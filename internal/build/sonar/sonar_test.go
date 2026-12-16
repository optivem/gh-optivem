package sonar

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func multitierConfig() *projectconfig.Config {
	return &projectconfig.Config{
		Sonar: projectconfig.Sonar{Organization: "optivem"},
		System: projectconfig.System{
			Architecture: "multitier",
			Backend:      projectconfig.TierSpec{Path: "system/multitier/backend-dotnet", Lang: "dotnet", SonarProject: "optivem_greeter-multitier-backend-dotnet"},
			Frontend:     projectconfig.TierSpec{Path: "./system/multitier/frontend-react/", Lang: "typescript", SonarProject: "optivem_greeter-multitier-frontend-react"},
		},
		SystemTest: projectconfig.TierSpec{Path: "system-test/java", Lang: "java", SonarProject: "optivem_greeter-tests-java"},
	}
}

func TestResolve(t *testing.T) {
	cfg := multitierConfig()
	p, err := Resolve(cfg, "system/multitier/frontend-react")
	if err != nil {
		t.Fatal(err)
	}
	if p.Lang != "typescript" || p.Key != "optivem_greeter-multitier-frontend-react" || p.Organization != "optivem" || p.Role != RoleSystem {
		t.Errorf("frontend = %+v", p)
	}
	if p.Name() != "greeter-multitier-frontend-react" {
		t.Errorf("Name() = %q", p.Name())
	}
	if p, err := Resolve(cfg, "./system-test/java/"); err != nil || p.Role != RoleSystemTest {
		t.Errorf("system-test = %+v, %v", p, err)
	}
	_, err = Resolve(cfg, "nope")
	if err == nil || !strings.Contains(err.Error(), "system/multitier/backend-dotnet") {
		t.Errorf("unknown path: want an error listing the projects, got %v", err)
	}
	cfg.Sonar.Organization = ""
	if _, err := Resolve(cfg, "system-test/java"); err == nil {
		t.Error("no organization accepted")
	}
	cfg = multitierConfig()
	cfg.SystemTest.SonarProject = ""
	if _, err := Resolve(cfg, "system-test/java"); err == nil {
		t.Error("no sonar-project accepted")
	}
}

func TestProjects_Monolith(t *testing.T) {
	cfg := &projectconfig.Config{
		Sonar:      projectconfig.Sonar{Organization: "o"},
		System:     projectconfig.System{Architecture: "monolith", Path: "system/monolith/java", Lang: "java", SonarProject: "o_s"},
		SystemTest: projectconfig.TierSpec{Path: "system-test/java", Lang: "java", SonarProject: "o_t"},
	}
	got := Projects(cfg)
	if len(got) != 2 || got[0].Path != "system/monolith/java" || got[1].Role != RoleSystemTest {
		t.Errorf("Projects = %+v", got)
	}
}

func TestPlan(t *testing.T) {
	java := Project{Path: "p", Lang: "java", Key: "o_k", Organization: "o", Role: RoleSystem}
	steps, err := Plan(java, "dir", "tok", nil)
	if err != nil || len(steps) != 1 || !steps[0].Sonar {
		t.Fatalf("java: %+v %v", steps, err)
	}
	argv := strings.Join(steps[0].Argv, " ")
	for _, want := range []string{"gradlew", " build sonar", "-Dsonar.projectKey=o_k", "-Dsonar.token=tok", "-Dsonar.scanner.skipJreProvisioning=true"} {
		if !strings.Contains(argv, want) {
			t.Errorf("java argv lacks %q: %s", want, argv)
		}
	}
	java.Role = RoleSystemTest
	steps, _ = Plan(java, "dir", "tok", nil)
	if argv := strings.Join(steps[0].Argv, " "); !strings.Contains(argv, "classes testClasses sonar") {
		t.Errorf("java system-test argv: %s", argv)
	}

	ts := Project{Path: "p", Lang: "typescript", Key: "o_k", Organization: "o", Role: RoleSystemTest}
	steps, _ = Plan(ts, "dir", "tok", nil)
	argv = strings.Join(steps[0].Argv, " ")
	for _, want := range []string{"npx -y sonarqube-scanner", "-Dsonar.projectName=k", "-Dsonar.organization=o", "-Dsonar.sources=src,tests"} {
		if !strings.Contains(argv, want) {
			t.Errorf("typescript argv lacks %q: %s", want, argv)
		}
	}

	dn := Project{Path: "p", Lang: "dotnet", Key: "o_k", Organization: "o", Role: RoleSystem}
	steps, err = Plan(dn, "dir", "tok", []string{"App.sln"})
	if err != nil || len(steps) != 4 {
		t.Fatalf("dotnet: %+v %v", steps, err)
	}
	if !steps[0].Tolerant || !steps[1].Sonar || steps[2].Sonar || !steps[3].Sonar {
		t.Errorf("dotnet step kinds: %+v", steps)
	}
	if got := strings.Join(steps[1].Argv, " "); !strings.Contains(got, "begin /k:o_k /n:k /o:o") {
		t.Errorf("begin: %s", got)
	}
	if got := strings.Join(steps[2].Argv, " "); got != "dotnet build App.sln --no-incremental" {
		t.Errorf("build: %s", got)
	}
	if _, err := Plan(dn, "dir", "tok", []string{"a.sln", "b.slnx"}); err == nil {
		t.Error("two solutions accepted")
	}
	if _, err := Plan(Project{Lang: "go"}, "dir", "tok", nil); err == nil {
		t.Error("unknown language accepted")
	}
}

func TestPlan_Properties(t *testing.T) {
	props := map[string]string{
		"sonar.exclusions":                                "**/Legacy/**",
		"sonar.issue.ignore.multicriteria":                "e1",
		"sonar.issue.ignore.multicriteria.e1.ruleKey":     "csharpsquid:S2699",
		"sonar.issue.ignore.multicriteria.e1.resourceKey": "Tests/**",
	}
	dn := Project{Path: "p", Lang: "dotnet", Key: "o_k", Organization: "o", Role: RoleSystem, Properties: props}
	steps, err := Plan(dn, "dir", "tok", nil)
	if err != nil {
		t.Fatal(err)
	}
	begin := strings.Join(steps[1].Argv, " ")
	if !strings.HasSuffix(begin, "/d:sonar.token=tok /d:sonar.exclusions=**/Legacy/** /d:sonar.issue.ignore.multicriteria=e1 "+
		"/d:sonar.issue.ignore.multicriteria.e1.resourceKey=Tests/** /d:sonar.issue.ignore.multicriteria.e1.ruleKey=csharpsquid:S2699") {
		t.Errorf("dotnet begin: %s", begin)
	}
	if end := strings.Join(steps[3].Argv, " "); strings.Contains(end, "exclusions") {
		t.Errorf("dotnet end carries properties: %s", end)
	}

	java := Project{Path: "p", Lang: "java", Key: "o_k", Organization: "o", Role: RoleSystem, Properties: map[string]string{"sonar.exclusions": "x/**"}}
	steps, _ = Plan(java, "dir", "tok", nil)
	if argv := strings.Join(steps[0].Argv, " "); !strings.HasSuffix(argv, " -Dsonar.exclusions=x/**") {
		t.Errorf("java argv: %s", argv)
	}

	ts := Project{Path: "p", Lang: "typescript", Key: "o_k", Organization: "o", Role: RoleSystem, Properties: map[string]string{"sonar.sources": "lib", "sonar.exclusions": "y"}}
	steps, _ = Plan(ts, "dir", "tok", nil)
	argv := strings.Join(steps[0].Argv, " ")
	if strings.Count(argv, "sonar.sources") != 1 || !strings.Contains(argv, "-Dsonar.sources=lib") || !strings.HasSuffix(argv, " -Dsonar.exclusions=y") {
		t.Errorf("typescript argv: %s", argv)
	}

	for _, bad := range []string{"sonar.token", "sonar.projectKey", " "} {
		dn.Properties = map[string]string{bad: "x"}
		if _, err := Plan(dn, "dir", "tok", nil); err == nil {
			t.Errorf("property %q accepted", bad)
		}
	}
}

func TestProjects_Properties(t *testing.T) {
	cfg := multitierConfig()
	cfg.System.Backend.SonarProperties = map[string]string{"sonar.exclusions": "**/wwwroot/lib/**"}
	p, err := Resolve(cfg, "system/multitier/backend-dotnet")
	if err != nil || p.Properties["sonar.exclusions"] != "**/wwwroot/lib/**" {
		t.Errorf("backend = %+v, %v", p, err)
	}
}

func TestSolutionFiles(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"b.slnx", "a.sln", "x.csproj"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := SolutionFiles(dir); !reflect.DeepEqual(got, []string{"a.sln", "b.slnx"}) {
		t.Errorf("SolutionFiles = %v", got)
	}
}

func TestClassify(t *testing.T) {
	for out, want := range map[string]Verdict{
		"ERROR: Error 503 on https://sonarcloud.io/api/x":                           Transient,
		"Request failed with status code 502":                                       Transient,
		"Response status code does not indicate success: 504 (Gateway Timeout)":     Transient,
		"connection reset by peer":                                                  Transient,
		"HTTP 401 Unauthorized":                                                     Hard,
		"Project key 'x' does not exist":                                            Hard,
		"compilation failed":                                                        Hard,
		"Failed to query JRE metadata: HTTP 403 Forbidden":                          Transient,
		"Error 500 on https://x\n\tat org.sonar.UnauthorizedException.of(X.java:1)": Transient,
	} {
		if got := Classify(out); got != want {
			t.Errorf("Classify(%q) = %v, want %v", out, got, want)
		}
	}
}

// fakeExec fails each call with the next output in outs ("" = success).
type fakeExec struct {
	outs  []string
	calls [][]string
}

func (f *fakeExec) exec(_ string, argv []string, out io.Writer) error {
	f.calls = append(f.calls, argv)
	i := len(f.calls) - 1
	if i >= len(f.outs) || f.outs[i] == "" {
		return nil
	}
	io.WriteString(out, f.outs[i])
	return errors.New("exit status 1")
}

func runner(f *fakeExec, slept *[]time.Duration) Runner {
	return Runner{Exec: f.exec, Sleep: func(d time.Duration) { *slept = append(*slept, d) }, Out: io.Discard}
}

func sonarStep() []Step { return []Step{{Label: "Code analysis", Argv: []string{"scan"}, Sonar: true}} }

func TestRun_RetriesTransientThenPasses(t *testing.T) {
	var slept []time.Duration
	f := &fakeExec{outs: []string{"Error 502 on https://sonarcloud.io", "connection reset", ""}}
	res, err := runner(f, &slept).Run("d", sonarStep())
	if err != nil || res.Skipped || len(f.calls) != 3 {
		t.Errorf("res=%+v err=%v calls=%d", res, err, len(f.calls))
	}
	if len(slept) != 2 || slept[0] != 5*time.Second || slept[1] != 15*time.Second {
		t.Errorf("slept %v", slept)
	}
}

func TestRun_OutageSkips(t *testing.T) {
	var slept []time.Duration
	o := "Error 503 on https://sonarcloud.io/api"
	f := &fakeExec{outs: []string{o, o, o, o}}
	steps := append(sonarStep(), Step{Label: "after", Argv: []string{"after"}})
	res, err := runner(f, &slept).Run("d", steps)
	if err != nil || !res.Skipped || !strings.Contains(res.Warning, "after 4 attempts") {
		t.Errorf("res=%+v err=%v", res, err)
	}
	if len(f.calls) != 4 {
		t.Errorf("an outage stops the scan: calls = %d", len(f.calls))
	}
}

func TestRun_TransientNon5xxExhaustedFails(t *testing.T) {
	var slept []time.Duration
	f := &fakeExec{outs: []string{"timed out", "timed out", "timed out", "timed out"}}
	if _, err := runner(f, &slept).Run("d", sonarStep()); err == nil {
		t.Error("exhausted non-5xx failure passed")
	}
}

func TestRun_HardFailFailsFast(t *testing.T) {
	var slept []time.Duration
	f := &fakeExec{outs: []string{"HTTP 401 Unauthorized"}}
	res, err := runner(f, &slept).Run("d", sonarStep())
	if err == nil || res.Skipped || len(f.calls) != 1 || len(slept) != 0 {
		t.Errorf("auth failure: res=%+v err=%v calls=%d", res, err, len(f.calls))
	}
}

func TestRun_BuildAndTolerantSteps(t *testing.T) {
	var slept []time.Duration
	steps := []Step{
		{Label: "install", Argv: []string{"install"}, Tolerant: true},
		{Label: "Build", Argv: []string{"build"}},
	}
	f := &fakeExec{outs: []string{"already installed", "Error 503 on https://x"}}
	if _, err := runner(f, &slept).Run("d", steps); err == nil || len(f.calls) != 2 {
		t.Errorf("a failed build step must fail once, not retry: err=%v calls=%d", err, len(f.calls))
	}
}

// The Java step runs with cmd.Dir = dir, so the wrapper must be named
// relative to that dir, never joined with dir again (a relative -c path
// would make it <dir>/<dir>/gradlew).
func TestPlan_JavaWrapperIsRelativeToStepDir(t *testing.T) {
	java := Project{Path: "p", Lang: "java", Key: "o_k", Organization: "o", Role: RoleSystem}
	steps, err := Plan(java, filepath.Join("system", "monolith", "java"), "tok", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "." + string(filepath.Separator) + "gradlew"
	if runtime.GOOS == "windows" {
		want += ".bat"
	}
	if got := steps[0].Argv[0]; got != want {
		t.Errorf("argv[0] = %q, want %q", got, want)
	}
}

func TestWriteOutput_FailsWhenOutputFileCannotBeOpened(t *testing.T) {
	t.Setenv("GITHUB_OUTPUT", filepath.Join(t.TempDir(), "missing-dir", "out"))
	if err := WriteOutput(Result{}); err == nil {
		t.Error("WriteOutput returned nil for an unwritable GITHUB_OUTPUT")
	}
}

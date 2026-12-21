package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestNewTestRunCmdRepeatableTestFlag verifies cobra's StringSliceVar
// wiring on --test: the flag is repeatable AND comma-separated, and an
// absent flag yields an empty slice (no filter).
func TestNewTestRunCmdRepeatableTestFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"repeated --test", []string{"--test", "T1", "--test", "T2"}, []string{"T1", "T2"}},
		{"comma-separated value", []string{"--test", "T1,T2"}, []string{"T1", "T2"}},
		{"mixed repeat + comma", []string{"--test", "T1,T2", "--test", "T3"}, []string{"T1", "T2", "T3"}},
		{"single value", []string{"--test", "Only"}, []string{"Only"}},
		{"flag absent", []string{}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := newTestRunCmd()
			if err := cmd.ParseFlags(c.args); err != nil {
				t.Fatalf("ParseFlags(%v): %v", c.args, err)
			}
			got, err := cmd.Flags().GetStringSlice("test")
			if err != nil {
				t.Fatalf("GetStringSlice: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// TestNewTestRunCmdRepeatableSuiteFlag verifies cobra's StringSliceVar
// wiring on --suite: the flag is repeatable AND comma-separated, and an
// absent flag yields an empty slice (run-all-suites behavior).
func TestNewTestRunCmdRepeatableSuiteFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
	}{
		{"repeated --suite", []string{"--suite", "A", "--suite", "B"}, []string{"A", "B"}},
		{"comma-separated value", []string{"--suite", "A,B"}, []string{"A", "B"}},
		{"mixed repeat + comma", []string{"--suite", "A,B", "--suite", "C"}, []string{"A", "B", "C"}},
		{"single value", []string{"--suite", "Only"}, []string{"Only"}},
		{"flag absent", []string{}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := newTestRunCmd()
			if err := cmd.ParseFlags(c.args); err != nil {
				t.Fatalf("ParseFlags(%v): %v", c.args, err)
			}
			got, err := cmd.Flags().GetStringSlice("suite")
			if err != nil {
				t.Fatalf("GetStringSlice: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// TestValidateSuiteTestCombo guards the rejection path for the
// --test + multi-`--suite` combination. The helper exists precisely so
// this can be exercised without mocking os.Exit.
func TestValidateSuiteTestCombo(t *testing.T) {
	cases := []struct {
		name    string
		suites  []string
		tests   []string
		wantErr bool
	}{
		{"no suites, no tests", nil, nil, false},
		{"no suites, one test", nil, []string{"T1"}, false},
		{"single suite, no tests", []string{"A"}, nil, false},
		{"single suite, one test", []string{"A"}, []string{"T1"}, false},
		{"single suite, multiple tests", []string{"A"}, []string{"T1", "T2"}, false},
		{"multiple suites, no tests", []string{"A", "B"}, nil, false},
		{"multiple suites, one test (rejected)", []string{"A", "B"}, []string{"T1"}, true},
		{"multiple suites, multiple tests (rejected)", []string{"A", "B"}, []string{"T1", "T2"}, true},
		// Regression guard: `--suite=acceptance` is a single raw value
		// (the group alias) and must pass validation even with --test.
		// Expansion to multiple canonical suite ids happens *after* this
		// check (see newTestRunCmd Run). A future "tighten the validator"
		// patch that forgets the alias case would break the workflow literal
		// `suite: acceptance` at process-flow.yaml:761,769.
		{"acceptance alias with --test (single raw value)", []string{"acceptance"}, []string{"T1"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateSuiteTestCombo(c.suites, c.tests)
			if (err != nil) != c.wantErr {
				t.Fatalf("got err=%v, wantErr=%v", err, c.wantErr)
			}
			if err == nil {
				return
			}
			msg := err.Error()
			for _, want := range []string{"--test", "--suite", "narrow to a single --suite"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error message missing %q hint, got: %v", want, err)
				}
			}
		})
	}
}

// runnerResolveSetup neutralizes the persistent --config / $GH_OPTIVEM_CONFIG
// state so a resolver test sees only the YAML it explicitly seeded in tmpDir.
// Sets up: $GH_OPTIVEM_CONFIG = <tmpDir>/gh-optivem.yaml (so projectconfig's
// resolver picks the seeded file), projectConfigPath cleared, original
// projectConfigPath restored via t.Cleanup. Callers seed the YAML themselves.
func runnerResolveSetup(t *testing.T, tmpDir string) {
	t.Helper()
	t.Setenv(projectconfig.EnvVar, filepath.Join(tmpDir, projectconfig.Path))
	saved := projectConfigPath
	projectConfigPath = ""
	t.Cleanup(func() { projectConfigPath = saved })
}

// writeYAMLConfig persists pc to tmpDir/gh-optivem.yaml so the resolver under
// test can pick it up via $GH_OPTIVEM_CONFIG. Skips Validate (the tests want
// to exercise the bare system.config: / system-test.config: fields without
// setting up a full architecture-shaped config).
func writeYAMLConfig(t *testing.T, tmpDir, systemConfig, testConfig string) {
	t.Helper()
	// project.url is mandatory in any loadable gh-optivem.yaml; the value
	// is irrelevant to these path-resolution tests but must be present so
	// projectconfig.Load returns a non-nil cfg rather than a Validate error.
	body := "project:\n  provider: github\n  url: https://github.com/orgs/acme/projects/1\n"
	if systemConfig != "" {
		body += "system:\n  config: " + systemConfig + "\n"
	}
	if testConfig != "" {
		body += "system-test:\n  config: " + testConfig + "\n"
	}
	if err := os.WriteFile(filepath.Join(tmpDir, projectconfig.Path), []byte(body), 0o644); err != nil {
		t.Fatalf("seed gh-optivem.yaml: %v", err)
	}
}

// TestResolveSystemPath_YAMLUsedWhenSet: YAML field set → YAML value.
func TestResolveSystemPath_YAMLUsedWhenSet(t *testing.T) {
	tmp := t.TempDir()
	runnerResolveSetup(t, tmp)
	writeYAMLConfig(t, tmp, "yaml/systems.json", "")

	got, err := resolveSystemPath()
	if err != nil {
		t.Fatalf("resolveSystemPath: %v", err)
	}
	if got != "yaml/systems.json" {
		t.Errorf("got %q, want yaml/systems.json (YAML field should be used)", got)
	}
}

// TestResolveSystemPath_EmptyYAMLErrors: gh-optivem.yaml exists but
// system.config: is empty → hard error pointing at the field plus --config.
// Runner commands no longer fall back to a default ./systems.yaml.
func TestResolveSystemPath_EmptyYAMLErrors(t *testing.T) {
	tmp := t.TempDir()
	runnerResolveSetup(t, tmp)
	writeYAMLConfig(t, tmp, "", "")

	_, err := resolveSystemPath()
	if err == nil {
		t.Fatalf("resolveSystemPath: want error, got nil")
	}
	for _, want := range []string{"system.config", "--config"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q hint: %v", want, err)
		}
	}
}

// TestResolveSystemPath_MissingYAMLErrors: no gh-optivem.yaml at the
// resolved path → hard error pointing the operator at `gh optivem config
// init` plus --config. Mirrors `gh optivem init`'s hard-error contract.
func TestResolveSystemPath_MissingYAMLErrors(t *testing.T) {
	tmp := t.TempDir()
	// Point $GH_OPTIVEM_CONFIG at a path inside tmp that we *don't* seed,
	// so the resolver attempts to load a file that doesn't exist.
	t.Setenv(projectconfig.EnvVar, filepath.Join(tmp, projectconfig.Path))
	saved := projectConfigPath
	projectConfigPath = ""
	t.Cleanup(func() { projectConfigPath = saved })

	_, err := resolveSystemPath()
	if err == nil {
		t.Fatalf("resolveSystemPath: want error, got nil")
	}
	for _, want := range []string{"no gh-optivem.yaml", "gh optivem config init", "--config"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q hint: %v", want, err)
		}
	}
}

// TestResolveTestsPath_YAMLUsedWhenSet mirrors the system case.
func TestResolveTestsPath_YAMLUsedWhenSet(t *testing.T) {
	tmp := t.TempDir()
	runnerResolveSetup(t, tmp)
	writeYAMLConfig(t, tmp, "", "yaml/tests.json")

	got, err := resolveTestsPath()
	if err != nil {
		t.Fatalf("resolveTestsPath: %v", err)
	}
	if got != "yaml/tests.json" {
		t.Errorf("got %q, want yaml/tests.json (YAML field should be used)", got)
	}
}

// TestResolveTestsPath_EmptyYAMLErrors mirrors the system case for
// system-test.config:.
func TestResolveTestsPath_EmptyYAMLErrors(t *testing.T) {
	tmp := t.TempDir()
	runnerResolveSetup(t, tmp)
	writeYAMLConfig(t, tmp, "", "")

	_, err := resolveTestsPath()
	if err == nil {
		t.Fatalf("resolveTestsPath: want error, got nil")
	}
	for _, want := range []string{"system-test.config", "--config"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q hint: %v", want, err)
		}
	}
}

// TestResolveTestsPath_MissingYAMLErrors mirrors the system case for a
// missing gh-optivem.yaml.
func TestResolveTestsPath_MissingYAMLErrors(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv(projectconfig.EnvVar, filepath.Join(tmp, projectconfig.Path))
	saved := projectConfigPath
	projectConfigPath = ""
	t.Cleanup(func() { projectConfigPath = saved })

	_, err := resolveTestsPath()
	if err == nil {
		t.Fatalf("resolveTestsPath: want error, got nil")
	}
	for _, want := range []string{"no gh-optivem.yaml", "gh optivem config init", "--config"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q hint: %v", want, err)
		}
	}
}

// TestNewTestRunCmdUseCaseFlag verifies --use-case is a repeatable,
// comma-separated StringSlice like --test.
func TestNewTestRunCmdUseCaseFlag(t *testing.T) {
	cmd := newTestRunCmd()
	if err := cmd.ParseFlags([]string{"--use-case", "UC-001,UC-003.2", "--use-case", "UC-004"}); err != nil {
		t.Fatal(err)
	}
	got, err := cmd.Flags().GetStringSlice("use-case")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"UC-001", "UC-003.2", "UC-004"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestResolveUseCaseSelectionRejectsTestCombo checks the mutual exclusion is
// enforced before any config is read.
func TestResolveUseCaseSelectionRejectsTestCombo(t *testing.T) {
	if _, err := resolveUseCaseSelection([]string{"UC-001"}, []string{"T1"}, false, "."); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("want mutual-exclusion error, got %v", err)
	}
	sel, err := resolveUseCaseSelection(nil, []string{"T1"}, false, ".")
	if err != nil || sel.Active() {
		t.Fatalf("no --use-case must be inactive, got %+v, %v", sel, err)
	}
}

// TestLoadSpecUseCasesReadsSpecDir checks the spec: section's specDir is
// honoured and a missing spec dir is an error.
func TestLoadSpecUseCasesReadsSpecDir(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "gh-optivem.yaml")
	if err := os.WriteFile(cfg, []byte("spec:\n  specDir: specs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSpecUseCases(cfg); err == nil {
		t.Fatal("want error for a missing spec dir")
	}
	ucDir := filepath.Join(root, "specs", "UC-001-place-order")
	if err := os.MkdirAll(ucDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nid: UC-001\ntitle: Place Order\n---\n"
	if err := os.WriteFile(filepath.Join(ucDir, "acceptance-criteria.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	ucs, err := loadSpecUseCases(cfg)
	if err != nil || len(ucs) != 1 || ucs[0].ID != "UC-001" {
		t.Fatalf("got %+v, %v", ucs, err)
	}
}

// TestNewTestRunCmdMembershipProbeFlagIsHidden: the membership probe is opt-in
// through a hidden flag the ATDD verify runs pass, so a manual --suite never
// runs suites outside the selection.
func TestNewTestRunCmdMembershipProbeFlagIsHidden(t *testing.T) {
	f := newTestRunCmd().Flags().Lookup("membership-probe")
	if f == nil || !f.Hidden || f.DefValue != "false" {
		t.Fatalf("want a hidden bool --membership-probe defaulting to false, got %+v", f)
	}
}

// TestSpecResultFilesListsSpecResults: the merge lister follows the results
// path and the spec: section's exclude globs, and is nil without a
// gh-optivem.yaml.
func TestSpecResultFilesListsSpecResults(t *testing.T) {
	dir := t.TempDir()
	if specResultFiles(dir, "") != nil {
		t.Fatal("no gh-optivem.yaml must disable the merge")
	}
	for p, body := range map[string]string{
		"gh-optivem.yaml":                 "system-test:\n  path: results\n  lang: typescript\nspec:\n  exclude: \"results/junit-results/skip.xml\"\n",
		"results/junit-results/a.xml":     "<testsuite/>",
		"results/junit-results/skip.xml":  "<testsuite/>",
		"results/junit-results/sub/b.xml": "<testsuite/>",
		"elsewhere/other.xml":             "<testsuite/>",
	} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list := specResultFiles(dir, "")
	if list == nil {
		t.Fatal("want a lister")
	}
	got, err := list()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(dir, "results", "junit-results", "a.xml")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// specRunRepo writes a repo with two gh-optivem configs (java under
// system-test/java, dotnet under system-test/dotnet), no root
// gh-optivem.yaml, a spec: section in each and one JUnit result file per
// config.
func specRunRepo(t *testing.T) (root, javaCfg, dotnetCfg string) {
	t.Helper()
	root = t.TempDir()
	files := map[string]string{
		"gh-optivem-monolith-java.yaml":                          "system-test:\n  path: system-test/java\n  lang: java\nspec:\n  specDir: docs/use-cases\n",
		"gh-optivem-monolith-dotnet.yaml":                        "system-test:\n  path: system-test/dotnet\n  lang: dotnet\nspec:\n  specDir: docs/use-cases\n",
		"system-test/java/build/test-results/test/java.xml":      "<testsuite/>",
		"system-test/dotnet/SystemTests/TestResults/junit/a.xml": "<testsuite/>",
	}
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, filepath.Join(root, "gh-optivem-monolith-java.yaml"), filepath.Join(root, "gh-optivem-monolith-dotnet.yaml")
}

// listSpecResults runs the filtered run's result lister for root and returns
// the base names of the files it lists.
func listSpecResults(t *testing.T, root string) []string {
	t.Helper()
	list := specResultFiles(root, specProjectConfig())
	if list == nil {
		t.Fatal("specResultFiles = nil: the run would merge no spec results")
	}
	files, err := list()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, filepath.Base(f))
	}
	return names
}

func TestSpecResultFiles_ConfigFlag_ReadsThatConfigsResults(t *testing.T) {
	root, javaCfg, _ := specRunRepo(t)
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	t.Setenv(projectconfig.EnvVar, "")
	projectConfigPath = javaCfg

	if got := listSpecResults(t, root); !reflect.DeepEqual(got, []string{"java.xml"}) {
		t.Errorf("-c %s: results = %v, want [java.xml]", filepath.Base(javaCfg), got)
	}
}

func TestSpecResultFiles_EnvConfig_ReadsThatConfigsResults(t *testing.T) {
	root, _, dotnetCfg := specRunRepo(t)
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	t.Setenv(projectconfig.EnvVar, dotnetCfg)

	if got := listSpecResults(t, root); !reflect.DeepEqual(got, []string{"a.xml"}) {
		t.Errorf("GH_OPTIVEM_CONFIG=%s: results = %v, want [a.xml]", filepath.Base(dotnetCfg), got)
	}
}

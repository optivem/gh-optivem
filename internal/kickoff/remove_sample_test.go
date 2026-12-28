package kickoff

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

const sampleAllowTXT = `# Allowed sample references
text greeter  # the product name
text greeting_ready_selector|greetingpage  # the UI page object stays
path scripts/*sample*  # the removal tooling
`

// removeSampleRepo seeds a monolith java repo the way init + kickoff leave
// it: the renumbered use case folder, a sample-only system file, a shared
// file with a marked region, and the student's own use case.
func removeSampleRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"docs/use-cases/UC-000-greet-user/acceptance-criteria.md":      "UC-000.1\n",
		"docs/use-cases/UC-001-book-class/acceptance-criteria.md":      "UC-001.1 book a class\n",
		"docs/use-cases/README.md":                                     "# Use cases\n<!-- optivem-sample:begin -->\n| UC-000 | Greet User |\n<!-- optivem-sample:end -->\n| UC-001 | Book Class |\n",
		"system/src/main/java/com/acme/yoga/core/GreetingService.java": "class GreetingService {}\n",
		"system/src/main/java/com/acme/yoga/App.java":                  "class App {\n  // optivem-sample:begin\n  GreetingService greetings;\n  // optivem-sample:end\n}\n",
		"system-test/src/test/java/com/acme/yoga/GreetingPage.java":    "class GreetingPage {}\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const removeManifestYAML = `files:
  - docs/use-cases/UC-001-greet-user
  - system/monolith/java/src/main/java/com/mycompany/mygreeter/core/
  - system/monolith/dotnet/Controllers/GreetingController.cs
`

// stubRemoveSampleSeams stubs greeter, the compile and the file listing.
func stubRemoveSampleSeams(t *testing.T, root string, compileErr error) *int {
	t.Helper()
	origR, origM, origA, origC, origL := resolveTemplateRef, fetchSampleManifest, fetchSampleAllowList, runCompile, listRepoFiles
	t.Cleanup(func() {
		resolveTemplateRef, fetchSampleManifest, fetchSampleAllowList, runCompile, listRepoFiles = origR, origM, origA, origC, origL
	})
	resolveTemplateRef = func() (string, error) { return "meta-v1", nil }
	fetchSampleManifest = func(string) ([]byte, error) { return []byte(removeManifestYAML), nil }
	fetchSampleAllowList = func(string) ([]byte, error) { return []byte(sampleAllowTXT), nil }
	compiles := 0
	runCompile = func(string) (string, error) { compiles++; return "BUILD FAILED: App.java:3", compileErr }
	listRepoFiles = func(r string) ([]string, error) {
		var out []string
		err := filepath.WalkDir(r, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(r, p)
				out = append(out, filepath.ToSlash(rel))
			}
			return err
		})
		return out, err
	}
	return &compiles
}

var javaMonolith = SampleLayout{UseCases: "docs/use-cases", Arch: "monolith", Lang: "java", TestLang: "java", Owner: "acme", SystemName: "Yoga"}

func greenPublisher() *fakePublisher {
	return &fakePublisher{created: []Created{{ID: "1"}, {ID: "2"}}, closed: map[string]bool{"1": true}}
}

func TestRemoveSample_RefusesBeforeAnOwnStoryIsGreen(t *testing.T) {
	root := removeSampleRepo(t)
	compiles := stubRemoveSampleSeams(t, root, nil)
	fp := &fakePublisher{created: []Created{{ID: "1"}}, closed: map[string]bool{}}
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, Publisher: fp, Stdout: &bytes.Buffer{}})
	if !errors.Is(err, ErrNoStoryGreen) {
		t.Fatalf("err = %v, want ErrNoStoryGreen", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs/use-cases/UC-000-greet-user")); err != nil || *compiles != 0 {
		t.Errorf("the guard deleted or compiled: %v, compiles=%d", err, *compiles)
	}
}

// storyGH answers gh issue list with one closed story and one open one.
type storyGH struct{ reason string }

func (g storyGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	const open = `{"number":8,"title":"Cancel","body":"","state":"OPEN","stateReason":""}`
	if slices.Contains(args, "open") {
		return []byte("[" + open + "]"), nil
	}
	return []byte(`[{"number":7,"title":"Book","body":"","state":"CLOSED","stateReason":"` + g.reason + `"},` + open + "]"), nil
}

func TestOwnStoryGreen_OnlyAStoryClosedAsCompletedIsDone(t *testing.T) {
	for reason, want := range map[string]bool{"COMPLETED": true, "NOT_PLANNED": false, "DUPLICATE": false} {
		got, err := OwnStoryGreen(context.Background(), GitHubPublisher{GH: storyGH{reason}, Repo: "acme/shop"})
		if err != nil || got != want {
			t.Errorf("closed as %s: green = %v, %v; want %v", reason, got, err, want)
		}
	}
}

func TestOwnStoryGreen_MarkdownBoard(t *testing.T) {
	for column, want := range map[string]bool{"done": true, "acceptance-criteria-approved": false} {
		board := t.TempDir()
		writeFiles(t, board, map[string]string{column + "/story-kickoff-001-book.md": "# Book\n"})
		got, err := OwnStoryGreen(context.Background(), MarkdownPublisher{BoardDir: board})
		if err != nil || got != want {
			t.Errorf("in %s: green = %v, %v; want %v", column, got, err, want)
		}
	}
}

func TestRemoveSample_DeletesStripsAndChecks(t *testing.T) {
	root := removeSampleRepo(t)
	compiles := stubRemoveSampleSeams(t, root, nil)
	var out bytes.Buffer
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, Publisher: greenPublisher(), Stdout: &out})
	if err != nil {
		t.Fatalf("RemoveSample: %v\n%s", err, out.String())
	}
	for _, gone := range []string{"docs/use-cases/UC-000-greet-user", "system/src/main/java/com/acme/yoga/core"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s was not deleted", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "docs/use-cases/UC-001-book-class")); err != nil {
		t.Errorf("the student's own use case was touched: %v", err)
	}
	readme, _ := os.ReadFile(filepath.Join(root, "docs/use-cases/README.md"))
	if string(readme) != "# Use cases\n| UC-001 | Book Class |\n" {
		t.Errorf("README = %q", readme)
	}
	app, _ := os.ReadFile(filepath.Join(root, "system/src/main/java/com/acme/yoga/App.java"))
	if string(app) != "class App {\n}\n" {
		t.Errorf("App.java = %q", app)
	}
	if *compiles != 1 || !strings.Contains(out.String(), "Deleted 2 of the 2 sample path(s)") || !strings.Contains(out.String(), "Stripped 2 marked sample region(s) in 2 file(s)") {
		t.Errorf("compiles=%d out=%s", *compiles, out.String())
	}
}

func TestRemoveSample_ReadsGreeterAtTheRecordedRef(t *testing.T) {
	root := removeSampleRepo(t)
	stubRemoveSampleSeams(t, root, nil)
	var manifestRef, allowRef string
	fetchSampleManifest = func(ref string) ([]byte, error) { manifestRef = ref; return []byte(removeManifestYAML), nil }
	fetchSampleAllowList = func(ref string) ([]byte, error) { allowRef = ref; return []byte(sampleAllowTXT), nil }
	resolveTemplateRef = func() (string, error) {
		t.Error("the pinned ref was resolved despite a recorded one")
		return "meta-v9", nil
	}
	var out bytes.Buffer
	if err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, TemplateRef: "meta-v1.4.0", Publisher: greenPublisher(), Stdout: &out}); err != nil {
		t.Fatalf("RemoveSample: %v\n%s", err, out.String())
	}
	if manifestRef != "meta-v1.4.0" || allowRef != "meta-v1.4.0" {
		t.Errorf("read the manifest at %q and the allow list at %q, want the recorded meta-v1.4.0", manifestRef, allowRef)
	}
	if strings.Contains(out.String(), "records no template-ref") {
		t.Errorf("the fallback was announced despite a recorded ref:\n%s", out.String())
	}
}

func TestRemoveSample_FallsBackToThePinnedRefAndSaysSo(t *testing.T) {
	root := removeSampleRepo(t)
	stubRemoveSampleSeams(t, root, nil)
	var manifestRef string
	fetchSampleManifest = func(ref string) ([]byte, error) { manifestRef = ref; return []byte(removeManifestYAML), nil }
	var out bytes.Buffer
	if err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, Publisher: greenPublisher(), Stdout: &out}); err != nil {
		t.Fatalf("RemoveSample: %v\n%s", err, out.String())
	}
	if manifestRef != "meta-v1" || !strings.Contains(out.String(), "records no template-ref") || !strings.Contains(out.String(), "pinned ref meta-v1") {
		t.Errorf("manifest ref = %q; output:\n%s", manifestRef, out.String())
	}
}

func TestRemoveSample_RedCommitStageAndLeftoversExitNonZero(t *testing.T) {
	root := removeSampleRepo(t)
	if err := os.WriteFile(filepath.Join(root, "system/src/main/java/com/acme/yoga/Home.java"), []byte("// links to the greet page\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubRemoveSampleSeams(t, root, errors.New("exit status 1"))
	var out bytes.Buffer
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, Publisher: greenPublisher(), Stdout: &out})
	if err == nil || !strings.Contains(err.Error(), "commit stage") || !strings.Contains(err.Error(), "1 leftover") || !strings.Contains(err.Error(), "nothing was rolled back") {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"BUILD FAILED: App.java:3", "system/src/main/java/com/acme/yoga/Home.java:1: // links to the greet page"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "GreetingPage.java") {
		t.Errorf("an allowed reference (greetingpage) was reported:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(root, "docs/use-cases/UC-000-greet-user")); !os.IsNotExist(err) {
		t.Errorf("the delete was rolled back")
	}
}

func TestRemoveSample_MultirepoWithoutTheCloneDeletesNothing(t *testing.T) {
	root := removeSampleRepo(t)
	compiles := stubRemoveSampleSeams(t, root, nil)
	s := javaMonolith
	s.Multirepo = true
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: s, Publisher: greenPublisher(), Stdout: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") || !strings.Contains(err.Error(), "system/src/main/java/com/acme/yoga/core (system repo)") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs/use-cases/UC-000-greet-user")); err != nil || *compiles != 0 {
		t.Errorf("a removal with a clone missing changed something: %v, compiles=%d", err, *compiles)
	}
}

// writeFiles writes repo-relative files under root.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// multirepoSample seeds a multirepo monolith: the main repo with the use
// cases and the system tests, and a sibling system clone with the system code
// and its own gh-optivem.yaml.
func multirepoSample(t *testing.T) (main, system string) {
	t.Helper()
	parent := t.TempDir()
	main, system = filepath.Join(parent, "yoga"), filepath.Join(parent, "yoga-system")
	writeFiles(t, main, map[string]string{
		"docs/use-cases/UC-000-greet-user/acceptance-criteria.md": "UC-000.1\n",
		"docs/use-cases/README.md":                                "# Use cases\n<!-- optivem-sample:begin -->\n| UC-000 | Greet User |\n<!-- optivem-sample:end -->\n",
	})
	writeFiles(t, system, map[string]string{
		"gh-optivem.yaml": "kind: system\n",
		"system/src/main/java/com/acme/yoga/core/GreetingService.java": "class GreetingService {}\n",
		"system/src/main/java/com/acme/yoga/App.java":                  "class App {\n  // optivem-sample:begin\n  GreetingService greetings;\n  // optivem-sample:end\n}\n",
		"system/src/main/java/com/acme/yoga/Home.java":                 "// links to the greet page\n",
	})
	return main, system
}

func TestRemoveSample_MultirepoWorksInEverySiblingClone(t *testing.T) {
	main, system := multirepoSample(t)
	stubRemoveSampleSeams(t, main, nil)
	var compiled []string
	runCompile = func(r string) (string, error) {
		compiled = append(compiled, filepath.Base(r))
		if r == system {
			return "BUILD FAILED: App.java:3", errors.New("exit status 1")
		}
		return "", nil
	}
	s := javaMonolith
	s.Multirepo = true
	var out bytes.Buffer
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: main}, Sample: s, Clones: []SampleClone{{Repo: SampleRepoSystem, Root: system}}, Publisher: greenPublisher(), Stdout: &out})
	if err == nil || !strings.Contains(err.Error(), "is red in yoga-system") || !strings.Contains(err.Error(), "1 leftover") {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	for _, gone := range []string{filepath.Join(main, "docs/use-cases/UC-000-greet-user"), filepath.Join(system, "system/src/main/java/com/acme/yoga/core")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s was not deleted", gone)
		}
	}
	if app, _ := os.ReadFile(filepath.Join(system, "system/src/main/java/com/acme/yoga/App.java")); string(app) != "class App {\n}\n" {
		t.Errorf("App.java in the system clone = %q", app)
	}
	if readme, _ := os.ReadFile(filepath.Join(main, "docs/use-cases/README.md")); string(readme) != "# Use cases\n" {
		t.Errorf("README = %q", readme)
	}
	if strings.Join(compiled, ",") != "yoga,yoga-system" {
		t.Errorf("compiled in %v, want each repo", compiled)
	}
	for _, want := range []string{"yoga: Deleted 1 of the 1 sample path(s)", "yoga-system: Deleted 1 of the 1 sample path(s)", "yoga-system: Stripped 1 marked sample region(s) in 1 file(s)", "yoga-system: The commit stage is red", "yoga-system/system/src/main/java/com/acme/yoga/Home.java:1: // links to the greet page"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestRemoveSample_MultirepoBrokenMarkerInACloneDeletesNothing(t *testing.T) {
	main, system := multirepoSample(t)
	compiles := stubRemoveSampleSeams(t, main, nil)
	writeFiles(t, system, map[string]string{"system/Broken.java": "// optivem-sample:begin\n"})
	s := javaMonolith
	s.Multirepo = true
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: main}, Sample: s, Clones: []SampleClone{{Repo: SampleRepoSystem, Root: system}}, Publisher: greenPublisher(), Stdout: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "yoga-system/system/Broken.java") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(main, "docs/use-cases/UC-000-greet-user")); err != nil || *compiles != 0 {
		t.Errorf("deleted in the main repo despite a broken marker in a clone: %v, compiles=%d", err, *compiles)
	}
}

func TestSampleClonesFor(t *testing.T) {
	main, system := multirepoSample(t)
	cfg := &projectconfig.Config{RepoStrategy: projectconfig.RepoStrategyMonoRepo}
	if c, err := SampleClonesFor(cfg, main); err != nil || c != nil {
		t.Errorf("monorepo: %v, %v", c, err)
	}
	cfg.RepoStrategy = projectconfig.RepoStrategyMultiRepo
	cfg.System.Architecture = projectconfig.ArchMonolith
	cfg.System.Repo = "acme/yoga-system"
	if _, err := SampleClonesFor(cfg, main); err == nil || !strings.Contains(err.Error(), "repos:") {
		t.Errorf("a multirepo config without repos: is accepted: %v", err)
	}
	cfg.LocalRepos = []projectconfig.RepoEntry{{Path: "../yoga"}, {Path: "../yoga-system"}}
	c, err := SampleClonesFor(cfg, main)
	if err != nil || len(c) != 1 || c[0].Repo != SampleRepoSystem || c[0].Root != system {
		t.Fatalf("clones = %+v, err = %v", c, err)
	}
	cfg.LocalRepos = append(cfg.LocalRepos, projectconfig.RepoEntry{Path: "../yoga-frontend"})
	if _, err := SampleClonesFor(cfg, main); err == nil || !strings.Contains(err.Error(), "../yoga-frontend") || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Errorf("a missing clone is not named: %v", err)
	}
}

func TestRemoveSample_BrokenMarkersDeleteNothing(t *testing.T) {
	root := removeSampleRepo(t)
	stubRemoveSampleSeams(t, root, nil)
	if err := os.WriteFile(filepath.Join(root, "system/Broken.java"), []byte("// optivem-sample:begin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, Publisher: greenPublisher(), Stdout: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "system/Broken.java") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs/use-cases/UC-000-greet-user")); err != nil {
		t.Errorf("deleted despite a broken marker pair")
	}
}

func TestParseSampleAllowList(t *testing.T) {
	a, err := ParseSampleAllowList([]byte(sampleAllowTXT), "allow")
	if err != nil || len(a.Texts) != 2 || len(a.Paths) != 1 || !a.Paths[0].MatchString("scripts/tests/dry-run-sample-removal.test.sh") {
		t.Fatalf("a=%+v err=%v", a, err)
	}
	if _, err := ParseSampleAllowList([]byte("file x # bad\n"), "allow"); err == nil {
		t.Errorf("an unknown rule is accepted")
	}
}

func TestSampleLayoutFor(t *testing.T) {
	cfg := &projectconfig.Config{SystemName: "Yoga Studio", RepoStrategy: projectconfig.RepoStrategyMonoRepo}
	cfg.System.Architecture = projectconfig.ArchMultitier
	cfg.System.Backend = projectconfig.TierSpec{Repo: "acme/yoga", Lang: "java"}
	cfg.System.Frontend = projectconfig.TierSpec{Repo: "acme/yoga", Lang: "typescript"}
	cfg.SystemTest = projectconfig.TierSpec{Repo: "acme/yoga", Lang: "dotnet"}
	one := func(string) ([]string, error) { return []string{"react"}, nil }
	s, err := SampleLayoutFor(cfg, Layout{UseCases: "specs"}, one)
	if err != nil {
		t.Fatal(err)
	}
	want := SampleLayout{UseCases: "specs", Arch: "multitier", BackendLang: "java", FrontendFramework: "react", TestLang: "dotnet", Owner: "acme", SystemName: "Yoga Studio"}
	if s != want {
		t.Errorf("got %+v\nwant %+v", s, want)
	}
	two := func(string) ([]string, error) { return []string{"react", "vue"}, nil }
	if _, err := SampleLayoutFor(cfg, Layout{}, two); err == nil || !strings.Contains(err.Error(), "frontend framework") {
		t.Errorf("an ambiguous frontend framework is not refused: %v", err)
	}
	cfg.System.Architecture = projectconfig.ArchMicroservices
	if _, err := SampleLayoutFor(cfg, Layout{}, one); err == nil {
		t.Errorf("microservices is not refused")
	}
}

func TestSampleReminder(t *testing.T) {
	root := removeSampleRepo(t)
	l := Layout{Root: root}
	if got, err := SampleReminder(context.Background(), l, greenPublisher()); err != nil || got != RemoveSampleHint {
		t.Errorf("sample there, story green: %q, %v", got, err)
	}
	notGreen := &fakePublisher{created: []Created{{ID: "1"}}, closed: map[string]bool{}}
	if got, err := SampleReminder(context.Background(), l, notGreen); err != nil || got != "" {
		t.Errorf("no story green: %q, %v", got, err)
	}
	if err := os.RemoveAll(filepath.Join(root, "docs/use-cases/UC-000-greet-user")); err != nil {
		t.Fatal(err)
	}
	if got, err := SampleReminder(context.Background(), l, greenPublisher()); err != nil || got != "" {
		t.Errorf("sample removed: %q, %v", got, err)
	}
}

func TestRemoveSample_NeverRecreatesADeletedFileItStrips(t *testing.T) {
	root := removeSampleRepo(t)
	stubRemoveSampleSeams(t, root, nil)
	inside := filepath.Join(root, "docs/use-cases/UC-000-greet-user/README.md")
	if err := os.WriteFile(inside, []byte("a\n<!-- optivem-sample:begin -->\nb\n<!-- optivem-sample:end -->\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: javaMonolith, Publisher: greenPublisher(), Stdout: &out}); err != nil {
		t.Fatalf("RemoveSample: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, "docs/use-cases/UC-000-greet-user")); !os.IsNotExist(err) {
		t.Errorf("a stripped file re-created the deleted sample folder")
	}
	if !strings.Contains(out.String(), "Stripped 2 marked sample region(s) in 2 file(s)") {
		t.Errorf("a file inside a deleted target was counted as stripped:\n%s", out.String())
	}
}

func TestRemoveSample_RefusesATargetOutsideTheRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(parent, "UC-000-greet-user")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	stubRemoveSampleSeams(t, root, nil)
	s := javaMonolith
	s.UseCases = ".."
	err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: root}, Sample: s, Publisher: greenPublisher(), Stdout: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "outside the project root") || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a folder outside the root was deleted: %v", err)
	}
}

func TestCheckInsideRoot(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"..", "../x", "a/../../x", `a\..\..\x`, "C:x", "."} {
		if err := checkInsideRoot(root, bad); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
	if err := checkInsideRoot(root, "docs/use-cases/UC-000-greet-user"); err != nil {
		t.Errorf("a plain path is refused: %v", err)
	}
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "system")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if err := checkInsideRoot(root, "system/core"); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("a target under a symlinked folder is accepted: %v", err)
	}
}

func TestParseSampleManifest_RefusesWindowsEscapes(t *testing.T) {
	for _, bad := range []string{"files:\n  - a\\..\\..\\x\n", "files:\n  - C:x\n"} {
		if _, err := ParseSampleManifest([]byte(bad), "m"); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
}

// Only a clone without a gh-optivem.yaml skips its commit stage quietly; one
// that can't be read is reported with its repo and file.
func TestRemoveSample_CloneConfigMissingOrUnreadable(t *testing.T) {
	for name, tc := range map[string]struct {
		statErr error
		wantErr string
	}{
		"missing":    {statErr: fs.ErrNotExist},
		"unreadable": {statErr: fs.ErrPermission, wantErr: "gh-optivem.yaml in yoga-system cannot be read (permission denied)"},
	} {
		t.Run(name, func(t *testing.T) {
			main, system := multirepoSample(t)
			stubRemoveSampleSeams(t, main, nil)
			if err := os.Remove(filepath.Join(system, "system/src/main/java/com/acme/yoga/Home.java")); err != nil {
				t.Fatal(err)
			}
			orig := statConfig
			t.Cleanup(func() { statConfig = orig })
			statConfig = func(string) (os.FileInfo, error) { return nil, tc.statErr }
			s := javaMonolith
			s.Multirepo = true
			var out bytes.Buffer
			err := RemoveSample(context.Background(), RemoveSampleOptions{Layout: Layout{Root: main}, Sample: s, Clones: []SampleClone{{Repo: SampleRepoSystem, Root: system}}, Publisher: greenPublisher(), Stdout: &out})
			if tc.wantErr == "" {
				if err != nil || !strings.Contains(out.String(), "yoga-system: No gh-optivem.yaml here") {
					t.Errorf("err = %v\n%s", err, out.String())
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(out.String(), "No gh-optivem.yaml here") {
				t.Errorf("err = %v\n%s", err, out.String())
			}
		})
	}
}

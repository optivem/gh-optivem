package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/spec"
)

// copySpec ships shop's spec.yaml (results flattened to system-test/) and the
// use-case markdown, so `gh optivem spec check` and `spec generate` find their
// config in a scaffolded repo.
func TestCopySpec(t *testing.T) {
	t.Parallel()
	shop, repo := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(shop, "spec.yaml"), `specDir: docs/use-cases
results:
  - "system-test/java/build/test-results/**/*.xml"
  - "system-test/dotnet/TestResults/**/*.xml"
  - "system-test/typescript/test-results/**/*.xml"
exclude:
  - "**/legacy/**"
threshold: 90
`)
	if err := os.MkdirAll(filepath.Join(shop, "docs", "use-cases"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(shop, "docs", "use-cases", "UC-001-place-order.md"), "---\nid: UC-001\ntitle: Place Order\n---\n\n## Acceptance criteria\n- UC-001.1: myshop places an order.\n")

	copySpec(shop, repo, "java")

	cfg, err := spec.LoadConfig(filepath.Join(repo, "spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"system-test/build/test-results/**/*.xml",
		"system-test/TestResults/**/*.xml",
		"system-test/test-results/**/*.xml",
	}
	if strings.Join(cfg.Results, " ") != strings.Join(want, " ") {
		t.Errorf("results = %v, want %v", cfg.Results, want)
	}
	if cfg.SpecDir != "docs/use-cases" || strings.Join(cfg.Exclude, " ") != "**/legacy/**" || cfg.ThresholdValue() != 90 {
		t.Errorf("spec.yaml not carried over: %+v", cfg)
	}
	ucs, err := spec.LoadDir(filepath.Join(repo, cfg.SpecDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(ucs) != 1 || ucs[0].ID != "UC-001" {
		t.Errorf("use cases = %+v", ucs)
	}
}

// Each test language's results glob points at what its runner writes in the
// flat system-test/ layout: Java keeps shop's (flattened) Gradle JUnit XML
// glob; .NET and TypeScript replace it, whether shop wrote results as a scalar
// or a list, and leave the other keys alone.
func TestCopySpec_ResultsPerTestLang(t *testing.T) {
	t.Parallel()
	shopSpecs := map[string]string{
		"scalar": "specDir: docs/use-cases\nresults: \"system-test/java/build/test-results/**/*.xml\"\nexclude:\n  - \"**/legacy/**\"\nthreshold: 90\n",
		"list":   "specDir: docs/use-cases\nresults:\n  - \"system-test/java/build/test-results/**/*.xml\"\n  - \"system-test/dotnet/x/*.xml\"\nexclude:\n  - \"**/legacy/**\"\nthreshold: 90\n",
	}
	want := map[string]string{
		"java":       "system-test/build/test-results/**/*.xml",
		"dotnet":     "system-test/SystemTests/TestResults/junit/*.xml",
		"typescript": "system-test/junit-results/*.xml",
	}
	for shape, body := range shopSpecs {
		for lang, glob := range want {
			t.Run(shape+"-"+lang, func(t *testing.T) {
				t.Parallel()
				shop, repo := t.TempDir(), t.TempDir()
				writeFile(t, filepath.Join(shop, "spec.yaml"), body)
				if err := os.MkdirAll(filepath.Join(shop, "docs", "use-cases"), 0o755); err != nil {
					t.Fatal(err)
				}
				copySpec(shop, repo, lang)
				cfg, err := spec.LoadConfig(filepath.Join(repo, "spec.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				got := cfg.Results
				if lang == "java" && shape == "list" {
					got = got[:1]
				}
				if len(got) != 1 || got[0] != glob {
					t.Errorf("results = %v, want [%s]", cfg.Results, glob)
				}
				if cfg.SpecDir != "docs/use-cases" || strings.Join(cfg.Exclude, " ") != "**/legacy/**" || cfg.ThresholdValue() != 90 {
					t.Errorf("other keys not carried over: %+v", cfg)
				}
			})
		}
	}
}

// Shop's current layout: spec.yaml holds only the shared settings, each test
// language has its own spec-<lang>.yaml with that language's results (what the
// acceptance stage's spec-gate step reads), and the use cases live wherever
// spec.yaml's specDir says. The scaffold ships the test language's file with
// its results flattened and copies the use cases from specDir.
func TestCopySpec_PerLanguageConfigAndSpecDir(t *testing.T) {
	t.Parallel()
	const specDir = "docs/shared/specs/use-cases"
	langResults := map[string][2]string{
		"java":       {"system-test/java/build/test-results/**/*.xml", "system-test/build/test-results/**/*.xml"},
		"dotnet":     {"system-test/dotnet/SystemTests/TestResults/junit/*.xml", "system-test/SystemTests/TestResults/junit/*.xml"},
		"typescript": {"system-test/typescript/junit-results/*.xml", "system-test/junit-results/*.xml"},
	}
	for lang, results := range langResults {
		t.Run(lang, func(t *testing.T) {
			t.Parallel()
			checkPerLanguageSpec(t, lang, results[1], specDir, langResults)
		})
	}
}

// checkPerLanguageSpec scaffolds from a shop with one spec-<lang>.yaml per
// language and checks that only lang's file ships, with its results flattened
// to wantResults, and that the use cases are copied from specDir.
func checkPerLanguageSpec(t *testing.T, lang, wantResults, specDir string, langResults map[string][2]string) {
	t.Helper()
	shop, repo := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(shop, "spec.yaml"), "specDir: "+specDir+"\nexclude:\n  - \"**/legacy/**\"\nthreshold: 90\n")
	for other, r := range langResults {
		writeFile(t, filepath.Join(shop, "spec-"+other+".yaml"), "specDir: "+specDir+"\nresults: \""+r[0]+"\"\nthreshold: 90\n")
	}
	ucDir := filepath.Join(shop, filepath.FromSlash(specDir), "UC-001-place-order")
	if err := os.MkdirAll(ucDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ucDir, "acceptance-criteria.md"), "x\n")

	copySpec(shop, repo, lang)

	cfg, err := spec.LoadConfig(filepath.Join(repo, "spec-"+lang+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Results) != 1 || cfg.Results[0] != wantResults {
		t.Errorf("results = %v, want [%s]", cfg.Results, wantResults)
	}
	for other := range langResults {
		if other == lang {
			continue
		}
		if _, err := os.Stat(filepath.Join(repo, "spec-"+other+".yaml")); !os.IsNotExist(err) {
			t.Errorf("spec-%s.yaml shipped for test language %s", other, lang)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(specDir), "UC-001-place-order", "acceptance-criteria.md")); err != nil {
		t.Errorf("use cases not copied from specDir: %v", err)
	}
}

// A shop ref without spec.yaml / docs/use-cases is skipped, not fatal.
func TestCopySpec_AbsentInShop(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	copySpec(t.TempDir(), repo, "java")
	if _, err := os.Stat(filepath.Join(repo, "spec.yaml")); !os.IsNotExist(err) {
		t.Errorf("spec.yaml created without a shop source: %v", err)
	}
	if dirExists(filepath.Join(repo, "docs", "use-cases")) {
		t.Error("docs/use-cases created without a shop source")
	}
}

// checkScaffoldedSpec asserts the scaffolded repo carries a spec gate config whose
// results point into the flat system-test/ dir and whose specDir resolves to
// valid use cases, and that the lenient gate passes once every criterion has
// a passing tagged test (what the java acceptance suites produce).
func checkScaffoldedSpec(t *testing.T, repoDir, testLang string) {
	t.Helper()
	// The gate reads the test language's own config when shop ships one.
	cfgFile := specLangFile(testLang)
	if _, err := os.Stat(filepath.Join(repoDir, cfgFile)); os.IsNotExist(err) {
		cfgFile = "spec.yaml"
	}
	cfg, err := spec.LoadConfig(filepath.Join(repoDir, cfgFile))
	if err != nil {
		t.Fatalf("%s: %v", cfgFile, err)
	}
	if err := cfg.RequireResults(); err != nil {
		t.Fatal(err)
	}
	wantGlob, ok := specResultsGlobs[testLang]
	if !ok {
		wantGlob = Names.TargetSystemTestDir + "/build/test-results/**/*.xml"
	}
	if len(cfg.Results) != 1 || cfg.Results[0] != wantGlob {
		t.Errorf("results = %v, want [%s] for test language %s", cfg.Results, wantGlob, testLang)
	}
	for _, r := range cfg.Results {
		if !strings.HasPrefix(r, Names.TargetSystemTestDir+"/") {
			t.Errorf("results %q not under %s/", r, Names.TargetSystemTestDir)
		}
		for _, l := range specTestLangs {
			if strings.Contains(r, dirSystemTest+"/"+l+"/") {
				t.Errorf("results %q still names shop's per-language dir", r)
			}
		}
	}
	ucs, err := spec.LoadDir(filepath.Join(repoDir, cfg.SpecDir))
	if err != nil {
		t.Fatalf("specDir %s: %v", cfg.SpecDir, err)
	}
	if len(ucs) == 0 {
		t.Fatalf("no use cases under %s", cfg.SpecDir)
	}
	if errs := spec.Validate(ucs); len(errs) > 0 {
		t.Errorf("use-case validation: %v", errs)
	}
	var tests []spec.Test
	for _, uc := range ucs {
		for _, c := range uc.Criteria {
			tests = append(tests, spec.Test{Class: "AcceptanceTest", Method: c.ID, IDs: []string{c.ID},
				Results: []spec.Result{{Name: c.ID, Status: spec.StatusPassed}}})
		}
	}
	rep := spec.BuildReport(ucs, tests, cfg, spec.Options{Mode: spec.ModeLenient, Now: time.Now()})
	if err := spec.ApplyGate(&rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Gate.Passed {
		t.Errorf("lenient spec gate failed: %v", rep.Gate.Reasons)
	}
}

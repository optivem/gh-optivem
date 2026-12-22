package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/spec"
)

// writeShopSpecSection writes shop's gh-optivem config with settings (spec
// settings text, one key per line) as its spec: section; "" writes a config
// with no spec: section.
func writeShopSpecSection(t *testing.T, shop, settings string) {
	t.Helper()
	body := "system-test:\n  lang: java\n"
	if settings != "" {
		body += "spec:\n"
		for _, line := range strings.Split(strings.TrimRight(settings, "\n"), "\n") {
			body += "  " + line + "\n"
		}
	}
	writeFile(t, filepath.Join(shop, "gh-optivem-monolith-java.yaml"), body)
}

// copySpec copies the use cases from the specDir of shop's spec: section, and
// templateSpecSection carries the section with shop's system-test/<lang>/ paths
// flattened. No spec.yaml is written or read: a stale one in shop is ignored.
func TestCopySpec(t *testing.T) {
	t.Parallel()
	const specDir = "docs/shared/specs/use-cases"
	shop, repo := t.TempDir(), t.TempDir()
	writeShopSpecSection(t, shop, "specDir: "+specDir+"\nexclude:\n  - \"system-test/java/**/legacy/**\"\nthreshold: 90\n")
	writeFile(t, filepath.Join(shop, "spec.yaml"), "specDir: elsewhere\n")
	ucDir := filepath.Join(shop, filepath.FromSlash(specDir))
	if err := os.MkdirAll(ucDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ucDir, "UC-001-place-order.md"), "---\nid: UC-001\ntitle: Place Order\n---\n\n## Acceptance criteria\n- UC-001.1: myshop places an order.\n")

	copySpec(shop, repo)

	if _, err := os.Stat(filepath.Join(repo, "spec.yaml")); !os.IsNotExist(err) {
		t.Errorf("spec.yaml shipped: %v", err)
	}
	ucs, err := spec.LoadDir(filepath.Join(repo, filepath.FromSlash(specDir)))
	if err != nil || len(ucs) != 1 || ucs[0].ID != "UC-001" {
		t.Errorf("use cases = %+v, %v", ucs, err)
	}
	cfg, err := spec.ParseSection(templateSpecSection(shop))
	if err != nil || !cfg.Configured || cfg.SpecDir != specDir || cfg.ThresholdValue() != 90 || strings.Join(cfg.Exclude, " ") != Names.TargetSystemTestDir+"/**/legacy/**" {
		t.Errorf("spec: section = %+v, %v", cfg, err)
	}
}

// A template that still has spec.yaml (or spec-<lang>.yaml) and no spec:
// section has its settings migrated on a copy, not dropped, and the template
// itself is left unchanged.
// TODO(optivem/greeter#178): goes with the migrate fallback in templateSpecSection.
func TestShopSpecSection_LegacySpecYamlIsMigrated(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"spec.yaml", "spec-java.yaml"} {
		shop := t.TempDir()
		writeShopSpecSection(t, shop, "")
		writeFile(t, filepath.Join(shop, name), "threshold: 90\n")
		cfg, err := spec.ParseSection(templateSpecSection(shop))
		if err != nil || cfg.Threshold == nil || *cfg.Threshold != 90 {
			t.Errorf("%s: want threshold 90 from the migrated spec file, got %+v, %v", name, cfg, err)
		}
		if _, err := os.Stat(filepath.Join(shop, name)); err != nil {
			t.Errorf("%s: the template's spec file was changed: %v", name, err)
		}
		if data, _ := os.ReadFile(filepath.Join(shop, "gh-optivem-monolith-java.yaml")); strings.Contains(string(data), "spec:") {
			t.Errorf("%s: the template's gh-optivem config was changed: %s", name, data)
		}
	}
}

// A template with spec files and no gh-optivem config to migrate them into
// fails loudly, naming the template and the fix.
func TestShopSpecSection_LegacySpecYamlWithoutConfigIsFatal(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"spec.yaml", "spec-java.yaml"} {
		shop := t.TempDir()
		writeFile(t, filepath.Join(shop, name), "threshold: 90\n")
		func() {
			defer func() {
				r := recover()
				se, ok := r.(*log.StepError)
				if !ok || !strings.Contains(se.Msg, shop) || !strings.Contains(se.Msg, name) || !strings.Contains(se.Msg, "gh optivem migrate spec") {
					t.Errorf("%s: want a fatal naming the template, %s and migrate spec, got %v", name, name, r)
				}
			}()
			templateSpecSection(shop)
		}()
	}
}

// A shop ref without a spec: section or docs/use-cases is skipped, not fatal.
func TestCopySpec_AbsentInShop(t *testing.T) {
	t.Parallel()
	shop, repo := t.TempDir(), t.TempDir()
	writeShopSpecSection(t, shop, "")
	copySpec(shop, repo)
	if dirExists(filepath.Join(repo, "docs", "use-cases")) {
		t.Error("docs/use-cases created without a shop source")
	}
	if templateSpecSection(shop) != nil {
		t.Error("want no spec: section")
	}
}

// checkScaffoldedSpec asserts the scaffolded repo carries no spec.yaml or
// spec-<lang>.yaml (the settings are the spec: section templateSpecSection gives
// the scaffold's gh-optivem.yaml), that the results path derived for the test
// language points into the flat system-test/ dir, that specDir resolves to
// valid use cases, and that the lenient gate passes once every criterion has a
// passing tagged test (what the java acceptance suites produce).
func checkScaffoldedSpec(t *testing.T, shop, repoDir, testLang string) {
	t.Helper()
	cfg, err := spec.ParseSection(templateSpecSection(shop))
	if err != nil {
		t.Fatalf("spec: section: %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(repoDir, "spec*.yaml")); len(matches) != 0 {
		t.Errorf("spec files shipped: %v", matches)
	}
	results, err := spec.ResultsGlobs(testLang, Names.TargetSystemTestDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if !strings.HasPrefix(r, Names.TargetSystemTestDir+"/") {
			t.Errorf("results %q not under %s/", r, Names.TargetSystemTestDir)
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

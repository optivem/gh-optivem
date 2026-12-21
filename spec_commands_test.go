package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

const specTestUseCase = `---
id: UC-001
title: Place Order
---

# UC-001 Place Order

- UC-001.1: A valid order is placed.
- UC-001.2: Price is computed.
`

const specTestXML = `<testsuite name="s"><testcase name="shouldPlace" classname="c">
<properties><property name="tag" value="UC-001.1"/></properties></testcase></testsuite>`

func writeSpecFixture(t *testing.T, uc string) string {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "docs", "use-cases"), 0o755))
	must(os.MkdirAll(filepath.Join(dir, "build", "test-results"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "docs", "use-cases", "uc1.md"), []byte(uc), 0o644))
	must(os.WriteFile(filepath.Join(dir, "build", "test-results", "a.xml"), []byte(specTestXML), 0o644))
	must(os.WriteFile(filepath.Join(dir, "gh-optivem.yaml"), []byte("system-test:\n  path: .\n  lang: java\nspec:\n  threshold: 100\n"), 0o644))
	return filepath.Join(dir, "gh-optivem.yaml")
}

func TestSpecCheck_LenientPassesStrictFails(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	var out bytes.Buffer
	code, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient}, nil, &out, true)
	if err != nil || code != spec.ExitPass {
		t.Fatalf("lenient: code=%d err=%v out=%s", code, err, out.String())
	}
	out.Reset()
	code, err = runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeStrict}, nil, &out, true)
	if err != nil || code != spec.ExitGateFailed {
		t.Fatalf("strict: code=%d err=%v", code, err)
	}
	code, err = runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeStrict}, nil, &out, false)
	if err != nil || code != spec.ExitPass {
		t.Fatalf("status must not enforce: code=%d err=%v", code, err)
	}
}

func TestSpecCheck_JSONAndPRComment(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	var out bytes.Buffer
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient, JSON: true}, nil, &out, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"schemaVersion": 1`) {
		t.Errorf("missing JSON: %s", out.String())
	}
	out.Reset()
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient, PRComment: true}, nil, &out, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), spec.PRCommentMarker) {
		t.Errorf("missing marker: %s", out.String())
	}
}

func TestSpecCheck_StepSummaryAndHTML(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	html := filepath.Join(t.TempDir(), "r.html")
	var out bytes.Buffer
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient, HTML: html}, nil, &out, true); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{summary, html} {
		if fi, err := os.Stat(f); err != nil || fi.Size() == 0 {
			t.Errorf("%s not written: %v", f, err)
		}
	}
}

func TestSpecCheck_ConfigErrorsAreLoud(t *testing.T) {
	var out bytes.Buffer
	if _, err := runSpecCheck(specOptions{Config: filepath.Join(t.TempDir(), "gh-optivem.yaml"), Mode: spec.ModeLenient}, nil, &out, true); err == nil {
		t.Error("missing gh-optivem.yaml must error")
	}
	cfg := writeSpecFixture(t, specTestUseCase)
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: "bogus"}, nil, &out, true); err == nil {
		t.Error("unknown mode must error")
	}
	if err := os.Remove(filepath.Join(filepath.Dir(cfg), "build", "test-results", "a.xml")); err != nil {
		t.Fatal(err)
	}
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient}, nil, &out, true); err == nil || !strings.Contains(err.Error(), "no JUnit XML files matched") {
		t.Errorf("no results must error, got %v", err)
	}
}

func TestSpecValidate(t *testing.T) {
	var out bytes.Buffer
	code, err := runSpecValidate(specOptions{Config: writeSpecFixture(t, specTestUseCase)}, &out)
	if err != nil || code != 0 {
		t.Fatalf("valid: code=%d err=%v", code, err)
	}
	bad := strings.Replace(specTestUseCase, "UC-001.2", "UC-001.1", 1)
	code, err = runSpecValidate(specOptions{Config: writeSpecFixture(t, bad)}, &out)
	if err != nil || code != spec.ExitGateFailed {
		t.Fatalf("duplicate id: code=%d err=%v", code, err)
	}
}

// spec check derives its results path from the gh-optivem config's
// system-test; without one there is no results path, which is a configuration
// error.
func TestSpecCheck_NoSystemTestIsAnError(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	if err := os.WriteFile(cfg, []byte("spec:\n  threshold: 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient}, nil, &out, true); err == nil || !strings.Contains(err.Error(), "system-test") {
		t.Fatalf("want an error naming system-test, got %v", err)
	}
}

// With no spec: section the settings are the defaults (use cases in
// docs/use-cases, threshold 100); the section overrides them. A spec.yaml
// next to the config is not read.
func TestSpecCheck_SpecSectionDefaultsAndOverride(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	dir := filepath.Dir(cfg)
	if err := os.WriteFile(filepath.Join(dir, "spec.yaml"), []byte("threshold: 10\nspecDir: nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report := func(body string) string {
		t.Helper()
		if err := os.WriteFile(cfg, []byte("system-test:\n  path: .\n  lang: java\n"+body), 0o644); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient, JSON: true}, nil, &out, true); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		return out.String()
	}
	if got := report(""); !strings.Contains(got, `"threshold": 100`) || !strings.Contains(got, "UC-001.1") {
		t.Errorf("defaults: want threshold 100 and the docs/use-cases criteria, got %s", got)
	}
	if err := os.Rename(filepath.Join(dir, "docs", "use-cases"), filepath.Join(dir, "specs")); err != nil {
		t.Fatal(err)
	}
	if got := report("spec:\n  specDir: specs\n  threshold: 90\n"); !strings.Contains(got, `"threshold": 90`) || !strings.Contains(got, "UC-001.1") {
		t.Errorf("override: want threshold 90 and the specs criteria, got %s", got)
	}
}

// A repo of several per-language configs, each with a spec: section, and no
// gh-optivem.yaml: spec check run with each config (-c or GH_OPTIVEM_CONFIG)
// reads that config's results, so the gate stays per language.
func TestSpecCheck_PerLanguageConfigReadsItsOwnResults(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	failingXML := `<testsuite name="s"><testcase name="shouldPlace" classname="c">
<properties><property name="tag" value="UC-001.1"/></properties><failure message="boom"/></testcase></testsuite>`
	must(os.MkdirAll(filepath.Join(dir, "docs", "use-cases"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "docs", "use-cases", "uc1.md"), []byte(specTestUseCase), 0o644))
	javaResults := filepath.Join(dir, "system-test", "java", "build", "test-results")
	dotnetResults := filepath.Join(dir, "system-test", "dotnet", "SystemTests", "TestResults", "junit")
	must(os.MkdirAll(javaResults, 0o755))
	must(os.MkdirAll(dotnetResults, 0o755))
	must(os.WriteFile(filepath.Join(javaResults, "a.xml"), []byte(specTestXML), 0o644))
	must(os.WriteFile(filepath.Join(dotnetResults, "a.xml"), []byte(failingXML), 0o644))
	javaCfg := filepath.Join(dir, "gh-optivem-monolith-java.yaml")
	dotnetCfg := filepath.Join(dir, "gh-optivem-monolith-dotnet.yaml")
	must(os.WriteFile(javaCfg, []byte("system-test:\n  path: system-test/java\n  lang: java\nspec:\n  threshold: 100\n"), 0o644))
	must(os.WriteFile(dotnetCfg, []byte("system-test:\n  path: system-test/dotnet\n  lang: dotnet\nspec:\n  threshold: 100\n"), 0o644))

	saved := projectConfigPath
	t.Cleanup(func() { projectConfigPath = saved })

	// -c names the java config: its results pass the lenient gate.
	projectConfigPath = javaCfg
	t.Setenv(projectconfig.EnvVar, "")
	var out bytes.Buffer
	code, err := runSpecCheck(specOptions{Config: specProjectConfig(), Mode: spec.ModeLenient}, nil, &out, true)
	if err != nil || code != spec.ExitPass {
		t.Fatalf("-c java: code=%d err=%v out=%s", code, err, out.String())
	}

	// GH_OPTIVEM_CONFIG names the dotnet config: its failing result fails it.
	projectConfigPath = ""
	t.Setenv(projectconfig.EnvVar, dotnetCfg)
	out.Reset()
	code, err = runSpecCheck(specOptions{Config: specProjectConfig(), Mode: spec.ModeLenient}, nil, &out, true)
	if err != nil || code != spec.ExitGateFailed {
		t.Fatalf("GH_OPTIVEM_CONFIG dotnet: code=%d err=%v out=%s", code, err, out.String())
	}

	// Neither set: no gh-optivem.yaml in the working directory is a
	// configuration error.
	t.Chdir(dir)
	t.Setenv(projectconfig.EnvVar, "")
	if _, err := runSpecCheck(specOptions{Config: specProjectConfig(), Mode: spec.ModeLenient}, nil, &out, true); err == nil || !strings.Contains(err.Error(), "gh-optivem.yaml") {
		t.Fatalf("no config: want an error naming gh-optivem.yaml, got %v", err)
	}
}

// A retired spec.yaml named as the config is refused, not read as a
// gh-optivem config with no spec: section.
func TestSpecCommands_RejectSpecYAML(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	old := filepath.Join(filepath.Dir(cfg), "spec.yaml")
	if err := os.WriteFile(old, []byte("threshold: 90\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if _, err := runSpecValidate(specOptions{Config: old}, &out); err == nil || !strings.Contains(err.Error(), "migrate spec") {
		t.Errorf("validate: want a spec.yaml refusal, got %v", err)
	}
	if _, err := runSpecCheck(specOptions{Config: old, Mode: spec.ModeLenient}, nil, &out, true); err == nil || !strings.Contains(err.Error(), "migrate spec") {
		t.Errorf("check: want a spec.yaml refusal, got %v", err)
	}
	if _, err := runSpecGenerate(specGenerateOptions{Config: filepath.Join(filepath.Dir(cfg), "spec-java.yaml")}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "migrate spec") {
		t.Errorf("generate: want a spec-<lang>.yaml refusal, got %v", err)
	}
}

// The spec commands have no --config of their own: the global -c/--config
// names the gh-optivem config they read.
func TestSpecCommands_UseTheGlobalConfigFlag(t *testing.T) {
	for _, cmd := range []*cobra.Command{newSpecCheckCmd(), newSpecStatusCmd(), newSpecValidateCmd(), newSpecGenerateCmd()} {
		if c := cmd.LocalFlags().Lookup("config"); c != nil {
			t.Errorf("%s: a local --config shadows the global gh-optivem config flag", cmd.Name())
		}
		if c := cmd.Flags().ShorthandLookup("c"); c != nil {
			t.Errorf("%s: a local -c shadows the global gh-optivem config flag", cmd.Name())
		}
	}
}

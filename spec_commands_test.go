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
	must(os.WriteFile(filepath.Join(dir, "spec.yaml"), []byte("threshold: 100\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "gh-optivem.yaml"), []byte("system-test:\n  path: .\n  lang: java\n"), 0o644))
	return filepath.Join(dir, "spec.yaml")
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
	if _, err := runSpecCheck(specOptions{Config: filepath.Join(t.TempDir(), "spec.yaml"), Mode: spec.ModeLenient}, nil, &out, true); err == nil {
		t.Error("missing spec.yaml must error")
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

// spec check derives its results path from gh-optivem.yaml next to spec.yaml;
// without it there is no results path, which is a configuration error.
func TestSpecCheck_NoProjectConfigIsAnError(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	if err := os.Remove(filepath.Join(filepath.Dir(cfg), "gh-optivem.yaml")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := runSpecCheck(specOptions{Config: cfg, Mode: spec.ModeLenient}, nil, &out, true); err == nil || !strings.Contains(err.Error(), "gh-optivem.yaml") {
		t.Fatalf("want an error naming gh-optivem.yaml, got %v", err)
	}
}

// A legacy spec config (e.g. spec-java.yaml with results:, read through
// --config) keeps working without a gh-optivem.yaml.
func TestSpecCheck_LegacyResultsKeyStillWorks(t *testing.T) {
	cfg := writeSpecFixture(t, specTestUseCase)
	dir := filepath.Dir(cfg)
	if err := os.Remove(filepath.Join(dir, "gh-optivem.yaml")); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "spec-java.yaml")
	if err := os.WriteFile(legacy, []byte("results: \"**/test-results/*.xml\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := runSpecCheck(specOptions{Config: legacy, Mode: spec.ModeLenient}, nil, &out, true)
	if err != nil || code != spec.ExitPass {
		t.Fatalf("legacy results: code=%d err=%v out=%s", code, err, out.String())
	}
}

// A repo of several per-language configs and one spec.yaml, with no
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
	must(os.WriteFile(filepath.Join(dir, "spec.yaml"), []byte("threshold: 100\n"), 0o644))
	javaResults := filepath.Join(dir, "system-test", "java", "build", "test-results")
	dotnetResults := filepath.Join(dir, "system-test", "dotnet", "SystemTests", "TestResults", "junit")
	must(os.MkdirAll(javaResults, 0o755))
	must(os.MkdirAll(dotnetResults, 0o755))
	must(os.WriteFile(filepath.Join(javaResults, "a.xml"), []byte(specTestXML), 0o644))
	must(os.WriteFile(filepath.Join(dotnetResults, "a.xml"), []byte(failingXML), 0o644))
	javaCfg := filepath.Join(dir, "gh-optivem-monolith-java.yaml")
	dotnetCfg := filepath.Join(dir, "gh-optivem-monolith-dotnet.yaml")
	must(os.WriteFile(javaCfg, []byte("system-test:\n  path: system-test/java\n  lang: java\n"), 0o644))
	must(os.WriteFile(dotnetCfg, []byte("system-test:\n  path: system-test/dotnet\n  lang: dotnet\n"), 0o644))
	specCfg := filepath.Join(dir, "spec.yaml")

	saved := projectConfigPath
	t.Cleanup(func() { projectConfigPath = saved })

	// -c names the java config: its results pass the lenient gate.
	projectConfigPath = javaCfg
	t.Setenv(projectconfig.EnvVar, "")
	var out bytes.Buffer
	code, err := runSpecCheck(specOptions{Config: specCfg, ProjectConfig: specProjectConfig(), Mode: spec.ModeLenient}, nil, &out, true)
	if err != nil || code != spec.ExitPass {
		t.Fatalf("-c java: code=%d err=%v out=%s", code, err, out.String())
	}

	// GH_OPTIVEM_CONFIG names the dotnet config: its failing result fails it.
	projectConfigPath = ""
	t.Setenv(projectconfig.EnvVar, dotnetCfg)
	out.Reset()
	code, err = runSpecCheck(specOptions{Config: specCfg, ProjectConfig: specProjectConfig(), Mode: spec.ModeLenient}, nil, &out, true)
	if err != nil || code != spec.ExitGateFailed {
		t.Fatalf("GH_OPTIVEM_CONFIG dotnet: code=%d err=%v out=%s", code, err, out.String())
	}

	// Neither set: no gh-optivem.yaml next to spec.yaml is a configuration error.
	t.Setenv(projectconfig.EnvVar, "")
	if _, err := runSpecCheck(specOptions{Config: specCfg, ProjectConfig: specProjectConfig(), Mode: spec.ModeLenient}, nil, &out, true); err == nil || !strings.Contains(err.Error(), "gh-optivem.yaml") {
		t.Fatalf("no config: want an error naming gh-optivem.yaml, got %v", err)
	}
}

// spec check and status take -c, bound to the gh-optivem config, while their
// --config keeps naming spec.yaml.
func TestSpecReportCommands_TakeShortC(t *testing.T) {
	for _, cmd := range []*cobra.Command{newSpecCheckCmd(), newSpecStatusCmd()} {
		f := cmd.Flags().ShorthandLookup("c")
		if f == nil || f.Name != specProjectConfigFlag {
			t.Errorf("%s: want -c bound to --%s, got %v", cmd.Name(), specProjectConfigFlag, f)
		}
		if c := cmd.Flags().Lookup("config"); c == nil || c.DefValue != defaultSpecConfig {
			t.Errorf("%s: --config must keep naming spec.yaml, got %v", cmd.Name(), c)
		}
	}
}

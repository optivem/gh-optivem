package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// seedSuitesConfig writes a valid config at path whose system-test tier names
// system-test/tests.yaml, and also a legacy suite when legacy is set.
func seedSuitesConfig(t *testing.T, path string, legacy bool) {
	t.Helper()
	f := monolithMonorepoFlags()
	f.Repo = "sky-travel"
	if _, err := configinit.Run(f, path, false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	var out []string
	for i, l := range lines {
		out = append(out, l)
		if strings.TrimRight(l, "\r") == "system-test:" && i+1 < len(lines) {
			indent := lines[i+1][:len(lines[i+1])-len(strings.TrimLeft(lines[i+1], " "))]
			out = append(out, indent+"config: system-test/tests.yaml")
			if legacy {
				out = append(out, indent+"suites:", indent+indent+"legacy: system-test/tests.legacy.yaml")
			}
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPickSuiteSelector(t *testing.T) {
	withSuites := projectconfig.TierSpec{Config: "tests.yaml", Suites: map[string]string{"legacy": "tests.legacy.yaml"}}
	cases := []struct {
		name   string
		tier   projectconfig.TierSpec
		in     []string
		picked string
		rest   []string
		err    bool
	}{
		{"no suites map keeps every value", projectconfig.TierSpec{Config: "tests.yaml"}, []string{"legacy", "smoke"}, "", []string{"legacy", "smoke"}, false},
		{"legacy picks the tests config", withSuites, []string{"legacy", "smoke"}, "legacy", []string{"smoke"}, false},
		{"latest picks the default", withSuites, []string{"latest"}, "latest", nil, false},
		{"suite ids only", withSuites, []string{"smoke"}, "", []string{"smoke"}, false},
		{"two selectors", withSuites, []string{"latest", "legacy"}, "", nil, true},
	}
	for _, tc := range cases {
		picked, rest, err := pickSuiteSelector(tc.tier, tc.in)
		if (err != nil) != tc.err {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		if !tc.err && (picked != tc.picked || !reflect.DeepEqual(rest, tc.rest)) {
			t.Errorf("%s: got %q %v, want %q %v", tc.name, picked, rest, tc.picked, tc.rest)
		}
	}
}

func TestResolveTestsPath_Suite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gh-optivem.yaml")
	seedSuitesConfig(t, path, true)
	prevPath, prevSuite := projectConfigPath, systemTestSuite
	t.Cleanup(func() { projectConfigPath, systemTestSuite = prevPath, prevSuite })
	projectConfigPath = path

	systemTestSuite = ""
	latest, err := resolveTestsPath()
	if err != nil || latest != "system-test/tests.yaml" {
		t.Errorf("default suite = %q, %v; want the latest tests config", latest, err)
	}
	systemTestSuite = "legacy"
	if got, err := resolveTestsPath(); err != nil || got != "system-test/tests.legacy.yaml" {
		t.Errorf("--suite legacy = %q, %v", got, err)
	}
	systemTestSuite = "nightly"
	if _, err := resolveTestsPath(); err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Errorf("--suite nightly: err = %v; want not declared", err)
	}
}

func TestResolveTestsPath_NoSuitesMapUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gh-optivem.yaml")
	seedSuitesConfig(t, path, false)
	prevPath, prevSuite := projectConfigPath, systemTestSuite
	t.Cleanup(func() { projectConfigPath, systemTestSuite = prevPath, prevSuite })
	projectConfigPath, systemTestSuite = path, ""
	cfg, _, err := loadProjectConfigForRunner()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := resolveTestsPath(); err != nil || got != cfg.SystemTest.Config {
		t.Errorf("resolveTestsPath = %q, %v; want system-test.config %q", got, err, cfg.SystemTest.Config)
	}
}

func TestRunAllConfigs_TestRunsEverySuite(t *testing.T) {
	dir := t.TempDir()
	seedSuitesConfig(t, filepath.Join(dir, "gh-optivem-a.yaml"), true)
	seedSuitesConfig(t, filepath.Join(dir, "gh-optivem-b.yaml"), false)
	t.Chdir(dir)
	prevRun, prevPath := runSelfForConfig, projectConfigPath
	t.Cleanup(func() { runSelfForConfig, projectConfigPath = prevRun, prevPath })
	projectConfigPath = ""
	var calls []string
	runSelfForConfig = func(cfg string, args []string) error {
		calls = append(calls, filepath.Base(cfg)+" "+strings.Join(args, " "))
		return nil
	}
	if err := runAllConfigs("test", true, testAllConfigsArgs(false, false, false, true)); err != nil {
		t.Fatal(err)
	}
	want := []string{"gh-optivem-a.yaml test --restart", "gh-optivem-a.yaml test --restart --suite legacy", "gh-optivem-b.yaml test --restart"}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("test calls = %v, want %v", calls, want)
	}
	calls = nil
	if err := runAllConfigs("compile", false, []string{"compile"}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Errorf("compile runs each config once: %v", calls)
	}
}

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config/configinit"
)

func writeConfigs(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func baseNames(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = filepath.Base(p)
	}
	return out
}

func TestDiscoverAllConfigs(t *testing.T) {
	dir := t.TempDir()
	writeConfigs(t, dir, "gh-optivem-multitier-java.yaml", "gh-optivem-monolith-java.yaml",
		"gh-optivem-monolith-java-legacy.yaml", "gh-optivem.yaml", "gh-optivem-progress.yaml", "other.yaml")
	got, err := discoverAllConfigs(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gh-optivem-monolith-java.yaml", "gh-optivem-multitier-java.yaml"}; !reflect.DeepEqual(baseNames(got), want) {
		t.Errorf("without legacy = %v, want %v", baseNames(got), want)
	}
	got, _ = discoverAllConfigs(dir, true)
	if len(got) != 3 || filepath.Base(got[0]) != "gh-optivem-monolith-java-legacy.yaml" {
		t.Errorf("with legacy = %v", baseNames(got))
	}
	if _, err := discoverAllConfigs(t.TempDir(), true); err == nil {
		t.Error("no configs: want an error")
	}
	onlyProgress := t.TempDir()
	writeConfigs(t, onlyProgress, "gh-optivem-progress.yaml")
	if got, err := discoverAllConfigs(onlyProgress, true); err == nil {
		t.Errorf("only the kickoff progress file: got %v, want an error", baseNames(got))
	}
}

func TestFanOutConfigs_RunsEveryConfigAndSummarises(t *testing.T) {
	var out bytes.Buffer
	var ran []string
	outcomes := fanOutConfigs(&out, []string{"a.yaml", "b.yaml", "c.yaml"}, func(cfg string) error {
		ran = append(ran, cfg)
		if cfg == "b.yaml" {
			return errors.New("boom")
		}
		return nil
	})
	if !reflect.DeepEqual(ran, []string{"a.yaml", "b.yaml", "c.yaml"}) {
		t.Errorf("a failure must not stop the fan-out: ran %v", ran)
	}
	err := printConfigSummary(&out, "compile", outcomes)
	if err == nil || !strings.Contains(err.Error(), "1 of 3") || !strings.Contains(err.Error(), "b.yaml") {
		t.Errorf("summary error = %v", err)
	}
	s := out.String()
	if strings.Count(s, "SUMMARY") != 1 || !strings.Contains(s, "FAILED") || strings.Count(s, "PASSED") != 2 {
		t.Errorf("summary:\n%s", s)
	}

	out.Reset()
	if err := printConfigSummary(&out, "compile", fanOutConfigs(&out, []string{"a.yaml"}, func(string) error { return nil })); err != nil {
		t.Errorf("all passed: %v", err)
	}
}

func TestRunAllConfigs_RefusesExplicitConfig(t *testing.T) {
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = "gh-optivem-x.yaml"
	if err := runAllConfigs("compile", false, []string{"compile"}); err == nil {
		t.Error("--all-configs with -c: want an error")
	}
}

func TestRunAllConfigs_SpawnsOnePerConfig(t *testing.T) {
	dir := t.TempDir()
	writeConfigs(t, dir, "gh-optivem-a.yaml", "gh-optivem-a-legacy.yaml", "gh-optivem-b.yaml")
	t.Chdir(dir)
	prevRun, prevPath := runSelfForConfig, projectConfigPath
	t.Cleanup(func() { runSelfForConfig, projectConfigPath = prevRun, prevPath })
	projectConfigPath = ""
	var calls []string
	runSelfForConfig = func(cfg string, args []string) error {
		calls = append(calls, filepath.Base(cfg)+" "+strings.Join(args, " "))
		return nil
	}
	if err := runAllConfigs("compile", false, []string{"compile"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"gh-optivem-a.yaml compile", "gh-optivem-b.yaml compile"}; !reflect.DeepEqual(calls, want) {
		t.Errorf("compile calls = %v, want %v", calls, want)
	}
	calls = nil
	if err := runAllConfigs("test", true, testAllConfigsArgs(false, false, false, true)); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0] != "gh-optivem-a-legacy.yaml test --restart" {
		t.Errorf("test calls = %v (legacy included, --restart passed on)", calls)
	}
}

func TestTestAllConfigsArgs(t *testing.T) {
	if got := testAllConfigsArgs(true, true, true, true); !reflect.DeepEqual(got, []string{"test", "--assume-running", "--wait", "--take-over", "--restart"}) {
		t.Errorf("all flags: %v", got)
	}
	if got := testAllConfigsArgs(false, false, false, false); !reflect.DeepEqual(got, []string{"test"}) {
		t.Errorf("no flags: %v", got)
	}
}

func TestRunConfigForAll_Validate(t *testing.T) {
	dir := t.TempDir()
	f := monolithMonorepoFlags()
	f.Repo = "sky-travel"
	if _, err := configinit.Run(f, filepath.Join(dir, "gh-optivem-monolith-java.yaml"), false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh-optivem-broken.yaml"), []byte("repo-strategy: bogus\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	var out bytes.Buffer
	err := runConfigForAll(&out, dir, "config validate", func(p string) error { _, err := runConfigValidate(p); return err })
	if err == nil || !strings.Contains(err.Error(), "gh-optivem-broken.yaml") || strings.Contains(err.Error(), "monolith-java") {
		t.Errorf("validate --all-configs error = %v", err)
	}
	if !strings.Contains(out.String(), "repo-strategy") {
		t.Errorf("summary lacks the failure:\n%s", out.String())
	}
}

func TestRunConfigPreflightAll_ReportsEveryFailingConfig(t *testing.T) {
	dir := t.TempDir()
	if _, err := configinit.Run(monolithMonorepoFlags(), filepath.Join(dir, "gh-optivem-monolith-java.yaml"), false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gh-optivem-broken.yaml"), []byte("repo-strategy: bogus\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	var out bytes.Buffer
	// The seeded config's tier directories do not exist, so it fails preflight too.
	err := runConfigPreflightAll(&out, dir, offlinePreflightOpts(dir, dir))
	if err == nil || !strings.Contains(err.Error(), "2 of 2 config(s) failed") ||
		!strings.Contains(err.Error(), "gh-optivem-broken.yaml") || !strings.Contains(err.Error(), "gh-optivem-monolith-java.yaml") {
		t.Errorf("preflight --all-configs error = %v", err)
	}
	if !strings.Contains(out.String(), "SUMMARY: config preflight") {
		t.Errorf("no summary:\n%s", out.String())
	}
}

func TestRunConfigPreflightAll_NoConfig_Errors(t *testing.T) {
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	dir := t.TempDir()
	if err := runConfigPreflightAll(&bytes.Buffer{}, dir, offlinePreflightOpts(dir, dir)); err == nil {
		t.Fatal("expected an error with no config")
	}
}

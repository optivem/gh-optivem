package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestCloudCmd_Subcommands(t *testing.T) {
	cmd := newCloudCmd()
	if sub, _, err := cmd.Find([]string{"settings"}); err != nil || sub.Name() != "settings" || sub.Flags().Lookup("env") == nil {
		t.Errorf("cloud settings not registered with --env: %v", err)
	}
	for _, name := range []string{"setup", "teardown", "domains", "view-all", "teardown-all"} {
		sub, _, err := cmd.Find([]string{name})
		if err != nil || sub.Name() != name {
			t.Errorf("cloud %s not registered: %v", name, err)
			continue
		}
		if !sub.DisableFlagParsing {
			t.Errorf("cloud %s parses flags; script args such as --yes must reach the script", name)
		}
	}
	root := newRootCmd()
	if c, _, err := root.Find([]string{"cloud", "setup"}); err != nil || c.Name() != "setup" {
		t.Errorf("root does not route cloud setup: %v", err)
	}
}

func TestCloudFlavorOf(t *testing.T) {
	multi := &projectconfig.Config{System: projectconfig.System{Architecture: "multitier", Lang: "java",
		Backend: projectconfig.TierSpec{Lang: "dotnet"}}}
	if arch, lang := cloudFlavorOf(multi); arch != "multitier" || lang != "dotnet" {
		t.Errorf("multitier: %s %s", arch, lang)
	}
	mono := &projectconfig.Config{System: projectconfig.System{Architecture: "monolith", Lang: "typescript"}}
	if arch, lang := cloudFlavorOf(mono); arch != "monolith" || lang != "typescript" {
		t.Errorf("monolith: %s %s", arch, lang)
	}
}

func TestCloudRepoFlavor_NoConfig(t *testing.T) {
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = filepath.Join(t.TempDir(), "gh-optivem.yaml")
	arch, lang, err := cloudRepoFlavor()
	if err != nil || arch != "" || lang != "" {
		t.Errorf("missing config: want no flavor and no error, got %q %q %v", arch, lang, err)
	}
	broken := filepath.Join(t.TempDir(), "gh-optivem.yaml")
	if err := os.WriteFile(broken, []byte("system: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	projectConfigPath = broken
	if _, _, err := cloudRepoFlavor(); err == nil {
		t.Error("broken config: want an error, never a silent run without rewrites")
	}
}

func TestCloudExitCode(t *testing.T) {
	if got := cloudExitCode(nil); got != 0 {
		t.Errorf("nil: %d", got)
	}
	if got := cloudExitCode(errors.New("boom")); got != 1 {
		t.Errorf("start failure: %d", got)
	}
}

func TestRunCloudSettings_WritesStepOutputs(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	repo := t.TempDir()
	ghOut := filepath.Join(t.TempDir(), "github_output")
	if err := os.WriteFile(ghOut, []byte("earlier=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runCloudSettings("qa", repo, &out, ghOut); err != nil {
		t.Fatalf("settings: %v", err)
	}
	if !strings.Contains(out.String(), "memory=1Gi\n") || !strings.Contains(out.String(), "database-provider=neon\n") {
		t.Errorf("printed settings lack the defaults:\n%s", out.String())
	}
	data, err := os.ReadFile(ghOut)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "earlier=1\n"+out.String() {
		t.Errorf("GITHUB_OUTPUT: want the earlier line plus the printed settings, got:\n%s", data)
	}
}

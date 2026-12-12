package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestNewCharacterizeCmd_Wiring: a top-level, argument-free command with the
// shared driver flags and no ticket flags.
func TestNewCharacterizeCmd_Wiring(t *testing.T) {
	t.Parallel()
	root := newRootCmd()
	cmd, _, err := root.Find([]string{"characterize"})
	if err != nil || cmd == nil || cmd.Name() != "characterize" {
		t.Fatalf("root cmd has no top-level characterize (found=%v, err=%v)", cmd, err)
	}
	if cmd.GroupID != "project" {
		t.Errorf("GroupID = %q, want project (beside kickoff)", cmd.GroupID)
	}
	for _, name := range []string{"approve", "feedback", "headless", "manual-agents", "workspace", "log-file", "log-level", "verbose", "keep-runs", "keep-run-history", "show-prompt"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("missing flag --%s", name)
		}
	}
	for _, name := range []string{"issue", "target", "channel", "autonomous"} {
		if cmd.Flags().Lookup(name) != nil {
			t.Errorf("unexpected ticket/deprecated flag --%s", name)
		}
	}
	if err := cmd.Args(cmd, []string{"42"}); err == nil {
		t.Error("Args should reject a positional argument")
	}
	if err := cmd.Args(cmd, nil); err != nil {
		t.Errorf("Args should accept no arguments, got %v", err)
	}
	if strings.Contains(cmd.Long+cmd.Example, "shop") {
		t.Error("help text must use myorg/myrepo-style placeholders, not shop")
	}
}

// TestCharacterizeReferenceFlag: --reference is shared with implement and
// must name an existing directory.
func TestCharacterizeReferenceFlag(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"characterize", "implement"} {
		cmd, _, err := newRootCmd().Find([]string{verb})
		if err != nil || cmd.Flags().Lookup("reference") == nil {
			t.Errorf("%s: missing --reference (%v)", verb, err)
		}
	}
	dir := t.TempDir()
	if err := (&driverRunFlags{reference: dir, keepRuns: 10, keepRunHistory: 100}).validate(); err != nil {
		t.Errorf("an existing directory must be accepted: %v", err)
	}
	if err := (&driverRunFlags{reference: dir + "/missing", keepRuns: 10, keepRunHistory: 100}).validate(); err == nil {
		t.Error("a missing directory must be rejected")
	}
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (&driverRunFlags{reference: file, keepRuns: 10, keepRunHistory: 100}).validate(); err == nil {
		t.Error("a file must be rejected")
	}
}

// writeCharacterizeConfig writes cfg as <workspace>/shop/gh-optivem.yaml (the
// clone of myorg/shop under the workspace) and returns the workspace and the
// config path.
func writeCharacterizeConfig(t *testing.T, cfg *projectconfig.Config) (workspace, configPath string) {
	t.Helper()
	workspace = t.TempDir()
	clone := filepath.Join(workspace, "shop")
	if err := os.MkdirAll(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	configPath = filepath.Join(clone, "gh-optivem.yaml")
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return workspace, configPath
}

// TestRequireSystemTestProject_MissingNamesInit: with no system test project,
// characterize stops before anything runs (requireSystemTestProject runs
// before runDriverCommand, so no agent is dispatched) and names
// `gh optivem init` (optivem/gh-optivem#304).
func TestRequireSystemTestProject_MissingNamesInit(t *testing.T) {
	t.Parallel()
	noSystemTest := minimalMonolithConfig(t)
	noSystemTest.SystemTest = projectconfig.TierSpec{}
	wsNoTier, pathNoTier := writeCharacterizeConfig(t, noSystemTest)
	wsNoDir, pathNoDir := writeCharacterizeConfig(t, minimalMonolithConfig(t))

	cases := map[string]struct{ configPath, workspace, why string }{
		"no gh-optivem.yaml":     {filepath.Join(t.TempDir(), "gh-optivem.yaml"), "", "no "},
		"no system-test section": {pathNoTier, wsNoTier, "declares no system-test"},
		"system-test path gone":  {pathNoDir, wsNoDir, "does not exist"},
	}
	for name, tc := range cases {
		err := requireSystemTestProject(tc.configPath, tc.workspace, tc.workspace)
		if err == nil {
			t.Errorf("%s: want an error, got nil", name)
			continue
		}
		if !strings.Contains(err.Error(), "`gh optivem init`") || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: error %q should name `gh optivem init` and say %q", name, err, tc.why)
		}
	}
}

// TestRequireSystemTestProject_PresentRunsAsBefore: with the system test
// project on disk, the check passes and characterize goes on to the driver.
func TestRequireSystemTestProject_PresentRunsAsBefore(t *testing.T) {
	t.Parallel()
	cfg := minimalMonolithConfig(t)
	workspace, configPath := writeCharacterizeConfig(t, cfg)
	if err := os.MkdirAll(filepath.Join(workspace, "shop", cfg.SystemTest.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := requireSystemTestProject(configPath, workspace, workspace); err != nil {
		t.Errorf("requireSystemTestProject = %v, want nil", err)
	}
}

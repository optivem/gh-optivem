package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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

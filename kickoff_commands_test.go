package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestKickoffCmdShape(t *testing.T) {
	cmd := newKickoffCmd()
	for _, flag := range []string{"description", "description-file", "mockups", "mockups-as-is", "from-scratch", "yes", "feedback", "approve", "no-commit", "redo", "autopilot", "status", "ui"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("missing --%s", flag)
		}
	}
	phase, _, err := cmd.Find([]string{"phase"})
	if err != nil || phase.Name() != "phase" || !phase.Hidden {
		t.Fatalf("phase subcommand must exist and be hidden: %v", err)
	}
}

func TestKickoffUI_RefusesTheUnattendedFlags(t *testing.T) {
	for _, other := range []string{"--approve", "--status"} {
		cmd := newKickoffCmd()
		cmd.SetArgs([]string{"--ui", other})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "ui") {
			t.Errorf("--ui %s: error = %v", other, err)
		}
	}
}

func TestKickoffRegisteredOnRoot(t *testing.T) {
	cmd, _, err := newRootCmd().Find([]string{"kickoff"})
	if err != nil || cmd.Name() != "kickoff" {
		t.Fatalf("kickoff not registered: %v", err)
	}
}

// Old scripts still pass --autopilot, and a removed step can still be named.
// Both are refused before the config is read.
func TestKickoff_NamesTheUseCaseCommandForWhatItNoLongerDoes(t *testing.T) {
	for _, args := range [][]string{{"--autopilot"}, {"--autopilot", "--approve"}, {"--redo", "use-cases"}, {"--redo", "stories"}} {
		t.Chdir(t.TempDir())
		cmd := newKickoffCmd()
		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		f := &kickoffFlags{autopilot: args[0] == "--autopilot"}
		if args[0] == "--redo" {
			f.redo = args[1]
		}
		if err := runKickoff(cmd, f); err == nil || !strings.Contains(err.Error(), "gh optivem use-case UC-NNN") {
			t.Errorf("%v: error = %v", args, err)
		}
	}
	if long := newKickoffCmd().Long; strings.Contains(long, "autopilot") || !strings.Contains(long, "gh optivem use-case --help") {
		t.Errorf("the help text:\n%s", long)
	}
}

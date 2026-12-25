package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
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

// With every step approved a plain kickoff opens the page. Unfinished steps, a
// flag and a run without a terminal stay as they are.
func TestKickoff_OpensThePageOnceEverythingIsApproved(t *testing.T) {
	root := t.TempDir()
	o := kickoff.Options{Layout: kickoff.Layout{Root: root}, Interactive: true, Commits: kickoff.GitCommitter{Root: root}}
	for f, text := range map[string]string{kickoff.ProductFile: "A booking site for small yoga studios where members book classes.", kickoff.PrototypeDir + "/index.html": "<h1>x</h1>", o.Layout.DiagramFile(): "UC-001", o.Layout.ContextFile(): "## Users\n\n- Member: books\n"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prog, err := kickoff.LoadProgress(o.Layout)
	if err != nil {
		t.Fatal(err)
	}
	approve := func(ph kickoff.Phase) {
		t.Helper()
		if err := prog.Approve(o.Layout, ph, "tester", time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := prog.Save(o.Layout); err != nil {
			t.Fatal(err)
		}
	}
	approve(kickoff.PhaseContext)
	approve(kickoff.PhasePrototype)
	for _, args := range [][]string{{"init", "-q"}, {"add", "docs"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "docs"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	want := func(name string, f kickoffFlags, o kickoff.Options, want bool) {
		t.Helper()
		if got, err := opensFinished(&f, o); err != nil || got != want {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	want("the diagram is not approved", kickoffFlags{}, o, false)
	approve(kickoff.PhaseDiagram)
	want("all approved", kickoffFlags{}, o, true)
	want("--no-commit", kickoffFlags{noCommit: true}, o, true)
	want("--redo", kickoffFlags{redo: "prototype"}, o, false)
	want("--feedback", kickoffFlags{feedback: "x"}, o, false)
	want("--approve", kickoffFlags{approve: true}, o, false)
	o.Interactive = false
	want("without a terminal", kickoffFlags{}, o, false)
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

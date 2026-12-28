package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/kickoff"

	"github.com/optivem/gh-optivem/internal/config"
)

func TestKickoffCmdShape(t *testing.T) {
	cmd := newKickoffCmd()
	for _, flag := range []string{"description", "description-file", "mockups", "mockups-as-is", "from-scratch", "yes", "feedback", "approve", "no-commit", "redo", "autopilot", "status", "ui", "no-ui"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("missing --%s", flag)
		}
	}
	phase, _, err := cmd.Find([]string{"phase"})
	if err != nil || phase.Name() != "phase" || !phase.Hidden {
		t.Fatalf("phase subcommand must exist and be hidden: %v", err)
	}
}

func TestKickoffUI_RefusesTheFlagsWithoutAPage(t *testing.T) {
	for _, other := range []string{"--approve", "--status", "--no-ui"} {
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

// kickoffRun runs the command in a project without a description, with a
// stand-in terminal and browser. Kickoff in the terminal then stops at its first
// question, because its standard input is empty; without one it has no description.
func kickoffRun(t *testing.T, terminal bool, open func(url string) error, args ...string) (string, error) {
	t.Helper()
	f := &kickoffFlags{}
	return runInProject(t, terminal, open, newKickoffCmdWith(f), args, func(cmd *cobra.Command) error { return runKickoff(cmd, f) })
}

// runInProject parses args for cmd and calls run in a new project, with a
// stand-in terminal and browser.
func runInProject(t *testing.T, terminal bool, open func(url string) error, cmd *cobra.Command, args []string, run func(*cobra.Command) error) (string, error) {
	t.Helper()
	dir := t.TempDir()
	writeContractFile(t, dir, "gh-optivem.yaml", strings.Replace(contractCfg,
		"  provider: github\n  url: https://github.com/acme/shop\n", "  provider: markdown\n  url: board\n", 1))
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "tester"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	chdir(t, dir)
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	origStdin, origTerminal, origOpen := os.Stdin, stdinIsTerminal, openInBrowser
	os.Stdin, stdinIsTerminal, openInBrowser = stdin, func() bool { return terminal }, open
	defer func() {
		os.Stdin, stdinIsTerminal, openInBrowser = origStdin, origTerminal, origOpen
		stdin.Close()
	}()

	var out bytes.Buffer
	cmd.SetOut(&out)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd.SetContext(ctx)
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	err = run(cmd)
	return out.String(), err
}

const terminalQuestion = kickoff.StartQuestion

func TestKickoff_ExistingSystemAnswersTheFirstQuestion(t *testing.T) {
	for arg, want := range map[string]string{"--existing-system": "existing-system: true", "--existing-system=false": "existing-system: false"} {
		out, err := kickoffRun(t, true, nil, "--no-ui", arg, "--description", "tiny")
		if err == nil || !strings.Contains(err.Error(), "too short") || strings.Contains(out, terminalQuestion) {
			t.Errorf("%s: error = %v\n%s", arg, err, out)
		}
		if data, err := os.ReadFile(kickoff.ProgressFile); err != nil || !strings.Contains(string(data), want) {
			t.Errorf("%s: %v\n%s", arg, err, data)
		}
	}
}

func TestKickoff_PicksThePageOrTheTerminal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
		args     []string
		page     bool
	}{
		{"terminal", true, nil, true},
		{"terminal, --redo", true, []string{"--redo", "prototype"}, true},
		{"terminal, --no-commit", true, []string{"--no-commit"}, true},
		{"terminal, --no-ui", true, []string{"--no-ui"}, false},
		{"terminal, --approve", true, []string{"--approve"}, false},
		{"terminal, --status", true, []string{"--status"}, false},
		{"terminal, --feedback", true, []string{"--feedback", "x"}, false},
		{"terminal, --feedback --ui", true, []string{"--feedback", "x", "--ui"}, true},
		{"no terminal", false, nil, false},
		{"no terminal, --ui", false, []string{"--ui"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened := false
			out, err := kickoffRun(t, tc.terminal, func(url string) error {
				opened = true
				return errors.New("no browser here")
			}, tc.args...)
			if opened != tc.page {
				t.Errorf("the page was opened: %v, want %v\n%s", opened, tc.page, out)
			}
			if tc.page {
				return
			}
			status := slices.Contains(tc.args, "--status")
			if (err == nil) != tc.terminal || strings.Contains(out, terminalQuestion) != (tc.terminal && !status) {
				t.Errorf("error = %v\n%s", err, out)
			}
		})
	}
}

// The page that is only the default gives way to the terminal; the one that
// was asked for stays, with its address.
func TestKickoff_WhenTheBrowserDoesNotOpen(t *testing.T) {
	noBrowser := func(string) error { return errors.New("no browser here") }
	out, err := kickoffRun(t, true, noBrowser)
	if err != nil || strings.Contains(out, "Review page (") {
		t.Errorf("default: error = %v\n%s", err, out)
	}
	why, asked := strings.Index(out, "did not open in the browser: no browser here"), strings.Index(out, terminalQuestion)
	if why < 0 || asked < why {
		t.Errorf("default: want the reason and then the question in the terminal:\n%s", out)
	}
	out, err = kickoffRun(t, true, noBrowser, "--ui")
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(out, "http://127.0.0.1:") || !strings.Contains(out, "open the address above yourself") || strings.Contains(out, terminalQuestion) {
		t.Errorf("--ui: want it to wait with the address: error = %v\n%s", err, out)
	}
}

func TestStartOpener_ReportsAnOpenerThatFails(t *testing.T) {
	if err := startOpener(exec.Command("git", "no-such-command"), true); err == nil {
		t.Error("an opener that starts and then fails is not reported")
	}
	if err := startOpener(exec.Command("no-such-opener-anywhere"), false); err == nil {
		t.Error("an opener that does not start is not reported")
	}
	if err := startOpener(exec.Command("git", "version"), true); err != nil {
		t.Errorf("an opener that works: %v", err)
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

// remove-sample reads the frontend frameworks at the template ref init
// recorded, like the sample manifest, not at this binary's own pin.
func TestKickoffRemoveSample_ReadsTheFrameworksAtTheRecordedRef(t *testing.T) {
	const monolith = `system:
    architecture: monolith
    config: docker/java/monolith/systems.yaml
    path: system/monolith/java
    repo: acme/shop
    lang: java
    sonar-project: acme_shop-monolith-java
`
	const multitier = `system:
    architecture: multitier
    config: docker/java/multitier/systems.yaml
    backend:
        path: system/multitier/backend-java
        repo: acme/shop
        lang: java
        sonar-project: acme_shop-backend
    frontend:
        path: system/multitier/frontend-react
        repo: acme/shop
        lang: typescript
        sonar-project: acme_shop-frontend
`
	body := strings.Replace(externalSystemConfig, monolith, multitier, 1)
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	for recorded, line := range map[string]string{"meta-v9": "template-ref: meta-v9\n", "": ""} {
		projectConfigPath = writeTestFile(t, t.TempDir(), "gh-optivem.yaml", body+"system-name: Yoga\n"+line)
		asked := []string{}
		restore := config.SetTemplateManifestSource(
			func(string) ([]byte, error) { return nil, errors.New("stop here") },
			func(rawRef string) (string, error) { asked = append(asked, rawRef); return "r", nil })
		err := runKickoffRemoveSample(newKickoffCmd())
		restore()
		if err == nil || !strings.Contains(err.Error(), "stop here") {
			t.Fatalf("recorded %q: err = %v, want it to stop at the template read", recorded, err)
		}
		if !slices.Equal(asked, []string{recorded}) {
			t.Errorf("recorded %q: asked for refs %q", recorded, asked)
		}
	}
}

func TestSystemCode_NamesEachTierWithItsClone(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "shop")
	cfg := &projectconfig.Config{RepoStrategy: projectconfig.RepoStrategyMultiRepo, System: projectconfig.System{
		Backend:  projectconfig.TierSpec{Path: "src", Repo: "acme/shop-backend"},
		Frontend: projectconfig.TierSpec{Path: ".", Repo: "acme/shop-frontend"},
	}}
	got, err := systemCode(cfg, root)
	want := []kickoff.CodeFolder{
		{Tier: "system.backend", Repo: "acme/shop-backend", Clone: filepath.Join(workspace, "shop-backend"), Path: "src"},
		{Tier: "system.frontend", Repo: "acme/shop-frontend", Clone: filepath.Join(workspace, "shop-frontend"), Path: "."},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("multi-repo: %+v, %v", got, err)
	}
	cfg.RepoStrategy = projectconfig.RepoStrategyMonoRepo
	if got, err = systemCode(cfg, root); err != nil || got[0].Clone != root || got[1].Clone != root {
		t.Errorf("mono-repo: %+v, %v", got, err)
	}
}

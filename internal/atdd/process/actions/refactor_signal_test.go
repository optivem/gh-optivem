package actions

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// refactorSignalGit answers the story-diff git calls of check-refactor-signal
// in /repo: origin's default branch, the merge base, and the changed system
// files (changed, one per line).
func refactorSignalGit(t *testing.T, changed string) *fakeRunner {
	g := newFakeRunner(t, "git")
	g.on([]string{"-C", "/repo", "symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, []byte("origin/main\n"), nil)
	g.on([]string{"-C", "/repo", "merge-base", "HEAD", "origin/main"}, []byte("base123\n"), nil)
	g.on([]string{"-C", "/repo", "diff", "--name-only", "--no-renames", "--diff-filter=d", "base123", "--", "system/monolith", "system/db/migrations"}, []byte(changed), nil)
	return g
}

func runRefactorSignalCheck(t *testing.T, command string, maxFindings int, git *fakeRunner, shell *fakeShell) (*statemachine.Context, string, statemachine.Outcome) {
	t.Helper()
	cfg := characterizeConfig()
	cfg.RefactorSignal.Command = command
	cfg.RefactorSignal.MaxFindings = maxFindings
	var out bytes.Buffer
	deps := Deps{Config: cfg, RepoPath: "/repo", Shell: shell, Out: outlog.Default(&out)}
	if git != nil {
		deps.Git = git
	}
	ctx := statemachine.NewContext()
	o := newActions(deps).checkRefactorSignal(ctx)
	return ctx, out.String(), o
}

// Without a configured command no signal fires, nothing runs, and the log
// says why the refactor step is skipped.
func TestCheckRefactorSignal_NotConfiguredSkips(t *testing.T) {
	shell := &fakeShell{}
	ctx, log, o := runRefactorSignalCheck(t, "", 0, newFakeRunner(t, "git"), shell)
	if o.Err != nil {
		t.Fatalf("err = %v", o.Err)
	}
	if v, ok := ctx.State[CtxKeyRefactorSignal].(bool); !ok || v {
		t.Errorf("refactor-signal = %v, want false", ctx.State[CtxKeyRefactorSignal])
	}
	if len(shell.calls) != 0 {
		t.Errorf("ran %q with no command configured", shell.calls)
	}
	if !strings.Contains(log, "no static signal is configured") {
		t.Errorf("log = %q, want the skip reason", log)
	}
}

// Findings over the threshold on the changed system files fire the signal:
// the command runs in the repo over exactly those files, the findings become
// the refactorer's checklist, and the log names them.
func TestCheckRefactorSignal_FindingsOverThresholdFire(t *testing.T) {
	shell := &fakeShell{out: []byte("system/monolith/Order.java:12: method too complex (14 > 10)\n\nsystem/monolith/Order.java:40: duplicated block\n"), exitCode: 1, err: errors.New("exit status 1")}
	ctx, log, o := runRefactorSignalCheck(t, "lint --max-complexity 10 {files} --format unix", 1, refactorSignalGit(t, "system/monolith/Order.java\nsystem/monolith/My Cart.java\n"), shell)
	if o.Err != nil {
		t.Fatalf("err = %v", o.Err)
	}
	if v, ok := ctx.State[CtxKeyRefactorSignal].(bool); !ok || !v {
		t.Fatalf("refactor-signal = %v, want true", ctx.State[CtxKeyRefactorSignal])
	}
	want := "cd /repo && lint --max-complexity 10 system/monolith/Order.java 'system/monolith/My Cart.java' --format unix"
	if len(shell.calls) != 1 || shell.calls[0] != want {
		t.Errorf("shell calls = %q, want [%q]", shell.calls, want)
	}
	checklist := ctx.GetString("checklist")
	for _, s := range []string{"- system/monolith/Order.java", "- [ ] system/monolith/Order.java:40: duplicated block"} {
		if !strings.Contains(checklist, s) {
			t.Errorf("checklist lacks %q:\n%s", s, checklist)
		}
	}
	if got := ctx.GetString(CtxKeyRefactorSignalFindings); strings.Count(got, "\n") != 1 {
		t.Errorf("findings = %q, want 2 lines", got)
	}
	if !strings.Contains(log, "Static refactor signal fired: 2 findings on 2 changed system files (threshold 1)") {
		t.Errorf("log = %q, want the fired signal", log)
	}
}

// Findings at or under the threshold fire nothing; the log says so.
func TestCheckRefactorSignal_FindingsUnderThresholdSkip(t *testing.T) {
	shell := &fakeShell{out: []byte("system/monolith/Order.java:12: long method\n")}
	ctx, log, o := runRefactorSignalCheck(t, "lint", 1, refactorSignalGit(t, "system/monolith/Order.java\n"), shell)
	if o.Err != nil {
		t.Fatalf("err = %v", o.Err)
	}
	if v, ok := ctx.State[CtxKeyRefactorSignal].(bool); !ok || v {
		t.Errorf("refactor-signal = %v, want false", ctx.State[CtxKeyRefactorSignal])
	}
	if want := "cd /repo && lint system/monolith/Order.java"; len(shell.calls) != 1 || shell.calls[0] != want {
		t.Errorf("shell calls = %q, want files appended: %q", shell.calls, want)
	}
	if _, ok := ctx.State["checklist"]; ok {
		t.Error("no signal must leave the checklist alone")
	}
	if !strings.Contains(log, "no static signal fired (1 findings on 1 changed system files, threshold 1)") {
		t.Errorf("log = %q, want the skip reason", log)
	}
}

// A story that changed no system file skips without running the command.
func TestCheckRefactorSignal_NoChangedSystemFilesSkip(t *testing.T) {
	shell := &fakeShell{}
	ctx, log, o := runRefactorSignalCheck(t, "lint", 0, refactorSignalGit(t, ""), shell)
	if o.Err != nil {
		t.Fatalf("err = %v", o.Err)
	}
	if v, ok := ctx.State[CtxKeyRefactorSignal].(bool); !ok || v {
		t.Errorf("refactor-signal = %v, want false", ctx.State[CtxKeyRefactorSignal])
	}
	if len(shell.calls) != 0 {
		t.Errorf("ran %q with no changed system file", shell.calls)
	}
	if !strings.Contains(log, "changed no system files") {
		t.Errorf("log = %q, want the skip reason", log)
	}
}

// A tool that fails without printing a finding is an error, never "no signal".
func TestCheckRefactorSignal_ToolFailureIsAnError(t *testing.T) {
	shell := &fakeShell{stderr: []byte("lint: not found"), exitCode: 127, err: errors.New("exit status 127")}
	ctx, _, o := runRefactorSignalCheck(t, "lint", 0, refactorSignalGit(t, "system/monolith/Order.java\n"), shell)
	if o.Err == nil || !strings.Contains(o.Err.Error(), "refactor-signal.command failed (exit 127)") {
		t.Fatalf("err = %v, want the tool failure", o.Err)
	}
	if _, ok := ctx.State[CtxKeyRefactorSignal]; ok {
		t.Error("a failed check must not stamp refactor-signal")
	}
}

// A tool that crashes (exit 2) with text on stdout is a failed check, never
// findings.
func TestCheckRefactorSignal_CrashWithOutputIsAnError(t *testing.T) {
	shell := &fakeShell{out: []byte("lint 3.1: internal error\n"), exitCode: 2, err: errors.New("exit status 2")}
	ctx, _, o := runRefactorSignalCheck(t, "lint", 0, refactorSignalGit(t, "system/monolith/Order.java\n"), shell)
	if o.Err == nil || !strings.Contains(o.Err.Error(), "refactor-signal.command failed (exit 2)") {
		t.Fatalf("err = %v, want the tool failure", o.Err)
	}
	if _, ok := ctx.State[CtxKeyRefactorSignal]; ok {
		t.Error("a failed check must not stamp refactor-signal")
	}
}

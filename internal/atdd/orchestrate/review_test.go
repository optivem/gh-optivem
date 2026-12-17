package orchestrate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// countingWorkspace counts the snapshots taken.
type countingWorkspace struct {
	fakeWorkspace
	snapshots int
}

func (w *countingWorkspace) Snapshot(context.Context) (Snapshot, error) {
	w.snapshots++
	return Snapshot{}, nil
}

func TestRun_OneSnapshotBeforeTheFirstAttempt(t *testing.T) {
	r := newRig(newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved)))
	ws := &countingWorkspace{}
	r.fail[CheckTestsCompile] = func(*Job) error { return Fail("", "does not compile") }
	l := r.loop(Options{})
	l.deps.Workspace = ws
	if _, err := l.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ws.snapshots != 1 {
		t.Errorf("snapshots = %d, want 1: a fix is checked against the checkout before the first attempt", ws.snapshots)
	}
}

func TestRun_ACommitMovesTheSnapshot(t *testing.T) {
	r := newRig(newTracker(at("1", tracker.StatusAcceptanceTestsApproved)))
	ws := &countingWorkspace{}
	r.fail[ActionCommit] = func(job *Job) error { job.Values[ValueCommitted] = "c" + job.Failure; return nil }
	r.fail[ActionCommitStageGreen] = func(*Job) error { return Fail("", "red on "+"abc") }
	l := r.loop(Options{})
	l.deps.Workspace = ws
	if _, err := l.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ws.snapshots != 2 {
		t.Errorf("snapshots = %d, want 2: the commit of attempt 1 is the fix's new base", ws.snapshots)
	}
}

func TestRun_PushedWorkStaysHeldWhenTheRunStops(t *testing.T) {
	tr := newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved))
	r := newRig(tr)
	r.fail[ActionPush] = func(job *Job) error {
		job.Values[ValuePushed] = "abc1234"
		return errors.New("record the story's tests: offline")
	}
	res, err := r.loop(Options{}).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "abc1234") {
		t.Fatalf("err = %v", err)
	}
	if got := tr.status["h1"]; got != tracker.StatusAcceptanceTestsInProgress {
		t.Errorf("status = %q: pushed work is never set back to its queue", got)
	}
	if res.Tickets[0].To != tracker.StatusAcceptanceTestsInProgress {
		t.Errorf("result = %+v", res.Tickets[0])
	}
}

func TestRun_AnInterruptStillParksAndMovesTheTicket(t *testing.T) {
	tr := newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved))
	r := newRig(tr)
	ctx, cancel := context.WithCancel(context.Background())
	parkCtx := errors.New("not run")
	l := r.loop(Options{})
	l.deps.Launcher = launcherFunc(func(context.Context, Job) (Report, error) {
		cancel()
		return Report{}, context.Canceled
	})
	l.deps.Actions[ActionPark] = func(c context.Context, _ *Job) error { parkCtx = c.Err(); return nil }
	l.deps.Tracker = ctxTracker{tr}
	_, _ = l.Run(ctx)
	if parkCtx != nil {
		t.Errorf("park ran on a cancelled context: %v", parkCtx)
	}
	if got := tr.status["h1"]; got != tracker.StatusAcceptanceCriteriaApproved {
		t.Errorf("status = %q, want back in its queue", got)
	}
}

func TestFailureComment_NamesWhereTheWorkIs(t *testing.T) {
	c := failureComment(Settings()[0], 2, &Failure{Check: "x", Reason: "r"}, "on the branch `blocked/7`")
	if !strings.Contains(c, "on the branch `blocked/7`") {
		t.Errorf("comment = %q", c)
	}
}

type launcherFunc func(context.Context, Job) (Report, error)

func (f launcherFunc) Launch(ctx context.Context, job Job) (Report, error) { return f(ctx, job) }

// ctxTracker refuses every call on a done context, as a real backend would.
type ctxTracker struct{ *fakeTracker }

func (c ctxTracker) SetStatus(ctx context.Context, t Ticket, s string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.fakeTracker.SetStatus(ctx, t, s)
}

// ghExec answers gh calls from a table keyed by the joined args.
func ghExec(answers map[string]string) Exec {
	return func(_ context.Context, _, name string, args ...string) ([]byte, error) {
		key := name + " " + strings.Join(args, " ")
		for k, v := range answers {
			if strings.HasPrefix(key, k) {
				return []byte(v), nil
			}
		}
		return nil, errors.New("unexpected: " + key)
	}
}

func TestCommitStageOnTrunk_AnUnknownStateIsAnError(t *testing.T) {
	ctx := context.Background()
	r := &Real{Cfg: &projectconfig.Config{}}
	r.Exec = ghExec(map[string]string{"gh workflow list": `[{"name":"acceptance-stage"}]`})
	if _, _, err := r.commitStageOnTrunk(ctx, "main", "commit-stage"); err == nil {
		t.Error("no commit stage workflow is an error, never green")
	}
	r.Exec = ghExec(map[string]string{"gh workflow list": `[{"name":"backend-commit-stage"}]`, "gh run list --workflow backend-commit-stage": `[]`})
	if _, _, err := r.commitStageOnTrunk(ctx, "main", "commit-stage"); err == nil || !strings.Contains(err.Error(), "no finished run") {
		t.Errorf("no finished run is an error: %v", err)
	}
	r.Exec = ghExec(map[string]string{"gh workflow list": `[{"name":"backend-commit-stage"},{"name":"commit-stage"}]`,
		"gh run list --workflow backend-commit-stage": `[{"status":"completed","conclusion":"success","headSha":"a"}]`,
		"gh run list --workflow commit-stage":         `[{"status":"completed","conclusion":"failure","headSha":"b","url":"u"}]`})
	red, why, err := r.commitStageOnTrunk(ctx, "main", "commit-stage")
	if err != nil || !red || !strings.Contains(why, "commit-stage failure") {
		t.Errorf("red=%v why=%q err=%v", red, why, err)
	}
	if _, _, err := commitStageRed([]byte(`[]`), "commit-stage"); err == nil {
		t.Error("no run read is an error, never green")
	}
}

func TestCommit_TakesTheTestFilesEnableTestsChanged(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	write(t, r.Dir, "tests/AT.java", "base")
	if _, err := r.git(ctx, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, err := r.git(ctx, "commit", "-q", "-m", "tests"); err != nil {
		t.Fatal(err)
	}
	write(t, r.Dir, "tests/AT.java", "enabled")
	write(t, r.Dir, "system/App.java", "code")
	job := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "4", Title: "Pay"}, MayChange: []string{"system"},
		Values: map[string]string{ValueEnabledFiles: "tests/AT.java"}}
	if err := r.commit(ctx, job); err != nil {
		t.Fatal(err)
	}
	out, _ := r.git(ctx, "log", "-1", "--name-only", "--format=%s")
	if !strings.Contains(out, "tests/AT.java") || !strings.Contains(out, "system/App.java") {
		t.Errorf("last commit = %q", out)
	}
	if err := r.Ready(ctx); err != nil {
		t.Errorf("the enabled tests are committed, the checkout is clean: %v", err)
	}
	if job.Values[ValueCommitted] == "" || job.Values[ValueCommitBase] == "" {
		t.Errorf("values = %v", job.Values)
	}
}

func TestPark_UndoesALocalCommitThatWasNotPushed(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	base, _ := r.git(ctx, "rev-parse", "HEAD")
	write(t, r.Dir, "system/App.java", "code")
	job := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "4"}, MayChange: []string{"system"}, Values: map[string]string{}}
	if err := r.commit(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := r.undoLocalCommits(ctx, job); err != nil {
		t.Fatal(err)
	}
	head, _ := r.git(ctx, "rev-parse", "HEAD")
	if head != base {
		t.Errorf("HEAD = %s, want back at %s", head, base)
	}
	files, _ := r.dirty(ctx)
	if len(files) != 1 || files[0] != "system/App.java" {
		t.Errorf("the commit's changes are kept in the checkout: %v", files)
	}
}

func TestCheckPushable(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	if _, err := r.git(ctx, "branch", "-M", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.git(ctx, "update-ref", "refs/remotes/origin/main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	job := &Job{Ticket: Ticket{ID: "4"}}
	write(t, r.Dir, "a.txt", "a")
	_, _ = r.git(ctx, "add", ".")
	_, _ = r.git(ctx, "commit", "-q", "-m", "Code for #4 Pay")
	if err := r.checkPushable(ctx, job, "main", "origin/main"); err != nil {
		t.Errorf("only the ticket's commit: %v", err)
	}
	write(t, r.Dir, "b.txt", "b")
	_, _ = r.git(ctx, "add", ".")
	_, _ = r.git(ctx, "commit", "-q", "-m", "WIP of someone else")
	if err := r.checkPushable(ctx, job, "main", "origin/main"); err == nil || !strings.Contains(err.Error(), "WIP of someone else") {
		t.Errorf("another commit is refused: %v", err)
	}
	_, _ = r.git(ctx, "checkout", "-q", "-b", "feature")
	if err := r.checkPushable(ctx, job, "main", "origin/main"); err == nil || !strings.Contains(err.Error(), "feature") {
		t.Errorf("another branch is refused: %v", err)
	}
	if ticketCommit("Code for #40 x", "4") || !ticketCommit("Acceptance tests for #4", "4") {
		t.Error("ticketCommit matches the ticket number exactly")
	}
}

// A push that rebased and then failed is undone back to the trunk it rebased
// onto, so no upstream change turns into a revert in the checkout.
func TestPark_AFailedPushIsUndoneOntoTheTrunkItRebasedOnto(t *testing.T) {
	r := gitRepo(t)
	bare := withOrigin(t, r)
	ctx := context.Background()
	for _, args := range [][]string{{"branch", "-M", "main"}, {"push", "-q", "origin", "main"}, {"remote", "set-head", "origin", "main"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Someone else pushes upstream.json to trunk.
	other := t.TempDir()
	for _, args := range [][]string{{"clone", "-q", "-b", "main", bare, other}, {"-C", other, "config", "user.email", "o@example.com"}, {"-C", other, "config", "user.name", "o"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	write(t, other, "upstream.json", "theirs")
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "upstream"}, {"push", "-q", "origin", "HEAD:main"}} {
		if out, err := exec.Command("git", append([]string{"-C", other}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	write(t, r.Dir, "system/App.java", "code")
	job := &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "4"}, MayChange: []string{"system"}, Values: map[string]string{}}
	if err := r.commit(ctx, job); err != nil {
		t.Fatal(err)
	}
	// The push is refused after the rebase (a hook stands in for a race).
	hook := filepath.Join(bare, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.push(ctx, job); err == nil {
		t.Fatal("the push is refused")
	}
	if err := r.undoLocalCommits(ctx, job); err != nil {
		t.Fatal(err)
	}
	files, _ := r.dirty(ctx)
	if len(files) != 1 || files[0] != "system/App.java" {
		t.Errorf("only the ticket's change is left to park, no upstream revert: %v", files)
	}
}

// After a pushed attempt, a later attempt's commit that was not pushed is
// undone back to the pushed commit and parked with the rest.
func TestPark_UndoesTheCommitsAfterTheLastPush(t *testing.T) {
	r := gitRepo(t)
	ctx := context.Background()
	pushed, _ := r.git(ctx, "rev-parse", "HEAD")
	job := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "4"}, MayChange: []string{"system"},
		Values: map[string]string{ValuePushed: strings.TrimSpace(pushed), ValueCommitted: strings.TrimSpace(pushed), ValueCommitBase: strings.TrimSpace(pushed)}}
	write(t, r.Dir, "system/App.java", "fix")
	if err := r.commit(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := r.undoLocalCommits(ctx, job); err != nil {
		t.Fatal(err)
	}
	if head, _ := r.git(ctx, "rev-parse", "HEAD"); head != pushed {
		t.Errorf("HEAD = %s, want back at the pushed %s", head, pushed)
	}
	if files, _ := r.dirty(ctx); len(files) != 1 {
		t.Errorf("the second attempt's change is kept to park: %v", files)
	}
}

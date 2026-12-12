package prstep

// Failure recovery against a real git repository with a bare origin: a failed
// commit, push or `gh pr create` must never make the next run skip review.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

type execGit struct{}

func (execGit) Run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %w (stderr: %s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// flakyHost fails OpenPR while failOpen is set.
type flakyHost struct {
	fakeHost
	failOpen bool
}

func (h *flakyHost) OpenPR(req OpenRequest) (PR, error) {
	if h.failOpen {
		return PR{}, errors.New("gh pr create: exit 1")
	}
	return h.fakeHost.OpenPR(req)
}

type gitRig struct {
	t      *testing.T
	dir    string
	origin string
	repo   GitRepo
}

func newGitRig(t *testing.T) *gitRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	r := &gitRig{t: t, dir: filepath.Join(root, "work"), origin: filepath.Join(root, "origin.git")}
	r.repo = GitRepo{Git: execGit{}, Dir: r.dir}
	r.git("", "init", "--bare", "--initial-branch=main", r.origin)
	r.git("", "init", "--initial-branch=main", r.dir)
	r.git(r.dir, "config", "user.email", "t@example.com")
	r.git(r.dir, "config", "user.name", "t")
	r.git(r.dir, "config", "commit.gpgsign", "false")
	r.write("README.md", "base\n")
	r.git(r.dir, "add", "--all")
	r.git(r.dir, "commit", "--message", "base")
	r.git(r.dir, "remote", "add", "origin", r.origin)
	r.git(r.dir, "push", "--set-upstream", "origin", "main")
	r.git(r.dir, "remote", "set-head", "origin", "main")
	return r
}

func (r *gitRig) git(dir string, args ...string) string {
	r.t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := execGit{}.Run(context.Background(), args...)
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (r *gitRig) write(name, body string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// hook installs a git hook that fails while it exists.
func (r *gitRig) hook(name string) func() {
	r.t.Helper()
	path := filepath.Join(r.dir, ".git", "hooks", name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		r.t.Fatal(err)
	}
	return func() { _ = os.Remove(path) }
}

func (r *gitRig) assertOpenedFromMain(host *flakyHost) {
	r.t.Helper()
	if len(host.opened) != 1 {
		r.t.Fatalf("opened = %+v, want one PR", host.opened)
	}
	if got := host.opened[0]; got.Head != wantBranch || got.Base != "main" {
		r.t.Errorf("PR head/base = %s/%s, want %s/main", got.Head, got.Base, wantBranch)
	}
	if b := r.git(r.dir, "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
		r.t.Errorf("checked out %s after the step, want main", b)
	}
	if r.git(r.dir, "ls-remote", "--heads", "origin", wantBranch) == "" {
		r.t.Errorf("review branch %s was not pushed", wantBranch)
	}
	if n := r.git(r.dir, "rev-list", "--count", "main.."+wantBranch); n != "1" {
		r.t.Errorf("review branch is %s commits ahead of main, want 1", n)
	}
	if r.git(r.dir, "status", "--porcelain") != "" {
		r.t.Errorf("working tree not clean after the step")
	}
}

func runStep(repo Repo, host Host) error {
	_, err := Step{Repo: repo, Host: host}.Run(request())
	return err
}

func wantWaiting(t *testing.T, err error) {
	t.Helper()
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", err)
	}
}

func TestRecovery_FailedCommitThenRerunOpensPR(t *testing.T) {
	r := newGitRig(t)
	host := &flakyHost{}
	r.write("spec.md", "spec\n")
	restore := r.hook("pre-commit")
	if err := runStep(r.repo, host); err == nil || errors.As(err, new(*statemachine.WaitingForReviewError)) {
		t.Fatalf("first run err = %v, want the commit failure", err)
	}
	restore()
	wantWaiting(t, runStep(r.repo, host))
	r.assertOpenedFromMain(host)
}

func TestRecovery_FailedCommitLeftOnReviewBranchStillUsesMainAsBase(t *testing.T) {
	r := newGitRig(t)
	host := &flakyHost{}
	// A run killed mid-commit: on the review branch, work uncommitted.
	r.git(r.dir, "switch", "-c", wantBranch)
	r.write("spec.md", "spec\n")
	wantWaiting(t, runStep(r.repo, host))
	r.assertOpenedFromMain(host)
}

func TestRecovery_FailedPushThenRerunOpensPR(t *testing.T) {
	r := newGitRig(t)
	host := &flakyHost{}
	r.write("spec.md", "spec\n")
	restore := r.hook("pre-push")
	if err := runStep(r.repo, host); err == nil || errors.As(err, new(*statemachine.WaitingForReviewError)) {
		t.Fatalf("first run err = %v, want the push failure", err)
	}
	if b := r.git(r.dir, "rev-parse", "--abbrev-ref", "HEAD"); b != "main" {
		t.Errorf("after the failed push checked out %s, want main", b)
	}
	restore()
	wantWaiting(t, runStep(r.repo, host))
	r.assertOpenedFromMain(host)
}

func TestRecovery_FailedPRCreateThenRerunOpensPR(t *testing.T) {
	r := newGitRig(t)
	host := &flakyHost{failOpen: true}
	r.write("spec.md", "spec\n")
	if err := runStep(r.repo, host); err == nil || errors.As(err, new(*statemachine.WaitingForReviewError)) {
		t.Fatalf("first run err = %v, want the gh pr create failure", err)
	}
	host.failOpen = false
	wantWaiting(t, runStep(r.repo, host))
	r.assertOpenedFromMain(host)
}

func TestRun_ReviewBranchIsNeverItsOwnBase(t *testing.T) {
	repo := &fakeRepo{branch: wantBranch, changes: true}
	req := request()
	req.Base = wantBranch
	if _, err := (Step{Repo: repo, Host: &fakeHost{}}).Run(req); err == nil || !strings.Contains(err.Error(), "own base") {
		t.Errorf("err = %v, want an own-base refusal naming the branch", err)
	}
}

// A unit whose work is committed step by step on its review branch
// (StartBranch): the steps commit on the branch, Run pushes it and opens the
// PR against the branch the run started on, and main is checked out again
// with none of the work. A run resumed on the review branch keeps it and takes
// origin's default branch as the base.
func TestStartBranch_StepCommitsGoToOnePR(t *testing.T) {
	r := newGitRig(t)
	host := &flakyHost{}
	step := Step{Repo: r.repo, Host: host}
	req := request()
	branch, base, err := step.StartBranch(req.Ticket, req.Unit)
	if err != nil || branch != wantBranch || base != "main" {
		t.Fatalf("StartBranch = %q, %q, %v; want %q, main", branch, base, err, wantBranch)
	}
	if b := r.git(r.dir, "rev-parse", "--abbrev-ref", "HEAD"); b != wantBranch {
		t.Fatalf("checked out %s, want the review branch", b)
	}
	r.write("tests.txt", "a test\n")
	r.git(r.dir, "add", "--all")
	r.git(r.dir, "commit", "--message", "ACCEPTANCE TESTS")
	// A resumed run finds the review branch checked out.
	branch, base, err = step.StartBranch(req.Ticket, req.Unit)
	if err != nil || branch != wantBranch || base != "main" {
		t.Fatalf("resumed StartBranch = %q, %q, %v; want %q, main", branch, base, err, wantBranch)
	}
	req.Base = base
	_, err = step.Run(req)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("Run err = %v, want WaitingForReviewError", err)
	}
	r.assertOpenedFromMain(host)
	if _, err := os.Stat(filepath.Join(r.dir, "tests.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("tests.txt on main after the step (err %v), want it only on the review branch", err)
	}
}

// optivem/gh-optivem#339: a characterize tests branch that exists only on
// origin (a run on another machine pushed it) is fetched and reused, not
// created afresh from the local HEAD.
func TestStartBranch_OriginOnlyCharacterizeTestsBranchIsReused(t *testing.T) {
	r := newGitRig(t)
	const unit = "characterize-use-case@USE_CASE_TESTS@UC-001"
	branch := BranchName("characterize", unit)
	r.git(r.dir, "switch", "-c", branch)
	r.write("tests.txt", "layer\n")
	r.git(r.dir, "add", "--all")
	r.git(r.dir, "commit", "--message", "ACCEPTANCE TESTS (UC-001)")
	r.git(r.dir, "push", "--set-upstream", "origin", branch)
	remoteTip := r.git(r.dir, "rev-parse", "HEAD")
	r.git(r.dir, "switch", "main")
	r.git(r.dir, "branch", "-D", branch)
	r.git(r.dir, "update-ref", "-d", "refs/remotes/origin/"+branch)

	got, base, err := Step{Repo: r.repo, Host: &fakeHost{}}.StartBranch("characterize", unit)
	if err != nil {
		t.Fatalf("StartBranch: %v", err)
	}
	if got != branch || base != "main" {
		t.Errorf("StartBranch = %s (base %s), want %s (base main)", got, base, branch)
	}
	if head := r.git(r.dir, "rev-parse", "HEAD"); head != remoteTip {
		t.Errorf("HEAD = %s, want origin's tip %s (the branch's committed layers)", head, remoteTip)
	}
}

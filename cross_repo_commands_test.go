package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"
)

// initTestRepo creates a fresh git repo in dir with one initial commit so
// HEAD exists. user.name/user.email are set locally so subsequent commits
// in the test do not fail on machines without a global git identity.
func initTestRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	mustGit(t, dir, "init", "-q", "-b", "main")
	mustGit(t, dir, "config", "user.email", "test@example.com")
	mustGit(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-q", "-m", "seed")
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
}

func captureGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return string(out)
}

func TestCommitOneRepo_DirtyWithYes_LandsCommitAndCoAuthorTrailer(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "dirty")
	initTestRepo(t, repo)

	// Modify a tracked file (not untracked — that path is covered separately).
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	committed, err := commitOneRepo(repo, "test commit message", commitOptions{Yes: true, All: true})
	if err != nil {
		t.Fatalf("commitOneRepo: %v", err)
	}
	if !committed {
		t.Fatalf("expected committed=true")
	}

	log := captureGitOut(t, repo, "log", "-1", "--pretty=%B")
	if !strings.Contains(log, "test commit message") {
		t.Errorf("commit message missing from log; got:\n%s", log)
	}
	if strings.Contains(strings.ToLower(log), "co-authored-by") {
		t.Errorf("the tool must not add a co-author trailer; got:\n%s", log)
	}
}

func TestCommitOneRepo_Clean_NoCommit(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "clean")
	initTestRepo(t, repo)

	before := strings.TrimSpace(captureGitOut(t, repo, "rev-parse", "HEAD"))

	committed, err := commitOneRepo(repo, "should-not-be-used", commitOptions{Yes: true})
	if err != nil {
		t.Fatalf("commitOneRepo: %v", err)
	}
	if committed {
		t.Fatalf("expected committed=false on clean repo")
	}
	after := strings.TrimSpace(captureGitOut(t, repo, "rev-parse", "HEAD"))
	if before != after {
		t.Errorf("HEAD moved on clean repo: %s → %s", before, after)
	}
}

func TestCommitOneRepo_YesUntrackedWithoutOptIn_Refuses(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "with-untracked")
	initTestRepo(t, repo)

	// Drop an untracked file in the working tree.
	if err := os.WriteFile(filepath.Join(repo, "stray.log"), []byte("oops\n"), 0o644); err != nil {
		t.Fatalf("write stray: %v", err)
	}

	// All: true isolates the untracked gate — without it the --all gate
	// (asserted separately) would fire first.
	committed, err := commitOneRepo(repo, "ignored", commitOptions{Yes: true, All: true})
	if err == nil {
		t.Fatalf("expected error refusing untracked stage; got committed=%v", committed)
	}
	if !strings.Contains(err.Error(), "--yes refuses to stage untracked files") {
		t.Errorf("error did not mention untracked-refusal: %v", err)
	}
}

func TestCommitOneRepo_YesUntrackedWithOptIn_Commits(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "include-untracked")
	initTestRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "stray.log"), []byte("oops\n"), 0o644); err != nil {
		t.Fatalf("write stray: %v", err)
	}

	committed, err := commitOneRepo(repo, "stage stray", commitOptions{Yes: true, All: true, IncludeUntracked: true})
	if err != nil {
		t.Fatalf("commitOneRepo: %v", err)
	}
	if !committed {
		t.Fatalf("expected committed=true with --include-untracked")
	}
	tracked := captureGitOut(t, repo, "ls-files", "stray.log")
	if !strings.Contains(tracked, "stray.log") {
		t.Errorf("stray.log not tracked after commit: %q", tracked)
	}
}

func TestCommitOneRepo_DirtyWithoutMessage_Errors(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "no-msg")
	initTestRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	_, err := commitOneRepo(repo, "", commitOptions{Yes: true})
	if err == nil {
		t.Fatalf("expected error when message is empty and repo is dirty")
	}
	if !strings.Contains(err.Error(), "commit message is required") {
		t.Errorf("unexpected error: %v", err)
	}
}

// TestCommitOneRepo_YesDirtyWithoutAll_Refuses pins the core foot-gun guard:
// a --yes caller with tracked modifications and no --paths is refused unless
// it opts into the blanket sweep with --all. This is what stops unrelated
// parallel-agent WIP from being swept into a scripted commit.
func TestCommitOneRepo_YesDirtyWithoutAll_Refuses(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "no-all")
	initTestRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	before := strings.TrimSpace(captureGitOut(t, repo, "rev-parse", "HEAD"))

	committed, err := commitOneRepo(repo, "should-not-land", commitOptions{Yes: true})
	if err == nil {
		t.Fatalf("expected error refusing blanket stage without --all; got committed=%v", committed)
	}
	if !strings.Contains(err.Error(), "--all") || !strings.Contains(err.Error(), "--paths") {
		t.Errorf("error should name both escapes (--all and --paths): %v", err)
	}
	if after := strings.TrimSpace(captureGitOut(t, repo, "rev-parse", "HEAD")); before != after {
		t.Errorf("HEAD moved despite refusal: %s → %s", before, after)
	}
}

// TestCommitOneRepo_YesWithPathsBypassesAllGate confirms the surgical form
// never trips the --all gate: --paths scopes the stage explicitly, so it
// commits without --all even under --yes.
func TestCommitOneRepo_YesWithPathsBypassesAllGate(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "paths-no-all")
	initTestRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	committed, err := commitOneRepo(repo, "surgical commit", commitOptions{Yes: true, Paths: []string{"seed.txt"}})
	if err != nil {
		t.Fatalf("commitOneRepo with --paths should not require --all: %v", err)
	}
	if !committed {
		t.Fatalf("expected committed=true with --paths")
	}
}

// TestCommitPaths_AcceptedForms parses each accepted --paths form through the
// real commit flag set and confirms both files are staged and committed.
func TestCommitPaths_AcceptedForms(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "space-separated", args: []string{"--paths", "a.txt b.txt"}},
		{name: "comma-separated", args: []string{"--paths", "a.txt,b.txt"}},
		{name: "repeated flag", args: []string{"--paths", "a.txt", "--paths", "b.txt"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkCommitPathsForm(t, tc.args) })
	}
}

// checkCommitPathsForm parses args as `commit` flags, then commits only the
// named files of a fresh repo and checks the third file stayed out.
func checkCommitPathsForm(t *testing.T, args []string) {
	t.Helper()
	cmd := newCommitCmd()
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	paths, err := cmd.Flags().GetStringArray("paths")
	if err != nil {
		t.Fatalf("get --paths: %v", err)
	}
	if strings.Join(splitPaths(paths...), "|") != "a.txt|b.txt" {
		t.Fatalf("splitPaths(%q) = %q, want [a.txt b.txt]", paths, splitPaths(paths...))
	}

	repo := filepath.Join(t.TempDir(), "forms")
	initTestRepo(t, repo)
	writeFile(t, filepath.Join(repo, "a.txt"), "a\n")
	writeFile(t, filepath.Join(repo, "b.txt"), "b\n")
	writeFile(t, filepath.Join(repo, "c.txt"), "c\n") // not named: must stay out
	committed, err := commitOneRepo(repo, "two files", commitOptions{Yes: true, Paths: paths})
	if err != nil || !committed {
		t.Fatalf("commitOneRepo: committed=%v err=%v", committed, err)
	}
	files := captureGitOut(t, repo, "show", "--name-only", "--pretty=", "HEAD")
	if strings.Join(strings.Fields(files), "|") != "a.txt|b.txt" {
		t.Errorf("want a.txt and b.txt committed (not c.txt), got:\n%s", files)
	}
}

// TestCommitPaths_AfterGitMv_RecordsRename: the old path of a staged rename
// is gone from the working tree, yet --paths must still accept it.
func TestCommitPaths_AfterGitMv_RecordsRename(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "mv")
	initTestRepo(t, repo)
	mustGit(t, repo, "mv", "seed.txt", "renamed.txt")

	committed, err := commitOneRepo(repo, "rename", commitOptions{Yes: true, Paths: []string{"seed.txt renamed.txt"}})
	if err != nil || !committed {
		t.Fatalf("commitOneRepo after git mv: committed=%v err=%v", committed, err)
	}
	status := captureGitOut(t, repo, "show", "-M", "--name-status", "--pretty=", "HEAD")
	if !strings.HasPrefix(status, "R") || !strings.Contains(status, "seed.txt") || !strings.Contains(status, "renamed.txt") {
		t.Errorf("want the commit to record seed.txt -> renamed.txt, got:\n%s", status)
	}
}

// TestCommitPaths_AfterGitRm_RecordsDelete: a path removed with git rm exists
// only in HEAD, yet --paths must still accept it and commit the deletion.
func TestCommitPaths_AfterGitRm_RecordsDelete(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "rm")
	initTestRepo(t, repo)
	mustGit(t, repo, "rm", "-q", "seed.txt")

	committed, err := commitOneRepo(repo, "delete", commitOptions{Yes: true, Paths: []string{"seed.txt"}})
	if err != nil || !committed {
		t.Fatalf("commitOneRepo after git rm: committed=%v err=%v", committed, err)
	}
	if status := strings.TrimSpace(captureGitOut(t, repo, "show", "--name-status", "--pretty=", "HEAD")); status != "D\tseed.txt" {
		t.Errorf("want the commit to delete seed.txt, got:\n%s", status)
	}
}

// TestCommitPaths_UnknownPath_StillFails: only paths with an already staged
// deletion are exempt from git add's pathspec check; a typo still fails.
func TestCommitPaths_UnknownPath_StillFails(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "typo")
	initTestRepo(t, repo)
	if _, err := commitOneRepo(repo, "typo", commitOptions{Yes: true, Paths: []string{"nope.txt"}}); err == nil {
		t.Fatalf("want an error for a path that matches nothing")
	}
}

// TestSplitPaths_CommaAndQuote: the --paths flag does no CSV parsing, so a
// double quote survives; an escaped comma stays part of the file name.
func TestSplitPaths_CommaAndQuote(t *testing.T) {
	cmd := newCommitCmd()
	if err := cmd.ParseFlags([]string{"--paths", `a"b.txt`, "--paths", `x\,y.txt,z.txt`}); err != nil {
		t.Fatalf("a double quote in --paths must parse: %v", err)
	}
	paths, err := cmd.Flags().GetStringArray("paths")
	if err != nil {
		t.Fatalf("get --paths: %v", err)
	}
	if got := strings.Join(splitPaths(paths...), "|"); got != `a"b.txt|x,y.txt|z.txt` {
		t.Errorf("splitPaths = %q", got)
	}
}

func TestCommitPaths_CommaInFileName(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "comma")
	initTestRepo(t, repo)
	writeFile(t, filepath.Join(repo, "x,y.txt"), "x\n")
	writeFile(t, filepath.Join(repo, "other.txt"), "o\n")
	committed, err := commitOneRepo(repo, "comma", commitOptions{Yes: true, Paths: []string{`x\,y.txt`}})
	if err != nil || !committed {
		t.Fatalf("commitOneRepo: committed=%v err=%v", committed, err)
	}
	if got := strings.TrimSpace(captureGitOut(t, repo, "show", "--name-only", "--pretty=", "HEAD")); got != "x,y.txt" {
		t.Errorf("want only x,y.txt committed, got %q", got)
	}
}

// TestCommitPaths_Declined_KeepsUsersStagedGitMv: declining must restore the
// index to what it was before the command staged anything, so the user's own
// git mv stays staged and the command's own staging is undone.
func TestCommitPaths_Declined_KeepsUsersStagedGitMv(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "decline")
	initTestRepo(t, repo)
	mustGit(t, repo, "mv", "seed.txt", "renamed.txt")
	writeFile(t, filepath.Join(repo, "new.txt"), "n\n")

	orig := confirmCommit
	confirmCommit = func(string, commitOptions) (bool, error) { return false, nil }
	defer func() { confirmCommit = orig }()

	committed, err := commitOneRepo(repo, "decline", commitOptions{Paths: []string{"seed.txt renamed.txt new.txt"}})
	if err != nil || committed {
		t.Fatalf("declined commit: committed=%v err=%v", committed, err)
	}
	status := captureGitOut(t, repo, "status", "--porcelain")
	if !strings.Contains(status, "R  seed.txt -> renamed.txt") {
		t.Errorf("the user's git mv must stay staged, got:\n%s", status)
	}
	if !strings.Contains(status, "?? new.txt") {
		t.Errorf("new.txt staged by the command must be unstaged again, got:\n%s", status)
	}
}

// TestCommitPaths_Declined_RestoresUnmergedIndex: during a conflicted merge
// the index has unmerged entries; --paths must still work and a decline must
// put the conflict back exactly as it was.
func TestCommitPaths_Declined_RestoresUnmergedIndex(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "conflict")
	initTestRepo(t, repo)
	mustGit(t, repo, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(repo, "seed.txt"), "side\n")
	mustGit(t, repo, "commit", "-q", "-am", "side")
	mustGit(t, repo, "checkout", "-q", "main")
	writeFile(t, filepath.Join(repo, "seed.txt"), "main\n")
	mustGit(t, repo, "commit", "-q", "-am", "main")
	if err := exec.Command("git", "-C", repo, "merge", "side").Run(); err == nil {
		t.Fatalf("expected a merge conflict")
	}
	writeFile(t, filepath.Join(repo, "seed.txt"), "resolved\n")

	orig := confirmCommit
	confirmCommit = func(string, commitOptions) (bool, error) { return false, nil }
	defer func() { confirmCommit = orig }()

	if committed, err := commitOneRepo(repo, "x", commitOptions{Paths: []string{"seed.txt"}}); err != nil || committed {
		t.Fatalf("declined commit in a conflicted index: committed=%v err=%v", committed, err)
	}
	if strings.TrimSpace(captureGitOut(t, repo, "ls-files", "-u")) == "" {
		t.Errorf("declining must restore the unmerged entries")
	}
}

// TestCommitPaths_FreshRepoWithoutIndex: a repo that never had an add has no
// index file; --paths must still work, and a decline must leave it untracked.
func TestCommitPaths_FreshRepoWithoutIndex(t *testing.T) {
	newFresh := func(name string) string {
		repo := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		mustGit(t, repo, "init", "-q", "-b", "main")
		mustGit(t, repo, "config", "user.email", "test@example.com")
		mustGit(t, repo, "config", "user.name", "Test")
		writeFile(t, filepath.Join(repo, "f.txt"), "f\n")
		return repo
	}
	orig := confirmCommit
	defer func() { confirmCommit = orig }()

	declined := newFresh("declined")
	confirmCommit = func(string, commitOptions) (bool, error) { return false, nil }
	if committed, err := commitOneRepo(declined, "x", commitOptions{Paths: []string{"f.txt"}}); err != nil || committed {
		t.Fatalf("declined in a fresh repo: committed=%v err=%v", committed, err)
	}
	if got := strings.TrimSpace(captureGitOut(t, declined, "status", "--porcelain")); got != "?? f.txt" {
		t.Errorf("want f.txt untracked again, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(declined, ".git", "index.lock")); err == nil {
		t.Errorf("index.lock must not remain after a decline")
	}

	accepted := newFresh("accepted")
	confirmCommit = func(string, commitOptions) (bool, error) { return true, nil }
	if committed, err := commitOneRepo(accepted, "x", commitOptions{Paths: []string{"f.txt"}}); err != nil || !committed {
		t.Fatalf("accepted in a fresh repo: committed=%v err=%v", committed, err)
	}
}

// TestSyncOneRepo_FailurePrintsHeadHint drives the sync per-repo step with a
// failing pull on a repo whose HEAD is already on the remote.
func TestSyncOneRepo_FailurePrintsHeadHint(t *testing.T) {
	_, a := initBareAndClone(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	ok := syncOneRepo(a, func(string) error { return errors.New("boom") }, func(string) error { return nil })
	os.Stdout = old
	w.Close()
	buf, _ := io.ReadAll(r)
	if ok {
		t.Fatalf("a failing pull must report failure")
	}
	if !strings.Contains(string(buf), "already on the remote branch") {
		t.Errorf("want the head-on-remote hint, got:\n%s", buf)
	}
}

func TestSyncFailureHint_AndHeadOnRemoteTimeout(t *testing.T) {
	_, a := initBareAndClone(t)
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")
	mustGit(t, a, "add", ".")
	mustGit(t, a, "commit", "-q", "-m", "mine")
	on, known := headOnRemote(a)
	if remoteHasHeadHint(known, on) != "" {
		t.Fatalf("unpushed commit must give no 'already on the remote' hint")
	}
	mustGit(t, a, "push", "-q", "origin", "main")
	on, known = headOnRemote(a)
	if hint := remoteHasHeadHint(known, on); !strings.Contains(hint, "already on the remote branch") {
		t.Fatalf("pushed commit: want the shared hint, got %q", hint)
	}
	old := headOnRemoteTimeout
	headOnRemoteTimeout = time.Nanosecond
	defer func() { headOnRemoteTimeout = old }()
	if _, known := headOnRemote(a); known {
		t.Errorf("a timed-out ls-remote must be reported as unknown")
	}
}

func TestSplitPaths_EmptyValuesDropped(t *testing.T) {
	if got := splitPaths("", "  ", "a  b", ""); strings.Join(got, "|") != "a|b" {
		t.Errorf("splitPaths = %q, want [a b]", got)
	}
	if (commitOptions{Paths: []string{" "}}).hasPaths() {
		t.Errorf("blank --paths must count as no paths")
	}
}

func TestCommitSummaryLine(t *testing.T) {
	cases := []struct {
		name string
		in   commitCounts
		want string
	}{
		{
			name: "all-zero",
			in:   commitCounts{},
			want: "  Done. 0 committed (0 pushed, 0 local only), 0 declined, 0 clean (0 pulled+pushed, 0 idle).",
		},
		{
			name: "declined-no-upstream — the rehearsal case (operator answered n on a local-only branch)",
			in:   commitCounts{declined: 1},
			want: "  Done. 0 committed (0 pushed, 0 local only), 1 declined, 0 clean (0 pulled+pushed, 0 idle).",
		},
		{
			name: "committed-local-only (no upstream, operator confirmed)",
			in:   commitCounts{committed: 1, localOnly: 1},
			want: "  Done. 1 committed (0 pushed, 1 local only), 0 declined, 0 clean (0 pulled+pushed, 0 idle).",
		},
		{
			name: "committed-and-pushed (upstream present)",
			in:   commitCounts{committed: 1, pushed: 1},
			want: "  Done. 1 committed (1 pushed, 0 local only), 0 declined, 0 clean (0 pulled+pushed, 0 idle).",
		},
		{
			name: "clean-rollup sums cleanSynced + idle into the umbrella count",
			in:   commitCounts{cleanSynced: 2, idle: 3},
			want: "  Done. 0 committed (0 pushed, 0 local only), 0 declined, 5 clean (2 pulled+pushed, 3 idle).",
		},
		{
			name: "mixed: 1 pushed, 1 local only, 1 declined, 1 clean+synced, 1 idle",
			in:   commitCounts{committed: 2, pushed: 1, localOnly: 1, declined: 1, cleanSynced: 1, idle: 1},
			want: "  Done. 2 committed (1 pushed, 1 local only), 1 declined, 2 clean (1 pulled+pushed, 1 idle).",
		},
		{
			name: "stranded: committed-but-not-pushed appends the warning line",
			in:   commitCounts{committed: 1, committedNotPushed: 1},
			want: "  Done. 1 committed (0 pushed, 0 local only), 0 declined, 0 clean (0 pulled+pushed, 0 idle).\n  ⚠ 1 committed but NOT pushed — see the per-repo warnings above.",
		},
		{
			name: "sync failure appends the warning line",
			in:   commitCounts{cleanSynced: 1, syncFailed: 2},
			want: "  Done. 0 committed (0 pushed, 0 local only), 0 declined, 1 clean (1 pulled+pushed, 0 idle).\n  ⚠ 2 sync failure(s) — see the per-repo warnings above.",
		},
		{
			name: "both failure kinds are named",
			in:   commitCounts{committed: 1, committedNotPushed: 1, syncFailed: 1},
			want: "  Done. 1 committed (0 pushed, 0 local only), 0 declined, 0 clean (0 pulled+pushed, 0 idle).\n  ⚠ 1 committed but NOT pushed, 1 sync failure(s) — see the per-repo warnings above.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := commitSummaryLine(c.in); got != c.want {
				t.Errorf("commitSummaryLine(%+v) =\n  got:  %q\n  want: %q", c.in, got, c.want)
			}
		})
	}
}

func TestWorkingTreeClean(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "clean-check")
	initTestRepo(t, repo)

	clean, err := workingTreeClean(repo)
	if err != nil {
		t.Fatalf("workingTreeClean (initial): %v", err)
	}
	if !clean {
		t.Errorf("expected clean on freshly-initialised repo")
	}

	// Untracked file → dirty.
	if err := os.WriteFile(filepath.Join(repo, "stray.log"), []byte("oops\n"), 0o644); err != nil {
		t.Fatalf("write stray: %v", err)
	}
	clean, err = workingTreeClean(repo)
	if err != nil {
		t.Fatalf("workingTreeClean (untracked): %v", err)
	}
	if clean {
		t.Errorf("expected dirty when an untracked file is present")
	}

	// Untracked removed, modified tracked file → dirty.
	if err := os.Remove(filepath.Join(repo, "stray.log")); err != nil {
		t.Fatalf("remove stray: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("modify seed: %v", err)
	}
	clean, err = workingTreeClean(repo)
	if err != nil {
		t.Fatalf("workingTreeClean (modified): %v", err)
	}
	if clean {
		t.Errorf("expected dirty when a tracked file is modified")
	}
}

func TestIsNonFastForwardRejection(t *testing.T) {
	cases := map[string]bool{
		"":                             false,
		"fatal: Authentication failed": false,
		" ! [rejected]        main -> main (non-fast-forward)\nerror: failed to push some refs":        true,
		" ! [rejected]        main -> main (fetch first)\nhint: Updates were rejected because the tip": true,
		"Updates were rejected because the remote contains work that you do":                           true,
	}
	for in, want := range cases {
		if got := isNonFastForwardRejection(in); got != want {
			t.Errorf("isNonFastForwardRejection(%q) = %v, want %v", in, got, want)
		}
	}
}

// initBareAndClone builds a bare origin and a clone, returning their paths.
// The clone has its committer identity configured locally (so commits in
// the test do not require a global git identity) and a fresh main branch
// pointing at one seed commit pushed to origin.
func initBareAndClone(t *testing.T) (origin, clone string) {
	t.Helper()
	root := t.TempDir()
	origin = filepath.Join(root, "origin.git")
	clone = filepath.Join(root, "clone")

	mustGit(t, root, "init", "-q", "--bare", "-b", "main", origin)

	mustGit(t, root, "clone", "-q", origin, clone)
	mustGit(t, clone, "config", "user.email", "test@example.com")
	mustGit(t, clone, "config", "user.name", "Test")

	if err := os.WriteFile(filepath.Join(clone, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	mustGit(t, clone, "add", ".")
	mustGit(t, clone, "commit", "-q", "-m", "seed")
	mustGit(t, clone, "push", "-q", "origin", "main")
	return origin, clone
}

func TestPushWithRebaseRetry_LosesRace_RecoversAndPushes(t *testing.T) {
	origin, a := initBareAndClone(t)

	// Second clone simulates a teammate / bot pushing first.
	rootB := t.TempDir()
	b := filepath.Join(rootB, "b")
	mustGit(t, rootB, "clone", "-q", origin, b)
	mustGit(t, b, "config", "user.email", "test@example.com")
	mustGit(t, b, "config", "user.name", "Test")

	// `a` commits locally but doesn't push yet.
	if err := os.WriteFile(filepath.Join(a, "from-a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatalf("write from-a: %v", err)
	}
	mustGit(t, a, "add", ".")
	mustGit(t, a, "commit", "-q", "-m", "from a")

	// `b` commits and pushes first — origin/main is now ahead of `a`.
	if err := os.WriteFile(filepath.Join(b, "from-b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatalf("write from-b: %v", err)
	}
	mustGit(t, b, "add", ".")
	mustGit(t, b, "commit", "-q", "-m", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	// `a`'s push should now fail non-fast-forward, the retry loop should
	// rebase onto origin/main and push again.
	if err := pushWithRebaseRetry(a); err != nil {
		t.Fatalf("pushWithRebaseRetry: %v", err)
	}

	// Both commits should be reachable from origin/main now.
	log := captureGitOut(t, b, "fetch", "-q", "origin", "main")
	_ = log
	out := captureGitOut(t, a, "log", "--pretty=%s", "origin/main")
	if !strings.Contains(out, "from a") || !strings.Contains(out, "from b") {
		t.Errorf("expected both commits on origin/main, got:\n%s", out)
	}
}

func TestUpstreamRemoteBranch_MainTracksOrigin(t *testing.T) {
	_, clone := initBareAndClone(t)
	remote, branch, err := upstreamRemoteBranch(clone)
	if err != nil {
		t.Fatalf("upstreamRemoteBranch: %v", err)
	}
	if remote != "origin" || branch != "main" {
		t.Errorf("got remote=%q branch=%q, want origin/main", remote, branch)
	}
}

func TestUpstreamRemoteBranch_FeatureBranch(t *testing.T) {
	_, clone := initBareAndClone(t)
	mustGit(t, clone, "checkout", "-q", "-b", "feature/x")
	if err := os.WriteFile(filepath.Join(clone, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write x: %v", err)
	}
	mustGit(t, clone, "add", ".")
	mustGit(t, clone, "commit", "-q", "-m", "x")
	mustGit(t, clone, "push", "-q", "-u", "origin", "feature/x")

	remote, branch, err := upstreamRemoteBranch(clone)
	if err != nil {
		t.Fatalf("upstreamRemoteBranch: %v", err)
	}
	if remote != "origin" || branch != "feature/x" {
		t.Errorf("got remote=%q branch=%q, want origin/feature/x", remote, branch)
	}
}

func TestUpstreamRemoteBranch_NoUpstream_Errors(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "no-up")
	initTestRepo(t, repo)
	mustGit(t, repo, "checkout", "-q", "-b", "feature/local")
	if _, _, err := upstreamRemoteBranch(repo); err == nil {
		t.Fatalf("expected error for a branch with no tracking config")
	}
}

func TestPullRebaseUpstream_BringsInRemoteCommit(t *testing.T) {
	origin, a := initBareAndClone(t)

	// A second clone lands a commit on origin/main.
	rootB := t.TempDir()
	b := filepath.Join(rootB, "b")
	mustGit(t, rootB, "clone", "-q", origin, b)
	mustGit(t, b, "config", "user.email", "test@example.com")
	mustGit(t, b, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(b, "from-b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatalf("write from-b: %v", err)
	}
	mustGit(t, b, "add", ".")
	mustGit(t, b, "commit", "-q", "-m", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	if err := pullRebaseUpstream(a); err != nil {
		t.Fatalf("pullRebaseUpstream: %v", err)
	}
	out := captureGitOut(t, a, "log", "--pretty=%s", "HEAD")
	if !strings.Contains(out, "from b") {
		t.Errorf("expected 'from b' pulled into local main, got:\n%s", out)
	}
}

// TestPullRebaseUpstream_WithManyWorktrees_Succeeds exercises the exact
// condition the fix targets: a checkout with several worktrees (each on its
// own rehearsal branch) plus a local main that is ahead 1 / behind 1. The
// bare `git pull --rebase` could abort here with "Cannot rebase onto multiple
// branches"; the explicit single-target form must rebase cleanly.
func TestPullRebaseUpstream_WithManyWorktrees_Succeeds(t *testing.T) {
	origin, a := initBareAndClone(t)

	wtRoot := t.TempDir()
	for i := 0; i < 5; i++ {
		wt := filepath.Join(wtRoot, fmt.Sprintf("wt%d", i))
		mustGit(t, a, "worktree", "add", "-q", "-b", fmt.Sprintf("rehearsal/%d", i), wt)
	}

	// origin/main advances via a second clone.
	rootB := t.TempDir()
	b := filepath.Join(rootB, "b")
	mustGit(t, rootB, "clone", "-q", origin, b)
	mustGit(t, b, "config", "user.email", "test@example.com")
	mustGit(t, b, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(b, "from-b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatalf("write from-b: %v", err)
	}
	mustGit(t, b, "add", ".")
	mustGit(t, b, "commit", "-q", "-m", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	// Local main also has a commit → ahead 1, behind 1.
	if err := os.WriteFile(filepath.Join(a, "from-a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatalf("write from-a: %v", err)
	}
	mustGit(t, a, "add", ".")
	mustGit(t, a, "commit", "-q", "-m", "from a")

	if err := pullRebaseUpstream(a); err != nil {
		t.Fatalf("pullRebaseUpstream with worktrees present: %v", err)
	}
	out := captureGitOut(t, a, "log", "--pretty=%s", "HEAD")
	if !strings.Contains(out, "from a") || !strings.Contains(out, "from b") {
		t.Errorf("expected both commits after rebase, got:\n%s", out)
	}
}

// TestPullRebaseUpstream_DoesNotUseFetchHead plants a FETCH_HEAD with two
// mergeable entries — what a concurrent fetch (an IDE auto-fetch) can leave,
// and what made `git pull --rebase` abort with "Cannot rebase onto multiple
// branches" — and confirms the pull neither reads nor rewrites it.
func TestPullRebaseUpstream_DoesNotUseFetchHead(t *testing.T) {
	origin, a := initBareAndClone(t)
	b := cloneOf(t, origin, "b")
	writeFile(t, filepath.Join(b, "from-b.txt"), "b\n")
	mustGit(t, b, "add", ".")
	mustGit(t, b, "commit", "-q", "-m", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	head := strings.TrimSpace(captureGitOut(t, a, "rev-parse", "HEAD"))
	gitDir := strings.TrimSpace(captureGitOut(t, a, "rev-parse", "--absolute-git-dir"))
	planted := head + "\t\tbranch 'main' of x\n" + head + "\t\tbranch 'other' of y\n"
	writeFile(t, filepath.Join(gitDir, "FETCH_HEAD"), planted)

	if err := pullRebaseUpstream(a); err != nil {
		t.Fatalf("pullRebaseUpstream with a multi-entry FETCH_HEAD: %v", err)
	}
	if out := captureGitOut(t, a, "log", "--pretty=%s", "HEAD"); !strings.Contains(out, "from b") {
		t.Errorf("behind repo must be updated, log:\n%s", out)
	}
	got, err := os.ReadFile(filepath.Join(gitDir, "FETCH_HEAD"))
	if err != nil || string(got) != planted {
		t.Errorf("FETCH_HEAD must be left alone, got %q (err %v)", got, err)
	}
}

// TestPullRebaseUpstream_Conflict_FailsLoud: a genuine conflict must return
// an error, not be swallowed or auto-resolved.
func TestPullRebaseUpstream_Conflict_FailsLoud(t *testing.T) {
	origin, a := initBareAndClone(t)
	b := cloneOf(t, origin, "b")
	writeFile(t, filepath.Join(b, "seed.txt"), "from b\n")
	mustGit(t, b, "commit", "-q", "-am", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")
	writeFile(t, filepath.Join(a, "seed.txt"), "from a\n")
	mustGit(t, a, "commit", "-q", "-am", "from a")

	err := pullRebaseUpstream(a)
	if err == nil {
		t.Fatalf("want an error for a conflicting rebase")
	}
	if !strings.Contains(err.Error(), "git rebase refs/remotes/origin/main") {
		t.Errorf("error should name the rebase onto the remote-tracking ref, got: %v", err)
	}
}

// TestReportSyncFailure_ChecksRemoteRef: a failed step after a commit that is
// already on the remote counts as pushed; one that is not stays stranded.
func TestReportSyncFailure_ChecksRemoteRef(t *testing.T) {
	_, a := initBareAndClone(t)
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")
	mustGit(t, a, "add", ".")
	mustGit(t, a, "commit", "-q", "-m", "mine")

	var c commitCounts
	reportSyncFailure(a, "pull/rebase", true, errors.New("boom"), &c)
	if c.committedNotPushed != 1 || c.pushed != 0 {
		t.Fatalf("unpushed commit: want committedNotPushed=1 pushed=0, got %+v", c)
	}

	mustGit(t, a, "push", "-q", "origin", "main")
	c = commitCounts{}
	reportSyncFailure(a, "pull/rebase", true, errors.New("boom"), &c)
	if c.pushed != 1 || c.committed != 1 || c.committedNotPushed != 0 {
		t.Fatalf("commit already on the remote: want pushed=1 committedNotPushed=0, got %+v", c)
	}

	c = commitCounts{}
	reportSyncFailure(a, "pull/rebase", false, errors.New("boom"), &c)
	if c.syncFailed != 1 {
		t.Fatalf("clean repo pull failure must stay a sync failure, got %+v", c)
	}
}

func TestTbdModeBanner_OnMain_ReportsPlain(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "main-branch")
	initTestRepo(t, repo)

	got := tbdModeBanner(repo)
	want := "trunk-based (on `main`)"
	if got != want {
		t.Errorf("banner on main = %q, want %q", got, want)
	}
}

func TestTbdModeBanner_OnFeatureBranch_ReportsScaledWithUpstream(t *testing.T) {
	origin, clone := initBareAndClone(t)
	_ = origin

	mustGit(t, clone, "checkout", "-q", "-b", "feature/x")
	if err := os.WriteFile(filepath.Join(clone, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write x: %v", err)
	}
	mustGit(t, clone, "add", ".")
	mustGit(t, clone, "commit", "-q", "-m", "x")
	mustGit(t, clone, "push", "-q", "-u", "origin", "feature/x")

	got := tbdModeBanner(clone)
	want := "trunk-based with short-lived PRs (on `feature/x`, upstream `origin/feature/x`)"
	if got != want {
		t.Errorf("banner on feature branch = %q, want %q", got, want)
	}
}

func TestTbdModeBanner_OnFeatureBranchNoUpstream_ReportsScaledNoUpstream(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "feature-no-up")
	initTestRepo(t, repo)
	mustGit(t, repo, "checkout", "-q", "-b", "feature/y")

	got := tbdModeBanner(repo)
	want := "trunk-based with short-lived PRs (on `feature/y`)"
	if got != want {
		t.Errorf("banner on local-only branch = %q, want %q", got, want)
	}
}

func TestMainForcePushGuard_FastForwardOnMain_Allows(t *testing.T) {
	_, clone := initBareAndClone(t)
	// New local commit beyond origin/main — fast-forward push is fine.
	if err := os.WriteFile(filepath.Join(clone, "ahead.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatalf("write ahead: %v", err)
	}
	mustGit(t, clone, "add", ".")
	mustGit(t, clone, "commit", "-q", "-m", "ahead")

	if err := mainForcePushGuard(clone); err != nil {
		t.Errorf("guard fired on fast-forward main: %v", err)
	}
}

func TestMainForcePushGuard_DivergedMain_Refuses(t *testing.T) {
	origin, a := initBareAndClone(t)

	// Land a commit on origin via a second clone.
	rootB := t.TempDir()
	b := filepath.Join(rootB, "b")
	mustGit(t, rootB, "clone", "-q", origin, b)
	mustGit(t, b, "config", "user.email", "test@example.com")
	mustGit(t, b, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(b, "from-b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatalf("write from-b: %v", err)
	}
	mustGit(t, b, "add", ".")
	mustGit(t, b, "commit", "-q", "-m", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	// `a` makes its own commit (now ahead 1) and then fetches so @{u}
	// advances to b's commit — local and remote diverge.
	if err := os.WriteFile(filepath.Join(a, "from-a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatalf("write from-a: %v", err)
	}
	mustGit(t, a, "add", ".")
	mustGit(t, a, "commit", "-q", "-m", "from a")
	mustGit(t, a, "fetch", "-q", "origin")

	err := mainForcePushGuard(a)
	if err == nil {
		t.Fatalf("expected guard to refuse divergent main, got nil")
	}
	if !strings.Contains(err.Error(), "diverged") {
		t.Errorf("guard error missing 'diverged': %v", err)
	}
}

func TestMainForcePushGuard_OnFeatureBranch_NoOp(t *testing.T) {
	origin, clone := initBareAndClone(t)
	_ = origin

	mustGit(t, clone, "checkout", "-q", "-b", "feature/x")
	// Even with a rewrite, a non-main branch is the guard's no-business case.
	if err := os.WriteFile(filepath.Join(clone, "x.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("write x: %v", err)
	}
	mustGit(t, clone, "add", ".")
	mustGit(t, clone, "commit", "-q", "-m", "x")

	if err := mainForcePushGuard(clone); err != nil {
		t.Errorf("guard fired on non-main branch: %v", err)
	}
}

func TestMainLintRef_PrefersOriginMain(t *testing.T) {
	_, clone := initBareAndClone(t)
	if got := mainLintRef(clone); got != "origin/main" {
		t.Errorf("ref = %q, want origin/main", got)
	}
}

func TestMainLintRef_FallsBackToLocalMain(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "local-only")
	initTestRepo(t, repo)
	if got := mainLintRef(repo); got != "main" {
		t.Errorf("ref = %q, want main", got)
	}
}

func TestMainLintRef_ReturnsEmptyWhenNeither(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "no-main")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mustGit(t, repo, "init", "-q", "-b", "trunk")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-q", "-m", "seed")
	if got := mainLintRef(repo); got != "" {
		t.Errorf("ref = %q, want empty (neither origin/main nor main present)", got)
	}
}

func TestLintHistoryOneRepo_LinearHistory_ReturnsNoMerges(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "linear")
	initTestRepo(t, repo)
	for i := 0; i < 3; i++ {
		path := filepath.Join(repo, fmt.Sprintf("f%d.txt", i))
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatalf("write f%d: %v", i, err)
		}
		mustGit(t, repo, "add", ".")
		mustGit(t, repo, "commit", "-q", "-m", fmt.Sprintf("c%d", i))
	}

	merges, err := lintHistoryOneRepo(repo, "main", 100)
	if err != nil {
		t.Fatalf("lintHistoryOneRepo: %v", err)
	}
	if len(merges) != 0 {
		t.Errorf("expected no merges on linear history, got %v", merges)
	}
}

func TestLintHistoryOneRepo_MergeCommitOnMain_FlagsIt(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "with-merge")
	initTestRepo(t, repo)

	mustGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "feat.txt"), []byte("f"), 0o644); err != nil {
		t.Fatalf("write feat: %v", err)
	}
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-q", "-m", "feat commit")

	mustGit(t, repo, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(repo, "mainfile.txt"), []byte("m"), 0o644); err != nil {
		t.Fatalf("write mainfile: %v", err)
	}
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-q", "-m", "main commit")
	mustGit(t, repo, "merge", "--no-ff", "-m", "merge feature", "feature")

	merges, err := lintHistoryOneRepo(repo, "main", 100)
	if err != nil {
		t.Fatalf("lintHistoryOneRepo: %v", err)
	}
	if len(merges) != 1 {
		t.Fatalf("expected 1 merge commit, got %d: %v", len(merges), merges)
	}
	if !strings.Contains(merges[0], "merge feature") {
		t.Errorf("merge line missing expected subject: %q", merges[0])
	}
}

func TestStaleBranchesOneRepo_MainOnly_ReturnsEmpty(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "main-only")
	initTestRepo(t, repo)
	stale, err := staleBranchesOneRepo(repo, time.Now())
	if err != nil {
		t.Fatalf("staleBranchesOneRepo: %v", err)
	}
	if len(stale) != 0 {
		t.Errorf("expected no stale branches, got %v", stale)
	}
}

func TestStaleBranchesOneRepo_FreshBranch_NotFlagged(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "fresh")
	initTestRepo(t, repo)
	mustGit(t, repo, "checkout", "-q", "-b", "feature/fresh")
	if err := os.WriteFile(filepath.Join(repo, "fresh.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write fresh: %v", err)
	}
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-q", "-m", "fresh commit")

	stale, err := staleBranchesOneRepo(repo, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("staleBranchesOneRepo: %v", err)
	}
	if len(stale) != 0 {
		t.Errorf("fresh branch flagged as stale: %v", stale)
	}
}

func TestStaleBranchesOneRepo_OldBranch_Flagged(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "stale")
	initTestRepo(t, repo)
	mustGit(t, repo, "checkout", "-q", "-b", "feature/old")
	// Force tip's committer-date 72h in the past via env-overrides on commit.
	oldUnix := fmt.Sprintf("%d -0000", time.Now().Add(-72*time.Hour).Unix())
	cmd := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "old work")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_DATE="+oldUnix,
		"GIT_COMMITTER_DATE="+oldUnix,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit with old date: %v\n%s", err, out)
	}

	stale, err := staleBranchesOneRepo(repo, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("staleBranchesOneRepo: %v", err)
	}
	if len(stale) != 1 {
		t.Fatalf("expected 1 stale branch, got %d: %v", len(stale), stale)
	}
	if stale[0].Name != "feature/old" {
		t.Errorf("stale branch name = %q, want feature/old", stale[0].Name)
	}
}

func TestStaleBranchesOneRepo_SortsOldestFirst(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "multi-stale")
	initTestRepo(t, repo)

	makeStaleBranch := func(name string, hoursAgo int) {
		t.Helper()
		mustGit(t, repo, "checkout", "-q", "main")
		mustGit(t, repo, "checkout", "-q", "-b", name)
		oldUnix := fmt.Sprintf("%d -0000", time.Now().Add(-time.Duration(hoursAgo)*time.Hour).Unix())
		cmd := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", name)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_DATE="+oldUnix,
			"GIT_COMMITTER_DATE="+oldUnix,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit on %s: %v\n%s", name, err, out)
		}
	}
	makeStaleBranch("feature/younger", 48)
	makeStaleBranch("feature/older", 200)

	stale, err := staleBranchesOneRepo(repo, time.Now().Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("staleBranchesOneRepo: %v", err)
	}
	if len(stale) != 2 {
		t.Fatalf("expected 2 stale branches, got %v", stale)
	}
	if stale[0].Name != "feature/older" || stale[1].Name != "feature/younger" {
		t.Errorf("not sorted oldest-first: got %v, %v", stale[0].Name, stale[1].Name)
	}
}

func TestFormatBranchAge(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{30 * time.Minute, "<1h"},
		{time.Hour, "1h"},
		{2 * time.Hour, "2h"},
		{23 * time.Hour, "23h"},
		{24 * time.Hour, "1d"},
		{25 * time.Hour, "1d 1h"},
		{72 * time.Hour, "3d"},
		{77 * time.Hour, "3d 5h"},
	}
	for _, c := range cases {
		if got := formatBranchAge(c.in); got != c.want {
			t.Errorf("formatBranchAge(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRepoBaseName(t *testing.T) {
	cases := map[string]string{
		`/a/b/myrepo`:    "myrepo",
		`C:\foo\bar\baz`: "baz",
		`myrepo`:         "myrepo",
		`/a/b/myrepo/`:   "myrepo",
		`C:\foo\baz\`:    "baz",
	}
	for in, want := range cases {
		if got := repoBaseName(in); got != want {
			t.Errorf("repoBaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCommitMessage_TrailersShareOneBlock(t *testing.T) {
	got := commitMessage("#1 Subject", []string{"Atdd-Unit: p@N", `Atdd-State: {"k":"v"}`})
	want := "#1 Subject\n\nAtdd-Unit: p@N\nAtdd-State: {\"k\":\"v\"}"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCommitMessage_NoTrailers_NoToolCoAuthor(t *testing.T) {
	if got := commitMessage("m\n", nil); got != "m" {
		t.Fatalf("a message without trailers must get no tool trailer, got %q", got)
	}
}

func TestCommitMessage_BodyCoAuthor_KeptVerbatim(t *testing.T) {
	msg := "feat: x\n\nbody text\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\nClaude-Session: https://example.test/s"
	if got := commitMessage(msg, nil); got != msg {
		t.Fatalf("message with its own Co-Authored-By must be kept verbatim\ngot  %q\nwant %q", got, msg)
	}
}

func TestCommitMessage_TrailerFlagCoAuthor_NoToolTrailer(t *testing.T) {
	co := "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
	got := commitMessage("fix: y", []string{"Atdd-Unit: p@N", co})
	want := "fix: y\n\nAtdd-Unit: p@N\n" + co
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCommitMessage_TrailerFlagsJoinBodyTrailerBlock(t *testing.T) {
	msg := "fix: y\n\nbody\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\n"
	got := commitMessage(msg, []string{"Atdd-Unit: p@N"})
	want := "fix: y\n\nbody\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\nAtdd-Unit: p@N"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A body ending in a prose paragraph still gets a blank line before the block.
	got = commitMessage("fix: y\n\nsome prose here", []string{"Atdd-Unit: p@N"})
	want = "fix: y\n\nsome prose here\n\nAtdd-Unit: p@N"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A subject that happens to look like "Key: value" is not a trailer block.
	got = commitMessage("fix: y", []string{"Atdd-Unit: p@N"})
	if got != "fix: y\n\nAtdd-Unit: p@N" {
		t.Fatalf("subject must not be treated as a trailer block, got %q", got)
	}
}

func TestCommitMessage_GitParsesOneTrailerBlock(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "trailers")
	initTestRepo(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "seed.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	mustGit(t, repo, "add", ".")
	msg := "fix: y\n\nbody\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
	if err := runGitCommit(repo, msg, []string{"Atdd-Unit: p@N"}); err != nil {
		t.Fatalf("runGitCommit: %v", err)
	}
	got := captureGitOut(t, repo, "log", "-1", "--format=%(trailers:only,unfold)")
	for _, want := range []string{"Co-Authored-By: Claude Opus 5.5", "Atdd-Unit: p@N"} {
		if !strings.Contains(got, want) {
			t.Errorf("git does not see %q as a trailer; trailers:\n%s", want, got)
		}
	}
	if n := strings.Count(strings.ToLower(got), "co-authored-by"); n != 1 {
		t.Errorf("want only the caller's co-author, got %d; trailers:\n%s", n, got)
	}
}

// cloneOf clones origin into a fresh temp dir with a local committer identity.
func cloneOf(t *testing.T, origin, name string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, name)
	mustGit(t, root, "clone", "-q", origin, dir)
	mustGit(t, dir, "config", "user.email", "test@example.com")
	mustGit(t, dir, "config", "user.name", "Test")
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// pathsCommitOpts is a --paths commit of one file under --yes.
func pathsCommitOpts(repo, paths string) commitOptions {
	return commitOptions{Repos: []string{filepath.Base(repo)}, Paths: []string{paths}, Yes: true}
}

func TestCommitAndSyncRepo_PathsDirtyTree_NothingToPull_PushesWithoutPull(t *testing.T) {
	origin, a := initBareAndClone(t)
	writeFile(t, filepath.Join(a, "seed.txt"), "foreign edit\n") // another session's WIP
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")

	var c commitCounts
	if err := commitAndSyncRepo(a, "feat: mine", pathsCommitOpts(a, "mine.txt"), &c); err != nil {
		t.Fatalf("commitAndSyncRepo: %v", err)
	}
	if c.pushed != 1 || c.committedNotPushed != 0 {
		t.Fatalf("want pushed=1 committedNotPushed=0, got %+v", c)
	}
	b := cloneOf(t, origin, "b")
	if out := captureGitOut(t, b, "log", "--pretty=%s", "HEAD"); !strings.Contains(out, "feat: mine") {
		t.Errorf("commit not on origin, log:\n%s", out)
	}
	if st := captureGitOut(t, a, "status", "--short"); !strings.Contains(st, "seed.txt") {
		t.Errorf("foreign change must stay dirty in the working tree, status:\n%s", st)
	}
	if stash := strings.TrimSpace(captureGitOut(t, a, "stash", "list")); stash != "" {
		t.Errorf("no stash expected, got:\n%s", stash)
	}
}

func TestCommitAndSyncRepo_PathsDirtyTree_UpstreamAhead_AutostashPullThenPush(t *testing.T) {
	origin, a := initBareAndClone(t)
	b := cloneOf(t, origin, "b")
	writeFile(t, filepath.Join(b, "from-b.txt"), "b\n")
	mustGit(t, b, "add", ".")
	mustGit(t, b, "commit", "-q", "-m", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	writeFile(t, filepath.Join(a, "seed.txt"), "foreign edit\n")
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")

	var c commitCounts
	if err := commitAndSyncRepo(a, "feat: mine", pathsCommitOpts(a, "mine.txt"), &c); err != nil {
		t.Fatalf("commitAndSyncRepo: %v", err)
	}
	if c.pushed != 1 || c.committedNotPushed != 0 {
		t.Fatalf("want pushed=1 committedNotPushed=0, got %+v", c)
	}
	mustGit(t, b, "pull", "-q", "--rebase", "origin", "main")
	if out := captureGitOut(t, b, "log", "--pretty=%s", "HEAD"); !strings.Contains(out, "feat: mine") || !strings.Contains(out, "from b") {
		t.Errorf("origin must hold both commits, log:\n%s", out)
	}
	got, err := os.ReadFile(filepath.Join(a, "seed.txt"))
	if err != nil {
		t.Fatalf("read seed: %v", err)
	}
	if strings.TrimSpace(string(got)) != "foreign edit" {
		t.Errorf("foreign change must be back in the working tree, got %q", got)
	}
	if stash := strings.TrimSpace(captureGitOut(t, a, "stash", "list")); stash != "" {
		t.Errorf("autostash must be popped, stash list:\n%s", stash)
	}
}

func TestCommitAndSyncRepo_PathsDirtyTree_AutostashConflict_CommittedNotPushed(t *testing.T) {
	origin, a := initBareAndClone(t)
	b := cloneOf(t, origin, "b")
	writeFile(t, filepath.Join(b, "seed.txt"), "upstream edit\n")
	mustGit(t, b, "commit", "-q", "-am", "from b")
	mustGit(t, b, "push", "-q", "origin", "main")

	writeFile(t, filepath.Join(a, "seed.txt"), "foreign edit\n") // conflicts with b's edit
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")

	var c commitCounts
	if err := commitAndSyncRepo(a, "feat: mine", pathsCommitOpts(a, "mine.txt"), &c); err != nil {
		t.Fatalf("commitAndSyncRepo: %v", err)
	}
	if c.committedNotPushed != 1 || c.pushed != 0 {
		t.Fatalf("want committedNotPushed=1 pushed=0, got %+v", c)
	}
	if stash := captureGitOut(t, a, "stash", "list"); !strings.Contains(stash, "autostash") {
		t.Errorf("conflicting pop must keep the autostash entry, stash list:\n%s", stash)
	}
	if out := captureGitOut(t, cloneOf(t, origin, "check"), "log", "--pretty=%s", "HEAD"); strings.Contains(out, "feat: mine") {
		t.Errorf("commit must not be pushed after a conflicting autostash pop, origin log:\n%s", out)
	}
}

func TestAutostashConflictError_NamesStashAndOtherSession(t *testing.T) {
	msg := (&autostashConflictError{repo: "r", stashSHA: "abc123"}).Error()
	for _, want := range []string{"stash@{0}", "abc123", "the other session's changes are in the stash"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
}

func TestCommitAndSyncRepo_PathsCleanTree_PushesAsBefore(t *testing.T) {
	origin, a := initBareAndClone(t)
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")
	var c commitCounts
	if err := commitAndSyncRepo(a, "feat: mine", pathsCommitOpts(a, "mine.txt"), &c); err != nil {
		t.Fatalf("commitAndSyncRepo: %v", err)
	}
	if c.pushed != 1 {
		t.Fatalf("want pushed=1, got %+v", c)
	}
	if out := captureGitOut(t, cloneOf(t, origin, "check"), "log", "--pretty=%s", "HEAD"); !strings.Contains(out, "feat: mine") {
		t.Errorf("commit not on origin, log:\n%s", out)
	}
}

func TestValidateTrailers(t *testing.T) {
	if err := validateTrailers([]string{"Atdd-Unit: p@N", `Atdd-State: {"a": "b"}`}); err != nil {
		t.Errorf("valid trailers rejected: %v", err)
	}
	for _, bad := range []string{"no colon", "Key:novalue", "Key: a\nInjected: b", ": x", "Key: "} {
		if err := validateTrailers([]string{bad}); err == nil {
			t.Errorf("trailer %q must be rejected", bad)
		}
	}
}

// ── #189: default scope is the current repo ─────────────────────────────

func TestCommitWorkspaceFlag(t *testing.T) {
	old := workspaceFlagValue
	defer func() { workspaceFlagValue = old }()

	workspaceFlagValue = ""
	if got := commitWorkspaceFlag(commitOptions{}); got != "" {
		t.Errorf("no flag, no --repo: want single-repo default (empty), got %q", got)
	}
	if got := commitWorkspaceFlag(commitOptions{Repos: []string{"x"}}); got != workspace.FlagAll {
		t.Errorf("--repo must widen to the workspace, got %q", got)
	}
	workspaceFlagValue = "/some/dir"
	if got := commitWorkspaceFlag(commitOptions{Repos: []string{"x"}}); got != "/some/dir" {
		t.Errorf("--workspace <dir> must be kept, got %q", got)
	}
}

func TestWorkspaceFlag_BareFormTakesNoValue(t *testing.T) {
	root := newRootCmd()
	flag := root.PersistentFlags().Lookup("workspace")
	if flag == nil || flag.NoOptDefVal != workspace.FlagAll {
		t.Fatalf("--workspace must use NoOptDefVal=%q for the bare form", workspace.FlagAll)
	}
}

func TestRewriteWorkspaceArgs(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"space form with existing dir", []string{"commit", "--workspace", dir, "msg"}, []string{"commit", "--workspace=" + dir, "msg"}},
		{"space form path-shaped", []string{"--workspace", "../x/y", "sync"}, []string{"--workspace=../x/y", "sync"}},
		{"bare then message", []string{"commit", "--workspace", "msg"}, []string{"commit", "--workspace", "msg"}},
		{"bare then flag", []string{"commit", "--workspace", "--yes"}, []string{"commit", "--workspace", "--yes"}},
		{"bare last", []string{"sync", "--workspace"}, []string{"sync", "--workspace"}},
		{"equals form", []string{"sync", "--workspace=" + dir}, []string{"sync", "--workspace=" + dir}},
		{"after double dash", []string{"commit", "--", "--workspace", dir}, []string{"commit", "--", "--workspace", dir}},
	}
	for _, c := range cases {
		if got := rewriteWorkspaceArgs(c.in); strings.Join(got, "\x00") != strings.Join(c.want, "\x00") {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

// parseWorkspaceArgs parses args the way main does and returns the resulting
// --workspace value and the positional arguments of the matched verb.
func parseWorkspaceArgs(t *testing.T, args []string) (string, []string) {
	t.Helper()
	old := workspaceFlagValue
	defer func() { workspaceFlagValue = old }()
	workspaceFlagValue = ""
	root := newRootCmd()
	args = rewriteWorkspaceArgs(args)
	sub, _, err := root.Find(args)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if err := sub.ParseFlags(args); err != nil {
		t.Fatalf("parse: %v", err)
	}
	return workspaceFlagValue, sub.Flags().Args()
}

func TestWorkspaceFlag_ParsedForms(t *testing.T) {
	dir := t.TempDir()
	if v, pos := parseWorkspaceArgs(t, []string{"commit", "--workspace", dir, "msg"}); v != dir || len(pos) != 2 || pos[len(pos)-1] != "msg" {
		t.Errorf("space form: value=%q positionals=%q", v, pos)
	}
	if v, _ := parseWorkspaceArgs(t, []string{"commit", "--workspace=" + dir, "msg"}); v != dir {
		t.Errorf("equals form: value=%q", v)
	}
	v, pos := parseWorkspaceArgs(t, []string{"commit", "--workspace", "msg"})
	if v != workspace.FlagAll || pos[len(pos)-1] != "msg" {
		t.Errorf("bare form: value=%q positionals=%q (msg must stay the commit message)", v, pos)
	}
	if v, _ := parseWorkspaceArgs(t, []string{"sync"}); v != "" {
		t.Errorf("no flag: value=%q", v)
	}
}

func TestSelectActionsRepos(t *testing.T) {
	folders := []string{"/ws/shop", "/ws/other"}
	nwo := func(f string) (string, error) {
		if f == "/ws/shop" {
			return "optivem/shop", nil
		}
		return "", fmt.Errorf("no remote")
	}
	for _, repo := range []string{"shop", "optivem/shop"} {
		got, err := selectActionsRepos(folders, repo, nwo)
		if err != nil || len(got) != 1 || got[0] != "/ws/shop" {
			t.Errorf("repo %q: got %v, %v", repo, got, err)
		}
	}
	if got, err := selectActionsRepos(folders, "", nwo); err != nil || len(got) != 2 {
		t.Errorf("empty repo should keep all: %v, %v", got, err)
	}
	if _, err := selectActionsRepos(folders, "other-org/shop", nwo); err == nil {
		t.Error("owner mismatch should fail")
	}
	if _, err := selectActionsRepos(folders, "evil-org/other", nwo); err == nil || !strings.Contains(err.Error(), "evil-org") {
		t.Errorf("owner given + unreadable remote should fail naming the owner, got %v", err)
	}
	if got, err := selectActionsRepos(folders, "other", nwo); err != nil || len(got) != 1 {
		t.Errorf("bare name needs no remote: %v, %v", got, err)
	}
	_, err := selectActionsRepos(folders, "nope", nwo)
	if err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("unknown repo: want error naming it, got %v", err)
	}
}

func TestResolveActionsTargets(t *testing.T) {
	folders := []string{"/ws/shop"}
	nwo := func(f string) (string, error) {
		if f == "/ws/shop" {
			return "optivem/shop", nil
		}
		return "", fmt.Errorf("no remote")
	}
	got, err := resolveActionsTargets(folders, "optivem/shop", nwo)
	if err != nil || len(got) != 1 || got[0].Dir != "/ws/shop" || got[0].NWO != "optivem/shop" {
		t.Errorf("workspace repo: got %+v, %v", got, err)
	}
	got, err = resolveActionsTargets(folders, "optivem/optivem-testing", nwo)
	if err != nil || len(got) != 1 || got[0].Dir != "" || got[0].NWO != "optivem/optivem-testing" || got[0].ghRepoArg() == "" {
		t.Errorf("owner/repo outside the workspace should be a remote target: got %+v, %v", got, err)
	}
	for _, bad := range []string{"nope", "/x", "owner/", "a/b/c"} {
		if _, err := resolveActionsTargets(folders, bad, nwo); err == nil {
			t.Errorf("%q is not a repo and should fail", bad)
		}
	}
}

func TestPrintWorkflowFailures_LinksOnly(t *testing.T) {
	out := strings.Join(workflowFailureLines([]workflowFailure{
		{Workflow: "ci", RunID: "42", RunURL: "https://github.com/o/r/actions/runs/42"},
		{Workflow: "nightly", RunID: "7"},
	}), "\n")
	want := "       ci  https://github.com/o/r/actions/runs/42\n       nightly  run 7"
	if out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestActionsStatusCmd_HasRepoFlag(t *testing.T) {
	if newActionsStatusCmd().Flags().Lookup("repo") == nil {
		t.Error("actions status must have --repo")
	}
}

func TestSelectCommitRepos_NameUnknownAndPath(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "alpha")
	b := filepath.Join(root, "beta")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	folders := []string{a, b}

	if got, err := selectCommitRepos(folders, nil); err != nil || len(got) != 2 {
		t.Fatalf("empty --repo: got %v, %v", got, err)
	}
	if got, err := selectCommitRepos(folders, []string{"beta"}); err != nil || len(got) != 1 || got[0] != b {
		t.Fatalf("name: got %v, %v", got, err)
	}
	if got, err := selectCommitRepos(folders, []string{a}); err != nil || len(got) != 1 || got[0] != a {
		t.Fatalf("path: got %v, %v", got, err)
	}
	_, err := selectCommitRepos(folders, []string{"nope"})
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("unknown name: want error naming value and repos, got %v", err)
	}
	if _, err := selectCommitRepos(folders, []string{root}); err == nil {
		t.Fatal("a directory that is not a workspace clone must be an error")
	}
}

// TestCommitPaths_ChangesButNothingStaged_Errors: a dirty submodule shows as
// changed under --paths but git add stages nothing; that must be an error,
// not a silent "0 committed".
func TestCommitPaths_ChangesButNothingStaged_Errors(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "subsrc")
	initTestRepo(t, sub)
	repo := filepath.Join(t.TempDir(), "main")
	initTestRepo(t, repo)
	mustGit(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
	mustGit(t, repo, "commit", "-q", "-m", "add sub")
	writeFile(t, filepath.Join(repo, "sub", "seed.txt"), "dirty\n")

	committed, err := commitOneRepo(repo, "x", commitOptions{Paths: []string{"sub"}})
	if err == nil || committed {
		t.Fatalf("want an error when paths have changes but nothing is committed, got committed=%v err=%v", committed, err)
	}
	if !strings.Contains(err.Error(), "nothing was committed") {
		t.Errorf("want a specific message, got %v", err)
	}
}

// TestCommitPaths_EarlyExitRestoresIndex: a missing message (an exit after
// staging, not a decline) must still put the pre-stage index back.
func TestCommitPaths_EarlyExitRestoresIndex(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "r")
	initTestRepo(t, repo)
	writeFile(t, filepath.Join(repo, "seed.txt"), "changed\n")

	committed, err := commitOneRepo(repo, "", commitOptions{Paths: []string{"seed.txt"}})
	if err == nil || committed {
		t.Fatalf("want a missing-message error, got committed=%v err=%v", committed, err)
	}
	if got := strings.TrimSpace(captureGitOut(t, repo, "diff", "--cached", "--name-only")); got != "" {
		t.Errorf("index must be restored after the early exit, still staged: %q", got)
	}
}

func TestCommitFlags_NoPushAndFilesOnlyRegistered(t *testing.T) {
	cmd := newCommitCmd()
	for _, name := range []string{"no-push", "files-only"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("commit must have --%s", name)
		}
	}
}

func TestCommitAndSyncRepo_NoPush_CommitsLocallyWithoutPushing(t *testing.T) {
	origin, a := initBareAndClone(t)
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")
	opts := pathsCommitOpts(a, "mine.txt")
	opts.NoPush = true

	var c commitCounts
	if err := commitAndSyncRepo(a, "feat: mine", opts, &c); err != nil {
		t.Fatalf("commitAndSyncRepo: %v", err)
	}
	if c.committed != 1 || c.pushed != 0 || c.localOnly != 1 {
		t.Fatalf("want committed=1 pushed=0 localOnly=1, got %+v", c)
	}
	if out := captureGitOut(t, a, "log", "--pretty=%s", "-1"); !strings.Contains(out, "feat: mine") {
		t.Errorf("commit missing locally:\n%s", out)
	}
	b := cloneOf(t, origin, "b")
	if out := captureGitOut(t, b, "log", "--pretty=%s", "HEAD"); strings.Contains(out, "feat: mine") {
		t.Errorf("--no-push must not push, origin log:\n%s", out)
	}
}

func TestCommitAndSyncRepo_NoPush_CleanRepoIsIdle(t *testing.T) {
	_, a := initBareAndClone(t)
	opts := commitOptions{Yes: true, NoPush: true}
	var c commitCounts
	if err := commitAndSyncRepo(a, "", opts, &c); err != nil {
		t.Fatalf("commitAndSyncRepo: %v", err)
	}
	if c.idle != 1 || c.cleanSynced != 0 {
		t.Fatalf("want idle=1 cleanSynced=0, got %+v", c)
	}
}

func TestCommitAndSyncRepo_FilesOnly_RefusesDirectory(t *testing.T) {
	_, a := initBareAndClone(t)
	if err := os.MkdirAll(filepath.Join(a, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(a, "dir", "x.txt"), "x\n")
	opts := pathsCommitOpts(a, "dir")
	opts.FilesOnly = true
	var c commitCounts
	err := commitAndSyncRepo(a, "feat: x", opts, &c)
	if err == nil || !strings.Contains(err.Error(), "--files-only") {
		t.Fatalf("want --files-only refusal, got %v", err)
	}
	if c.committed != 0 {
		t.Fatalf("nothing may be committed, got %+v", c)
	}

	opts = pathsCommitOpts(a, "dir/x.txt")
	opts.FilesOnly = true
	opts.NoPush = true
	if err := commitAndSyncRepo(a, "feat: x", opts, &c); err != nil {
		t.Fatalf("a file entry must pass: %v", err)
	}
	if c.committed != 1 {
		t.Fatalf("want committed=1, got %+v", c)
	}
}

func TestSelectCommitRepos_SeveralRepos(t *testing.T) {
	root := t.TempDir()
	var folders []string
	for _, n := range []string{"alpha", "beta", "gamma"} {
		d := filepath.Join(root, n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		folders = append(folders, d)
	}
	// Workspace order wins over the order of the flags; a repeat is dropped.
	got, err := selectCommitRepos(folders, []string{"gamma", "alpha", "gamma"})
	if err != nil || len(got) != 2 || got[0] != folders[0] || got[1] != folders[2] {
		t.Fatalf("several --repo: got %v, %v", got, err)
	}
	// An unknown name among valid ones fails and returns nothing.
	got, err = selectCommitRepos(folders, []string{"alpha", "nope"})
	if err == nil || got != nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("unknown among several: want error and no repos, got %v, %v", got, err)
	}
}

func TestCommitCmd_RepoRepeatableAndPathsNeedsOneRepo(t *testing.T) {
	cmd := newCommitCmd()
	if err := cmd.Flags().Parse([]string{"--repo", "a", "--repo", "b"}); err != nil {
		t.Fatal(err)
	}
	repos, err := cmd.Flags().GetStringArray("repo")
	if err != nil || len(repos) != 2 || repos[0] != "a" || repos[1] != "b" {
		t.Fatalf("--repo must keep every value, got %v, %v", repos, err)
	}
}

func TestCommitPathsRepoError(t *testing.T) {
	if err := commitPathsRepoError(commitOptions{Paths: []string{"x"}}); err == nil || !strings.Contains(err.Error(), "requires --repo") {
		t.Errorf("no --repo: got %v", err)
	}
	err := commitPathsRepoError(commitOptions{Paths: []string{"x"}, Repos: []string{"a", "b"}})
	if err == nil || !strings.Contains(err.Error(), "exactly one --repo") {
		t.Errorf("several --repo with --paths: got %v", err)
	}
	if err := commitPathsRepoError(commitOptions{Paths: []string{"x"}, Repos: []string{"a"}}); err != nil {
		t.Errorf("one --repo: got %v", err)
	}
	if err := commitPathsRepoError(commitOptions{Repos: []string{"a", "b"}}); err != nil {
		t.Errorf("several --repo without --paths: got %v", err)
	}
}

// TestCommitOneRepo_YesSingleRepoIncludeUntracked_NoPathsNoAll: naming one
// --repo is a deliberate scope, so --yes --repo <name> --include-untracked
// commits without --paths and without --all.
func TestCommitOneRepo_YesSingleRepoIncludeUntracked_NoPathsNoAll(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "one-repo")
	initTestRepo(t, repo)
	writeFile(t, filepath.Join(repo, "seed.txt"), "changed\n")
	writeFile(t, filepath.Join(repo, "new.txt"), "new\n")

	opts := commitOptions{Repos: []string{"one-repo"}, Yes: true, IncludeUntracked: true}
	committed, err := commitOneRepo(repo, "one repo", opts)
	if err != nil || !committed {
		t.Fatalf("want committed, got committed=%v err=%v", committed, err)
	}
	if !strings.Contains(captureGitOut(t, repo, "ls-files", "new.txt"), "new.txt") {
		t.Error("new.txt not committed")
	}
}

// With --repo but without --include-untracked the untracked guard still holds,
// and with several --repo the --all requirement stays.
func TestCommitOneRepo_YesSingleRepo_KeepsOtherGuards(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "guards")
	initTestRepo(t, repo)
	writeFile(t, filepath.Join(repo, "new.txt"), "new\n")

	_, err := commitOneRepo(repo, "m", commitOptions{Repos: []string{"guards"}, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "untracked") {
		t.Fatalf("single --repo without --include-untracked: want untracked refusal, got %v", err)
	}
	_, err = commitOneRepo(repo, "m", commitOptions{Repos: []string{"guards", "other"}, Yes: true, IncludeUntracked: true})
	if err == nil || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("several --repo: want --all refusal, got %v", err)
	}
}

func TestCommitPaths_UnchangedPaths_ErrorsNamingCause(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "r")
	initTestRepo(t, repo)
	committed, err := commitOneRepo(repo, "x", commitOptions{Paths: []string{"seed.txt"}})
	if err == nil || committed {
		t.Fatalf("want an error when no requested path was committed, got committed=%v err=%v", committed, err)
	}
	if !strings.Contains(err.Error(), "nothing was committed") || !strings.Contains(err.Error(), "seed.txt") {
		t.Errorf("want a message naming the cause and paths, got %v", err)
	}
}

func TestCommitPaths_GenericClaudeMessageOnProductCode_Refused(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "r")
	initTestRepo(t, repo)
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "src", "a.go"), "package a\n")
	msg := "Sync changes\n\nCo-Authored-By: Claude <noreply@anthropic.com>"
	committed, err := commitOneRepo(repo, msg, commitOptions{Yes: true, Paths: []string{"src/a.go"}})
	if err == nil || committed || !strings.Contains(err.Error(), "src/a.go") || !strings.Contains(err.Error(), "generic message") {
		t.Fatalf("want a refusal naming the file, got committed=%v err=%v", committed, err)
	}
	// A descriptive message passes.
	good := "Add a (o/r#1)\n\nCo-Authored-By: Claude <noreply@anthropic.com>"
	if committed, err := commitOneRepo(repo, good, commitOptions{Yes: true, Paths: []string{"src/a.go"}}); err != nil || !committed {
		t.Fatalf("descriptive message must commit, got committed=%v err=%v", committed, err)
	}
}

func TestRefuseGenericMessage(t *testing.T) {
	claude := []string{"Co-Authored-By: Claude <noreply@anthropic.com>"}
	cases := []struct {
		name     string
		msg      string
		trailers []string
		files    []string
		refuse   bool
	}{
		{"generic+claude+product", "WIP", claude, []string{"system/x.go"}, true},
		{"generic, no claude", "WIP", nil, []string{"system/x.go"}, false},
		{"generic+claude, docs only", "Update", claude, []string{"docs/a.md"}, false},
		{"specific", "Add retry (o/r#1)", claude, []string{"src/a.go"}, false},
	}
	for _, tc := range cases {
		err := refuseGenericMessage(tc.msg, tc.trailers, tc.files)
		if (err != nil) != tc.refuse {
			t.Errorf("%s: refuse=%v, got %v", tc.name, tc.refuse, err)
		}
	}
}

// writePushHold writes the plugin's push-hold file in repo's git dir.
func writePushHold(t *testing.T, repo, who string) {
	t.Helper()
	writeFile(t, filepath.Join(repo, ".git", pushHoldFile), who+"\n")
}

func TestCommitAndSyncRepo_PushHold_CommitsWithoutPullOrPush(t *testing.T) {
	origin, a := initBareAndClone(t)
	writePushHold(t, a, "implement run o/r#1")
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")
	opts := pathsCommitOpts(a, "mine.txt")

	var c commitCounts
	out := captureStdout(t, func() {
		if err := commitAndSyncRepo(a, "feat: mine", opts, &c); err != nil {
			t.Fatalf("commitAndSyncRepo: %v", err)
		}
	})
	if c.committed != 1 || c.pushed != 0 || c.localOnly != 1 {
		t.Fatalf("want committed=1 pushed=0 localOnly=1, got %+v", c)
	}
	if !strings.Contains(out, "pull held by implement run o/r#1") {
		t.Errorf("want the holder named, got:\n%s", out)
	}
	b := cloneOf(t, origin, "b")
	if log := captureGitOut(t, b, "log", "--pretty=%s", "HEAD"); strings.Contains(log, "feat: mine") {
		t.Errorf("a held clone must not push, origin log:\n%s", log)
	}
}

func TestSyncHeldOrOne_PushHold_RefusesPullAndPush(t *testing.T) {
	_, a := initBareAndClone(t)
	writePushHold(t, a, "implement run o/r#2")
	called := false
	step := func(string) error { called = true; return nil }
	var got syncOutcome
	out := captureStdout(t, func() { got = syncHeldOrOne(a, step, step) })
	if got != syncHeld || called {
		t.Fatalf("want syncHeld with no pull or push, got %v called=%v", got, called)
	}
	if !strings.Contains(out, "pull held by implement run o/r#2") {
		t.Errorf("want the holder named, got:\n%s", out)
	}
}

// writeUnreadablePushHold puts a directory where the hold file belongs, so
// reading the hold fails for a reason other than its absence.
func writeUnreadablePushHold(t *testing.T, repo string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(repo, ".git", pushHoldFile), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPushHold_UnreadableOrNoGitDir_IsAnError(t *testing.T) {
	_, a := initBareAndClone(t)
	writeUnreadablePushHold(t, a)
	if _, _, held, err := pushHold(a); err == nil || held {
		t.Errorf("unreadable hold: want an error, got held=%v err=%v", held, err)
	}
	if _, _, held, err := pushHold(t.TempDir()); err == nil || held {
		t.Errorf("no git dir: want an error, got held=%v err=%v", held, err)
	}
}

func TestCommitAndSyncRepo_UnreadablePushHold_FailsWithoutPullOrPush(t *testing.T) {
	origin, a := initBareAndClone(t)
	writeUnreadablePushHold(t, a)
	writeFile(t, filepath.Join(a, "mine.txt"), "mine\n")
	opts := pathsCommitOpts(a, "mine.txt")

	var c commitCounts
	out := captureStdout(t, func() {
		if err := commitAndSyncRepo(a, "feat: mine", opts, &c); err != nil {
			t.Fatalf("commitAndSyncRepo: %v", err)
		}
	})
	if c.committed != 1 || c.pushed != 0 || c.committedNotPushed != 1 {
		t.Fatalf("want committed=1 pushed=0 committedNotPushed=1, got %+v", c)
	}
	if !strings.Contains(out, "push hold could not be checked") {
		t.Errorf("want the failed hold check named, got:\n%s", out)
	}
	b := cloneOf(t, origin, "b")
	if log := captureGitOut(t, b, "log", "--pretty=%s", "HEAD"); strings.Contains(log, "feat: mine") {
		t.Errorf("an unreadable hold must not push, origin log:\n%s", log)
	}
}

func TestSyncHeldOrOne_UnreadablePushHold_Fails(t *testing.T) {
	_, a := initBareAndClone(t)
	writeUnreadablePushHold(t, a)
	called := false
	step := func(string) error { called = true; return nil }
	var got syncOutcome
	captureStdout(t, func() { got = syncHeldOrOne(a, step, step) })
	if got != syncFailed || called {
		t.Fatalf("want syncFailed with no pull or push, got %v called=%v", got, called)
	}
}

func TestSyncHeldOrOne_NoHold_Syncs(t *testing.T) {
	_, a := initBareAndClone(t)
	ok := func(string) error { return nil }
	var got syncOutcome
	captureStdout(t, func() { got = syncHeldOrOne(a, ok, ok) })
	if got != syncDone {
		t.Fatalf("want syncDone, got %v", got)
	}
}

// captureStdout runs fn with os.Stdout redirected and returns what it printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); done <- b }()
	defer func() { os.Stdout = old }()
	fn()
	os.Stdout = old
	w.Close()
	return string(<-done)
}

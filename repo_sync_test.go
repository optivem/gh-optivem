package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// syncClones returns a bare origin and two clones of it, a and b, with the
// user-level settings isolated and a's branchingStrategy set.
func syncClones(t *testing.T, strategy string) (origin, a, b string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	origin, a = initBareAndClone(t)
	mustGit(t, a, "remote", "set-head", "origin", "main")
	setStrategy(t, a, strategy)
	return origin, a, cloneOf(t, origin, "b")
}

func setStrategy(t *testing.T, repo, strategy string) {
	t.Helper()
	if strategy == "" {
		return
	}
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".claude", "optivem.json"), `{"branchingStrategy":"`+strategy+`"}`)
}

// commitIn writes name and commits it in repo.
func commitIn(t *testing.T, repo, name, content, msg string) {
	t.Helper()
	writeFile(t, filepath.Join(repo, name), content)
	mustGit(t, repo, "add", "--", name)
	mustGit(t, repo, "commit", "-q", "-m", msg)
}

func pushFrom(t *testing.T, repo, name, content, msg string) {
	t.Helper()
	commitIn(t, repo, name, content, msg)
	mustGit(t, repo, "push", "-q", "-u", "origin", "HEAD")
}

func gitLine(t *testing.T, repo string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(captureGitOut(t, repo, args...))
}

func integrateQuiet(t *testing.T, repo string, autostash bool) syncResult {
	t.Helper()
	var r syncResult
	captureStdout(t, func() { r = integrateRepo(repo, autostash) })
	return r
}

func wantState(t *testing.T, r syncResult, want syncState, text string) {
	t.Helper()
	if r.state != want || !strings.Contains(r.line(), text) {
		t.Fatalf("got state %d %q, want state %d with %q", r.state, r.line(), want, text)
	}
}

func TestIntegrate_TrunkBased_RebasesAndPushes(t *testing.T) {
	origin, a, b := syncClones(t, "")
	pushFrom(t, b, "b.txt", "b\n", "from b")
	commitIn(t, a, "a.txt", "a\n", "from a")
	wantState(t, integrateQuiet(t, a, false), syncDone, "pushed 1 commit(s) to origin/main (trunk-based)")
	if got := gitLine(t, origin, "log", "--format=%s", "-2", "main"); got != "from a\nfrom b" {
		t.Errorf("origin log: %q", got)
	}
	wantState(t, integrateQuiet(t, a, false), syncDone, "up to date")
}

func TestIntegrate_TrunkBased_KeepsHandMadeMergeCommit(t *testing.T) {
	origin, a, _ := syncClones(t, "")
	mustGit(t, a, "switch", "-q", "-c", "side")
	commitIn(t, a, "side.txt", "s\n", "side")
	mustGit(t, a, "switch", "-q", "main")
	commitIn(t, a, "a.txt", "a\n", "from a")
	mustGit(t, a, "merge", "-q", "--no-ff", "-m", "by hand", "side")
	wantState(t, integrateQuiet(t, a, false), syncDone, "pushed")
	if got := gitLine(t, origin, "log", "--merges", "--format=%s", "main"); got != "by hand" {
		t.Errorf("the merge commit was lost: %q", got)
	}
}

func TestIntegrate_NoUpstream(t *testing.T) {
	origin, a, _ := syncClones(t, "")
	mustGit(t, a, "switch", "-q", "-c", "topic")
	commitIn(t, a, "a.txt", "a\n", "topic work")
	wantState(t, integrateQuiet(t, a, false), syncDone, "upstream set")
	if got := gitLine(t, origin, "log", "-1", "--format=%s", "topic"); got != "topic work" {
		t.Errorf("origin topic: %q", got)
	}
	mustGit(t, a, "switch", "-q", "-c", "rehearsal/1")
	wantState(t, integrateQuiet(t, a, false), syncLocal, "never pushed")
	if out := gitLine(t, origin, "branch", "--list", "rehearsal/*"); out != "" {
		t.Errorf("a rehearsal branch reached origin: %q", out)
	}
	mustGit(t, a, "remote", "remove", "origin")
	mustGit(t, a, "switch", "-q", "topic")
	wantState(t, integrateQuiet(t, a, false), syncLocal, "no remote")
}

func TestIntegrate_PRStrategies_TrunkIsOnlyPulled(t *testing.T) {
	for _, strategy := range []string{"scaled-trunk-based", "feature-branching"} {
		t.Run(strategy, func(t *testing.T) {
			origin, a, b := syncClones(t, strategy)
			pushFrom(t, b, "b.txt", "b\n", "from b")
			wantState(t, integrateQuiet(t, a, false), syncDone, "up to date")
			if got := gitLine(t, a, "log", "-1", "--format=%s"); got != "from b" {
				t.Errorf("main was not pulled: %q", got)
			}
			commitIn(t, a, "a.txt", "a\n", "from a")
			wantState(t, integrateQuiet(t, a, false), syncRefused, "through a PR")
			if got := gitLine(t, origin, "log", "-1", "--format=%s", "main"); got != "from b" {
				t.Errorf("main was pushed: %q", got)
			}
		})
	}
}

func TestIntegrate_Scaled_RebasesBranchAndPushesWithLease(t *testing.T) {
	origin, a, b := syncClones(t, "scaled-trunk-based")
	mustGit(t, a, "switch", "-q", "-c", "issue-1")
	commitIn(t, a, "a.txt", "a\n", "work")
	wantState(t, integrateQuiet(t, a, false), syncDone, "pushed issue-1, rebased on origin/main")
	pushFrom(t, b, "b.txt", "b\n", "from b")
	wantState(t, integrateQuiet(t, a, false), syncDone, "pushed issue-1") // pushed commits rewritten
	if got := gitLine(t, origin, "log", "--format=%s", "-2", "issue-1"); got != "work\nfrom b" {
		t.Errorf("origin issue-1: %q", got)
	}
	wantState(t, integrateQuiet(t, a, false), syncDone, "up to date")
}

func TestIntegrate_Scaled_RefusesToRewriteSomeoneElsesCommits(t *testing.T) {
	origin, a, b := syncClones(t, "scaled-trunk-based")
	mustGit(t, b, "config", "user.email", "other@example.com")
	mustGit(t, b, "switch", "-q", "-c", "shared")
	pushFrom(t, b, "other.txt", "o\n", "by other")
	mustGit(t, b, "switch", "-q", "main")
	pushFrom(t, b, "b.txt", "b\n", "from b")
	mustGit(t, a, "fetch", "-q", "origin")
	mustGit(t, a, "switch", "-q", "shared")
	before := gitLine(t, origin, "rev-parse", "shared")
	wantState(t, integrateQuiet(t, a, false), syncRefused, "other@example.com")
	if after := gitLine(t, origin, "rev-parse", "shared"); after != before {
		t.Error("someone else's branch was rewritten")
	}
}

func TestIntegrate_FeatureBranching_MergesTrunkIn(t *testing.T) {
	origin, a, b := syncClones(t, "feature-branching")
	mustGit(t, a, "switch", "-q", "-c", "feature/1")
	commitIn(t, a, "a.txt", "a\n", "work")
	first := gitLine(t, a, "rev-parse", "HEAD")
	pushFrom(t, b, "b.txt", "b\n", "from b")
	wantState(t, integrateQuiet(t, a, false), syncDone, "merged origin/main in")
	if gitLine(t, origin, "log", "--merges", "--format=%h", "feature/1") == "" {
		t.Error("want a merge commit on origin")
	}
	mustGit(t, origin, "merge-base", "--is-ancestor", first, "feature/1") // never rewritten
	wantState(t, integrateQuiet(t, a, false), syncDone, "up to date")
}

func TestIntegrate_UnknownStrategyFails(t *testing.T) {
	_, a, _ := syncClones(t, "gitflow")
	wantState(t, integrateQuiet(t, a, false), syncFailed, "unknown branchingStrategy")
}

func TestIntegrate_SkipsUncommittedTrackedChanges(t *testing.T) {
	origin, a, _ := syncClones(t, "")
	commitIn(t, a, "a.txt", "a\n", "from a")
	writeFile(t, filepath.Join(a, "untracked.txt"), "u\n")
	writeFile(t, filepath.Join(a, "seed.txt"), "dirty\n")
	wantState(t, integrateQuiet(t, a, false), syncSkipped, "uncommitted changes")
	if got := gitLine(t, origin, "log", "-1", "--format=%s", "main"); got != "seed" {
		t.Errorf("a skipped repo was pushed: %q", got)
	}
	mustGit(t, a, "checkout", "-q", "seed.txt")
	wantState(t, integrateQuiet(t, a, false), syncDone, "pushed") // untracked files don't matter
}

func TestIntegrate_PushHold(t *testing.T) {
	_, a, _ := syncClones(t, "")
	commitIn(t, a, "a.txt", "a\n", "from a")
	writePushHold(t, a, "implement run o/r#2")
	wantState(t, integrateQuiet(t, a, false), syncHeld, "pull held by implement run o/r#2")
	if err := os.Remove(filepath.Join(a, ".git", pushHoldFile)); err != nil {
		t.Fatal(err)
	}
	writeUnreadablePushHold(t, a)
	wantState(t, integrateQuiet(t, a, false), syncFailed, "push hold could not be checked")
}

func TestIntegrate_BothSidesAddedLines_KeepsBothRemoteFirst(t *testing.T) {
	origin, a, b := syncClones(t, "")
	pushFrom(t, b, "seed.txt", "seed\nremote\n", "from b")
	commitIn(t, a, "seed.txt", "seed\nlocal 1\n", "from a 1")
	commitIn(t, a, "seed.txt", "seed\nlocal 1\nlocal 2\n", "from a 2")
	wantState(t, integrateQuiet(t, a, false), syncDone, "seed.txt: resolved: both sides added lines, kept both")
	if got := gitLine(t, origin, "show", "main:seed.txt"); got != "seed\nremote\nlocal 1\nlocal 2" {
		t.Errorf("merged file: %q", got)
	}
}

func TestIntegrate_Conflict_AbortsAndNamesTheFiles(t *testing.T) {
	for _, tc := range []struct{ strategy, branch string }{
		{"", "main"}, {"scaled-trunk-based", "issue-1"}, {"feature-branching", "feature/1"},
	} {
		t.Run(tc.branch, func(t *testing.T) {
			_, a, b := syncClones(t, tc.strategy)
			pushFrom(t, b, "seed.txt", "remote\n", "from b")
			if tc.branch != "main" {
				mustGit(t, a, "switch", "-q", "-c", tc.branch)
			}
			commitIn(t, a, "seed.txt", "local\n", "from a")
			before := gitLine(t, a, "rev-parse", "HEAD")
			wantState(t, integrateQuiet(t, a, false), syncConflict, "in seed.txt; aborted")
			if after := gitLine(t, a, "rev-parse", "HEAD"); after != before || gitLine(t, a, "status", "--porcelain", "-uno") != "" {
				t.Error("the repo must be left as it was")
			}
		})
	}
}

func TestIntegrate_AdditionsNextToAChangedLineConflict(t *testing.T) {
	_, a, b := syncClones(t, "")
	pushFrom(t, b, "seed.txt", "changed\nremote\n", "from b")
	commitIn(t, a, "seed.txt", "seed\nlocal\n", "from a")
	wantState(t, integrateQuiet(t, a, false), syncConflict, "seed.txt")
}

func TestSyncFolders_ExitCodes(t *testing.T) {
	_, clean, _ := syncClones(t, "")
	_, conflicted, b1 := syncClones(t, "")
	pushFrom(t, b1, "seed.txt", "remote\n", "from b")
	commitIn(t, conflicted, "seed.txt", "local\n", "from a")
	_, refused, _ := syncClones(t, "feature-branching")
	commitIn(t, refused, "a.txt", "a\n", "from a")
	_, failed, _ := syncClones(t, "gitflow")
	for _, tc := range []struct {
		name    string
		folders []string
		want    int
	}{
		{"ok", []string{clean}, 0},
		{"failed", []string{failed, clean}, 1},
		{"refused over failed", []string{failed, refused}, 7},
		{"conflict over all", []string{failed, refused, conflicted}, 6},
	} {
		var err error
		captureStdout(t, func() { err = syncFolders(tc.folders) })
		got := 0
		if err != nil {
			got = exitCodeOf(err)
		}
		if got != tc.want {
			t.Errorf("%s: exit %d (%v), want %d", tc.name, got, err, tc.want)
		}
	}
	if exitCodeOf(errors.New("x")) != 1 {
		t.Error("a plain error exits 1")
	}
}

// Two syncs of one clone at once take turns: both succeed.
func TestSyncRepo_TwoAtOnceInOneClone(t *testing.T) {
	origin, a, b := syncClones(t, "")
	pushFrom(t, b, "b.txt", "b\n", "from b")
	commitIn(t, a, "a.txt", "a\n", "from a")
	results := make([]syncResult, 2)
	captureStdout(t, func() {
		var wg sync.WaitGroup
		for i := range results {
			wg.Go(func() { results[i] = syncRepo(a) })
		}
		wg.Wait()
	})
	for _, r := range results {
		if r.state != syncDone {
			t.Errorf("got %+v", r)
		}
	}
	if got := gitLine(t, origin, "log", "--format=%s", "-2", "main"); got != "from a\nfrom b" {
		t.Errorf("origin log: %q", got)
	}
}

func TestSyncRepo_OwnedCloneStillSyncs(t *testing.T) {
	_, a, _ := syncClones(t, "")
	t.Setenv("OPTIVEM_OWNER", "")
	writeFile(t, filepath.Join(a, ".git", "optivem-owner"), "implement run o/r#9\n0\n")
	old := os.Stderr
	f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = f
	var r syncResult
	captureStdout(t, func() { r = syncRepo(a) })
	os.Stderr = old
	f.Close()
	notes, _ := os.ReadFile(f.Name())
	if r.state != syncDone || !strings.Contains(string(notes), "owned by implement run o/r#9") {
		t.Errorf("state %d, notes %q", r.state, notes)
	}
}

func TestSyncCmd_HelpAndRepoFlag(t *testing.T) {
	cmd := newSyncCmd()
	if err := cmd.ParseFlags([]string{"--repo", "a", "--repo", "b"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := cmd.Flags().GetStringArray("repo"); len(got) != 2 {
		t.Errorf("--repo must be repeatable, got %v", got)
	}
	for _, want := range []string{"6 a conflict", "7 refused", "1 a repo failed"} {
		if !strings.Contains(cmd.Long, want) {
			t.Errorf("--help misses %q", want)
		}
	}
}

func TestStaleAutostash_UnreadableStateIsAnError(t *testing.T) {
	_, a, _ := syncClones(t, "")
	if err := staleAutostash(a); err != nil {
		t.Fatalf("no rebase state: %v", err)
	}
	dir := filepath.Join(a, ".git", "rebase-merge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "autostash"), "not-a-commit\n")
	if err := staleAutostash(a); err == nil {
		t.Error("an autostash that cannot be read must be an error")
	}
}

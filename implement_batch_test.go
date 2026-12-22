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
	"sync"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/batch"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
)

func TestStoryWorktree_IsASiblingOfTheCheckout(t *testing.T) {
	root := filepath.Join("ws", "shop")
	if got, want := storyWorktree(root, "12"), filepath.Join("ws", "shop-story-12"); got != want {
		t.Errorf("storyWorktree = %q, want %q", got, want)
	}
}

func TestChildConfigPath(t *testing.T) {
	root := filepath.Join("ws", "shop")
	wt := filepath.Join("ws", "shop-story-12")
	if got, want := childConfigPath(root, filepath.Join(root, "gh-optivem.yaml"), wt), filepath.Join(wt, "gh-optivem.yaml"); got != want {
		t.Errorf("config in the checkout: %q, want %q", got, want)
	}
	outside := filepath.Join("ws", "configs", "gh-optivem.yaml")
	if got := childConfigPath(root, outside, wt); got != outside {
		t.Errorf("config outside the checkout: %q, want %q", got, outside)
	}
}

func TestChildOutcome(t *testing.T) {
	out := []byte("Using gh-optivem config: x\n{\"result\":\"waiting-for-review\",\"issue\":12,\"commits\":[],\"steps\":[]}\n")
	if got, err := childOutcome(out, errors.New("exit status 2"), "log"); err != nil || got.Result != "waiting-for-review" {
		t.Errorf("childOutcome = %+v, %v", got, err)
	}
	failed := []byte(`{"result":"failed","failed_step":"RUN_TESTS","error":"red"}` + "\n")
	if _, err := childOutcome(failed, errors.New("exit status 1"), "story.log"); err == nil || !strings.Contains(err.Error(), "RUN_TESTS: red; log: story.log") {
		t.Errorf("failed child: err = %v", err)
	}
	if _, err := childOutcome([]byte("panic\n"), errors.New("exit status 1"), "story.log"); err == nil {
		t.Error("a child with no result must be a failure")
	}
}

func TestSummarizeBatch_WorstOutcomeWins(t *testing.T) {
	res := summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: "waiting-for-review"},
		{Story: batch.Story{ID: "2"}, Reason: "limit"},
	}, 3)
	if res.Result != "needs-approval" || res.Stories[1].Result != resultNotStarted {
		t.Errorf("summary = %+v", res)
	}
	res = summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: "waiting-for-review"},
		{Story: batch.Story{ID: "2"}, Started: true, Outcome: batch.OutcomeFailed, Err: errors.New("x")},
	}, 3)
	if res.Result != "failed" {
		t.Errorf("a failed story must fail the run: %+v", res)
	}
}

func TestSummarizeBatch_ReviewLimitIsNeedsApproval(t *testing.T) {
	res := summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Reason: "3 PR(s) wait for review, at or above the limit of 3"},
		{Story: batch.Story{ID: "2"}, Reason: "3 PR(s) wait for review, at or above the limit of 3"},
	}, 3)
	if res.Result != "needs-approval" {
		t.Errorf("every story kept back by the review limit: result %q, want needs-approval", res.Result)
	}
	res = summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: "done"},
		{Story: batch.Story{ID: "2"}, Reason: "limit"},
	}, 3)
	if res.Result != "needs-approval" {
		t.Errorf("one done, one kept back by the review limit: result %q, want needs-approval", res.Result)
	}
}

func TestStoryCheckouts_MonoRepoKeepsTheSiblingWorktree(t *testing.T) {
	root := filepath.Join("ws", "shop")
	l, err := storyCheckouts(root, "", []string{root}, "12", true)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join("ws", "shop-story-12")
	if l.dir != want || l.workspace != "" || len(l.checkouts) != 1 || l.checkouts[0].worktree != want {
		t.Errorf("layout = %+v, want one worktree %q and no story workspace", l, want)
	}
	if got := l.childArgs([]string{"--headless"}); strings.Join(got, " ") != "--headless" {
		t.Errorf("childArgs = %v: a mono-repo story with no --workspace passes none", got)
	}
}

// A single repo the child resolves through the workspace (a --workspace, or
// a repo strategy other than mono-repo) needs a story workspace too, or the
// child would resolve <workspace>/shop, the main clone.
func TestStoryCheckouts_SingleRepoResolvedByWorkspaceGetsAStoryWorkspace(t *testing.T) {
	ws := filepath.Join("home", "ws")
	root := filepath.Join(ws, "shop")
	for _, c := range []struct {
		name      string
		workspace string
		monoRepo  bool
	}{{"mono-repo with --workspace", ws, true}, {"multi-repo strategy, one repo", "", false}} {
		l, err := storyCheckouts(root, c.workspace, []string{root}, "12", c.monoRepo)
		if err != nil {
			t.Fatal(err)
		}
		sws := filepath.Join("home", "ws-story-12")
		if l.workspace != sws || l.dir != filepath.Join(sws, "shop") {
			t.Errorf("%s: layout = %+v, want story workspace %q", c.name, l, sws)
		}
	}
}

func TestStoryCheckouts_MultiRepoGetsAStoryWorkspace(t *testing.T) {
	ws := filepath.Join("home", "ws")
	root := filepath.Join(ws, "shop")
	tests := filepath.Join(ws, "shop-tests")
	l, err := storyCheckouts(root, ws, []string{tests, root}, "12", false)
	if err != nil {
		t.Fatal(err)
	}
	sws := filepath.Join("home", "ws-story-12")
	if l.workspace != sws || l.dir != filepath.Join(sws, "shop") {
		t.Errorf("layout = %+v, want story workspace %q", l, sws)
	}
	got := map[string]string{}
	for _, c := range l.checkouts {
		got[c.clone] = c.worktree
	}
	if got[root] != filepath.Join(sws, "shop") || got[tests] != filepath.Join(sws, "shop-tests") {
		t.Errorf("checkouts = %v", got)
	}
	if args := strings.Join(l.childArgs([]string{"--headless"}), " "); args != "--headless --workspace "+sws {
		t.Errorf("childArgs = %q: the child must be pointed at the story workspace", args)
	}
}

func TestStoryCheckouts_SameFolderNameIsAnError(t *testing.T) {
	root := filepath.Join("a", "shop")
	if _, err := storyCheckouts(root, "", []string{root, filepath.Join("b", "shop")}, "1", false); err == nil {
		t.Error("two clones named shop cannot share a story workspace")
	}
}

// TestStoryRunner_ParallelStoriesNeverShareACheckout adds the worktrees of two
// stories at once in a fake two-repo workspace and checks that every repo of
// every story is its own checkout.
func TestStoryRunner_ParallelStoriesNeverShareACheckout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	ws := filepath.Join(t.TempDir(), "ws")
	var clones []string
	for _, name := range []string{"shop", "shop-tests"} {
		dir := filepath.Join(ws, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"init", "-q"},
			{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		clones = append(clones, dir)
	}
	r := &storyRunner{root: clones[0], clones: clones}
	layouts := make([]storyLayout, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, id := range []string{"1", "2"} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			l, err := storyCheckouts(r.root, r.workspace, r.clones, id, r.monoRepo)
			if err == nil {
				err = r.ensureWorktrees(context.Background(), l)
			}
			layouts[i], errs[i] = l, err
		}(i, id)
	}
	wg.Wait()
	seen := map[string]string{}
	for _, c := range clones {
		seen[toplevel(t, c)] = "main clone " + c
	}
	for i, l := range layouts {
		if errs[i] != nil {
			t.Fatalf("story %d: %v", i+1, errs[i])
		}
		if len(l.checkouts) != len(clones) {
			t.Fatalf("story %d has %d checkouts, want one per repo (%d)", i+1, len(l.checkouts), len(clones))
		}
		for _, c := range l.checkouts {
			top := toplevel(t, c.worktree)
			if prev, ok := seen[top]; ok {
				t.Errorf("story %d's checkout %s is also %s", i+1, top, prev)
			}
			seen[top] = "a checkout of story " + string(rune('1'+i))
		}
	}
}

func toplevel(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("%s is not a git checkout: %v", dir, err)
	}
	return filepath.Clean(strings.TrimSpace(string(out)))
}

// The next run takes the stories whose tests were approved first
// (optivem/gh-optivem#399), then the ones whose tests were sent back before the
// ready ones (optivem/gh-optivem#392): a Tests In Progress story with a Story
// tests comment and no pick-up since; one with no Story tests comment (a run
// writes it) or already picked up is left out.
func TestReadyStories_ApprovedThenSentBackThenReady(t *testing.T) {
	board := t.TempDir()
	for _, d := range markdown.StatusDirs() {
		if err := os.MkdirAll(filepath.Join(board, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(dir, id string) string {
		path := filepath.Join(board, dir, id+".md")
		if err := os.WriteFile(path, []byte("---\ntype: story\n---\n# "+id+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("acceptance-criteria-approved", "001-ready")
	sentBack := write("acceptance-tests-in-progress", "002-sent-back")
	write("acceptance-tests-in-progress", "003-being-written")
	pickedUp := write("acceptance-tests-in-progress", "004-picked-up")
	write("acceptance-tests-approved", "005-approved")
	write("design-approved", "006-design-approved")
	tr, err := markdown.New(board, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, h := range []string{sentBack, pickedUp} {
		if _, err := tr.AddComment(ctx, h, tracker.FormatStoryTests("#"+filepath.Base(h), "abc", []string{"shouldA"})); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		if _, err := tr.AddComment(ctx, h, "rename shouldA"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tr.AddComment(ctx, pickedUp, tracker.PickedUpBy("run-a")); err != nil {
		t.Fatal(err)
	}
	queue := func(rt *regressionTracker) ([]string, string, error) {
		var out bytes.Buffer
		stories, err := readyStories(ctx, rt, rt, 2*time.Hour, &out)
		var ids []string
		for _, s := range stories {
			ids = append(ids, s.ID)
		}
		return ids, out.String(), err
	}
	ids, _, err := queue(&regressionTracker{Tracker: tr})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"006-design-approved", "005-approved", "002-sent-back", "001-ready"}; !slices.Equal(ids, want) {
		t.Errorf("queue = %q, want %q", ids, want)
	}

	// A pick-up older than the stale limit with no push after it is a crashed
	// run's (optivem/gh-optivem#398): the story is sent back again.
	got, err := sentBackStories(ctx, tr, tr, time.Now().Add(3*time.Hour), 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var gotIDs []string
	for _, i := range got {
		gotIDs = append(gotIDs, i.ID)
	}
	if want := []string{"002-sent-back", "004-picked-up"}; !slices.Equal(gotIDs, want) {
		t.Errorf("sent back three hours later = %q, want %q", gotIDs, want)
	}

	// An open regression bug skips the Ready stories, with the reason, and
	// keeps the approved and sent-back ones (optivem/gh-optivem#395).
	open := []tracker.Issue{{ID: "9", Title: "Regression: shouldB", Handle: "o/r#9"}}
	ids, out, err := queue(&regressionTracker{Tracker: tr, open: open})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"006-design-approved", "005-approved", "002-sent-back"}; !slices.Equal(ids, want) {
		t.Errorf("queue with a regression = %q, want %q", ids, want)
	}
	if !strings.Contains(out, "regression bug is open") || !strings.Contains(out, "#9") {
		t.Errorf("skip reason = %q, want it to name the open regression", out)
	}

	// A failed read of the regressions fails the batch, never "none open".
	if _, _, err := queue(&regressionTracker{Tracker: tr, err: errors.New("boom")}); err == nil {
		t.Error("a failed regression read must fail readyStories")
	}
	// A markdown board never holds a regression (they are filed on GitHub
	// only): it reports none, so its Ready stories stay in the queue.
	var out2 bytes.Buffer
	if _, err := readyStories(ctx, tr, tr, 2*time.Hour, &out2); err != nil {
		t.Errorf("a markdown board must report no regression: %v", err)
	}
}

// regressionTracker adds a fixed open-regression list (or a read error) to a
// tracker.
type regressionTracker struct {
	*markdown.Tracker
	open []tracker.Issue
	err  error
}

func (r *regressionTracker) OpenRegressions(context.Context) ([]tracker.Issue, error) {
	return r.open, r.err
}

// statusLister lists fixed issues per status.
type statusLister map[string][]tracker.Issue

func (l statusLister) ListByStatus(_ context.Context, status string) ([]tracker.Issue, error) {
	return l[status], nil
}

// The review limit counts the stories whose tests wait for review
// (optivem/gh-optivem#397): Development Done is a finished code side with no
// review, so it is not counted.
func TestWaitingForReview_CountsDraftedAndInReviewOnly(t *testing.T) {
	l := statusLister{
		tracker.StatusTestsInReview:          {{ID: "1"}, {ID: "2"}},
		tracker.StatusAcceptanceTestsDrafted: {{ID: "4"}},
		tracker.StatusDevelopmentDone:        {{ID: "3"}},
	}
	if n, err := waitingForReview(context.Background(), l); err != nil || n != 3 {
		t.Errorf("waitingForReview = %d, %v; want 3", n, err)
	}
}

// gitRun runs git in dir and fails the test on error; it returns the output.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// originAndClone makes a bare origin with one commit on main and a clone of
// it; it returns both.
func originAndClone(t *testing.T) (origin, clone string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := t.TempDir()
	seed := filepath.Join(base, "seed")
	origin = filepath.Join(base, "origin.git")
	clone = filepath.Join(base, "shop")
	if err := os.MkdirAll(seed, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, seed, "init", "-q", "-b", "main")
	gitRun(t, seed, "commit", "-q", "--allow-empty", "-m", "one")
	gitRun(t, base, "clone", "-q", "--bare", seed, origin)
	gitRun(t, base, "clone", "-q", origin, clone)
	return origin, clone
}

// pushCommit adds a commit to origin's main through a scratch clone.
func pushCommit(t *testing.T, origin, msg string) string {
	t.Helper()
	scratch := filepath.Join(t.TempDir(), "scratch")
	gitRun(t, filepath.Dir(scratch), "clone", "-q", origin, scratch)
	gitRun(t, scratch, "commit", "-q", "--allow-empty", "-m", msg)
	gitRun(t, scratch, "push", "-q", "origin", "main")
	return gitRun(t, scratch, "rev-parse", "HEAD")
}

// A new story worktree starts from the default branch's latest commit
// (fetched now), not from the clone's current HEAD (optivem/gh-optivem#372).
func TestEnsureWorktrees_NewWorktreeStartsFromTheLatestDefaultBranch(t *testing.T) {
	origin, clone := originAndClone(t)
	gitRun(t, clone, "switch", "-q", "-c", "feature")
	gitRun(t, clone, "commit", "-q", "--allow-empty", "-m", "unmerged feature work")
	latest := pushCommit(t, origin, "two")
	r := &storyRunner{root: clone, clones: []string{clone}, monoRepo: true}
	l, err := storyCheckouts(r.root, "", r.clones, "5", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ensureWorktrees(context.Background(), l); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(t, l.dir, "rev-parse", "HEAD"); got != latest {
		t.Errorf("worktree starts at %s, want the default branch's latest %s", got, latest)
	}
}

// An existing story worktree is checked to belong to its clone and, when it
// is a clean detached checkout, brought up to date; anything else fails loudly.
func TestEnsureWorktrees_ReuseIsCheckedAndUpdated(t *testing.T) {
	origin, clone := originAndClone(t)
	r := &storyRunner{root: clone, clones: []string{clone}, monoRepo: true}
	l, _ := storyCheckouts(r.root, "", r.clones, "5", true)
	ctx := context.Background()
	if err := r.ensureWorktrees(ctx, l); err != nil {
		t.Fatal(err)
	}
	latest := pushCommit(t, origin, "two")
	if err := r.ensureWorktrees(ctx, l); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(t, l.dir, "rev-parse", "HEAD"); got != latest {
		t.Errorf("a stale worktree must move to %s, is at %s", latest, got)
	}

	// A story on its own branch resumes as it is.
	gitRun(t, l.dir, "switch", "-q", "-c", "story-5")
	gitRun(t, l.dir, "commit", "-q", "--allow-empty", "-m", "story work")
	head := gitRun(t, l.dir, "rev-parse", "HEAD")
	pushCommit(t, origin, "three")
	if err := r.ensureWorktrees(ctx, l); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(t, l.dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("a worktree on a branch must be left alone")
	}

	// A plain folder is not a worktree of this repo.
	l6, _ := storyCheckouts(r.root, "", r.clones, "6", true)
	if err := os.MkdirAll(l6.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureWorktrees(ctx, l6); err == nil || !strings.Contains(err.Error(), "not a git worktree") {
		t.Errorf("a plain folder: err = %v", err)
	}

	// A checkout of another repo is not one either.
	l7, _ := storyCheckouts(r.root, "", r.clones, "7", true)
	other := filepath.Join(t.TempDir(), "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, other, "init", "-q")
	if err := os.Rename(other, l7.dir); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureWorktrees(ctx, l7); err == nil || !strings.Contains(err.Error(), "not a git worktree") {
		t.Errorf("another repo's checkout: err = %v", err)
	}
}

// The worktrees of Done stories are removed at the start of a run; the
// others stay (optivem/gh-optivem#372).
func TestPruneDone_RemovesOnlyDoneStoryWorktrees(t *testing.T) {
	_, clone := originAndClone(t)
	r := &storyRunner{root: clone, clones: []string{clone}, monoRepo: true}
	ctx := context.Background()
	for _, id := range []string{"1", "2"} {
		l, _ := storyCheckouts(r.root, "", r.clones, id, true)
		if err := r.ensureWorktrees(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	r.pruneDone(ctx, func(_ context.Context, id string) (bool, error) { return id == "1", nil }, &out)
	if _, err := os.Stat(storyWorktree(clone, "1")); !os.IsNotExist(err) {
		t.Errorf("the Done story's worktree must be removed: %v", err)
	}
	if _, err := os.Stat(storyWorktree(clone, "2")); err != nil {
		t.Errorf("the open story's worktree must stay: %v", err)
	}
	if !strings.Contains(out.String(), "story 1 is Done") {
		t.Errorf("out = %q", out.String())
	}
	if wts := gitRun(t, clone, "worktree", "list"); strings.Contains(wts, "-story-1") {
		t.Errorf("git still lists the removed worktree:\n%s", wts)
	}
}

// A story on a use case waits for the PR of the story before it: not started
// while that PR is open, started once it is merged (optivem/gh-optivem#372).
func TestWaitForPredecessor(t *testing.T) {
	merged := false
	r := &storyRunner{
		pending:  map[string]string{"UC-1": "https://example.com/pr/9"},
		prMerged: func(context.Context, string) (bool, error) { return merged, nil },
	}
	next := batch.Story{ID: "2", UseCase: "UC-1"}
	var d *batch.DeferredError
	if err := r.waitForPredecessor(context.Background(), next); !errors.As(err, &d) || !strings.Contains(d.Reason, "pr/9") {
		t.Errorf("open predecessor PR: err = %v, want a deferral naming the PR", err)
	}
	if err := r.waitForPredecessor(context.Background(), batch.Story{ID: "3", UseCase: "UC-2"}); err != nil {
		t.Errorf("another use case must not wait: %v", err)
	}
	merged = true
	if err := r.waitForPredecessor(context.Background(), next); err != nil {
		t.Errorf("merged predecessor PR: %v", err)
	}
	if len(r.pending) != 0 {
		t.Errorf("the merged PR must stop being pending: %v", r.pending)
	}
}

func TestNotePending_KeepsTheReviewPR(t *testing.T) {
	r := &storyRunner{pending: map[string]string{}}
	s := batch.Story{ID: "1", UseCase: "UC-1"}
	rep, err := childOutcome([]byte("noise\n"+`{"result":"waiting-for-review","pr":"https://example.com/pr/4"}`+"\n"), nil, "story.log")
	if err != nil {
		t.Fatal(err)
	}
	r.notePending(s, rep)
	if r.pending["UC-1"] != "https://example.com/pr/4" {
		t.Errorf("pending = %v", r.pending)
	}
	r.notePending(s, driver.RunReport{Result: "done"})
	if len(r.pending) != 0 {
		t.Errorf("a story that finished leaves nothing pending: %v", r.pending)
	}
}

// The story children of a markdown board run point at the main board; any
// other tracker needs nothing (optivem/gh-optivem#373).
func TestBoardEnv(t *testing.T) {
	board := t.TempDir()
	tr, err := markdown.New(board, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := boardEnv(tr)
	if len(got) != 1 || !strings.HasPrefix(got[0], factory.EnvBoardDir+"=") || !strings.HasSuffix(got[0], filepath.Base(board)) {
		t.Errorf("boardEnv = %v", got)
	}
	if got := boardEnv(nil); got != nil {
		t.Errorf("no markdown tracker: boardEnv = %v", got)
	}
}

// A story's earlier log is kept: the next run appends (optivem/gh-optivem#375).
func TestOpenStoryLog_AppendsToTheEarlierRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".gh-optivem", "implement-story.log")
	for _, line := range []string{"first run output\n", "second run output\n"} {
		f, err := openStoryLog(path, "12")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.Contains(got, "first run output") || !strings.Contains(got, "second run output") || strings.Count(got, "=== story 12: run started") != 2 {
		t.Errorf("log = %q: want both runs, each under its header", got)
	}
}

// TestHelperChild is the story child of TestRunChild_*: it is not a test of
// its own. It prints a headless result, or, as the sleeper, waits to be
// stopped.
func TestHelperChild(t *testing.T) {
	switch os.Getenv("GH_OPTIVEM_TEST_CHILD") {
	case "":
		return
	case "sleep":
		time.Sleep(time.Minute)
	case "done":
		os.Stdout.WriteString(`{"result":"done"}` + "\n")
	}
	os.Exit(0)
}

func helperChild(ctx context.Context, mode string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperChild$")
	cmd.Env = append(os.Environ(), "GH_OPTIVEM_TEST_CHILD="+mode)
	return cmd
}

// Ctrl-C of the batch stops the running child and reports it as interrupted,
// not failed (optivem/gh-optivem#375).
func TestRunChild_CancelStopsTheChildAndReportsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var log bytes.Buffer
	type res struct {
		outcome string
		err     error
	}
	done := make(chan res, 1)
	go func() {
		rep, err := runChild(ctx, helperChild(ctx, "sleep"), &log, "story.log")
		done <- res{rep.Result, err}
	}()
	time.Sleep(500 * time.Millisecond)
	cancel()
	select {
	case r := <-done:
		if r.err != nil || r.outcome != resultInterrupted {
			t.Errorf("outcome = %q, %v; want %q", r.outcome, r.err, resultInterrupted)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the child was not stopped by the cancel")
	}
	if !strings.Contains(log.String(), "interrupted") {
		t.Errorf("log = %q", log.String())
	}
}

func TestRunChild_ReadsTheResultOfAChildThatFinishes(t *testing.T) {
	var log bytes.Buffer
	rep, err := runChild(context.Background(), helperChild(context.Background(), "done"), &log, "story.log")
	if err != nil || rep.Result != "done" {
		t.Errorf("outcome = %q, %v", rep.Result, err)
	}
}

func TestSummarizeBatch_InterruptedStoryFailsTheRun(t *testing.T) {
	res := summarizeBatch([]batch.Result{
		{Story: batch.Story{ID: "1"}, Started: true, Outcome: resultInterrupted},
		{Story: batch.Story{ID: "2"}, Err: context.Canceled, Reason: "the run was cancelled"},
	}, 3)
	if res.Result != "failed" || res.Stories[0].Result != resultInterrupted {
		t.Errorf("summary = %+v", res)
	}
}

// A story whose use-case predecessor from an EARLIER run still has its review
// PR open (Tests In Review) is not started, loudly (optivem/gh-optivem#372).
func TestWaitForPredecessor_EarlierRunsOpenPR(t *testing.T) {
	board := t.TempDir()
	for _, d := range markdown.StatusDirs() {
		if err := os.MkdirAll(filepath.Join(board, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	body := "---\ntype: story\n---\n# 001\n\n## Acceptance Criteria\n\n@UC-7\nScenario: x\n"
	for dir, id := range map[string]string{"acceptance-tests-in-review": "001-a", "development-done": "002-b"} {
		if err := os.WriteFile(filepath.Join(board, dir, id+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tr, err := markdown.New(board, nil)
	if err != nil {
		t.Fatal(err)
	}
	open, err := openPredecessors(context.Background(), tr, tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &storyRunner{pending: map[string]string{}, inFlight: open}
	var d *batch.DeferredError
	if err := r.waitForPredecessor(context.Background(), batch.Story{ID: "2", UseCase: "UC-7"}); !errors.As(err, &d) || !strings.Contains(d.Reason, "001-a (Acceptance Tests In Review)") || !strings.Contains(d.Reason, "002-b (Development Done)") {
		t.Errorf("open earlier PR: err = %v (inFlight %v), want a deferral naming #001-a", err, open)
	}
	// Stories of this batch's own queue are not "earlier runs".
	queued, err := openPredecessors(context.Background(), tr, tr, []batch.Story{{ID: "001-a"}, {ID: "002-b"}})
	if err != nil || len(queued) != 0 {
		t.Errorf("queued stories: %v, %v; want none", queued, err)
	}
	if err := r.waitForPredecessor(context.Background(), batch.Story{ID: "3", UseCase: "UC-8"}); err != nil {
		t.Errorf("another use case must start: %v", err)
	}
}

// statusTracker is a tracker whatever its handle shape: FindIssue returns the
// id as the handle, Status reads a fixed map.
type statusTracker struct {
	tracker.Tracker
	status map[string]string
	closed map[string]bool
}

func (s statusTracker) Closed(_ context.Context, handle string) (bool, error) {
	return s.closed[handle], nil
}

func (s statusTracker) FindIssue(_ context.Context, id string) (tracker.Issue, error) {
	return tracker.Issue{Handle: id}, nil
}

func (s statusTracker) Status(_ context.Context, handle string) (string, error) {
	return s.status[handle], nil
}

// storyDone asks the tracker for the status, for a GitHub-shaped handle, a
// markdown board and an arbitrary handle alike (optivem/gh-optivem#483).
func TestStoryDone_AsksTheTrackerForTheStatus(t *testing.T) {
	ctx := context.Background()
	gh := statusTracker{status: map[string]string{"o/r#5": tracker.StatusDone, "o/r#6": tracker.StatusInAcceptanceStage}}
	gh.closed = map[string]bool{"o/r#7": true}
	gh.status["o/r#7"] = tracker.StatusInAcceptanceStage // closed, but not labelled Done
	for id, want := range map[string]bool{"o/r#5": true, "o/r#6": false, "o/r#7": true} {
		if got, err := storyDone(gh)(ctx, id); err != nil || got != want {
			t.Errorf("github-shaped %s: got %v, %v; want %v", id, got, err, want)
		}
	}

	root := t.TempDir()
	for rel := range map[string]string{"done/001-a.md": "", "backlog/002-b.md": ""} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	md, err := markdown.New(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"001-a": true, "002-b": false} {
		if got, err := storyDone(md)(ctx, id); err != nil || got != want {
			t.Errorf("markdown %s: got %v, %v; want %v", id, got, err, want)
		}
	}
}

// refreshWorktree says what is wrong: a dirty detached tree has uncommitted
// changes, a failing `git status` is reported as that failure
// (optivem/gh-optivem#486).
func TestRefreshWorktree_ReportsDirtyAndStatusFailureApart(t *testing.T) {
	_, clone := originAndClone(t)
	r := &storyRunner{root: clone, clones: []string{clone}, monoRepo: true}
	l, _ := storyCheckouts(r.root, "", r.clones, "8", true)
	ctx := context.Background()
	if err := r.ensureWorktrees(ctx, l); err != nil {
		t.Fatal(err)
	}
	c := l.checkouts[0]

	if err := os.WriteFile(filepath.Join(c.worktree, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := refreshWorktree(ctx, c, "origin/main")
	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") || strings.Contains(err.Error(), "<nil>") {
		t.Errorf("dirty tree: err = %v", err)
	}
	if err := os.Remove(filepath.Join(c.worktree, "scratch.txt")); err != nil {
		t.Fatal(err)
	}

	gitDir := gitRun(t, c.worktree, "rev-parse", "--absolute-git-dir")
	if err := os.WriteFile(filepath.Join(gitDir, "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = refreshWorktree(ctx, c, "origin/main")
	if err == nil || !strings.Contains(err.Error(), "could not read the status of "+c.worktree) || strings.Contains(err.Error(), "uncommitted changes") {
		t.Errorf("failing git status: err = %v", err)
	}
}

// A closed story whose status is not Done is pruned, with the check pruneDone
// really uses (optivem/gh-optivem#483).
func TestPruneDone_RemovesAClosedStoryWithANonDoneStatus(t *testing.T) {
	_, clone := originAndClone(t)
	r := &storyRunner{root: clone, clones: []string{clone}, monoRepo: true}
	ctx := context.Background()
	l, _ := storyCheckouts(r.root, "", r.clones, "1", true)
	if err := r.ensureWorktrees(ctx, l); err != nil {
		t.Fatal(err)
	}
	tr := statusTracker{status: map[string]string{"1": tracker.StatusInAcceptanceStage}, closed: map[string]bool{"1": true}}
	var out bytes.Buffer
	r.pruneDone(ctx, storyDone(tr), &out)
	if _, err := os.Stat(storyWorktree(clone, "1")); !os.IsNotExist(err) {
		t.Errorf("the closed story's worktree must be removed: %v (%s)", err, out.String())
	}
}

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
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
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
	if got, err := childOutcome(out, errors.New("exit status 2"), "log"); err != nil || got != "waiting-for-review" {
		t.Errorf("childOutcome = %q, %v", got, err)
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
	write("ready", "001-ready")
	sentBack := write("tests-in-progress", "002-sent-back")
	write("tests-in-progress", "003-being-written")
	pickedUp := write("tests-in-progress", "004-picked-up")
	write("tests-approved", "005-approved")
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
	if want := []string{"005-approved", "002-sent-back", "001-ready"}; !slices.Equal(ids, want) {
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
	if want := []string{"005-approved", "002-sent-back"}; !slices.Equal(ids, want) {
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
func TestWaitingForReview_CountsTestsInReviewOnly(t *testing.T) {
	l := statusLister{
		tracker.StatusTestsInReview:   {{ID: "1"}, {ID: "2"}},
		tracker.StatusDevelopmentDone: {{ID: "3"}},
	}
	if n, err := waitingForReview(context.Background(), l); err != nil || n != 2 {
		t.Errorf("waitingForReview = %d, %v; want 2", n, err)
	}
}

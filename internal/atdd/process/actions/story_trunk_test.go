package actions

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// commentTracker is a tracker with a status and comments
// (optivem/gh-optivem#392). Every comment write advances its clock a minute;
// beforeAdd, when set, runs once before the next AddComment stores its
// comment (another run commenting first).
type commentTracker struct {
	statusTracker
	status    string
	comments  []tracker.Comment
	clock     time.Time
	edits     int
	beforeAdd func(*commentTracker)
}

func (c *commentTracker) Status(context.Context, string) (string, error) { return c.status, nil }

func (c *commentTracker) Comments(context.Context, string) ([]tracker.Comment, error) {
	return slices.Clone(c.comments), nil
}

func (c *commentTracker) AddComment(_ context.Context, _, body string) (tracker.Comment, error) {
	if f := c.beforeAdd; f != nil {
		c.beforeAdd = nil
		f(c)
	}
	return c.say(body), nil
}

func (c *commentTracker) EditComment(_ context.Context, _, id, body string) (tracker.Comment, error) {
	for i := range c.comments {
		if c.comments[i].ID == id {
			c.clock = c.clock.Add(time.Minute)
			c.comments[i].Body, c.comments[i].Updated = body, c.clock
			c.edits++
			return c.comments[i], nil
		}
	}
	return tracker.Comment{}, errors.New("no comment " + id)
}

// say posts body as the next comment.
func (c *commentTracker) say(body string) tracker.Comment {
	c.clock = c.clock.Add(time.Minute)
	cm := tracker.Comment{ID: strconv.Itoa(len(c.comments) + 1), Body: body, Created: c.clock, Updated: c.clock}
	c.comments = append(c.comments, cm)
	return cm
}

// sentBackClock is when sentBackTracker's comments start, a minute apart.
var sentBackClock = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// fixedStoryNow sets the clock pick-ups are judged against
// (optivem/gh-optivem#398) for the test.
func fixedStoryNow(t *testing.T, now time.Time) {
	t.Helper()
	old := storyNow
	storyNow = func() time.Time { return now }
	t.Cleanup(func() { storyNow = old })
}

// sentBackTracker is a story whose tests were pushed (its Story tests comment)
// and then commented on with comments, in Tests In Progress.
func sentBackTracker(comments ...string) *commentTracker {
	tk := &commentTracker{status: tracker.StatusTestsInProgress, clock: sentBackClock}
	tk.say("an early question, before the push")
	tk.say(tracker.FormatStoryTests("#1", "abc123", []string{"shouldA"}))
	for _, c := range comments {
		tk.say(c)
	}
	return tk
}

func storyCtx() *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Set("ticket-kind", "story")
	ctx.Set("ticket-id", "1")
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	ctx.Set("issue-url", "https://github.com/o/r/issues/1")
	return ctx
}

// The test side's stage follows the ticket's status (optivem/gh-optivem#392):
// Ready writes the tests; Tests In Review waits for test review; Tests In
// Progress after a push with comments since is a fix run with those comments
// as feedback. Sent back with no comment, never pushed, or already picked up
// stops the run with the ticket as it is.
func TestStoryStage_FollowsTheTicketStatus(t *testing.T) {
	fixedStoryNow(t, sentBackClock.Add(30*time.Minute))
	t.Run("ready", func(t *testing.T) {
		tk := &commentTracker{status: tracker.StatusReady}
		ctx := storyCtx()
		if out := newActions(Deps{Tracker: tk}).storyStage(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
		if ctx.GetString(CtxKeyStoryStage) != "tests" || ctx.Get(CtxKeyStoryFixRun) != false {
			t.Errorf("stage %q fix %v, want tests, not a fix run", ctx.GetString(CtxKeyStoryStage), ctx.Get(CtxKeyStoryFixRun))
		}
	})
	for _, status := range []string{tracker.StatusAcceptanceTestsDrafted, tracker.StatusTestsInReview} {
		t.Run(status, func(t *testing.T) {
			tk := &commentTracker{status: status}
			out := newActions(Deps{Tracker: tk}).storyStage(storyCtx())
			var waiting *statemachine.WaitingForReviewError
			if !errors.As(out.Err, &waiting) || waiting.Status != status || !strings.Contains(out.Err.Error(), "waiting for test review") {
				t.Fatalf("err = %v, want waiting for test review", out.Err)
			}
		})
	}
	t.Run("sent back with a comment", func(t *testing.T) {
		tk := sentBackTracker("rename shouldA")
		ctx := storyCtx()
		if out := newActions(Deps{Tracker: tk}).storyStage(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
		fb := ctx.GetString("feedback")
		if ctx.GetString(CtxKeyStoryStage) != "tests" || ctx.Get(CtxKeyStoryFixRun) != true || !strings.Contains(fb, "rename shouldA") {
			t.Errorf("stage %q fix %v feedback %q, want a tests fix run with the comment", ctx.GetString(CtxKeyStoryStage), ctx.Get(CtxKeyStoryFixRun), fb)
		}
		if strings.Contains(fb, "early question") {
			t.Errorf("feedback %q holds a comment from before the push", fb)
		}
	})
	for name, tc := range map[string]struct {
		tk   *commentTracker
		want error
		text string
	}{
		"sent back with no comment": {sentBackTracker(), tracker.ErrNoRejectionReason, "comment on the ticket what to change"},
		"never pushed":              {&commentTracker{status: tracker.StatusTestsInProgress}, tracker.ErrClaimLost, "never pushed"},
		"already picked up":         {sentBackTracker("rename shouldA", tracker.PickedUpBy("run-a")), tracker.ErrClaimLost, "Picked up by run-a"},
	} {
		t.Run(name, func(t *testing.T) {
			before := len(tc.tk.comments)
			out := newActions(Deps{Tracker: tc.tk}).storyStage(storyCtx())
			if !errors.Is(out.Err, tc.want) || !strings.Contains(out.Err.Error(), tc.text) {
				t.Fatalf("err = %v, want %v saying %q", out.Err, tc.want, tc.text)
			}
			if len(tc.tk.statuses) != 0 || len(tc.tk.comments) != before {
				t.Errorf("the ticket changed: moves %q, comments %d -> %d", tc.tk.statuses, before, len(tc.tk.comments))
			}
		})
	}
}

// A sent-back story is picked up by a "Picked up by" comment, not a move
// (optivem/gh-optivem#392): the first pick-up after the push wins.
func TestClaimSentBack_FirstPickupWins(t *testing.T) {
	tk := sentBackTracker("rename shouldA")
	ctx := storyCtx()
	ctx.Set(CtxKeyStoryStage, "tests")
	ctx.Set(CtxKeyStoryFixRun, true)
	if out := newActions(Deps{Tracker: tk}).moveToInProgress(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	last := tk.comments[len(tk.comments)-1].Body
	if !strings.HasPrefix(last, tracker.PickedUpByPrefix) {
		t.Errorf("last comment = %q, want a pick-up", last)
	}
	if len(tk.statuses) != 0 {
		t.Errorf("moves = %q, want none: the story stays Tests In Progress", tk.statuses)
	}
}

// Two runs race for one sent-back story: the one whose pick-up comes first
// holds it, the other stops on the re-read, whether its comment came second
// or another run commented between its check and its own comment.
func TestClaimSentBack_RacingRunsOneWins(t *testing.T) {
	fixedStoryNow(t, sentBackClock.Add(30*time.Minute))
	tk := sentBackTracker("rename shouldA")
	runs := []string{"run-a", "run-b"}
	defer func(f func() string) { storyRunName = f }(storyRunName)
	var outs []error
	for _, r := range runs {
		storyRunName = func() string { return r }
		ctx := storyCtx()
		ctx.Set(CtxKeyStoryStage, "tests")
		ctx.Set(CtxKeyStoryFixRun, true)
		outs = append(outs, newActions(Deps{Tracker: tk}).moveToInProgress(ctx).Err)
	}
	if outs[0] != nil {
		t.Fatalf("run-a: %v, want it to hold the story", outs[0])
	}
	if !errors.Is(outs[1], tracker.ErrClaimLost) || !strings.Contains(outs[1].Error(), "Picked up by run-a") {
		t.Fatalf("run-b: %v, want the lost pick-up naming run-a", outs[1])
	}

	tk = sentBackTracker("rename shouldA")
	tk.beforeAdd = func(c *commentTracker) { c.say(tracker.PickedUpBy("run-a")) }
	storyRunName = func() string { return "run-b" }
	ctx := storyCtx()
	ctx.Set(CtxKeyStoryStage, "tests")
	ctx.Set(CtxKeyStoryFixRun, true)
	if err := newActions(Deps{Tracker: tk}).moveToInProgress(ctx).Err; !errors.Is(err, tracker.ErrClaimLost) {
		t.Fatalf("run-b after run-a commented in between: %v, want the lost pick-up", err)
	}
}

// pushActions is a story checkout with shouldA and shouldB disabled for #42,
// a git that answers the push's calls, and a comment tracker.
func pushActions(t *testing.T, log string) (actions, *fakeRunner, *commentTracker) {
	t.Helper()
	a, file := storyTestsActions(t)
	src := strings.Replace(storyTestsJava, "    @Test\n    void shouldA()", "    @Test\n    @Disabled(\"#42\")\n    void shouldA()", 1)
	src = strings.Replace(src, "    @Test\n    void shouldB()", "    @Test\n    @Disabled(\"#42\")\n    void shouldB()", 1)
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	git := newFakeRunner(t, "git")
	repo := a.deps.RepoPath
	git.on([]string{"-C", repo, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, []byte("origin/main"), nil)
	git.on([]string{"-C", repo, "fetch", "origin", "+refs/heads/main:refs/remotes/origin/main"}, nil, nil)
	git.on([]string{"-C", repo, "log", "--format=%H%x00%B%x1e", "origin/main..HEAD"}, []byte(log), nil)
	git.on([]string{"-C", repo, "rev-parse", "HEAD"}, []byte("ccc\n"), nil)
	tk := &commentTracker{status: tracker.StatusTestsInProgress}
	a.deps.Git, a.deps.Tracker = git, tk
	return a, git, tk
}

func pushCtx() *statemachine.Context {
	ctx := storyCtx()
	ctx.Set("ticket-id", "42")
	ctx.Set(CtxKeyIssueHandle, "o/r#42")
	ctx.Set("issue-url", "https://github.com/o/r/issues/42")
	return ctx
}

const storyLog = "aaa\x00#42 Gift wrap - ACCEPTANCE TESTS\n\x1e\nbbb\x00#42 Gift wrap - DISABLED TESTS\n\x1e\n"

// The story's own commits are rebased onto trunk and pushed there; its tests
// go into one Story tests comment, the ticket to Acceptance Tests Drafted, and the run
// ends waiting for test review. A second push edits the same comment.
func TestPushStoryTests_PushesToTrunkAndRecordsTheTests(t *testing.T) {
	a, git, tk := pushActions(t, storyLog)
	repo := a.deps.RepoPath
	git.on([]string{"-C", repo, "rebase", "origin/main"}, nil, nil)
	git.on([]string{"-C", repo, "push", "origin", "HEAD:refs/heads/main"}, nil, nil)
	for i := range 2 {
		out := a.pushStoryTests(pushCtx())
		var waiting *statemachine.WaitingForReviewError
		if !errors.As(out.Err, &waiting) || waiting.Status != tracker.StatusAcceptanceTestsDrafted || waiting.PR != "https://github.com/o/r/issues/42" {
			t.Fatalf("push %d: err = %v, want waiting for test review of the ticket", i+1, out.Err)
		}
	}
	if len(tk.comments) != 1 || tk.edits != 1 {
		t.Fatalf("comments %d, edits %d: want one Story tests comment, edited on the second push", len(tk.comments), tk.edits)
	}
	names, ok := tracker.ParseStoryTests(tk.comments[0].Body)
	// Each test with its fully qualified class (optivem/gh-optivem#401).
	if !ok || !reflect.DeepEqual(names, []string{"acceptance.GiftWrapTest#shouldA", "acceptance.GiftWrapTest#shouldB"}) || !strings.Contains(tk.comments[0].Body, "ccc") {
		t.Errorf("Story tests comment = %q, want acceptance.GiftWrapTest#shouldA, #shouldB at ccc", tk.comments[0].Body)
	}
	want := []string{"o/r#42 " + tracker.StatusAcceptanceTestsDrafted, "o/r#42 " + tracker.StatusAcceptanceTestsDrafted}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("moves = %q, want %q", tk.statuses, want)
	}
	var pushes int
	for _, c := range git.calls {
		if slices.Contains(c, "push") {
			pushes++
		}
	}
	if pushes != 2 {
		t.Errorf("pushes = %d, want one per run", pushes)
	}
}

// A commit that does not name the story is not the run's: nothing is rebased
// or pushed (the git fake fails any call it did not expect) and the ticket is
// left as it is.
func TestPushStoryTests_ForeignCommitPushesNothing(t *testing.T) {
	a, _, tk := pushActions(t, storyLog+"zzz\x00Unrelated change\n\x1e\n")
	out := a.pushStoryTests(pushCtx())
	if out.Err == nil || !strings.Contains(out.Err.Error(), "zzz does not name story #42") {
		t.Fatalf("err = %v, want the foreign commit named", out.Err)
	}
	if len(tk.comments) != 0 || len(tk.statuses) != 0 {
		t.Errorf("comments %d, moves %q: want the ticket untouched", len(tk.comments), tk.statuses)
	}
}

// A rebase conflict stops the run: the rebase is aborted, nothing is pushed
// and the ticket is left as it is.
func TestPushStoryTests_RebaseConflictStops(t *testing.T) {
	a, git, tk := pushActions(t, storyLog)
	repo := a.deps.RepoPath
	git.on([]string{"-C", repo, "rebase", "origin/main"}, []byte("CONFLICT (content)"), errors.New("exit status 1"))
	git.on([]string{"-C", repo, "rebase", "--abort"}, nil, nil)
	out := a.pushStoryTests(pushCtx())
	if out.Err == nil || !strings.Contains(out.Err.Error(), "rebase was aborted and nothing was pushed") {
		t.Fatalf("err = %v, want the stopped rebase", out.Err)
	}
	if !slices.ContainsFunc(git.calls, func(c []string) bool { return slices.Contains(c, "--abort") }) {
		t.Error("the rebase was not aborted")
	}
	if len(tk.comments) != 0 || len(tk.statuses) != 0 {
		t.Errorf("comments %d, moves %q: want the ticket untouched", len(tk.comments), tk.statuses)
	}
}

// Not a story: the push passes straight through.
func TestPushStoryTests_NotAStory(t *testing.T) {
	ctx := statemachine.NewContext()
	ctx.Set("ticket-kind", "bug")
	if out := newActions(Deps{Stdout: &bytes.Buffer{}}).pushStoryTests(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
}

// The Story tests lines carry each test's class or file
// (optivem/gh-optivem#401): Java / C# the fully qualified class, Playwright
// the file under the acceptance test path; a test found twice is one line.
func TestRecordedTests_ClassOrFile(t *testing.T) {
	dir := filepath.Join("at", "tests")
	found := []disabledtests.Test{
		{File: filepath.Join(dir, "CartTest.java"), Name: "place", Class: "com.shop.CartTest"},
		{File: filepath.Join(dir, "OrderTest.java"), Name: "place", Class: "com.shop.OrderTest"},
		{File: filepath.Join(dir, "OrderTest.java"), Name: "place", Class: "com.shop.OrderTest"},
		{File: filepath.Join(dir, "web", "cart.spec.ts"), Name: "adds an item"},
		{File: filepath.Join(dir, "Old.java"), Name: "bare"},
		{File: filepath.Join(dir, "Unnamed.java")},
	}
	want := []string{"com.shop.CartTest#place", "com.shop.OrderTest#place", "web/cart.spec.ts#adds an item", "bare"}
	if got := recordedTests(dir, found); !slices.Equal(got, want) {
		t.Errorf("recordedTests = %q, want %q", got, want)
	}
}

// A crashed run's pick-up (optivem/gh-optivem#398): more than
// stories.pick-up-stale-after (default 2h) old with no push after it, it
// counts as released, so the next run reads the story as sent back and its
// own pick-up holds it; a live pick-up stops the run naming the blocking
// comment and how to release it.
func TestSentBack_CrashedRunsPickUpIsReleased(t *testing.T) {
	newStale := func() *commentTracker {
		return sentBackTracker("rename shouldA", tracker.PickedUpBy("crashed-run"))
	}
	fixedStoryNow(t, sentBackClock.Add(3*time.Hour))
	ctx := storyCtx()
	if out := newActions(Deps{Tracker: newStale()}).storyStage(ctx); out.Err != nil {
		t.Fatalf("stage over a stale pick-up: %v, want a fix run", out.Err)
	}
	if ctx.Get(CtxKeyStoryFixRun) != true || !strings.Contains(ctx.GetString("feedback"), "rename shouldA") {
		t.Errorf("fix %v feedback %q, want a fix run with the comment", ctx.Get(CtxKeyStoryFixRun), ctx.GetString("feedback"))
	}

	defer func(f func() string) { storyRunName = f }(storyRunName)
	storyRunName = func() string { return "run-b" }
	ctx = storyCtx()
	ctx.Set(CtxKeyStoryStage, "tests")
	ctx.Set(CtxKeyStoryFixRun, true)
	tk := newStale()
	tk.clock = sentBackClock.Add(3 * time.Hour) // this run comments three hours on
	if out := newActions(Deps{Tracker: tk}).moveToInProgress(ctx); out.Err != nil {
		t.Fatalf("pick-up over a stale one: %v, want this run to hold the story", out.Err)
	}

	// A configured limit longer than the age keeps the pick-up live, and the
	// claim-lost error names it and how to release it.
	cfg := &projectconfig.Config{Stories: projectconfig.Stories{PickUpStaleAfter: "4h"}}
	out := newActions(Deps{Tracker: newStale(), Config: cfg}).storyStage(storyCtx())
	if !errors.Is(out.Err, tracker.ErrClaimLost) {
		t.Fatalf("live pick-up: %v, want claim lost", out.Err)
	}
	for _, want := range []string{"Picked up by crashed-run", "comment 4", "delete the comment", "stories.pick-up-stale-after"} {
		if !strings.Contains(out.Err.Error(), want) {
			t.Errorf("claim-lost error %q, want it to say %q", out.Err, want)
		}
	}
}

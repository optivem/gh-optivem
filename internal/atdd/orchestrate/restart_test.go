package orchestrate

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

func TestRun_ATicketACrashedRunLeftIsResumedFirst(t *testing.T) {
	tr := newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved), at("2", tracker.StatusCodeInProgress))
	tr.orphan["h2"] = true
	r := newRig(tr)
	res, err := r.loop(Options{MaxTickets: 1}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.reclaimed) != 1 || tr.reclaimed[0] != "2" {
		t.Fatalf("reclaimed = %v", tr.reclaimed)
	}
	if res.Tickets[0].From != tracker.StatusCodeInProgress || tr.status["h2"] != tracker.StatusDevelopmentDone {
		t.Errorf("result = %+v, status = %q", res.Tickets[0], tr.status["h2"])
	}
	if !contains(r.steps, "resume#2@0") || !contains(r.steps, "enable-tests#2@0") {
		t.Errorf("nothing finished: worked from the start, steps = %v", r.steps)
	}
}

func TestRun_TheFinishedCommittedStepsAreSkipped(t *testing.T) {
	tr := newTracker(at("2", tracker.StatusCodeInProgress))
	tr.orphan["h2"] = true
	r := newRig(tr)
	r.fail[ActionResume] = func(job *Job) error {
		job.Values[ValuePushed] = "abc"
		job.Values[ValueResumedAfter] = ActionPush
		return nil
	}
	var stageOn string
	r.fail[ActionCommitStageGreen] = func(job *Job) error { stageOn = job.Values[ValuePushed]; return nil }
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 0 || contains(r.steps, "story-tests-pass#2@1") || contains(r.steps, "commit#2@1") {
		t.Errorf("no agent, no checks, no commit again: jobs=%d steps=%v", len(r.agent.jobs), r.steps)
	}
	if stageOn != "abc" || tr.status["h2"] != tracker.StatusDevelopmentDone {
		t.Errorf("the commit stage of the restored push decides: on %q, status %q", stageOn, tr.status["h2"])
	}
}

func TestRun_AResumedTicketWhoseLastStepFailsIsBlocked(t *testing.T) {
	tr := newTracker(at("2", tracker.StatusCodeInProgress))
	tr.orphan["h2"] = true
	r := newRig(tr)
	r.fail[ActionResume] = func(job *Job) error { job.Values[ValueResumedAfter] = ActionPush; return nil }
	r.fail[ActionCommitStageGreen] = func(*Job) error { return Fail("", "red") }
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tr.status["h2"] != tracker.StatusCodeBlocked || len(tr.comments["2"]) != 1 {
		t.Errorf("status %q, comments %v", tr.status["h2"], tr.comments["2"])
	}
}

func TestRun_ATicketAnotherRunResumedFirstIsSkipped(t *testing.T) {
	tr := newTracker(at("2", tracker.StatusCodeInProgress))
	tr.orphan["h2"], tr.stealing["h2"] = true, true
	r := newRig(tr)
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil || res.Tickets[0].Outcome != OutcomeLost {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestRealTracker_PickUpsTellALiveRunFromACrashedOne(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	b := &boardStub{byStatus: map[string][]tracker.Issue{tracker.StatusCodeInProgress: {{ID: "1", Handle: "h1"}}}, kinds: map[string]string{"1": "Feature"}, at: now}
	got, err := NewTracker(b)
	if err != nil {
		t.Fatal(err)
	}
	rt := got.(*realTracker)
	rt.now = func() time.Time { return now }
	rt.staleAfter = time.Hour
	b.timed = []tracker.Comment{{ID: "c1", Body: tracker.PickedUpBy("old run"), Created: now.Add(-30 * time.Minute)}}
	if o, _ := rt.Orphans(context.Background(), tracker.StatusCodeInProgress); len(o) != 0 {
		t.Errorf("a live pick-up holds the ticket: %v", o)
	}
	b.timed[0].Created = now.Add(-2 * time.Hour)
	o, err := rt.Orphans(context.Background(), tracker.StatusCodeInProgress)
	if err != nil || len(o) != 1 {
		t.Fatalf("a stale pick-up holds nothing: %v %v", o, err)
	}
	if err := rt.Reclaim(context.Background(), o[0], tracker.StatusCodeInProgress); err != nil {
		t.Errorf("reclaim: %v", err)
	}
	b.timed = append([]tracker.Comment{{ID: "c0", Body: tracker.PickedUpBy("other run"), Created: now.Add(-time.Minute)}}, b.timed...)
	if err := rt.Reclaim(context.Background(), o[0], tracker.StatusCodeInProgress); err == nil || !strings.Contains(err.Error(), "other run") {
		t.Errorf("an earlier live pick-up wins: %v", err)
	}
}

// A live run refreshes its pick-up, so a ticket worked longer than the stale
// limit is never taken for an orphan.
func TestRealTracker_ARefreshedPickUpKeepsTheTicketLive(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	b := &boardStub{byStatus: map[string][]tracker.Issue{tracker.StatusCodeInProgress: {{ID: "1", Handle: "h1"}}}, kinds: map[string]string{"1": "Feature"}, at: now}
	got, err := NewTracker(b)
	if err != nil {
		t.Fatal(err)
	}
	rt := got.(*realTracker)
	rt.now = func() time.Time { return now }
	rt.staleAfter = 3 * time.Hour
	if rt.RefreshEvery() != time.Hour {
		t.Errorf("refresh every %v, want a third of the stale limit", rt.RefreshEvery())
	}
	b.timed = []tracker.Comment{{ID: "c1", Body: tracker.PickedUpBy("live run"), Created: now.Add(-5 * time.Hour)}}
	if err := rt.Refresh(context.Background(), Ticket{ID: "1", Handle: "h1"}); err != nil {
		t.Fatal(err)
	}
	if o, err := rt.Orphans(context.Background(), tracker.StatusCodeInProgress); err != nil || len(o) != 0 {
		t.Errorf("a refreshed pick-up holds the ticket: %v %v", o, err)
	}
	rt.staleAfter = 0
	if rt.RefreshEvery() != 0 {
		t.Error("no stale limit: no refresh")
	}
}

type countingRefresher struct {
	mu sync.Mutex
	n  int
}

func (c *countingRefresher) RefreshEvery() time.Duration { return time.Millisecond }
func (c *countingRefresher) Refresh(context.Context, Ticket) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return nil
}

func TestKeepPickUp_RefreshesUntilStopped(t *testing.T) {
	l := &Loop{deps: Deps{Out: io.Discard}}
	rf := &countingRefresher{}
	stop := l.keepPickUp(context.Background(), rf, Ticket{ID: "1"}, func(error) { t.Error("the claim is not lost") })
	time.Sleep(30 * time.Millisecond)
	stop()
	rf.mu.Lock()
	n := rf.n
	rf.mu.Unlock()
	if n == 0 {
		t.Fatal("no refresh while the ticket was worked")
	}
	time.Sleep(10 * time.Millisecond)
	rf.mu.Lock()
	defer rf.mu.Unlock()
	if rf.n != n {
		t.Errorf("refreshed after stop: %d then %d", n, rf.n)
	}
}

// After two crashes (the first run pushed, the second resumed it and stopped
// before moving the ticket), the third run still finds the pushed work: the
// claim is the first run's, not the second run's resume.
func TestResume_PushedWorkIsFoundAfterTwoCrashes(t *testing.T) {
	r := trunkRepo(t)
	ctx := context.Background()
	write(t, r.Dir, "system/App.java", "code")
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "Code for #4 Pay"}, {"push", "-q", "origin", "main"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	r.Tracker = &boardStub{timed: []tracker.Comment{
		{ID: "a", Body: tracker.PickedUpBy("run A"), Created: now.Add(-3 * time.Hour)},
		{ID: "b", Body: tracker.PickedUpBy("run A") + pickUpRefresh, Created: now.Add(-2 * time.Hour)},
		{ID: "c", Body: tracker.PickedUpBy("run B") + pickUpResumed, Created: now.Add(30 * time.Minute)},
		{ID: "d", Body: tracker.PickedUpBy("run C") + pickUpResumed, Created: now.Add(time.Hour)},
	}}
	job := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
	if err := r.resume(ctx, job); err != nil {
		t.Fatal(err)
	}
	if job.Values[ValueResumedAfter] != ActionPush {
		t.Errorf("the pushed work of the first run is not resumed: %v", job.Values)
	}
}

func TestResume_RestoresThePushedCommitFromTrunk(t *testing.T) {
	r := gitRepo(t)
	withOrigin(t, r)
	ctx := context.Background()
	write(t, r.Dir, "system/App.java", "code")
	for _, args := range [][]string{{"branch", "-M", "main"}, {"add", "."}, {"commit", "-q", "-m", "Code for #4 Pay"}, {"push", "-q", "origin", "main"}, {"remote", "set-head", "origin", "main"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	head, _ := r.git(ctx, "rev-parse", "HEAD")
	r.Tracker = pickUps(time.Now().Add(-time.Hour), time.Now())
	job := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
	if err := r.resume(ctx, job); err != nil {
		t.Fatal(err)
	}
	if job.Values[ValueResumedAfter] != ActionPush || job.Values[ValuePushed] != strings.TrimSpace(head) {
		t.Errorf("values = %v", job.Values)
	}
	other := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "40"}, Values: map[string]string{}}
	if err := r.resume(ctx, other); err != nil || other.Values[ValueResumedAfter] != "" {
		t.Errorf("#40 has no commit: %v %v", other.Values, err)
	}
}

// pickUps is a board whose ticket has a pick-up comment at each time: the
// last one is the resuming run's own.
func pickUps(at ...time.Time) *boardStub {
	b := &boardStub{}
	for i, t := range at {
		b.timed = append(b.timed, tracker.Comment{ID: string(rune('a' + i)), Body: tracker.PickedUpBy("run"), Created: t})
	}
	return b
}

func trunkRepo(t *testing.T) *Real {
	t.Helper()
	r := gitRepo(t)
	withOrigin(t, r)
	for _, args := range [][]string{{"branch", "-M", "main"}, {"push", "-q", "origin", "main"}, {"remote", "set-head", "origin", "main"}} {
		if _, err := r.git(context.Background(), args...); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// A commit of an earlier claim (the ticket went back to its queue, or was
// Blocked and fixed) is not the stopped run's work.
func TestResume_ACommitOfAnEarlierClaimIsNotResumed(t *testing.T) {
	r := trunkRepo(t)
	ctx := context.Background()
	write(t, r.Dir, "system/App.java", "code")
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "Code for #4 Pay"}, {"push", "-q", "origin", "main"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	r.Tracker = pickUps(time.Now().Add(-3*time.Hour), time.Now().Add(time.Hour), time.Now().Add(2*time.Hour))
	job := &Job{Setting: Setting{Agent: CodeWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
	if err := r.resume(ctx, job); err != nil || job.Values[ValueResumedAfter] != "" {
		t.Errorf("an older commit is resumed: %v %v", job.Values, err)
	}
	r.Tracker = pickUps(time.Now())
	if err := r.resume(ctx, job); err != nil || job.Values[ValueResumedAfter] != "" {
		t.Errorf("no pick-up of a stopped run: %v %v", job.Values, err)
	}
}

// The tests writer's names are read from the pushed commit, which the
// checkout may not have.
func TestResume_TheTestsAreReadFromThePushedCommit(t *testing.T) {
	r := trunkRepo(t)
	ctx := context.Background()
	other := t.TempDir()
	bare, _ := r.git(ctx, "remote", "get-url", "origin")
	for _, args := range [][]string{{"clone", "-q", "-b", "main", strings.TrimSpace(bare), other}, {"-C", other, "config", "user.email", "o@example.com"}, {"-C", other, "config", "user.name", "o"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	write(t, other, "system-test/PayTest.java", "class PayTest {\n    @Disabled(\"#4\")\n    @Test\n    void shouldPay() {\n    }\n}\n")
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "Acceptance tests for #4 Pay"}, {"push", "-q", "origin", "HEAD:main"}} {
		if out, err := exec.Command("git", append([]string{"-C", other}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	r.Tracker = pickUps(time.Now().Add(-time.Hour), time.Now())
	job := &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "4"}, Values: map[string]string{}}
	if err := r.resume(ctx, job); err != nil {
		t.Fatal(err)
	}
	if job.Values[OutputTestNames] != "shouldPay" {
		t.Errorf("names = %q", job.Values[OutputTestNames])
	}
}

func TestRecordTests_NoNameIsAnError(t *testing.T) {
	b := &boardStub{}
	r := &Real{Tracker: b}
	if err := r.recordTests(context.Background(), &Job{Ticket: Ticket{ID: "4"}, Values: map[string]string{}}); err == nil || len(b.comments) != 0 {
		t.Errorf("err %v, comments %v", err, b.comments)
	}
}

// A Story tests comment is edited in place when the tests changed (a review
// renamed or added one), and kept when they are the same tests.
func TestRecordTests_AChangedTestSetUpdatesTheComment(t *testing.T) {
	b := &boardStub{timed: []tracker.Comment{{ID: "st", Body: tracker.FormatStoryTests("4", "abc1234", []string{"a.CartTest#place"})}}}
	r := &Real{Tracker: b}
	job := &Job{Ticket: Ticket{ID: "4"}, Values: map[string]string{OutputTestNames: "place", ValuePushed: "def5678"}}
	if err := r.recordTests(context.Background(), job); err != nil || len(b.edited) != 0 || len(b.comments) != 0 {
		t.Errorf("the same test: kept (err %v, edited %v, added %v)", err, b.edited, b.comments)
	}
	job.Values[OutputTestNames] = "placeOrder,cancel"
	if err := r.recordTests(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(b.edited) != 1 || len(b.comments) != 0 || !strings.Contains(b.edited[0], "placeOrder\ncancel\n") || !strings.Contains(b.edited[0], "def5678") {
		t.Errorf("edited %q, added %v", b.edited, b.comments)
	}
}

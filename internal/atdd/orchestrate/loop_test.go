package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// fakeTracker keeps each ticket's status in memory, queues in the order the
// tickets were added.
type fakeTracker struct {
	tickets  []Ticket
	status   map[string]string
	comments map[string][]string
	moves    []string
	// onQueue runs on every Queue read (to add tickets between turns).
	onQueue  func(f *fakeTracker)
	stealing map[string]bool
	// orphan marks the tickets no live run holds; reclaimed records each
	// reclaim.
	orphan    map[string]bool
	reclaimed []string
	mu        sync.Mutex
}

func newTracker(ts ...struct {
	t      Ticket
	status string
}) *fakeTracker {
	f := &fakeTracker{status: map[string]string{}, comments: map[string][]string{}, stealing: map[string]bool{}, orphan: map[string]bool{}}
	for _, x := range ts {
		f.add(x.t, x.status)
	}
	return f
}

func (f *fakeTracker) add(t Ticket, status string) {
	if t.Handle == "" {
		t.Handle = "h" + t.ID
	}
	if t.Kind == "" {
		t.Kind = "story"
	}
	f.tickets = append(f.tickets, t)
	f.status[t.Handle] = status
}

func (f *fakeTracker) Queue(_ context.Context, status string) ([]Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onQueue != nil {
		f.onQueue(f)
	}
	var out []Ticket
	for _, t := range f.tickets {
		if f.status[t.Handle] == status {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *fakeTracker) Count(_ context.Context, statuses []string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, t := range f.tickets {
		for _, s := range statuses {
			if f.status[t.Handle] == s {
				n++
			}
		}
	}
	return n, nil
}

func (f *fakeTracker) Claim(_ context.Context, t Ticket, from, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stealing[t.Handle] {
		f.status[t.Handle] = to
		return tracker.ClaimLostError("#"+t.ID, to, from)
	}
	if f.status[t.Handle] != from {
		return tracker.ClaimLostError("#"+t.ID, f.status[t.Handle], from)
	}
	f.status[t.Handle] = to
	f.moves = append(f.moves, t.ID+": "+to)
	return nil
}

func (f *fakeTracker) Orphans(_ context.Context, status string) ([]Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Ticket
	for _, t := range f.tickets {
		if f.status[t.Handle] == status && f.orphan[t.Handle] {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *fakeTracker) Reclaim(_ context.Context, t Ticket, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status[t.Handle] != status || f.stealing[t.Handle] {
		return tracker.ClaimLostError("#"+t.ID, f.status[t.Handle], status)
	}
	f.orphan[t.Handle] = false
	f.reclaimed = append(f.reclaimed, t.ID)
	return nil
}

func (f *fakeTracker) SetStatus(_ context.Context, t Ticket, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[t.Handle] = status
	f.moves = append(f.moves, t.ID+": "+status)
	return nil
}

func (f *fakeTracker) Comment(_ context.Context, t Ticket, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments[t.ID] = append(f.comments[t.ID], body)
	return nil
}

type fakePipeline struct {
	red   bool
	reads int
}

func (p *fakePipeline) Red(context.Context) (bool, string, error) {
	p.reads++
	return p.red, "commit-stage failed on main", nil
}

// fakeLauncher answers each launch with run(job); it records each job.
type fakeLauncher struct {
	mu   sync.Mutex
	jobs []Job
	run  func(job Job) Report
}

func (l *fakeLauncher) Launch(_ context.Context, job Job) (Report, error) {
	l.mu.Lock()
	l.jobs = append(l.jobs, job)
	l.mu.Unlock()
	if l.run == nil {
		return Report{Usage: Usage{InputTokens: 10, OutputTokens: 2, CostUSD: 0.5}}, nil
	}
	return l.run(job), nil
}

// fakeWorkspace reports changed as the files of every agent run.
type fakeWorkspace struct {
	changed  []string
	notReady error
}

func (w *fakeWorkspace) Ready(context.Context) error { return w.notReady }
func (w *fakeWorkspace) Paths(lists []string) ([]string, error) {
	out := make([]string, len(lists))
	for i, l := range lists {
		out[i] = l + "-dir"
	}
	return out, nil
}
func (w *fakeWorkspace) Snapshot(context.Context) (Snapshot, error) { return Snapshot{}, nil }
func (w *fakeWorkspace) Changed(context.Context, Snapshot) ([]string, error) {
	return w.changed, nil
}

type rig struct {
	tr    *fakeTracker
	pipe  *fakePipeline
	agent *fakeLauncher
	ws    *fakeWorkspace
	steps []string
	// fail makes the named check or action return its error.
	fail map[string]func(job *Job) error
	out  strings.Builder
	mu   sync.Mutex
}

func newRig(tr *fakeTracker) *rig {
	return &rig{tr: tr, pipe: &fakePipeline{}, agent: &fakeLauncher{}, ws: &fakeWorkspace{}, fail: map[string]func(*Job) error{}}
}

func (r *rig) step(name string) Step {
	return func(_ context.Context, job *Job) error {
		r.mu.Lock()
		r.steps = append(r.steps, fmt.Sprintf("%s#%s@%d", name, job.Ticket.ID, job.Attempt))
		f, ok := r.fail[name]
		r.mu.Unlock()
		if ok {
			return f(job)
		}
		return nil
	}
}

func (r *rig) loop(opts Options) *Loop {
	checks, actions := map[string]Step{}, map[string]Step{}
	for _, n := range []string{CheckExternalSystemsConfigured, CheckTestsCompile, CheckTestsFailForRightReason, CheckChannelsConfigured, CheckTestsCheckOutcome, CheckEveryCriterionHasFailing, CheckStoryTestsPass, CheckApprovedTestsUnchanged, CheckInnerLoop} {
		checks[n] = r.step(n)
	}
	for _, n := range []string{ActionEnableTests, ActionReopenDraft, ActionDisableTests, ActionCommit, ActionPush, ActionCommitStageGreen, ActionPark, ActionRecordTests, ActionResume, ActionTidyUp, ActionExternalContracts} {
		actions[n] = r.step(n)
	}
	return New(Deps{Tracker: r.tr, Pipeline: r.pipe, Launcher: r.agent, Workspace: r.ws, Checks: checks, Actions: actions, Out: &r.out}, opts)
}

func at(id, status string) struct {
	t      Ticket
	status string
} {
	return struct {
		t      Ticket
		status string
	}{Ticket{ID: id, Title: "story " + id}, status}
}

func TestSettings_TheAutonomousSessionTable(t *testing.T) {
	got := map[string]Setting{}
	for _, s := range Settings() {
		got[s.Agent] = s
	}
	tests := got[AcceptanceTestsWriter]
	if tests.TakesFrom != tracker.StatusAcceptanceCriteriaApproved || tests.InProgress != tracker.StatusAcceptanceTestsInProgress ||
		tests.Success != tracker.StatusAcceptanceTestsDrafted || tests.Failure != tracker.StatusAcceptanceTestsBlocked {
		t.Errorf("acceptance tests writer statuses = %+v", tests)
	}
	if !reflect.DeepEqual(tests.MayChange, []string{PathsTests}) || !reflect.DeepEqual(tests.SuccessAction, []string{ActionDisableTests, ActionCommit, ActionPush, ActionRecordTests}) {
		t.Errorf("acceptance tests writer may change %v, success action %v", tests.MayChange, tests.SuccessAction)
	}
	if !reflect.DeepEqual(tests.Prepare, []string{ActionReopenDraft}) {
		t.Errorf("acceptance tests writer prepare = %v", tests.Prepare)
	}
	if !reflect.DeepEqual(tests.Before, []string{ActionExternalContracts}) {
		t.Errorf("acceptance tests writer before = %v", tests.Before)
	}
	if !reflect.DeepEqual(tests.Checks, []string{CheckExternalSystemsConfigured, CheckTestsCompile, CheckTestsFailForRightReason, CheckChannelsConfigured, CheckTestsCheckOutcome, CheckEveryCriterionHasFailing}) {
		t.Errorf("acceptance tests writer checks = %v", tests.Checks)
	}
	code := got[CodeWriter]
	if code.TakesFrom != tracker.StatusAcceptanceTestsApproved || code.InProgress != tracker.StatusCodeInProgress ||
		code.Success != tracker.StatusDevelopmentDone || code.Failure != tracker.StatusCodeBlocked {
		t.Errorf("code writer statuses = %+v", code)
	}
	if !reflect.DeepEqual(code.MayChange, []string{PathsSystem, PathsUseCases}) || !reflect.DeepEqual(code.Checks, []string{CheckStoryTestsPass, CheckInnerLoop, CheckApprovedTestsUnchanged}) ||
		!reflect.DeepEqual(code.SuccessAction, []string{ActionTidyUp, ActionCommit, ActionPush, ActionCommitStageGreen}) {
		t.Errorf("code writer = %+v", code)
	}
	for _, s := range Settings() {
		if s.Retries != 1 {
			t.Errorf("%s retries = %d, want 1 by default", s.Agent, s.Retries)
		}
		for _, st := range []string{s.TakesFrom, s.InProgress, s.Success, s.Failure} {
			if _, err := tracker.Canonical(st); err != nil {
				t.Errorf("%s: %v", s.Agent, err)
			}
		}
	}
	if Settings()[0].Agent != CodeWriter {
		t.Errorf("the code writer, closest to Done, comes first")
	}
}

func TestRun_TestsWriterSuccess(t *testing.T) {
	r := newRig(newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved)))
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.tr.status["h1"]; got != tracker.StatusAcceptanceTestsDrafted {
		t.Fatalf("status = %q", got)
	}
	wantMoves := []string{"1: " + tracker.StatusAcceptanceTestsInProgress, "1: " + tracker.StatusAcceptanceTestsDrafted}
	if !reflect.DeepEqual(r.tr.moves, wantMoves) {
		t.Errorf("moves = %v", r.tr.moves)
	}
	wantSteps := []string{"reopen-draft#1@0", "external-system-contracts#1@1", "external-systems-configured#1@1", "tests-compile#1@1", "tests-fail-for-right-reason#1@1", "channels-configured#1@1", "tests-check-outcome#1@1", "every-criterion-has-a-failing-test#1@1", "disable-tests#1@1", "commit#1@1", "push#1@1", "record-tests#1@1"}
	if !reflect.DeepEqual(r.steps, wantSteps) {
		t.Errorf("steps = %v", r.steps)
	}
	if len(res.Tickets) != 1 || res.Tickets[0].Outcome != OutcomeSuccess || res.Tickets[0].Usage.CostUSD != 0.5 || res.Stopped != "no ticket waits" {
		t.Errorf("result = %+v", res)
	}
	if j := r.agent.jobs[0]; !reflect.DeepEqual(j.MayChange, []string{"tests-dir"}) || j.Attempt != 1 || j.Attempts != 2 {
		t.Errorf("job = %+v", j)
	}
}

func TestRun_CodeWriterSuccess(t *testing.T) {
	r := newRig(newTracker(at("2", tracker.StatusAcceptanceTestsApproved)))
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.tr.status["h2"]; got != tracker.StatusDevelopmentDone {
		t.Fatalf("status = %q", got)
	}
	want := []string{"enable-tests#2@0", "story-tests-pass#2@1", "component-tests-and-mutation#2@1", "approved-tests-unchanged#2@1", "tidy-up#2@1", "commit#2@1", "push#2@1", "commit-stage-green#2@1"}
	if !reflect.DeepEqual(r.steps, want) {
		t.Errorf("steps = %v", r.steps)
	}
}

func TestRun_FailureAfterTheRetryGoesToBlockedWithTheFailure(t *testing.T) {
	r := newRig(newTracker(at("3", tracker.StatusAcceptanceCriteriaApproved)))
	n := 0
	r.fail[CheckTestsFailForRightReason] = func(*Job) error {
		n++
		return Fail("", fmt.Sprintf("shouldX passed (run %d)", n*7+3))
	}
	r.fail[CheckTestsCompile] = nil
	delete(r.fail, CheckTestsCompile)
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.tr.status["h3"]; got != tracker.StatusAcceptanceTestsBlocked {
		t.Fatalf("status = %q", got)
	}
	if len(r.agent.jobs) != 2 || r.agent.jobs[1].Failure == "" || !strings.Contains(r.agent.jobs[1].Failure, "tests-fail-for-right-reason") {
		t.Errorf("the fixer gets the failure: %+v", r.agent.jobs)
	}
	c := r.tr.comments["3"]
	if len(c) != 1 || !strings.Contains(c[0], tracker.StatusAcceptanceTestsBlocked) || !strings.Contains(c[0], "shouldX passed") {
		t.Errorf("comment = %v", c)
	}
	if !contains(r.steps, "park#3@2") {
		t.Errorf("the failure action parks the work: %v", r.steps)
	}
	if contains(r.steps, "disable-tests#3@1") {
		t.Errorf("no success action after a failed check: %v", r.steps)
	}
	if res.Tickets[0].Outcome != OutcomeFailure || res.Tickets[0].Attempts != 2 {
		t.Errorf("result = %+v", res.Tickets[0])
	}
}

func TestRun_RetriesIsASetting(t *testing.T) {
	r := newRig(newTracker(at("4", tracker.StatusAcceptanceTestsApproved)))
	n := 0
	r.fail[CheckStoryTestsPass] = func(*Job) error { n++; return Fail("", fmt.Sprintf("failure kind %c", 'a'+n)) }
	three := 3
	if _, err := r.loop(Options{Retries: &three}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 4 {
		t.Errorf("1 + 3 retries = 4 runs, got %d", len(r.agent.jobs))
	}
	zero := 0
	r2 := newRig(newTracker(at("5", tracker.StatusAcceptanceTestsApproved)))
	r2.fail[CheckStoryTestsPass] = func(*Job) error { return Fail("", "red") }
	if _, err := r2.loop(Options{Retries: &zero}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r2.agent.jobs) != 1 || r2.tr.status["h5"] != tracker.StatusCodeBlocked {
		t.Errorf("no retry: %d runs, status %q", len(r2.agent.jobs), r2.tr.status["h5"])
	}
}

func TestRun_StopsEarlyWhenTheFixChangedNothingAboutTheFailure(t *testing.T) {
	r := newRig(newTracker(at("6", tracker.StatusAcceptanceTestsApproved)))
	n := 0
	r.fail[CheckStoryTestsPass] = func(*Job) error { n++; return Fail("", fmt.Sprintf("expected 3 got 4 after %dms", n*100)) }
	three := 3
	res, err := r.loop(Options{Retries: &three}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 2 || res.Tickets[0].Attempts != 2 || r.tr.status["h6"] != tracker.StatusCodeBlocked {
		t.Errorf("stopped after the fix that changed nothing: %d runs, %+v", len(r.agent.jobs), res.Tickets[0])
	}
}

func TestRun_TheAgentCanOnlyReportFailure(t *testing.T) {
	r := newRig(newTracker(at("7", tracker.StatusAcceptanceCriteriaApproved)))
	r.agent.run = func(Job) Report { return Report{Failed: true, Reason: "the criteria contradict UC-003"} }
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.tr.status["h7"] != tracker.StatusAcceptanceTestsBlocked || !strings.Contains(r.tr.comments["7"][0], "contradict UC-003") {
		t.Errorf("status %q, comments %v", r.tr.status["h7"], r.tr.comments["7"])
	}
	for _, s := range r.steps {
		if !strings.HasPrefix(s, "park") && !strings.HasPrefix(s, ActionReopenDraft) && !strings.HasPrefix(s, ActionExternalContracts) {
			t.Errorf("no check or success action after a reported failure: %v", r.steps)
		}
	}
}

func TestRun_OnlyTheChecksDeclareSuccess(t *testing.T) {
	r := newRig(newTracker(at("8", tracker.StatusAcceptanceTestsApproved)))
	r.agent.run = func(Job) Report { return Report{Reason: "all done, tests pass"} }
	r.fail[CheckApprovedTestsUnchanged] = func(*Job) error { return Fail("", "AcceptanceTest.java:12 changed") }
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.tr.status["h8"] != tracker.StatusCodeBlocked {
		t.Errorf("status = %q", r.tr.status["h8"])
	}
}

func TestRun_ChangesOutsideTheStepsPathsFail(t *testing.T) {
	r := newRig(newTracker(at("9", tracker.StatusAcceptanceCriteriaApproved)))
	r.ws.changed = []string{"tests-dir/a/AcceptanceTest.java", "system-dir/Order.java"}
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.tr.status["h9"] != tracker.StatusAcceptanceTestsBlocked || !strings.Contains(r.tr.comments["9"][0], "system-dir/Order.java") ||
		strings.Contains(r.tr.comments["9"][0], "AcceptanceTest.java") {
		t.Errorf("status %q, comments %v", r.tr.status["h9"], r.tr.comments["9"])
	}
	if contains(r.steps, "tests-compile#9@1") {
		t.Errorf("the changed files are checked first: %v", r.steps)
	}
}

func TestRun_ABrokenEnvironmentStopsTheRunWithoutAFixer(t *testing.T) {
	r := newRig(newTracker(at("10", tracker.StatusAcceptanceCriteriaApproved), at("11", tracker.StatusAcceptanceCriteriaApproved)))
	r.fail[CheckTestsFailForRightReason] = func(*Job) error { return Broken("connection refused: is the system running?") }
	res, err := r.loop(Options{}).Run(context.Background())
	if !errors.Is(err, ErrBrokenEnvironment) {
		t.Fatalf("err = %v", err)
	}
	if len(r.agent.jobs) != 1 {
		t.Errorf("never sent to a fixer: %d runs", len(r.agent.jobs))
	}
	if r.tr.status["h10"] != tracker.StatusAcceptanceCriteriaApproved || r.tr.status["h11"] != tracker.StatusAcceptanceCriteriaApproved {
		t.Errorf("the ticket goes back to its queue, the next is not taken: %v", r.tr.status)
	}
	if !contains(r.steps, "park#10@1") || res.Tickets[0].Outcome != OutcomeStopped {
		t.Errorf("steps %v, result %+v", r.steps, res)
	}
}

func TestRun_AP0IsTakenFirst(t *testing.T) {
	tr := newTracker(at("20", tracker.StatusAcceptanceTestsApproved), at("21", tracker.StatusAcceptanceCriteriaApproved))
	tr.add(Ticket{ID: "22", P0: true}, tracker.StatusAcceptanceCriteriaApproved)
	r := newRig(tr)
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, j := range r.agent.jobs {
		order = append(order, j.Ticket.ID)
	}
	if !reflect.DeepEqual(order, []string{"22", "20", "21"}) {
		t.Errorf("order = %v, want the P0 first, then closest to Done", order)
	}
}

func TestRun_NoTicketIsClaimedWhileThePipelineIsRed(t *testing.T) {
	r := newRig(newTracker(at("30", tracker.StatusAcceptanceCriteriaApproved)))
	r.pipe.red = true
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.tr.moves) != 0 || len(r.agent.jobs) != 0 || !strings.Contains(res.Stopped, "pipeline is red") {
		t.Errorf("moves %v, result %+v", r.tr.moves, res)
	}
}

func TestRun_ThePipelineIsReadBeforeEveryClaim(t *testing.T) {
	r := newRig(newTracker(at("31", tracker.StatusAcceptanceCriteriaApproved), at("32", tracker.StatusAcceptanceCriteriaApproved)))
	r.fail[ActionPush] = func(*Job) error { r.pipe.red = true; return nil }
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tickets) != 1 || r.tr.status["h32"] != tracker.StatusAcceptanceCriteriaApproved {
		t.Errorf("the second ticket waits for a green pipeline: %+v", res)
	}
}

func TestRun_WIPLimit(t *testing.T) {
	tr := newTracker(at("40", tracker.StatusAcceptanceTestsDrafted), at("41", tracker.StatusAcceptanceTestsInReview), at("42", tracker.StatusAcceptanceCriteriaApproved), at("43", tracker.StatusAcceptanceTestsApproved))
	r := newRig(tr)
	if _, err := r.loop(Options{WIPLimit: 2}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 1 || r.agent.jobs[0].Ticket.ID != "43" || tr.status["h42"] != tracker.StatusAcceptanceCriteriaApproved {
		t.Errorf("only the code writer works at the WIP limit: %+v", r.agent.jobs)
	}
	r2 := newRig(newTracker(at("44", tracker.StatusAcceptanceTestsDrafted), at("45", tracker.StatusAcceptanceCriteriaApproved), at("46", tracker.StatusAcceptanceCriteriaApproved)))
	if _, err := r2.loop(Options{WIPLimit: 2}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r2.agent.jobs) != 1 || r2.tr.status["h46"] != tracker.StatusAcceptanceCriteriaApproved {
		t.Errorf("the limit is read again before each ticket: %d runs", len(r2.agent.jobs))
	}
}

func TestRun_LooksTheNextTicketUpEachTime(t *testing.T) {
	tr := newTracker(at("50", tracker.StatusAcceptanceCriteriaApproved))
	added := false
	tr.onQueue = func(f *fakeTracker) {
		if f.status["h50"] == tracker.StatusAcceptanceTestsDrafted && !added {
			added = true
			f.add(Ticket{ID: "51"}, tracker.StatusAcceptanceTestsApproved)
		}
	}
	r := newRig(tr)
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 2 || tr.status["h51"] != tracker.StatusDevelopmentDone {
		t.Errorf("a ticket approved during the run is taken: %v", tr.status)
	}
}

func TestRun_ALostClaimIsSkipped(t *testing.T) {
	tr := newTracker(at("60", tracker.StatusAcceptanceCriteriaApproved), at("61", tracker.StatusAcceptanceCriteriaApproved))
	tr.stealing["h60"] = true
	r := newRig(tr)
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 1 || r.agent.jobs[0].Ticket.ID != "61" || res.Tickets[0].Outcome != OutcomeLost {
		t.Errorf("jobs %+v, result %+v", r.agent.jobs, res)
	}
}

func TestRun_OnlyStoriesAndBugs(t *testing.T) {
	tr := newTracker()
	tr.add(Ticket{ID: "70", Kind: "task"}, tracker.StatusAcceptanceCriteriaApproved)
	tr.add(Ticket{ID: "71", Kind: "epic"}, tracker.StatusAcceptanceCriteriaApproved)
	tr.add(Ticket{ID: "72", Kind: "bug"}, tracker.StatusAcceptanceCriteriaApproved)
	r := newRig(tr)
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 1 || r.agent.jobs[0].Ticket.ID != "72" {
		t.Errorf("jobs = %+v", r.agent.jobs)
	}
	var skipped []string
	for _, x := range res.Tickets {
		if x.Outcome == OutcomeSkipped {
			skipped = append(skipped, x.Ticket+": "+x.Failure)
		}
	}
	if len(skipped) != 2 || !strings.Contains(skipped[1], `unknown ticket type "epic"`) {
		t.Errorf("skipped = %v", skipped)
	}
}

func TestRun_MaxTickets(t *testing.T) {
	r := newRig(newTracker(at("80", tracker.StatusAcceptanceCriteriaApproved), at("81", tracker.StatusAcceptanceCriteriaApproved)))
	res, err := r.loop(Options{MaxTickets: 1}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 1 || !strings.Contains(res.Stopped, "1 ticket") {
		t.Errorf("result = %+v", res)
	}
}

func TestRun_ACheckoutThatIsNotReadyStops(t *testing.T) {
	r := newRig(newTracker(at("90", tracker.StatusAcceptanceCriteriaApproved)))
	r.ws.notReady = errors.New("uncommitted changes")
	if _, err := r.loop(Options{}).Run(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	if len(r.tr.moves) != 0 {
		t.Errorf("nothing is claimed: %v", r.tr.moves)
	}
}

func TestRun_ARedCommitStageIsAFailedAttempt(t *testing.T) {
	r := newRig(newTracker(at("95", tracker.StatusAcceptanceTestsApproved)))
	n := 0
	r.fail[ActionCommitStageGreen] = func(*Job) error {
		n++
		if n == 1 {
			return Fail(ActionCommitStageGreen, "commit-stage failed on abc1234")
		}
		return nil
	}
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.agent.jobs) != 2 || r.tr.status["h95"] != tracker.StatusDevelopmentDone {
		t.Errorf("%d runs, status %q", len(r.agent.jobs), r.tr.status["h95"])
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

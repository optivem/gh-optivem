package orchestrate

import (
	"context"
	"strings"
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

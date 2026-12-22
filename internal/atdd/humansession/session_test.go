package humansession

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// fakeTracker holds each ticket's status, oldest first, and its pick-ups.
type fakeTracker struct {
	order    []string
	status   map[string]string
	p0       map[string]bool
	pickUp   map[string]string
	comments map[string][]string
	moves    []string
	lose     map[string]bool
	// design marks the stories whose design still needs an approval.
	design map[string]bool
}

func newFakeTracker() *fakeTracker {
	return &fakeTracker{status: map[string]string{}, p0: map[string]bool{}, pickUp: map[string]string{}, comments: map[string][]string{}, lose: map[string]bool{}, design: map[string]bool{}}
}

func (f *fakeTracker) add(id, status string) *fakeTracker {
	f.order = append(f.order, id)
	f.status[id] = status
	return f
}

func (f *fakeTracker) Queue(_ context.Context, status string) ([]orchestrate.Ticket, error) {
	var out []orchestrate.Ticket
	for _, id := range f.order {
		if f.status[id] == status {
			out = append(out, orchestrate.Ticket{ID: id, Handle: id, P0: f.p0[id]})
		}
	}
	return out, nil
}

func (f *fakeTracker) Claim(_ context.Context, t orchestrate.Ticket, from, to string) error {
	if f.lose[t.ID] || f.status[t.ID] != from {
		return fmt.Errorf("%w: #%s", tracker.ErrClaimLost, t.ID)
	}
	f.status[t.ID] = to
	f.pickUp[t.ID] = PickUp("ann")
	f.moves = append(f.moves, "#"+t.ID+" "+to)
	return nil
}

func (f *fakeTracker) PickedUp(_ context.Context, t orchestrate.Ticket) (string, error) {
	return f.pickUp[t.ID], nil
}

func (f *fakeTracker) SetStatus(_ context.Context, t orchestrate.Ticket, status string) error {
	f.status[t.ID] = status
	f.moves = append(f.moves, "#"+t.ID+" "+status)
	return nil
}

func (f *fakeTracker) SendBack(ctx context.Context, t orchestrate.Ticket, from, to, body string) error {
	if f.lose[t.ID] || f.status[t.ID] != from {
		return fmt.Errorf("%w: #%s", tracker.ErrClaimLost, t.ID)
	}
	f.comments[t.ID] = append(f.comments[t.ID], body)
	return f.SetStatus(ctx, t, to)
}

func (f *fakeTracker) Comment(_ context.Context, t orchestrate.Ticket, body string) error {
	f.comments[t.ID] = append(f.comments[t.ID], body)
	return nil
}

func (f *fakeTracker) RouteToDesign(_ context.Context, t orchestrate.Ticket) (bool, error) {
	if !f.design[t.ID] || f.status[t.ID] != tracker.StatusAcceptanceTestsApproved {
		return false, nil
	}
	f.status[t.ID] = tracker.StatusDesignDrafted
	f.moves = append(f.moves, "#"+t.ID+" "+tracker.StatusDesignDrafted)
	return true, nil
}

// fakeWork fails the approve of the tickets in failOnce the first time.
type fakeWork struct {
	failOnce map[string]bool
	approved []string
	kept     []string
	ready    int
	// enter is the entry checks' result per ticket; entered lists them.
	enter   map[string]error
	entered []string
}

func (w *fakeWork) Enter(_ context.Context, r Review, t orchestrate.Ticket) error {
	w.entered = append(w.entered, "#"+t.ID+" "+strings.Join(r.EntryChecks, ","))
	return w.enter[t.ID]
}

func (w *fakeWork) Ready(context.Context) error { w.ready++; return nil }

func (w *fakeWork) Prepare(_ context.Context, _ Review, t orchestrate.Ticket) (*orchestrate.Job, error) {
	return &orchestrate.Job{Ticket: t, Values: map[string]string{}}, nil
}

func (w *fakeWork) Approve(_ context.Context, r Review, job *orchestrate.Job) error {
	if w.failOnce[job.Ticket.ID] {
		delete(w.failOnce, job.Ticket.ID)
		return orchestrate.Fail(orchestrate.CheckStoryTestsPass, "the story's tests fail")
	}
	w.approved = append(w.approved, "#"+job.Ticket.ID+" "+r.Name)
	return nil
}

func (w *fakeWork) Keep(_ context.Context, _ Review, job *orchestrate.Job) (string, error) {
	w.kept = append(w.kept, job.Ticket.ID)
	return "on the branch `blocked/" + job.Ticket.ID + "`", nil
}

type fakeLauncher struct{ opened []string }

func (l *fakeLauncher) Open(_ context.Context, r Review, job *orchestrate.Job) error {
	l.opened = append(l.opened, "#"+job.Ticket.ID+" "+r.Skill)
	return nil
}

// script answers the questions in order; it fails when it runs out.
type script struct {
	answers []string
	asked   []string
}

func (s *script) Ask(q string) (string, error) {
	s.asked = append(s.asked, q)
	if len(s.answers) == 0 {
		return "", errors.New("no answer left for: " + q)
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a, nil
}

func run(t *testing.T, tr *fakeTracker, w *fakeWork, l *fakeLauncher, p *script, max int) (Result, string) {
	t.Helper()
	var out bytes.Buffer
	res, err := New(Deps{Tracker: tr, Work: w, Launcher: l, Prompter: p, Person: "ann", Out: &out}, Options{MaxTickets: max}).Run(context.Background())
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	return res, out.String()
}

func TestPickOrder_ClosestToDoneFirst(t *testing.T) {
	tr := newFakeTracker().
		add("1", tracker.StatusAcceptanceTestsBlocked).
		add("2", tracker.StatusAcceptanceTestsDrafted).
		add("3", tracker.StatusCodeBlocked).
		add("4", tracker.StatusAcceptanceTestsDrafted)
	l := &fakeLauncher{}
	// approve each, take the next each time
	// #1's fix sends it to Acceptance Tests Drafted, offered next: stop there.
	p := &script{answers: []string{"a", "y", "a", "y", "a", "y", "a", "n"}}
	res, _ := run(t, tr, &fakeWork{}, l, p, 0)
	want := []string{"#3 fix-blocked-code", "#2 review-acceptance-tests", "#4 review-acceptance-tests", "#1 fix-blocked-acceptance-tests"}
	if !slices.Equal(l.opened, want) {
		t.Errorf("order %v, want %v", l.opened, want)
	}
	if res.Stopped != "the person stopped" || len(res.Tickets) != 4 || !strings.Contains(p.asked[len(p.asked)-1], "#1 (acceptance tests review)") {
		t.Errorf("result %+v", res)
	}
}

func TestPickOrder_P0First(t *testing.T) {
	tr := newFakeTracker().
		add("3", tracker.StatusCodeBlocked).
		add("1", tracker.StatusAcceptanceTestsBlocked)
	tr.p0["1"] = true
	l := &fakeLauncher{}
	run(t, tr, &fakeWork{}, l, &script{answers: []string{"a"}}, 1)
	if len(l.opened) != 1 || l.opened[0] != "#1 fix-blocked-acceptance-tests" {
		t.Errorf("opened %v, want the P0 #1 first", l.opened)
	}
}

func TestApprove_SetsTheNextStatus(t *testing.T) {
	tr := newFakeTracker().add("7", tracker.StatusAcceptanceTestsDrafted)
	w := &fakeWork{}
	res, _ := run(t, tr, w, &fakeLauncher{}, &script{answers: []string{"approve"}}, 0)
	if got := tr.moves; !slices.Equal(got, []string{"#7 " + tracker.StatusAcceptanceTestsInReview, "#7 " + tracker.StatusAcceptanceTestsApproved}) {
		t.Errorf("moves %v", got)
	}
	if tr.pickUp["7"] != PickUp("ann") {
		t.Errorf("pick-up %q", tr.pickUp["7"])
	}
	if !slices.Equal(w.approved, []string{"#7 " + AcceptanceTestsReview}) || w.ready != 1 {
		t.Errorf("approved %v, ready checked %d times", w.approved, w.ready)
	}
	if res.Tickets[0].Outcome != OutcomeApproved || res.Tickets[0].To != tracker.StatusAcceptanceTestsApproved {
		t.Errorf("result %+v", res.Tickets[0])
	}
}

func TestApprove_FailedCheckKeepsTheTicketHeldAndAsksAgain(t *testing.T) {
	tr := newFakeTracker().add("8", tracker.StatusCodeBlocked)
	w := &fakeWork{failOnce: map[string]bool{"8": true}}
	l := &fakeLauncher{}
	p := &script{answers: []string{"a", "r", "a"}}
	_, out := run(t, tr, w, l, p, 0)
	if !strings.Contains(out, "the story's tests fail") || !strings.Contains(out, "stays in "+tracker.StatusCodeFixInProgress) {
		t.Errorf("the failure is not told:\n%s", out)
	}
	if len(l.opened) != 2 {
		t.Errorf("reopen opens the Claude session again: %v", l.opened)
	}
	if tr.status["8"] != tracker.StatusDevelopmentDone {
		t.Errorf("status %q", tr.status["8"])
	}
}

func TestNotFinished_BackToItsQueueWithTheComment(t *testing.T) {
	tr := newFakeTracker().add("9", tracker.StatusAcceptanceTestsBlocked)
	w := &fakeWork{}
	res, _ := run(t, tr, w, &fakeLauncher{}, &script{answers: []string{"n", "the second criterion needs a stub"}}, 0)
	if tr.status["9"] != tracker.StatusAcceptanceTestsBlocked {
		t.Errorf("status %q, want back in %s", tr.status["9"], tracker.StatusAcceptanceTestsBlocked)
	}
	c := strings.Join(tr.comments["9"], "\n")
	for _, want := range []string{"Not finished", "the second criterion needs a stub", "blocked/9"} {
		if !strings.Contains(c, want) {
			t.Errorf("comment misses %q:\n%s", want, c)
		}
	}
	if len(w.approved) != 0 || !slices.Equal(w.kept, []string{"9"}) {
		t.Errorf("approved %v, kept %v", w.approved, w.kept)
	}
	if res.Tickets[0].Outcome != OutcomeNotFinished {
		t.Errorf("result %+v", res.Tickets[0])
	}
}

func TestLeftOver_OfferedFirstToTheSamePerson(t *testing.T) {
	tr := newFakeTracker().
		add("3", tracker.StatusCodeBlocked).
		add("5", tracker.StatusAcceptanceTestsInReview).
		add("6", tracker.StatusAcceptanceTestsFixInProgress)
	tr.p0["3"] = true
	tr.pickUp["5"] = PickUp("bob")
	tr.pickUp["6"] = PickUp("ann")
	w := &fakeWork{}
	l := &fakeLauncher{}
	res, out := run(t, tr, w, l, &script{answers: []string{"a"}}, 1)
	if !slices.Equal(l.opened, []string{"#6 fix-blocked-acceptance-tests"}) {
		t.Errorf("opened %v, want ann's left-over #6 before the P0 and before bob's #5", l.opened)
	}
	if !res.Tickets[0].LeftOver || !strings.Contains(out, "your last session left it") {
		t.Errorf("not offered as a left-over: %+v\n%s", res.Tickets[0], out)
	}
	if w.ready != 0 || slices.Contains(tr.moves, "#6 "+tracker.StatusAcceptanceTestsFixInProgress) {
		t.Errorf("a left-over is not claimed again: moves %v", tr.moves)
	}
	if tr.status["6"] != tracker.StatusAcceptanceTestsDrafted || tr.status["5"] != tracker.StatusAcceptanceTestsInReview {
		t.Errorf("statuses %v", tr.status)
	}
}

func TestPersonStopsBetweenTickets(t *testing.T) {
	tr := newFakeTracker().add("1", tracker.StatusCodeBlocked).add("2", tracker.StatusCodeBlocked)
	l := &fakeLauncher{}
	p := &script{answers: []string{"a", "n"}}
	res, _ := run(t, tr, &fakeWork{}, l, p, 0)
	if len(l.opened) != 1 || res.Stopped != "the person stopped" {
		t.Errorf("opened %v, stopped %q", l.opened, res.Stopped)
	}
	if !strings.Contains(p.asked[1], "#2") {
		t.Errorf("the next-ticket question names the ticket: %q", p.asked[1])
	}
}

func TestClaimLost_TakesTheNextTicket(t *testing.T) {
	tr := newFakeTracker().add("1", tracker.StatusCodeBlocked).add("2", tracker.StatusCodeBlocked)
	tr.lose["1"] = true
	l := &fakeLauncher{}
	res, _ := run(t, tr, &fakeWork{}, l, &script{answers: []string{"y", "a"}}, 0)
	if !slices.Equal(l.opened, []string{"#2 fix-blocked-code"}) || res.Tickets[0].Outcome != OutcomeLost {
		t.Errorf("opened %v, result %+v", l.opened, res.Tickets)
	}
}

// The check before Acceptance Tests In Review (optivem/gh-optivem#586): green
// moves the ticket on, red sends it back to the writer with the failing tests
// named, and a check with no result stops the session with nothing moved.
func TestEntryCheck_BeforeTheAcceptanceTestsReview(t *testing.T) {
	red := orchestrate.Fail(orchestrate.CheckSwitchedOnTests, "these switched-on tests fail on the draft (commit abc):\n- viewOrder")
	for name, c := range map[string]struct {
		enter   error
		status  string
		outcome string
		wantErr string
	}{
		"green":      {nil, tracker.StatusAcceptanceTestsApproved, OutcomeApproved, ""},
		"red":        {red, tracker.StatusAcceptanceCriteriaApproved, OutcomeSentBack, ""},
		"unreadable": {errors.New("HTTP 502"), tracker.StatusAcceptanceTestsDrafted, "", "HTTP 502"},
	} {
		t.Run(name, func(t *testing.T) {
			tr := newFakeTracker().add("1", tracker.StatusAcceptanceTestsDrafted)
			w, l := &fakeWork{enter: map[string]error{"1": c.enter}}, &fakeLauncher{}
			res, err := New(Deps{Tracker: tr, Work: w, Launcher: l, Prompter: &script{answers: []string{"a"}}, Person: "ann"}, Options{}).Run(context.Background())
			if (err != nil) != (c.wantErr != "") || (err != nil && !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("err = %v", err)
			}
			if tr.status["1"] != c.status {
				t.Errorf("status = %q, want %q", tr.status["1"], c.status)
			}
			if !slices.Equal(w.entered, []string{"#1 " + orchestrate.CheckSwitchedOnTests}) {
				t.Errorf("entered = %v", w.entered)
			}
			got := ""
			if len(res.Tickets) > 0 {
				got = res.Tickets[0].Outcome
			}
			if got != c.outcome || (len(l.opened) > 0) != (name == "green") {
				t.Errorf("outcome %q, opened %v", got, l.opened)
			}
			if name == "red" && (len(tr.comments["1"]) != 1 || !strings.HasPrefix(tr.comments["1"][0], orchestrate.SentBackPrefix) || !strings.Contains(tr.comments["1"][0], "- viewOrder")) {
				t.Errorf("comments = %q", tr.comments["1"])
			}
		})
	}
}

func TestEntryCheck_NotForATicketAlreadyInReviewNorOtherReviews(t *testing.T) {
	tr := newFakeTracker().add("1", tracker.StatusAcceptanceTestsInReview).add("2", tracker.StatusAcceptanceTestsBlocked)
	tr.pickUp["1"] = PickUp("ann")
	w := &fakeWork{}
	run(t, tr, w, &fakeLauncher{}, &script{answers: []string{"a", "y", "n", ""}}, 2)
	if len(w.entered) != 0 {
		t.Errorf("entered = %v", w.entered)
	}
}

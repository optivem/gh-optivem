package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// oneTicket is a tracker with at most one ticket.
type oneTicket struct {
	ticket  *kickoff.Ticket
	created int
	fail    error
}

func (o *oneTicket) Where() string { return "acme/shop" }
func (o *oneTicket) Get(context.Context, string) (*kickoff.Ticket, error) {
	return o.Find(context.Background(), "")
}
func (o *oneTicket) Find(context.Context, string) (*kickoff.Ticket, error) {
	if o.ticket == nil {
		return nil, o.fail
	}
	t := *o.ticket
	return &t, o.fail
}
func (o *oneTicket) Create(_ context.Context, _, body string) (*kickoff.Ticket, error) {
	o.created++
	o.ticket = &kickoff.Ticket{Ref: "acme/shop#1", Body: body, Open: true}
	return o.Find(context.Background(), "")
}
func (o *oneTicket) Update(_ context.Context, _ *kickoff.Ticket, body string, open bool) error {
	o.ticket.Body, o.ticket.Open = body, open
	return o.fail
}

func TestTheProgressTicketFollowsThePage(t *testing.T) {
	p := describedProject(t)
	tracker := &oneTicket{}
	p.opts.Ticket = &kickoff.ProgressTicket{Tracker: tracker}
	b := p.open()
	b.toDiagram()
	if !strings.Contains(tracker.ticket.Body, "Use case diagram: waiting for approval") {
		t.Errorf("at the diagram:\n%s", tracker.ticket.Body)
	}
	b.startOver()
	b.yes()
	b.mustAnswer(answerNo, "") // no own mockups
	b.until(statusWaiting, kickoff.PhaseMockup)
	if !strings.Contains(tracker.ticket.Body, "Mockups: waiting for approval") || !strings.Contains(tracker.ticket.Body, "diagram: not started") {
		t.Errorf("after starting again:\n%s", tracker.ticket.Body)
	}

	tracker.fail = errors.New("no route to host")
	b.mustAnswer(answerApprove, "")
	v := b.until(statusWaiting, kickoff.PhaseDiagram)
	inOrder(t, history(t, v, kickoff.PhaseDiagram), "The progress ticket acme/shop#1 was not updated: no route to host")
	tracker.fail = nil
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	if tracker.ticket.Open || tracker.created != 1 {
		t.Errorf("at the end: %+v, created %d", tracker.ticket, tracker.created)
	}
	if got := git(t, p.root, "status", "--porcelain"); got != "" {
		t.Errorf("left behind:\n%s", got)
	}
}

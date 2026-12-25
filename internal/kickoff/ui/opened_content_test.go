package ui

import (
	"net/http"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// An opened step has its own use cases, areas and agent steps, never those of
// the step kickoff is at.
func TestAnOpenedStepHasItsOwnContent(t *testing.T) {
	p := projectAtContext(t)
	inputs := p.watch()
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseContext)
	wantPrototype := func(c content) {
		t.Helper()
		if c.Routes == nil || c.Routes.Actors[0].UseCases[0].Title != "Book Class" || len(c.RouteProblems) != 1 || c.Pages != nil || c.Problems != nil {
			t.Errorf("prototype: %+v", c)
		}
		if got := workOf(view{agentWork: c.agentWork}); got != "done: "+twoStepsShown || c.Took <= 0 {
			t.Errorf("the prototype's run: %q, %d ms", got, c.Took)
		}
	}
	wantDiagram := func(c content, work string) {
		t.Helper()
		if len(c.Pages) != 1 || c.Pages[0].Name != "Classes" || strings.Join(c.Pages[0].UseCases, " ") != "UC-001" || c.Routes != nil || c.RouteProblems != nil {
			t.Errorf("diagram: %+v", c)
		}
		if got := workOf(view{agentWork: c.agentWork}); got != work {
			t.Errorf("the diagram's run: %q, want %q", got, work)
		}
	}

	gate := p.hold()
	b.mustAnswer(answerApprove, "")
	b.working(kickoff.PhasePrototype)
	(<-inputs).Steps(twoSteps)
	b.wantWork(b.refresh(), ": "+twoStepsShown)
	write(t, p.root, kickoff.RoutesFile, `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"gone.html"}]}]}]}`)
	close(gate)
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	<-inputs
	wantPrototype(b.look(kickoff.PhasePrototype))

	// The areas stay from the message to the end of its run.
	gate = p.hold()
	b.send("add the bank")
	if v := b.until(statusRunning, kickoff.PhaseDiagram); len(v.Pages) != 1 {
		t.Errorf("the areas are gone while the agent starts: %+v", v)
	}
	b.working(kickoff.PhaseDiagram)
	wantPrototype(b.look(kickoff.PhasePrototype))
	<-inputs
	close(gate)
	b.until(statusWaiting, kickoff.PhaseDiagram)

	// The other way round: the diagram from the reopened prototype.
	gate = p.hold()
	b.mustReopen(kickoff.PhasePrototype, "blue")
	b.working(kickoff.PhasePrototype)
	wantDiagram(b.look(kickoff.PhaseDiagram), "done: ")
	<-inputs
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if v.Routes == nil || v.Pages != nil {
		t.Errorf("reopened prototype: %+v", v)
	}
	wantDiagram(b.look(kickoff.PhaseDiagram), "done: ")

	// Back at the prototype without a run there, their last one still shows.
	b.mustReopen(kickoff.PhaseDescription, product+" Payments too.")
	v = b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	b.until(statusWaiting, kickoff.PhaseContext)
	b.mustAnswer(answerApprove, "")
	b.wantWork(b.until(statusWaiting, kickoff.PhasePrototype), "done: ")

	// The runs about prototype that were started again are forgotten.
	b.mustAnswer(answerEverything, "")
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerYes, "")
	for v = b.until(statusWaiting, kickoff.PhaseDescription); v.Question != ""; v = b.until(statusWaiting, kickoff.PhaseDescription) {
	}
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	if v = b.until(statusWaiting, kickoff.PhaseContext); v.Ended != "" || v.Routes != nil {
		t.Errorf("started again: %+v", v)
	}
	if code, body := b.request("GET", b.base+"/api/step?phase=prototype", b.secret, "", nil); code != http.StatusNotFound {
		t.Errorf("the prototype that was deleted: %d %s", code, body)
	}
}

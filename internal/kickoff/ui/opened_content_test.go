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
	wantPrototype := func(c content, work string) {
		t.Helper()
		if c.Routes == nil || c.Routes.Actors[0].UseCases[0].Title != "Book Class" || len(c.RouteProblems) != 1 || c.Pages != nil {
			t.Errorf("prototype: %+v", c)
		}
		if got := workOf(view{agentWork: c.agentWork}); got != work || c.Took <= 0 {
			t.Errorf("the prototype's run: %q, %d ms", got, c.Took)
		}
	}
	wantDiagram := func(c content, work string) {
		t.Helper()
		if len(c.Pages) != 4 || c.Pages[3].Name != "Classes" || strings.Join(c.Pages[3].UseCases, " ") != "UC-001" || c.Routes != nil || c.RouteProblems != nil {
			t.Errorf("diagram: %+v", c)
		}
		if got := workOf(view{agentWork: c.agentWork}); got != work {
			t.Errorf("the diagram's run: %q, want %q", got, work)
		}
	}

	gate := p.hold()
	b.mustAnswer(answerApprove, "")
	b.working(kickoff.PhaseDiagram)
	(<-inputs).Steps(twoSteps)
	b.wantWork(b.refresh(), ": "+twoStepsShown)
	close(gate)
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.choosePrototype()
	<-inputs
	b.until(statusWaiting, kickoff.PhasePrototype)
	wantDiagram(b.look(kickoff.PhaseDiagram), "done: "+twoStepsShown)

	// The prototype's run, while the diagram stays as it is.
	gate = p.hold()
	b.send("blue")
	b.working(kickoff.PhasePrototype)
	wantDiagram(b.look(kickoff.PhaseDiagram), "done: "+twoStepsShown)
	(<-inputs).Steps(twoSteps)
	b.wantWork(b.refresh(), ": "+twoStepsShown)
	write(t, p.root, kickoff.RoutesFile, `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"gone.html"}]}]}]}`)
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if v.Routes == nil || v.Pages != nil {
		t.Errorf("prototype: %+v", v)
	}

	// The other way round: the prototype from the reopened diagram. The areas stay
	// from the message to the end of its run.
	gate = p.hold()
	b.mustReopen(kickoff.PhaseDiagram, "add the bank")
	if v := b.until(statusRunning, kickoff.PhaseDiagram); len(v.Pages) != 4 {
		t.Errorf("the areas are gone while the agent starts: %+v", v)
	}
	b.working(kickoff.PhaseDiagram)
	wantPrototype(b.look(kickoff.PhasePrototype), "done: "+twoStepsShown)
	<-inputs
	close(gate)
	if v = b.until(statusWaiting, kickoff.PhaseDiagram); len(v.Pages) != 4 || v.Routes != nil {
		t.Errorf("reopened diagram: %+v", v)
	}
	wantPrototype(b.look(kickoff.PhasePrototype), "done: "+twoStepsShown)

	// Back at the diagram without a run there, their last one still shows.
	b.mustReopen(kickoff.PhaseDescription, product+" Payments too.")
	v = b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	b.until(statusWaiting, kickoff.PhaseContext)
	b.mustAnswer(answerApprove, "")
	b.wantWork(b.until(statusWaiting, kickoff.PhaseDiagram), "done: ")
	b.mustAnswer(answerApprove, "")
	b.wantWork(b.until(statusWaiting, kickoff.PhasePrototype), "done: "+twoStepsShown)

	// The runs about prototype that were started again are forgotten.
	b.mustAnswer(answerEverything, "")
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerYes, "")
	for v = b.until(statusWaiting, kickoff.PhaseDescription); v.Question != ""; v = b.until(statusWaiting, kickoff.PhaseDescription) {
	}
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	if v = b.until(statusWaiting, kickoff.PhaseContext); len(v.AgentSteps) != 0 || v.Routes != nil {
		t.Errorf("started again: %+v", v)
	}
	if code, body := b.request("GET", b.base+"/api/step?phase=prototype", b.secret, "", nil); code != http.StatusNotFound {
		t.Errorf("the prototype that was deleted: %d %s", code, body)
	}
}

package ui

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

// watchedAgents hands the test the page's side of each run when it starts.
type watchedAgents struct {
	next   kickoff.AgentDispatcher
	inputs chan clauderun.Input
}

func (w watchedAgents) Run(ctx context.Context, name string, vars map[string]string) error {
	w.inputs <- kickoff.InputOf(ctx)
	return w.next.Run(ctx, name, vars)
}

func (p *project) watch() chan clauderun.Input {
	inputs := make(chan clauderun.Input, 9)
	p.opts.Agents = watchedAgents{p.agents, inputs}
	return inputs
}

// hold lets the next agents work until the returned gate is closed.
func (p *project) hold() chan struct{} {
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	return gate
}

func workOf(v view) string {
	var out []string
	for _, s := range v.AgentSteps {
		out = append(out, s.Name+" "+s.State)
	}
	return v.Ended + ": " + strings.Join(out, ", ")
}

func (b *browser) wantWork(v view, want string) {
	b.t.Helper()
	if got := workOf(v); got != want {
		b.t.Fatalf("the agent's work is %q, want %q", got, want)
	}
	if v.Ended == "" && v.Started == 0 {
		b.t.Error("the page can't show the time spent")
	}
	if v.Ended == "" {
		time.Sleep(5 * time.Millisecond) // a run takes some time
	}
	if v.Ended != "" && v.Took <= 0 {
		b.t.Error("the page can't show how long it took")
	}
}

var twoSteps = []clauderun.Step{{Name: "Read", State: clauderun.StepCompleted}, {Name: "Draw", State: clauderun.StepWorking}}

const twoStepsShown = "Read completed, Draw in_progress"

func TestTheAgentsStepsAreShown(t *testing.T) {
	p := projectAtContext(t)
	inputs := p.watch()
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseContext)

	// The first run, before there are prototype.
	gate := p.hold()
	b.mustAnswer(answerApprove, "")
	v := b.working(kickoff.PhasePrototype)
	b.wantWork(v, ": ")
	(<-inputs).Steps(twoSteps)
	if v = b.refresh(); v.Prototype != nil {
		t.Errorf("there are no prototype yet: %+v", v)
	}
	b.wantWork(v, ": "+twoStepsShown)
	close(gate)
	b.wantWork(b.until(statusWaiting, kickoff.PhasePrototype), "done: "+twoStepsShown)

	// The next run begins without the steps of the one before, and names none.
	gate = p.hold()
	b.send("larger")
	b.wantWork(b.working(kickoff.PhasePrototype), ": ")
	<-inputs
	close(gate)
	b.wantWork(b.until(statusWaiting, kickoff.PhasePrototype), "done: ")

	// The first diagram: another step, so nothing of the prototype's run is left.
	gate = p.hold()
	b.mustAnswer(answerApprove, "")
	b.wantWork(b.working(kickoff.PhaseDiagram), ": ")
	(<-inputs).Steps(twoSteps)
	if v = b.refresh(); v.Docs != nil {
		t.Errorf("there is no diagram yet: %+v", v)
	}
	b.wantWork(v, ": "+twoStepsShown)
	close(gate)
	b.wantWork(b.until(statusWaiting, kickoff.PhaseDiagram), "done: "+twoStepsShown)
}

func TestTheStepsOfAStoppedAndAFailedRunAreKept(t *testing.T) {
	p := describedProject(t)
	inputs := p.watch()
	b := p.open()
	b.prototype()
	<-inputs

	p.hold()
	b.send("larger")
	b.wantWork(b.working(kickoff.PhasePrototype), ": ")
	(<-inputs).Steps(twoSteps)
	if code, body := b.halt(); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	b.wantWork(b.until(statusWaiting, kickoff.PhasePrototype), "stopped: "+twoStepsShown)

	gate := p.hold()
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.send("faster")
	b.wantWork(b.working(kickoff.PhasePrototype), ": ")
	(<-inputs).Steps(twoSteps)
	close(gate)
	b.wantWork(b.until(statusFailed, kickoff.PhasePrototype), "failed: "+twoStepsShown)
}

func TestANewRunBeginsWithoutTheEarlierSteps(t *testing.T) {
	cur := view{Status: statusWaiting, Phase: kickoff.PhasePrototype, agentWork: agentWork{AgentSteps: twoSteps, Ended: workStopped, Took: 5}}
	// Between the message and the start of its agent.
	if v := keepRunData(view{Status: statusRunning, Phase: kickoff.PhasePrototype}, cur); workOf(v) != ": " || v.Took != 0 {
		t.Errorf("a new run shows the work of the one before: %+v", v.agentWork)
	}
	if v := keepRunData(view{Status: statusWaiting, Phase: kickoff.PhasePrototype}, cur); workOf(v) != "stopped: "+twoStepsShown {
		t.Errorf("the review lost what the agent did: %+v", v.agentWork)
	}
}

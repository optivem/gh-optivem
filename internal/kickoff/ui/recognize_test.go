package ui

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// ownMockups is a project whose user gives mockups to be used as they are.
func ownMockups(t *testing.T, files ...string) *project {
	p := describedProject(t)
	own := t.TempDir()
	for _, f := range files {
		write(t, own, f, "<h1>mine</h1>")
	}
	p.opts.Mockups, p.opts.MockupsAsIs = own, true
	return p
}

func TestThePageShowsTheRecognizedUseCases(t *testing.T) {
	for name, files := range map[string][2]string{"HTML": {"index.html", "help.html"}, "images": {"1.png", "2.png"}} {
		t.Run(name, func(t *testing.T) {
			p := ownMockups(t, files[:]...)
			p.agents.recognized = strings.Replace(goodRoutes, "index.html", files[0], 1)
			b := p.open()
			v := b.until(statusWaiting, kickoff.PhasePrototype)
			if v.Routes == nil || v.Routes.Actors[0].UseCases[0].Title != "Book Class" || len(v.RouteProblems) != 0 || !v.Recognize || v.NotRecognized != "" {
				t.Errorf("view %+v", v)
			}
			if len(v.Prototype) != 2 || strings.Join(v.Rest, ",") != files[1] {
				t.Errorf("screens %+v, in no use case %v", v.Prototype, v.Rest)
			}
			b.mustAnswer(answerApprove, "")
			b.until(statusWaiting, kickoff.PhaseDiagram)
		})
	}
}

func TestAFailedSearchOnThePageCanBeTriedAgainOrApproved(t *testing.T) {
	p := ownMockups(t, "index.html")
	p.agents.fail = errors.New("the usage limit is reached")
	b := p.open()
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if v.Routes != nil || !v.Recognize || !strings.Contains(v.NotRecognized, "the usage limit is reached") || len(v.Prototype) != 1 {
		t.Fatalf("view %+v", v)
	}

	// A message sent meanwhile is not for this agent: the next one gets it.
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	b.mustAnswer(answerRecognize, "")
	for b.until(statusRunning, kickoff.PhasePrototype).Agent == "" {
	}
	if b.view.Agent != kickoff.AgentRecognizer || !b.view.Chat || len(b.view.Prototype) != 1 {
		t.Errorf("while it looks: %+v", b.view)
	}
	// The user stops it: that is a reason too, and nothing is approved.
	if code, body := b.request("POST", b.base+"/api/halt", b.secret, "", nil); code != http.StatusNoContent {
		t.Fatalf("stop: %d %s", code, body)
	}
	if v = b.until(statusWaiting, kickoff.PhasePrototype); !strings.Contains(v.NotRecognized, "you stopped the agent") {
		t.Errorf("after the stop: %+v", v)
	}
	p.agents.set(func() { p.agents.gate, p.agents.recognized = nil, goodRoutes })
	b.mustAnswer(answerRecognize, "")
	if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Routes == nil || v.NotRecognized != "" {
		t.Errorf("tried again: %+v", v)
	}
	if got := strings.Count(p.agents.ran(), kickoff.AgentRecognizer); got != 3 || strings.Contains(p.agents.ran(), kickoff.AgentPrototyper) {
		t.Errorf("agents:\n%s", p.agents.ran())
	}
}

func TestAMessageDuringTheSearchWaitsForThePrototypesAgent(t *testing.T) {
	p := ownMockups(t, "index.html")
	gate := make(chan struct{})
	p.agents.gate, p.agents.recognized = gate, goodRoutes
	b := p.open()
	for b.until(statusRunning, kickoff.PhasePrototype).Agent == "" {
	}
	p.agents.set(func() { p.agents.gate = nil })
	b.send("make it blue")
	close(gate)
	for !strings.Contains(p.agents.ran(), kickoff.AgentPrototyper) {
		b.refresh()
	}
	runs := strings.Split(p.agents.ran(), "\n")
	if strings.Contains(runs[0], "blue") || !strings.Contains(p.agents.ran(), kickoff.AgentPrototyper+": "+oneMessage(1, "make it blue")) {
		t.Errorf("agents:\n%s", p.agents.ran())
	}
}

// Only the user's own mockups take the answer.
func TestThePrototypeOfTheAgentIsNotSearched(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	if v := b.prototype(); v.Recognize || v.Rest != nil {
		t.Errorf("view %+v", v)
	}
	if code, _ := b.answer(answerRecognize, ""); code != http.StatusBadRequest {
		t.Errorf("answer: %d", code)
	}
}

type agentFunc func(ctx context.Context, name string) error

func (f agentFunc) Run(ctx context.Context, name string, _ map[string]string) error {
	return f(ctx, name)
}

// The page is gone then, so the terminal says what happened to the mockups.
func TestAnEndedRunSaysInTheTerminalWhatHappenedToTheMockups(t *testing.T) {
	for name, want := range map[string]string{"put back": "mockups-changed-", "not put back": "MAY NOT BE AS YOU IMPORTED THEM"} {
		t.Run(name, func(t *testing.T) {
			p := ownMockups(t, "index.html")
			var out bytes.Buffer
			p.opts.Stdout = &out
			p.opts.Agents = agentFunc(func(ctx context.Context, _ string) error {
				<-ctx.Done()
				write(t, p.root, kickoff.PrototypeDir+"/index.html", "changed")
				if name == "not put back" {
					write(t, p.root, ".gh-optivem/kickoff/mockups-before/files/index.html", "changed too")
				}
				return ctx.Err()
			})
			b := p.open()
			for b.until(statusRunning, kickoff.PhasePrototype).Agent == "" {
			}
			b.stop()
			if err := b.ended(); !errors.Is(err, context.Canceled) {
				t.Errorf("error %v", err)
			}
			if !strings.Contains(out.String(), want) {
				t.Errorf("output:\n%s", &out)
			}
		})
	}
}

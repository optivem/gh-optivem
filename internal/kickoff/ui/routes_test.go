package ui

import (
	"os"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// The page gets the use cases with what is wrong in them, also after a round of
// the agent, and shows mockups without a list as before.
func TestThePageGetsTheCheckedUseCases(t *testing.T) {
	const good = `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"index.html"}]}]}]}`
	p := describedProject(t)
	own := t.TempDir()
	write(t, own, "index.html", "<h1>mine</h1>")
	write(t, own, "use-cases.json", strings.Replace(good, "index.html", "gone.html", 1))
	p.opts.Mockups, p.opts.MockupsAsIs = own, true
	b := p.open()
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	if v.Routes == nil || v.Routes.Actors[0].UseCases[0].Title != "Book Class" || len(v.RouteProblems) != 1 || !strings.Contains(v.RouteProblems[0], "gone.html is missing") {
		t.Fatalf("routes %+v, problems %q", v.Routes, v.RouteProblems)
	}

	// While the agent works the list stays; then it is the new one.
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	b.send("fix it")
	if v = b.until(statusRunning, kickoff.PhaseMockup); v.Routes == nil {
		t.Error("the use cases are gone while the agent works")
	}
	write(t, p.root, kickoff.RoutesFile, good)
	close(gate)
	if v = b.until(statusWaiting, kickoff.PhaseMockup); v.Routes == nil || len(v.RouteProblems) != 0 {
		t.Errorf("after the round: routes %+v, problems %q", v.Routes, v.RouteProblems)
	}

	if err := os.Remove(p.opts.Layout.Abs(kickoff.RoutesFile)); err != nil {
		t.Fatal(err)
	}
	b.answer(answerApprove, "") // refused, it shows the changed files
	if v = b.until(statusWaiting, kickoff.PhaseMockup); v.Routes != nil || len(v.Mockups) != 1 {
		t.Errorf("without the list: routes %+v, mockups %+v", v.Routes, v.Mockups)
	}
}

package ui

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// goodRoutes fits any prototype with an index.html.
const goodRoutes = `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"index.html"}]}]}]}`

// The page gets the use cases with what is wrong in them, also after a round of
// the agent, and shows prototype without a list as before.
func TestThePageGetsTheCheckedUseCases(t *testing.T) {
	p := describedProject(t)
	own := t.TempDir()
	write(t, own, "index.html", "<h1>mine</h1>")
	write(t, own, "use-cases.json", strings.Replace(goodRoutes, "index.html", "gone.html", 1))
	p.opts.Mockups, p.opts.MockupsAsIs = own, true
	b := p.open()
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if v.Routes == nil || v.Routes.Actors[0].UseCases[0].Title != "Book Class" || len(v.RouteProblems) != 1 || !strings.Contains(v.RouteProblems[0], "gone.html is missing") {
		t.Fatalf("routes %+v, problems %q", v.Routes, v.RouteProblems)
	}

	// While the agent works the list stays; then it is the new one.
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	b.send("fix it")
	if v = b.until(statusRunning, kickoff.PhasePrototype); v.Routes == nil {
		t.Error("the use cases are gone while the agent works")
	}
	write(t, p.root, kickoff.RoutesFile, goodRoutes)
	close(gate)
	if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Routes == nil || len(v.RouteProblems) != 0 {
		t.Errorf("after the round: routes %+v, problems %q", v.Routes, v.RouteProblems)
	}
}

// The user's own mockups, used as they are, are shown without a list.
func TestThePageShowsOwnMockupsWithoutUseCases(t *testing.T) {
	p := describedProject(t)
	own := t.TempDir()
	write(t, own, "index.html", "<h1>mine</h1>")
	p.opts.Mockups, p.opts.MockupsAsIs = own, true
	b := p.open()
	if v := b.until(statusWaiting, kickoff.PhasePrototype); v.Routes != nil || len(v.RouteProblems) != 0 || len(v.Prototype) != 1 {
		t.Errorf("routes %+v, problems %q, prototype %+v", v.Routes, v.RouteProblems, v.Prototype)
	}
}

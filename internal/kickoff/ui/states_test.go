package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

// storyGH answers the listing of the story tickets, and of the epics of the
// versions, of which there are none unless set.
type storyGH struct {
	mu    sync.Mutex
	out   string
	epics string
	err   error
	calls int
}

func (g *storyGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.Join(args[:2], " ") != "issue list" {
		return nil, errors.New("not expected: gh " + strings.Join(args, " "))
	}
	if strings.Contains(strings.Join(args, " "), "--label "+ticketstatus.UseCaseVersionLabel) {
		return []byte(cmp.Or(g.epics, "[]")), nil
	}
	g.calls++
	return []byte(g.out), g.err
}

func (g *storyGH) set(out string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.out, g.err = out, err
}

func (g *storyGH) called() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

func (b *browser) untilStates(ok func(view) bool) view {
	b.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if v := b.refresh(); ok(v) {
			return v
		}
	}
	b.t.Fatalf("the states did not come: %+v", b.view.useCaseStates)
	return view{}
}

const doneStory = `[{"number":7,"title":"Book","body":"## Description\n\nCovers UC-001.1.","state":"CLOSED","stateReason":"COMPLETED","labels":[{"name":"kickoff"}]}]`

func shortStoriesAge(t *testing.T, age time.Duration) {
	was := storiesAge
	storiesAge = age
	t.Cleanup(func() { storiesAge = was })
}

func TestThePageShowsHowFarAUseCaseIs(t *testing.T) {
	p := finishedProject(t)
	gh := &storyGH{out: doneStory}
	p.opts.Publisher = kickoff.GitHubPublisher{GH: gh, Repo: "acme/shop"}
	b := p.open()
	b.until(statusDone, "")
	v := b.untilStates(func(v view) bool { return len(v.UseCases) > 0 })
	if u := v.UseCases[0]; u.ID != "UC-001" || u.State != kickoff.UseCaseDone || strings.Join(u.Titles, ",") != "Book Class" || v.Unread != "" {
		t.Errorf("states: %+v", v.useCaseStates)
	}
	// Neither the polls of the page nor a look at a step reads them again so soon.
	for range 5 {
		b.refresh()
	}
	b.look(kickoff.PhasePrototype)
	if n := gh.called(); n != 1 {
		t.Errorf("the tickets were read %d times", n)
	}
	b.close()
}

func TestThePageShowsTheVersionOfAUseCase(t *testing.T) {
	p := finishedProject(t)
	p.opts.Publisher = kickoff.GitHubPublisher{GH: &storyGH{out: doneStory,
		epics: `[{"number":6,"body":"<!-- gh-optivem use-case-version: UC-001 V1 -->","state":"CLOSED","stateReason":"COMPLETED","labels":[{"name":"use-case-version"}]}]`}, Repo: "acme/shop"}
	b := p.open()
	b.until(statusDone, "")
	v := b.untilStates(func(v view) bool { return len(v.UseCases) > 0 })
	if u := v.UseCases[0]; u.Version != 1 || u.State != kickoff.UseCaseDone {
		t.Errorf("states: %+v", v.useCaseStates)
	}
	b.close()
}

func TestTicketsThatCannotBeReadShowNoState(t *testing.T) {
	shortStoriesAge(t, 0)
	p := finishedProject(t)
	gh := &storyGH{out: doneStory}
	p.opts.Publisher = kickoff.GitHubPublisher{GH: gh, Repo: "acme/shop"}
	b := p.open()
	b.until(statusDone, "")
	b.untilStates(func(v view) bool { return len(v.UseCases) > 0 })
	gh.set("", errors.New("no network"))
	b.look(kickoff.PhaseDiagram)
	if v := b.untilStates(func(v view) bool { return v.Unread != "" }); !strings.Contains(v.Unread, "no network") || v.UseCases != nil {
		t.Errorf("states: %+v", v.useCaseStates)
	}
	gh.set(doneStory, nil)
	b.look(kickoff.PhaseDiagram)
	b.untilStates(func(v view) bool { return len(v.UseCases) > 0 && v.Unread == "" })
	b.close()
}

func TestTicketsAreNotReadBeforeThereAreUseCases(t *testing.T) {
	p := projectAtContext(t)
	gh := &storyGH{out: doneStory}
	p.opts.Publisher = kickoff.GitHubPublisher{GH: gh, Repo: "acme/shop"}
	b := p.open()
	if v := b.until(statusWaiting, kickoff.PhaseContext); gh.called() != 0 || v.UseCases != nil || v.Unread != "" {
		t.Errorf("%d calls, %+v", gh.called(), v.useCaseStates)
	}
}

func TestTheStatesComeWhenTheDiagramIsMade(t *testing.T) {
	p := projectAtContext(t)
	p.opts.Publisher = kickoff.GitHubPublisher{GH: &storyGH{out: doneStory}, Repo: "acme/shop"}
	b := p.open()
	v := b.until(statusWaiting, kickoff.PhaseContext)
	b.mustAnswer(answerApprove, "")
	// The page only waits for news: it is not loaded again and opens no step.
	for deadline := time.Now().Add(30 * time.Second); len(v.UseCases) == 0; {
		if time.Now().After(deadline) {
			t.Fatalf("no states at %s %s: %+v", v.Status, v.Phase, v.useCaseStates)
		}
		code, body := b.request("GET", fmt.Sprintf("%s/api/state?seen=%d", b.base, v.Version), b.secret, "", nil)
		v = view{}
		if err := json.Unmarshal([]byte(body), &v); code != 200 || err != nil {
			t.Fatalf("state: %d %s (%v)", code, body, err)
		}
	}
	if v.UseCases[0].ID != "UC-001" {
		t.Errorf("states: %+v", v.useCaseStates)
	}
}

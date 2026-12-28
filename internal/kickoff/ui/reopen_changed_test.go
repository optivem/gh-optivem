package ui

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// Files that change while the page asks about a deletion survive the yes, and
// the page asks again with the new list.
func TestThePageAsksAgainWhenTheFilesToDeleteChanged(t *testing.T) {
	for _, flow := range []string{answerOver, answerEverything} {
		t.Run(flow, func(t *testing.T) {
			p := finishedProject(t)
			b := p.open()
			b.until(statusDone, "")
			b.mustAnswer(flow, "")
			b.until(statusWaiting, "")
			write(t, p.root, "docs/prototype/new.html", "new")
			write(t, p.root, "docs/prototype/index.html", "edited")
			b.mustAnswer(answerYes, "")
			v := b.until(statusWaiting, "")
			if flow == answerOver { // the question about own mockups is in between
				b.mustAnswer(answerNo, "")
				v = b.until(statusWaiting, "")
			}
			if !v.StartOver || !strings.Contains(v.Question, "Delete these files") {
				t.Fatalf("want the question again: %+v", v)
			}
			inOrder(t, v.Notes, "Nothing was deleted, because the files changed", "docs/prototype/index.html (has changes not committed", "docs/prototype/new.html (never committed")
			b.mustAnswer(answerNo, "")
			b.until(statusWaiting, kickoff.PhasePrototype) // the edit needs an approval
			if now := p.files(); now["docs/prototype/new.html"] != "new" || now["docs/prototype/index.html"] != "edited" || now["docs/use-cases/use-cases.md"] == "" {
				t.Errorf("deleted: %v", now)
			}
		})
	}
}

func TestAChangeWaitsForAnEarlierStepThatChanged(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	ran := p.agents.ran()
	write(t, p.root, p.opts.Layout.DiagramFile(), editedDiagram)
	c := b.look(kickoff.PhasePrototype)
	if code, body := b.reopen(c, "show the seats"); code != http.StatusBadRequest || !strings.Contains(body, `\"Use case diagram\" changed`) || !strings.Contains(body, "run it again") {
		t.Errorf("the diagram changed: %d %s", code, body)
	}
	write(t, p.root, kickoff.ProductFile, product+" Edited.")
	b.refresh()
	if code, body := b.reopen(b.look(kickoff.PhaseDiagram), "add the bank"); code != http.StatusBadRequest || !strings.Contains(body, `\"Description\" changed`) {
		t.Errorf("the description changed: %d %s", code, body)
	}
	if p.agents.ran() != ran || p.files()[p.opts.Layout.DiagramFile()] != editedDiagram {
		t.Errorf("agents:\n%s", p.agents.ran())
	}
}

// changingCommitter calls change once, at the end of the check of a change.
type changingCommitter struct {
	kickoff.Committer
	change func()
}

func (c *changingCommitter) Dirty(paths []string) ([]string, error) {
	files, err := c.Committer.Dirty(paths)
	if c.change != nil && len(paths) == 1 && paths[0] == kickoff.ProductFile {
		c.change()
		c.change = nil
	}
	return files, err
}

// The diagram changes right after the check: the message still reaches only the
// prototype's agent, also when it fails and is tried again.
func TestAMessageNeverReachesAnotherStepsAgent(t *testing.T) {
	p := finishedProject(t)
	commits := &changingCommitter{Committer: p.opts.Commits}
	p.opts.Commits = commits
	b := p.open()
	b.until(statusDone, "")
	p.agents.set(func() { p.agents.runs = nil })
	c := b.look(kickoff.PhasePrototype)
	commits.change = func() { write(t, p.root, p.opts.Layout.DiagramFile(), editedDiagram) }
	if code, body := b.reopen(c, "blue"); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := p.agents.ran(); got != "" || p.files()[p.opts.Layout.DiagramFile()] != editedDiagram {
		t.Fatalf("an agent ran:\n%s", got)
	}
	b.send("add the bank")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := p.agents.lastRun(); !strings.Contains(got, "> add the bank") || strings.Contains(got, "> blue") {
		t.Errorf("the diagram's agent got:\n%s", got)
	}
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.mustAnswer(answerApprove, "")
	b.until(statusFailed, kickoff.PhasePrototype)
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhasePrototype)
	got := p.agents.ran()
	if strings.Count(got, "> blue") != 2 || strings.Count(got, kickoff.AgentDiagramWriter+": ") != 1 || !strings.Contains(p.agents.lastRun(), "> blue") {
		t.Errorf("agents:\n%s", got)
	}
}

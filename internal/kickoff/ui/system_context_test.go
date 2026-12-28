package ui

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

func fileOf(t *testing.T, p *project, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheSystemContextIsReviewedOnThePage(t *testing.T) {
	p := projectWithoutContext(t)
	b := p.open()
	v := b.until(statusWaiting, kickoff.PhaseContext)
	if len(v.Pages) != 3 || v.Pages[0].Name != "Diagram" || !strings.HasPrefix(v.Pages[0].Text, "## Diagram\n\n```mermaid\n") || !strings.Contains(v.Pages[0].Text, `user1(["Member"]) --> system`) ||
		v.Pages[1].Name != "Users" || v.Pages[1].Text != "## Users\n\n- **Member**: books classes\n" || v.Pages[2].Name != "External systems" || v.Pages[2].Text != "## External systems\n\nNone.\n" || !v.Chat || v.Context == nil || len(v.Context.Problems) != 0 {
		t.Fatalf("the review: %+v", v)
	}
	b.send("add the trainer")
	b.until(statusWaiting, kickoff.PhaseContext)
	if got := p.agents.lastRun(); !strings.HasPrefix(got, kickoff.AgentContextWriter+":") || !strings.Contains(got, "> add the trainer") {
		t.Errorf("the agent got:\n%s", got)
	}

	// Lists that can't be used are named, and can't be approved.
	file := p.opts.Layout.ContextFile()
	write(t, p.root, file, strings.Replace(contextFile, "## Users", "## People", 1))
	b.refresh()
	if code, body := b.answer(answerApprove, ""); code == http.StatusNoContent {
		t.Errorf("approved: %d %s", code, body)
	}
	if v = b.refresh(); v.Context == nil || !strings.Contains(strings.Join(v.Context.Problems, " "), "`## Users` is missing") {
		t.Errorf("the problems: %+v", v.Context)
	}
	write(t, p.root, file, contextFile)
	if code, body := b.answer(answerApprove, ""); code == http.StatusNoContent {
		t.Errorf("approved what the page did not show: %d %s", code, body)
	}

	// A diagram changed by hand is replaced, and the page says so.
	b.refresh()
	write(t, p.root, file, strings.Replace(contextFile, "user1", "admin1", 1))
	if code, body := b.answer(answerApprove, ""); code == http.StatusNoContent || !strings.Contains(body, "drawn again from them") {
		t.Errorf("a diagram changed by hand: %d %s", code, body)
	}
	if v = b.refresh(); !strings.Contains(v.Notes, "drawn again from them") || fileOf(t, p, file) != contextFile {
		t.Errorf("after the change by hand: %q", v.Notes)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := p.committed(); !strings.HasPrefix(got, "Kickoff: approve system-context\n\n") || !strings.Contains(got, file) {
		t.Errorf("the commit:\n%s", got)
	}
}

// A name that is not in the lists blocks the step that uses it, until the system
// context is opened again and has it.
func TestAMissingNameIsAddedToTheSystemContextFromALaterStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	write(t, p.root, "docs/prototype/index.html", "<!-- actor: Trainer --><p>proto</p>")
	b.refresh()
	if code, body := b.answer(answerApprove, ""); code == http.StatusNoContent {
		t.Fatalf("approved: %d %s", code, body)
	}
	v := b.refresh()
	if v.Context == nil || len(v.Context.Missing) != 1 || v.Context.Missing[0].Name != "Trainer" || strings.Join(v.Context.Missing[0].Where, ",") != "index.html" {
		t.Fatalf("the missing name: %+v", v.Context)
	}
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "Trainer") {
		t.Errorf("approved from the page that shows it: %d %s", code, body)
	}
	b.refresh()

	p.agents.set(func() {
		p.agents.context = strings.Replace(contextFile, "- **Member**", "- **Trainer**: plans classes\n- **Member**", 1)
	})
	b.mustReopen(kickoff.PhaseContext, "Add the trainer.")
	if v = b.until(statusWaiting, kickoff.PhaseContext); stepStatuses(v) != "done waiting todo todo" {
		t.Errorf("reopened: %s", stepStatuses(v))
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	if v.Context == nil || v.Context.Blocks() != "" || len(v.Context.Unused) != 0 {
		t.Errorf("after the change: %+v", v.Context)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
}

func TestChangingTheSystemContextOfAFinishedKickoffReopensEveryLaterStep(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	b.mustReopen(kickoff.PhaseContext, "one more line")
	if v := b.until(statusWaiting, kickoff.PhaseContext); stepStatuses(v) != "done waiting todo todo" {
		t.Errorf("reopened: %s", stepStatuses(v))
	}
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusWaiting, kickoff.PhaseDiagram); len(v.Docs) != 1 {
		t.Errorf("the diagram comes back as it is: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); prototypeList(v.Prototype) == "" {
		t.Errorf("the prototype comes back as it is: %+v", v)
	}
}

// The missing name was added to the file by hand: that is no approval of it.
func TestASystemContextChangedByHandStopsTheApprovalOfALaterStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	file, commits := p.opts.Layout.ContextFile(), p.subjects()
	write(t, p.root, file, strings.Replace(contextFile, "books classes", "books and cancels classes", 1))
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, file+" changed since you approved it") || !strings.Contains(body, "approve the system context first") {
		t.Errorf("approved: %d %s", code, body)
	}
	if v := b.refresh(); v.Context == nil || v.Context.Changed == "" || p.subjects() != commits {
		t.Errorf("the page: %+v\n%s", v.Context, p.subjects())
	}
	// Undone, the step can be approved.
	write(t, p.root, file, contextFile)
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")

	// Kept, the next run asks about it first.
	write(t, p.root, file, strings.Replace(contextFile, "books classes", "books and cancels classes", 1))
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	b = p.open()
	b.until(statusWaiting, kickoff.PhaseContext)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := p.committed(); !strings.HasPrefix(got, "Kickoff: approve system-context\n") || !strings.Contains(got, file) {
		t.Errorf("the commit:\n%s", got)
	}
}

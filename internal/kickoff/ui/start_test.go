package ui

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// descriptionDraft is what the agent drafts from the code of an existing system.
const descriptionDraft = "# Yoga\n\n## What is it, and what problem does it solve?\n\nA booking site.\n\n## Who uses it, and what do they want to achieve?\n\n- **Member**: books classes.\n"

// newProduct answers the first question.
func (b *browser) newProduct() {
	b.t.Helper()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); !v.AskStart {
		b.t.Fatalf("want the first question: %+v", v)
	}
	b.mustAnswer(answerNew, "")
}

func TestAnExistingSystemOnThePage(t *testing.T) {
	p := newProject(t)
	write(t, p.root, p.opts.Layout.DiagramFile(), "| Use case | Who |\n|---|---|\n| UC-001 Book Class | Member |\n")
	b := p.open()
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	if !v.AskStart || v.Describe {
		t.Fatalf("the first question: %+v", v)
	}
	if code, body := b.answer(answerYes, ""); code == http.StatusNoContent {
		t.Fatalf("took a yes: %s", body)
	}
	b.mustAnswer(answerExisting, "")

	// The draft is in the fields; the user adds what the code can't tell.
	if v = b.until(statusWaiting, kickoff.PhaseDescription); !v.Describe || !v.Drafted || v.Fields == nil || v.Fields.What != "A booking site." || v.Chat {
		t.Fatalf("the draft: %+v", v)
	}
	d := *v.Fields
	if code, body := b.answerFields(answerDescribe, d); code != http.StatusBadRequest || !strings.Contains(body, "Why does it exist") {
		t.Fatalf("without a why: %d %s", code, body)
	}
	b.refresh()
	d.Why, d.OutOfScope = "Paper lists got lost.", "Payments."
	if code, body := b.answerFields(answerDescribe, d); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	v = b.until(statusWaiting, kickoff.PhaseDescription)
	if v.Fields == nil || v.Fields.What != "A booking site.\n\nPaper lists got lost." || v.Fields.OutOfScope != "Payments." || strings.Join(v.Files, ",") != kickoff.ProductFile+","+kickoff.ProgressFile {
		t.Fatalf("the review: %+v", v)
	}
	b.mustAnswer(answerApprove, v.Docs[0].Text)

	if v = b.toDiagram(); strings.Join(v.Existing, ",") != "UC-001" {
		t.Errorf("marked as existing: %v", v.Existing)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Question != kickoff.FullPrototypeQuestion {
		t.Errorf("the steps after it are the same: %+v", v)
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
}

func TestAStopAtTheStart(t *testing.T) {
	yes := true
	for name, existing := range map[string]*bool{"question": nil, "draft": &yes} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			p.opts.ExistingSystem = existing
			b := p.open()
			if v := b.until(statusWaiting, kickoff.PhaseDescription); v.AskStart != (existing == nil) {
				t.Fatalf("view: %+v", v)
			}
			b.mustAnswer(answerStop, "")
			b.until(statusStopped, "")
			if err := b.ended(); err != nil {
				t.Errorf("a stop is no failure: %v", err)
			}
			if _, err := os.Stat(p.opts.Layout.Abs(kickoff.ProductFile)); !os.IsNotExist(err) {
				t.Errorf("a description was written (%v)", err)
			}
		})
	}
}

// The agent of the draft can be stopped and started again.
func TestTheDraftOfTheDescriptionIsStopped(t *testing.T) {
	yes := true
	p := newProject(t)
	p.opts.ExistingSystem = &yes
	p.agents.gate = make(chan struct{})
	b := p.open()
	if v := b.working(kickoff.PhaseDescription); v.Agent != kickoff.AgentDescriber || v.Chat {
		t.Errorf("the run: %+v", v)
	}
	if code, body := b.halt(); code != http.StatusNoContent {
		t.Fatalf("stop the agent: %d %s", code, body)
	}
	if v := b.until(statusFailed, kickoff.PhaseDescription); !v.Halted || v.Chat {
		t.Fatalf("after the stop: %+v", v)
	}
	p.agents.set(func() { p.agents.gate = nil })
	b.mustAnswer(answerRetry, "")
	if v := b.until(statusWaiting, kickoff.PhaseDescription); !v.Drafted {
		t.Errorf("after the second run: %+v", v)
	}
}

// A description that is there does not answer the first question.
func TestTheFirstQuestionComesAlsoWithADescription(t *testing.T) {
	p := newProject(t)
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.newProduct()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); v.AskStart || v.Describe || len(v.Docs) != 1 {
		t.Errorf("the review of the description: %+v", v)
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Error(err)
	}
}

// A stopped agent can have dropped a use case already: the page says that the
// file was put back.
func TestAStoppedAgentLosesNoExistingUseCase(t *testing.T) {
	p := projectAtDiagram(t)
	yes, file := true, p.opts.Layout.DiagramFile()
	p.opts.ExistingSystem = &yes
	write(t, p.root, file, diagram)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseDiagram)
	p.agents.set(func() { p.agents.gate = make(chan struct{}) })
	b.send("shorter")
	b.working(kickoff.PhaseDiagram)
	write(t, p.root, file, strings.Replace(useCaseList, "| UC-001 Book Class | Classes | Member | None |\n", "", 1))
	if code, body := b.halt(); code != http.StatusNoContent {
		t.Fatalf("stop the agent: %d %s", code, body)
	}
	p.agents.set(func() { p.agents.gate = nil })
	v := b.until(statusWaiting, kickoff.PhaseDiagram)
	said := ""
	for _, e := range v.Log {
		said += e.Text + "\n"
	}
	if !strings.Contains(said, "UC-001 Book Class was there before kickoff, and is missing") || !strings.Contains(said, "use-cases-refused-") {
		t.Errorf("the page says:\n%s", said)
	}
	if text, err := os.ReadFile(p.opts.Layout.Abs(file)); err != nil || string(text) != diagram {
		t.Errorf("not put back: %v\n%s", err, text)
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Error(err)
	}
}

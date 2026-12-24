package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// Starting again is history of the mockups, whichever step it is pressed at.
func TestStartingAgainAndCommitAndStopAreInTheHistoryOfTheirStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.startOver()
	b.mustAnswer(answerStop, "") // go back
	v := b.until(statusWaiting, kickoff.PhaseDiagram)
	inOrder(t, history(t, v, kickoff.PhaseMockup), "Approved mockup", "Starting again deletes", "docs/mockups/index.html", "Nothing was deleted or changed.")
	diagram := history(t, v, kickoff.PhaseDiagram)
	inOrder(t, diagram, "agent finished.", "Review docs/use-cases/use-cases.md", "Review docs/use-cases/use-cases.md")
	if strings.Contains(diagram, "deletes") || strings.Contains(diagram, "deleted") {
		t.Errorf("the diagram's history has the deletion:\n%s", diagram)
	}

	b.startOver()
	b.yes()
	b.mustAnswer(answerNo, "") // no own mockups
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	inOrder(t, history(t, v, kickoff.PhaseMockup), "Nothing was deleted or changed.", "Starting again deletes", "docs/mockups/index.html",
		"Started the mockups again", "Running the "+kickoff.AgentPrototyper, "agent finished.")

	write(t, p.root, ".git/index.lock", "")
	b.mustAnswer(answerCommit, "")
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	inOrder(t, history(t, v, kickoff.PhaseMockup), "Started the mockups again", "Committing the unfinished mockup", "Nothing was committed, so kickoff did not stop")
	if err := os.Remove(filepath.Join(p.root, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	v = b.stopWithCommit("", nil)
	inOrder(t, history(t, v, kickoff.PhaseMockup), "Nothing was committed, so kickoff did not stop", "Committing the unfinished mockup", `"Kickoff: mockup in progress"`)
	if !strings.Contains(v.Notes, "Kickoff: mockup in progress") || strings.Contains(v.Notes, "agent finished") {
		t.Errorf("the page at the end: %q", v.Notes)
	}
}

func TestARefusedApprovalIsAnErrorOfItsStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	write(t, p.root, ".git/info/exclude", "use-cases.md\n")
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	v := b.until(statusFailed, kickoff.PhaseDiagram)
	inOrder(t, history(t, v, kickoff.PhaseDiagram), "agent finished.", "ERROR use-case-diagram is not approved: git ignores docs/use-cases/use-cases.md")
	if strings.Contains(history(t, v, kickoff.PhaseMockup), "ERROR") {
		t.Error("the mockups have the error of the diagram")
	}
}

// git status does not list an ignored file, so the page says it at the end.
func TestTheEndNamesFilesACommitWouldMiss(t *testing.T) {
	p := describedProject(t)
	p.opts.NoCommit = true
	write(t, p.root, ".git/info/exclude", "use-cases.md\n")
	b := p.open()
	b.toUseCases()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseStories)
	b.mustAnswer(answerApprove, "")
	v := b.until(statusDone, "")
	if !strings.Contains(v.Notes, "git ignores docs/use-cases/use-cases.md") || strings.Contains(strings.Join(v.Files, ","), "use-cases.md") {
		t.Errorf("files %v, notes %q", v.Files, v.Notes)
	}
}

type brokenTracker struct{ fakePublisher }

func (brokenTracker) Finish(context.Context, string) error { return nil }
func (brokenTracker) Existing(context.Context) ([]kickoff.Created, error) {
	return nil, errors.New("the tracker does not answer")
}

// The step before the failed one was approved: it does not stay "running".
func TestAFailureLeavesNoOtherStepRunning(t *testing.T) {
	p := describedProject(t)
	p.opts.Publisher = &brokenTracker{}
	b := p.open()
	b.toUseCases()
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusFailed, kickoff.PhaseStories); stepStatuses(v) != "done done done done failed" {
		t.Errorf("failed: %s", stepStatuses(v))
	}
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); stepStatuses(v) != "done done done done waiting" {
		t.Errorf("stopped: %s", stepStatuses(v))
	}
	if err := b.ended(); err == nil || !strings.Contains(err.Error(), "the tracker does not answer") {
		t.Errorf("ended with %v", err)
	}
}

func TestAFailedStartAgainLeavesNoOtherStepRunning(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	mockups, moved := filepath.Join(p.root, "docs", "mockups"), filepath.Join(t.TempDir(), "mockups")
	if err := os.Rename(mockups, moved); err != nil {
		t.Fatal(err)
	}
	link(t, moved, mockups)
	b.mustAnswer(answerOver, "")
	v := b.until(statusFailed, kickoff.PhaseMockup)
	if !strings.Contains(v.Error, "is a link") || stepStatuses(v) != "done failed todo todo todo" {
		t.Errorf("failed: %s, %s", stepStatuses(v), v.Error)
	}
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); stepStatuses(v) != "done waiting todo todo todo" {
		t.Errorf("stopped: %s", stepStatuses(v))
	}
}

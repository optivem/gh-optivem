package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// Starting again is history of the prototype, whichever step it is pressed at.
func TestStartingAgainAndCommitAndStopAreInTheHistoryOfTheirStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.startOver()
	b.mustAnswer(answerStop, "") // go back
	v := b.until(statusWaiting, kickoff.PhaseDiagram)
	inOrder(t, history(t, v, kickoff.PhasePrototype), "Approved prototype", "Starting again deletes", "docs/prototype/index.html", "Nothing was deleted or changed.")
	diagram := history(t, v, kickoff.PhaseDiagram)
	inOrder(t, diagram, "agent finished.", "Review docs/use-cases/use-cases.md", "Review docs/use-cases/use-cases.md")
	if strings.Contains(diagram, "deletes") || strings.Contains(diagram, "deleted") {
		t.Errorf("the diagram's history has the deletion:\n%s", diagram)
	}

	b.startOver()
	b.yes()
	b.mustAnswer(answerNo, "") // no own mockups
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	inOrder(t, history(t, v, kickoff.PhasePrototype), "Nothing was deleted or changed.", "Starting again deletes", "docs/prototype/index.html",
		"Started the prototype again", "Running the "+kickoff.AgentPrototyper, "agent finished.")

	write(t, p.root, ".git/index.lock", "")
	b.mustAnswer(answerCommit, "")
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	inOrder(t, history(t, v, kickoff.PhasePrototype), "Started the prototype again", "Committing the unfinished prototype", "Nothing was committed, so kickoff did not stop")
	if err := os.Remove(filepath.Join(p.root, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	v = b.stopWithCommit("")
	inOrder(t, history(t, v, kickoff.PhasePrototype), "Nothing was committed, so kickoff did not stop", "Committing the unfinished prototype", `"Kickoff: prototype in progress"`)
	if !strings.Contains(v.Notes, "Kickoff: prototype in progress") || strings.Contains(v.Notes, "agent finished") {
		t.Errorf("the page at the end: %q", v.Notes)
	}
}

func TestARefusedApprovalIsAnErrorOfItsStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	write(t, p.root, ".git/info/exclude", "use-cases.md\n")
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	v := b.until(statusFailed, kickoff.PhaseDiagram)
	inOrder(t, history(t, v, kickoff.PhaseDiagram), "agent finished.", "ERROR use-case-diagram is not approved: git ignores docs/use-cases/use-cases.md")
	if strings.Contains(history(t, v, kickoff.PhasePrototype), "ERROR") {
		t.Error("the prototype has the error of the diagram")
	}
}

// git status does not list an ignored file, so the page says it at the end.
func TestTheEndNamesFilesACommitWouldMiss(t *testing.T) {
	p := describedProject(t)
	p.opts.NoCommit = true
	write(t, p.root, ".git/info/exclude", "use-cases.md\n")
	b := p.open()
	b.toDiagram()
	b.mustAnswer(answerApprove, "")
	v := b.until(statusDone, "")
	if !strings.Contains(v.Notes, "git ignores docs/use-cases/use-cases.md") || strings.Contains(strings.Join(v.Files, ","), "use-cases.md") {
		t.Errorf("files %v, notes %q", v.Files, v.Notes)
	}
}

// The step before the failed one was approved: it does not stay "running".
func TestAFailureLeavesNoOtherStepRunning(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusFailed, kickoff.PhaseDiagram); stepStatuses(v) != "done done done failed" {
		t.Errorf("failed: %s", stepStatuses(v))
	}
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); stepStatuses(v) != "done done done waiting" {
		t.Errorf("stopped: %s", stepStatuses(v))
	}
	if err := b.ended(); err == nil || !strings.Contains(err.Error(), "no network") {
		t.Errorf("ended with %v", err)
	}
}

func TestAFailedStartAgainLeavesNoOtherStepRunning(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	prototype, moved := filepath.Join(p.root, "docs", "prototype"), filepath.Join(t.TempDir(), "prototype")
	if err := os.Rename(prototype, moved); err != nil {
		t.Fatal(err)
	}
	link(t, moved, prototype)
	b.mustAnswer(answerOver, "")
	v := b.until(statusFailed, kickoff.PhasePrototype)
	if !strings.Contains(v.Error, "is a link") || stepStatuses(v) != "done done failed todo" {
		t.Errorf("failed: %s, %s", stepStatuses(v), v.Error)
	}
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); stepStatuses(v) != "done done waiting todo" {
		t.Errorf("stopped: %s", stepStatuses(v))
	}
}

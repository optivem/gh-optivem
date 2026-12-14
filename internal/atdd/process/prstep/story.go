package prstep

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// A story's stages (optivem/gh-optivem#392, #393, #397): the story's tests
// and code go to trunk, never through a PR; the stage follows the ticket's
// status (actions.storyStage), so any machine resumes it.

// Story stages, as story-stage stamps them.
const (
	// StageTests: the test side is to be written, or fixed (sent back).
	StageTests = "tests"
	// StageCode: the tests are approved; the system side is to be written.
	StageCode = "code"
	// StageDone: Development Done or later, nothing left for a run.
	StageDone = "done"
)

// CIResult is how CI ended on a commit (optivem/gh-optivem#346, #393).
type CIResult struct {
	// Green: every run passed (or was skipped).
	Green bool
	// Runs counts the CI runs on the commit; Failed names the ones that did
	// not pass, as "<workflow> (<conclusion>)" text.
	Runs   int
	Failed []string
	// Workflows is each run on the commit with its workflow name and
	// conclusion apart (optivem/gh-optivem#363); FailedWorkflows names the
	// workflows of the runs in Failed, without the conclusion.
	Workflows       []CIRun
	FailedWorkflows []string
	// Commit is the commit CI was read on.
	Commit string
}

// CIRun is one CI run on a commit: its workflow name and how it ended.
type CIRun struct {
	ID         int64
	Workflow   string
	Conclusion string
}

// FailedRuns is the runs that did not pass (optivem/gh-optivem#361): their
// ids read the failed logs for the fixer.
func (r CIResult) FailedRuns() []CIRun {
	var failed []CIRun
	for _, run := range r.Workflows {
		switch strings.ToLower(run.Conclusion) {
		case "success", "skipped", "neutral":
		default:
			failed = append(failed, run)
		}
	}
	return failed
}

// ciPoll is the pause between polls for a CI run to start on a commit:
// GitHub queues workflow runs a little after the push.
const ciPoll = 10 * time.Second

// FailedLog reads the failed steps' log of CI run id (gh run view
// --log-failed, optivem/gh-optivem#361), unmasked and whole: the caller masks
// and bounds it before it goes into a prompt.
func (h GhHost) FailedLog(id int64) (string, error) {
	out, err := h.run("run", "view", strconv.FormatInt(id, 10), "--log-failed")
	if err != nil {
		return "", fmt.Errorf("read the failed log of CI run %d: %w", id, err)
	}
	return string(out), nil
}

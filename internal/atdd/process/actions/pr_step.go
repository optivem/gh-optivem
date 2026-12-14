package actions

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// ActionOpenReviewPR is the PR step's action name (optivem/gh-optivem#299): a
// `service-task` node with `action: open-review-pr` inside a resumable unit
// commits the unit's work on a short-lived branch, pushes it and opens a PR,
// then ends the run as "waiting for review" (no prompt). A later run that
// reaches it again goes on once the PR is merged, keeps waiting while it is
// open, and labels the ticket `human` when it was closed unmerged.
//
// Params (from the calling sub-flow's `params:`):
//
//   - pr-title (required), pr-body, pr-label: the PR to open;
//   - message: the commit message (pr-title when empty);
//   - pr-base: the PR's base branch (the current branch when empty);
//   - pr-branch: the review branch (e.g. characterize's named tests
//     branch); derived from the unit id when empty. With it the step needs
//     no resumable unit.
//
// A story never opens a PR (optivem/gh-optivem#392, #393, #397): its tests
// and code go to trunk. The step stays for characterize and the diagram
// regeneration.
const ActionOpenReviewPR = "open-review-pr"

// Param names of the open-review-pr action.
const (
	ParamPRTitle  = "pr-title"
	ParamPRBody   = "pr-body"
	ParamPRLabel  = "pr-label"
	ParamPRBase   = "pr-base"
	ParamPRBranch = "pr-branch"
)

// CtxKeyReviewPR holds the merged review PR's URL once the step goes on.
const CtxKeyReviewPR = "review-pr-url"

// reviewStep builds the PR step over the action's git and gh runners.
func (a actions) reviewStep() prstep.Step {
	return prstep.Step{
		Repo: prstep.GitRepo{Git: a.deps.Git, Dir: a.deps.RepoPath},
		Host: prstep.GhHost{Gh: a.deps.Gh, Dir: a.deps.RepoPath},
		Logf: func(format string, args ...any) {
			fmt.Fprintf(a.deps.Out.Phase, format+"\n", args...)
		},
	}
}

// ReviewProbe returns the engine's review probe over deps' git and gh runners,
// for a driver that wires statemachine.ResumeConfig.Review.
func ReviewProbe(deps Deps) statemachine.ReviewProbe {
	return actions{deps: deps.withDefaults()}.reviewStep()
}

func (a actions) openReviewPR(ctx *statemachine.Context) statemachine.Outcome {
	branch := strings.TrimSpace(ctx.Params[ParamPRBranch])
	if ctx.Unit == "" && branch == "" {
		return statemachine.Outcome{Err: fmt.Errorf("%s: must run inside a resumable unit (its unit id names the review branch) or name its pr-branch", ActionOpenReviewPR)}
	}
	trailers, err := a.commitTrailers(ctx)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionOpenReviewPR, err)}
	}
	req := prstep.Request{
		Ticket:   ctx.GetString("ticket-id"),
		Issue:    ctx.GetString(CtxKeyUseCaseIssue),
		Unit:     ctx.Unit,
		Branch:   branch,
		Base:     strings.TrimSpace(ctx.Params[ParamPRBase]),
		Title:    ctx.Params[ParamPRTitle],
		Body:     ctx.Params[ParamPRBody],
		Label:    strings.TrimSpace(ctx.Params[ParamPRLabel]),
		Message:  ctx.Params["message"],
		Trailers: trailers,
	}
	res, err := a.reviewStep().Run(req)
	if err != nil {
		var waiting *statemachine.WaitingForReviewError
		if errors.As(err, &waiting) {
			// A characterize use case's PR waits for a person: its ticket
			// shows it (optivem/gh-optivem#312). A failed move stops the run
			// loudly; the PR is open, so the next run resumes at the wait.
			if serr := a.setUseCaseStatus(ctx, tracker.StatusTestsInReview); serr != nil {
				return statemachine.Outcome{Err: fmt.Errorf("%s: the PR waits for review, but its ticket could not be set to In review: %w", ActionOpenReviewPR, serr)}
			}
		}
		return statemachine.Outcome{Err: err}
	}
	if res.PR != "" {
		ctx.Set(CtxKeyReviewPR, res.PR)
	}
	return statemachine.Outcome{}
}

// ActionStoryStage is the story-stage service task (optivem/gh-optivem#318):
// at the start of change-system-behavior it asks where a story stands and
// stamps CtxKeyStoryStage. The test side follows the ticket's status
// (optivem/gh-optivem#392, testSideStage): Ready writes the tests, Tests In
// Progress with a Story tests comment fixes them (sent back), Tests In Review
// ends the run waiting for test review. From Tests Approved on, the code side
// follows the status too (optivem/gh-optivem#393, codeSideStage):
//
//   - tests: write the test side (or fix it: sent back on the ticket);
//   - code: Tests Approved, trunk (which holds the approved tests) is brought
//     in and the system side is written on it, then pushed to trunk;
//     test-names is re-derived from the tests disabled for the story
//     (package disabledtests, by the exact reason string), since the test
//     side ran in an earlier run;
//   - done: Development Done or later, nothing to do;
//   - none: not a story.
//
// Code In Progress stops the run (tracker.ErrClaimLost): another run holds
// the code side.
const ActionStoryStage = "story-stage"

// CtxKeyStoryStage is the story-stage binding.
const CtxKeyStoryStage = "story-stage"

// CtxKeyStoryFixRun is true when story-stage found the story's tests sent
// back (optivem/gh-optivem#392): a fix run, picked up by a comment instead of
// a claim (move-to-in-progress, optivem/gh-optivem#390).
const CtxKeyStoryFixRun = "story-fix-run"

func (a actions) storyStage(ctx *statemachine.Context) statemachine.Outcome {
	if ctx.GetString("ticket-kind") != "story" {
		ctx.Set(CtxKeyStoryStage, "none")
		return statemachine.Outcome{}
	}
	ticket := ctx.GetString("ticket-id")
	// One retry per gate, then a person (optivem/gh-optivem#322): the
	// story's fix loops cap at one fix pass (max-visits-state), and a gate
	// that fails its retry hands this ticket to hand-to-human, which labels
	// it `human` and ends the story's run cleanly. Bugs and tasks keep
	// their caps and halt as before.
	ctx.Set(CtxKeyFixRetries, 1)
	human := strings.TrimSpace(ctx.GetString("issue-url"))
	if human == "" {
		human = ticket
	}
	ctx.Set(CtxKeyHumanTicket, human)
	// The test side follows the ticket's status (optivem/gh-optivem#392):
	// the tests go to trunk and are reviewed on the ticket, not in a PR.
	status, err := a.storyTicketStatus(ctx)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionStoryStage, err)}
	}
	if done, err := a.testSideStage(ctx, status); done {
		return statemachine.Outcome{Err: err}
	}
	// Tests Approved and on: the code side, on trunk (optivem/gh-optivem#393).
	return a.codeSideStage(ctx, ticket, status)
}

// CtxKeyFixRetries is the fix-pass cap the shared fix loops read through
// max-visits-state (characterize presets it; a story sets it in story-stage).
const CtxKeyFixRetries = "fix-retries"

// State keys of a story's red commit stage (optivem/gh-optivem#393), stamped
// by wait-commit-stage: the failed runs as text (also a hand-off's failure
// when no local output exists), and the failed runs as "<id>\t<workflow>"
// lines whose failed logs the fix reads (optivem/gh-optivem#361).
const (
	CtxKeyTrunkCIFailure = "trunk-ci-failure"
	CtxKeyTrunkCIRuns    = "trunk-ci-runs"
)

// trunkCIRuns renders failed runs as CtxKeyTrunkCIRuns lines.
func trunkCIRuns(runs []prstep.CIRun) string {
	lines := make([]string, 0, len(runs))
	for _, r := range runs {
		lines = append(lines, strconv.FormatInt(r.ID, 10)+"\t"+r.Workflow)
	}
	return strings.Join(lines, "\n")
}

// trunkCIFailedLogs is the masked, bounded failed-log tail of each failed
// trunk CI run in CtxKeyTrunkCIRuns (optivem/gh-optivem#361), masked like a
// hand-off's failure text and capped at handoffFailureMaxLines. A run whose
// log cannot be read is left out: the reason still names it.
func (a actions) trunkCIFailedLogs(ctx *statemachine.Context) string {
	var b strings.Builder
	host := prstep.GhHost{Gh: a.deps.Gh, Dir: a.deps.RepoPath}
	for _, line := range strings.Split(strings.TrimSpace(ctx.GetString(CtxKeyTrunkCIRuns)), "\n") {
		idText, workflow, _ := strings.Cut(line, "\t")
		id, err := strconv.ParseInt(strings.TrimSpace(idText), 10, 64)
		if err != nil || id == 0 {
			continue
		}
		log, err := host.FailedLog(id)
		if err != nil {
			fmt.Fprintf(a.deps.Out.Phase, "Could not read the failed log of trunk CI run %d (%v); the CI fixer gets the run names only.\n", id, err)
			continue
		}
		if log = strings.TrimSpace(log); log == "" {
			continue
		}
		fmt.Fprintf(&b, "\n\nThe failed log of trunk CI run %d (%s), last lines:\n\n%s", id, workflow, maskFailure(log))
	}
	return b.String()
}

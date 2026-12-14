package actions

import (
	"context"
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
//   - pr-branch: the review branch (e.g. a story's story/<issue>-tests,
//     optivem/gh-optivem#317); derived from the unit id when empty. With it
//     the step needs no resumable unit.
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
			// A story's PR exists now (opened, or still open after a fix
			// run): only then is the story In review for its side
			// (optivem/gh-optivem#351). A PR that failed to open never
			// gets here, so the ticket stays In progress. A failed move
			// stops the run loudly; the next run resumes at the wait.
			if ctx.GetString("ticket-kind") == "story" {
				if serr := a.setStoryInReview(ctx, req.Label); serr != nil {
					return statemachine.Outcome{Err: fmt.Errorf("%s: pull request %s waits for review, but the story could not be set to In review: %w", ActionOpenReviewPR, waiting.PR, serr)}
				}
			}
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
// ends the run waiting for test review. From Tests Approved on, trunk is
// brought in and the code side's PRs are read (prstep.Step.CodeStage):
//
//   - tests: write the test side (or fix it: sent back on the ticket);
//   - code: the tests are approved, write the system side on
//     story/<issue>-code (or fix it); test-names is re-derived from the
//     tests disabled for the story (package disabledtests, by the exact
//     reason string), since the test side ran in an earlier run;
//   - ci-fix: the code PR is merged but trunk CI is red on its merge
//     commit: the story's one fix attempt (optivem/gh-optivem#322);
//   - done: the code PR (or the CI fix PR) is merged, trunk CI read;
//   - none: not a story.
//
// A fix run's review comments go to State `feedback`, which the redone agents
// render as ${feedback-section}. An open PR with no new comment ends the run
// waiting for review; a PR closed unmerged labels the ticket `human`.
const ActionStoryStage = "story-stage"

// CtxKeyStoryStage is the story-stage binding.
const CtxKeyStoryStage = "story-stage"

// CtxKeyStoryFixRun is true when story-stage found review comments on the
// side's open PR: a fix run, which does not claim the story
// (move-to-in-progress, optivem/gh-optivem#390).
const CtxKeyStoryFixRun = "story-fix-run"

// CtxKeyTrunkCIGreen holds whether CI on the code PR's merge commit is green,
// stamped by story-stage once the code PR is merged (optivem/gh-optivem#346)
// and read by move-after-merge.
const CtxKeyTrunkCIGreen = "trunk-ci-green"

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
	// Tests Approved and on: the code side, still over its PRs (until
	// optivem/gh-optivem#393), from trunk, which holds the approved tests.
	st, err := a.reviewStep().CodeStage(ticket)
	if err != nil {
		var waiting *statemachine.WaitingForReviewError
		if errors.As(err, &waiting) {
			// A story PR still waiting for review keeps the ticket with the
			// person: its In review status is set again.
			if serr := a.restoreInReview(ctx, waiting.Unit); serr != nil {
				return statemachine.Outcome{Err: errors.Join(err, serr)}
			}
		}
		return statemachine.Outcome{Err: err}
	}
	ctx.Set(CtxKeyStoryStage, st.Stage)
	ctx.Set(CtxKeyStoryFixRun, len(st.Feedback) > 0)
	if st.TrunkCI != nil {
		ctx.Set(CtxKeyTrunkCIGreen, st.TrunkCI.Green)
		if !st.TrunkCI.Green {
			// The trunk context the CI fix and the hand-off carry: the
			// runs that failed on trunk after the merge, and the commit
			// they failed on (prepare-ci-fix diffs it).
			ctx.Set(CtxKeyTrunkCIFailure, trunkCIFailure(st))
			ctx.Set(CtxKeyTrunkCICommit, st.TrunkCI.Commit)
			ctx.Set(CtxKeyTrunkCIRuns, trunkCIRuns(st.TrunkCI.FailedRuns()))
		}
	}
	if len(st.Feedback) > 0 {
		ctx.Set("feedback", "Review comments on the story's PR ("+st.Branch+") to address:\n\n- "+strings.Join(st.Feedback, "\n- "))
	}
	if st.Stage == prstep.StageCode {
		names, err := a.storyDisabledTestNames(ticket)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionStoryStage, err)}
		}
		if len(names) > 0 {
			ctx.Set("test-names", names)
		}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Story #%s: %s stage%s.\n", strings.TrimPrefix(ticket, "#"), st.Stage, map[bool]string{true: " (fix run: review comments)", false: ""}[len(st.Feedback) > 0])
	return statemachine.Outcome{}
}

// CtxKeyFixRetries is the fix-pass cap the shared fix loops read through
// max-visits-state (characterize presets it; a story sets it in story-stage).
const CtxKeyFixRetries = "fix-retries"

// trunkCIFailure says which CI runs are red on trunk after the story's merge.
func trunkCIFailure(st prstep.StoryStatus) string {
	what := "the merge commit of the story's code PR"
	if st.CIFixSpent {
		what = "the merge commit of the story's CI fix PR (its one fix attempt)"
	}
	failed := "(no failed run named)"
	if len(st.TrunkCI.Failed) > 0 {
		failed = strings.Join(st.TrunkCI.Failed, ", ")
	}
	return fmt.Sprintf("Trunk CI is red on %s: %s.", what, failed)
}

// State keys of a story's red trunk (optivem/gh-optivem#322), stamped by
// story-stage: the failed trunk runs (also a hand-off's failure when no
// local output exists), the commit CI was red on, and the failed runs as
// "<id>\t<workflow>" lines (optivem/gh-optivem#361: prepare-ci-fix reads
// their failed logs).
const (
	CtxKeyTrunkCIFailure = "trunk-ci-failure"
	CtxKeyTrunkCICommit  = "trunk-ci-commit"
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

// ActionPrepareCIFix gives the story's one trunk CI fix its reason
// (optivem/gh-optivem#322). It runs after the acceptance suite reproduced the
// red trunk locally on story/<issue>-ci-fix: verify_failure_output becomes
// the trunk context (a regression on the default branch after the story's
// merge, the failed trunk runs) followed by the real local failure, and
// phase-changed-files the merged change's files (the red commit's diff), so
// the fixer can tie the failure to a line of that diff.
const ActionPrepareCIFix = "prepare-ci-fix"

func (a actions) prepareCIFix(ctx *statemachine.Context) statemachine.Outcome {
	local := strings.TrimSpace(ctx.GetString("verify_failure_output"))
	if local == "" {
		return statemachine.Outcome{Err: fmt.Errorf("%s: no local failure output: the acceptance suite must reproduce the red trunk first", ActionPrepareCIFix)}
	}
	var b strings.Builder
	b.WriteString("Trunk CI went red after this story's change was merged: a regression on the default branch, introduced by the merged change listed under changed files, not a test the story is still writing. ")
	b.WriteString(ctx.GetString(CtxKeyTrunkCIFailure))
	if commit := strings.TrimSpace(ctx.GetString(CtxKeyTrunkCICommit)); commit != "" {
		out, err := a.gitIn(a.deps.RepoPath, "diff", "--name-only", commit+"^1", commit)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: list the files of the merged change %s: %w (%s)", ActionPrepareCIFix, commit, err, strings.TrimSpace(string(out)))}
		}
		if files := strings.TrimSpace(string(out)); files != "" {
			ctx.Set("phase-changed-files", files)
		}
		fmt.Fprintf(&b, " The merged change is commit %s; its files are the changed files.", commit)
	}
	b.WriteString(a.trunkCIFailedLogs(ctx))
	b.WriteString("\n\nThe same failure, reproduced locally by the acceptance suite on the CI fix branch:\n\n")
	b.WriteString(local)
	ctx.Set("verify_failure_output", b.String())
	fmt.Fprintln(a.deps.Out.Phase, "Trunk CI's red reproduced locally; the CI fixer gets the local failure and the merged change.")
	return statemachine.Outcome{}
}

// restoreInReview sets the story back to In review for the side whose PR
// (on branch) waits for review (optivem/gh-optivem#346).
func (a actions) restoreInReview(ctx *statemachine.Context, branch string) error {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" || a.deps.Tracker == nil {
		return nil
	}
	side := prstep.StoryTests
	if strings.HasSuffix(branch, "-"+prstep.StoryCode) || strings.HasSuffix(branch, "-"+prstep.StoryCIFix) {
		side = prstep.StoryCode
	}
	status, err := inReviewStatus(side)
	if err != nil {
		return err
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, status); err != nil {
		return fmt.Errorf("%s: %w", ActionStoryStage, err)
	}
	fmt.Fprintf(a.deps.Out.Phase, "Moved card back to %s.\n", status)
	return nil
}

package actions

import (
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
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
		Host: prstep.GhHost{Gh: a.deps.Gh},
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
		return statemachine.Outcome{Err: err}
	}
	if res.PR != "" {
		ctx.Set(CtxKeyReviewPR, res.PR)
	}
	return statemachine.Outcome{}
}

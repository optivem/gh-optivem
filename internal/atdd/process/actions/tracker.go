package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// CtxKeyIssueHandle is the state key carrying the picked issue's tracker handle,
// read by every MARK_* state-transition action.
const CtxKeyIssueHandle = "issue-handle"

// ---------------------------------------------------------------------------
// State-transition actions (MARK_* service tasks)
// ---------------------------------------------------------------------------

// moveToInRefinement flips the picked issue's status to "In refinement"
// via Tracker.SetStatus. Wired to the MARK_IN_REFINEMENT node at the
// start of refine-ticket.
func (a actions) moveToInRefinement(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-refinement: issue-handle not in Context")}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, "In refinement"); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-refinement: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Moved card to In refinement.")
	return statemachine.Outcome{}
}

// moveToReady flips the picked issue's status to "Ready" via
// Tracker.SetStatus. Wired to the MARK_READY node at the end of
// refine-ticket.
func (a actions) moveToReady(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-ready: issue-handle not in Context")}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, "Ready"); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-ready: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Moved card to Ready.")
	return statemachine.Outcome{}
}

// moveToInProgress sets the picked issue's status to "In progress" via
// Tracker.SetStatus. Reads issue-handle from Context — populated by the
// driver's issue-lookup path (preResolveIssue).
func (a actions) moveToInProgress(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: issue-handle not in Context (requires explicit pre-resolution)")}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, "In progress"); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Moved card to In progress.")
	return statemachine.Outcome{}
}

// moveToInAcceptance sets the item status to "In acceptance" via
// Tracker.SetStatus. Errors out hard on failure — a missing Status
// option or a permission failure on edit is a misconfiguration the
// operator must fix before re-running.
func (a actions) moveToInAcceptance(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-acceptance: issue-handle not in Context")}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, "In acceptance"); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-acceptance: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Moved card to In acceptance.")
	return statemachine.Outcome{}
}

// parseTicket runs the deterministic markdown parser against the picked
// issue's body and stashes the canonical sections into Context state
// under kebab-cased keys (description, acceptance-criteria,
// steps-to-reproduce, checklist, plus the External System Contract Criteria
// triple: ticket-has-escc, escc-systems, external-system-contract-criteria).
// YAML placeholders consume these
// directly via ExpandParams's state-fallback path; agent prompt bodies
// consume them via the renderer's struct→params translation in
// clauderun.go, which exposes them under the matching kebab-cased
// placeholders (${acceptance-criteria}, ${checklist}).
//
// Wired in implement-ticket between MARK_IN_PROGRESS and GATE_TICKET_KIND
// — runs once per ticket, before the branch routes to the cycle. It reads the
// raw body via Tracker.ReadBody and hands it to intake.Parse, which both
// extracts the sections and enforces the closed-section contract: only the
// canonical headings, no unknown headings, no stray content, plus the
// shape rules (AC XOR Checklist, Checklist-is-a-list, AC/ESCC Gherkin syntax).
// The raw body (not a pre-split section map) is required because the whitelist
// and stray-content checks have nothing to inspect once the body is split.
//
// The parser is ticket-kind-agnostic (Decision 2 in plan 20260526-1300): the
// whitelist is the union across all kinds, and the load-bearing placeholder
// check in clauderun.go enforces per-kind required sections at dispatch time.
// That lets one PARSE_TICKET node serve all six branches off GATE_TICKET_KIND.
func (a actions) parseTicket(ctx *statemachine.Context) statemachine.Outcome {
	issue, err := issueFromContext(ctx)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("parse-ticket: %w", err)}
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("parse-ticket: read body: %w", err)}
	}
	r, err := intake.Parse(body)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("parse-ticket: %w", err)}
	}
	ctx.Set("description", r.Description.Body)
	ctx.Set("acceptance-criteria", r.AcceptanceCriteria.Body)
	ctx.Set("steps-to-reproduce", r.StepsToReproduce.Body)
	ctx.Set("checklist", r.Checklist.Body)
	// External System Contract Criteria (optional). `ticket-has-escc` is the
	// routing signal the contract/stub room reads to open regardless of the
	// file-change-derived `external-driver-port-changed` cascade;
	// `escc-systems` feeds validate-external-systems-registered; the verbatim
	// body flows to the contract-test writers via ${external-system-contract-
	// criteria}. parse-ticket stays dumb — it reads only presence + names.
	stampESCC(ctx, r.ExternalSystemContractCriteria)
	return statemachine.Outcome{}
}

// stampESCC writes the External System Contract Criteria triple
// (ticket-has-escc, escc-systems, external-system-contract-criteria) the
// contract/stub room reads. Shared by parse-ticket (from the ticket body) and
// select-next-use-case (from the use case's criteria file), so both feed the
// downstream ESCC consumers identically.
func stampESCC(ctx *statemachine.Context, escc intake.ESCCResult) {
	ctx.Set("ticket-has-escc", escc.Found)
	ctx.Set("escc-systems", escc.Systems)
	ctx.Set("external-system-contract-criteria", escc.Body)
}

// issueFromContext builds a tracker.Issue from the conventional Context
// keys preResolveIssue writes (issue-num, issue-url, issue-title,
// issue-handle). issue-url is the addressable form every Tracker call
// site needs; callers that don't seed it get a clear error rather than
// a downstream parse failure.
func issueFromContext(ctx *statemachine.Context) (tracker.Issue, error) {
	url := ctx.GetString("issue-url")
	if url == "" {
		return tracker.Issue{}, fmt.Errorf("issue-url not in Context")
	}
	return tracker.Issue{
		ID:     ctx.GetString("issue-num"),
		Title:  ctx.GetString("issue-title"),
		URL:    url,
		Handle: ctx.GetString(CtxKeyIssueHandle),
	}, nil
}

// ---------------------------------------------------------------------------
// Cover-legacy blocker (optivem/gh-optivem#298)
// ---------------------------------------------------------------------------

// coverLegacySubtype is the `subtype:` label of a cover-legacy Task: the value
// GATE_TASK_SUBTYPE dispatches to cover-system-behavior (the docs call the
// ticket `task/cover-legacy`).
const coverLegacySubtype = "legacy-coverage"

// ghIssue is the slice of a GitHub REST issue the cover-legacy steps read.
type ghIssue struct {
	ID          int64           `json:"id"`
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	PullRequest json.RawMessage `json:"pull_request"`
}

// splitIssueHandle splits a github tracker handle ("owner/repo#N") into the
// repo ("owner/repo") and the issue number.
func splitIssueHandle(handle string) (repo, num string, err error) {
	repo, num, ok := strings.Cut(handle, "#")
	if !ok || strings.Count(repo, "/") != 1 || num == "" {
		return "", "", fmt.Errorf("issue handle %q is not a GitHub owner/repo#N", handle)
	}
	return repo, num, nil
}

// ensureCoverLegacyBlocker finds the open cover-legacy Task for useCase in the
// story's repo (a `subtype:legacy-coverage` issue naming the use case), or
// files one, and links it as blocking the story. A link already there is left
// alone, so a re-run files and links nothing new. It returns the Task's ref
// (#N) and whether it was filed now.
func (a actions) ensureCoverLegacyBlocker(storyHandle, useCase string) (ref string, filed bool, err error) {
	ctx := context.Background()
	repo, story, err := splitIssueHandle(storyHandle)
	if err != nil {
		return "", false, err
	}
	out, err := a.deps.Gh.Run(ctx, "api", fmt.Sprintf("repos/%s/issues?state=open&labels=subtype:%s&per_page=100", repo, coverLegacySubtype))
	if err != nil {
		return "", false, fmt.Errorf("list the open cover-legacy tasks of %s: %w", repo, err)
	}
	var open []ghIssue
	if err := json.Unmarshal(out, &open); err != nil {
		return "", false, fmt.Errorf("parse the open cover-legacy tasks of %s: %w", repo, err)
	}
	mentions := useCaseMentionRE(useCase)
	var task *ghIssue
	for i := range open {
		if len(open[i].PullRequest) == 0 && (mentions.MatchString(open[i].Title) || mentions.MatchString(open[i].Body)) {
			task = &open[i]
			break
		}
	}
	if task == nil {
		out, err := a.deps.Gh.Run(ctx, "api", "-X", "POST", "repos/"+repo+"/issues",
			"-f", "title=Cover "+useCase+" with acceptance tests",
			"-f", "body="+coverLegacyBody(useCase, "#"+story),
			"-f", "type=Task",
			"-f", "labels[]=subtype:"+coverLegacySubtype)
		if err != nil {
			return "", false, fmt.Errorf("file a cover-legacy task for %s in %s: %w", useCase, repo, err)
		}
		task = &ghIssue{}
		if err := json.Unmarshal(out, task); err != nil {
			return "", false, fmt.Errorf("parse the filed cover-legacy task: %w", err)
		}
		filed = true
	}
	ref = fmt.Sprintf("#%d", task.Number)
	out, err = a.deps.Gh.Run(ctx, "api", fmt.Sprintf("repos/%s/issues/%s/dependencies/blocked_by", repo, story))
	if err != nil {
		return ref, filed, fmt.Errorf("read what blocks %s#%s: %w", repo, story, err)
	}
	var blockers []ghIssue
	if err := json.Unmarshal(out, &blockers); err != nil {
		return ref, filed, fmt.Errorf("parse what blocks %s#%s: %w", repo, story, err)
	}
	for _, b := range blockers {
		if b.Number == task.Number {
			return ref, filed, nil
		}
	}
	if _, err := a.deps.Gh.Run(ctx, "api", "-X", "POST", fmt.Sprintf("repos/%s/issues/%s/dependencies/blocked_by", repo, story),
		"-F", fmt.Sprintf("issue_id=%d", task.ID)); err != nil {
		return ref, filed, fmt.Errorf("link %s as blocking %s#%s: %w", ref, repo, story, err)
	}
	return ref, filed, nil
}

// coverLegacyBody is the body of a filed cover-legacy Task: a Description
// only, so it passes intake's closed-section contract.
func coverLegacyBody(useCase, storyRef string) string {
	return "## Description\n\nUse case " + useCase + " has no acceptance tests yet. Write acceptance tests that pin how the system behaves today, use case " +
		useCase + " only, without changing the system code, so story " + storyRef + " changes a use case whose behaviour is pinned.\n"
}

// useCaseMentionRE matches useCase (UC-NNN) as a whole id: UC-012 and its
// criteria UC-012.3, never UC-0123.
func useCaseMentionRE(useCase string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9])` + regexp.QuoteMeta(useCase) + `($|[^0-9])`)
}

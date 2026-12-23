package actions

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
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

// moveToInRefinement claims the picked issue for refinement: Tracker.Claim
// moves it Selected -> Business Needs In Preparation, failing when it is no
// longer Selected (another run claimed it, optivem/gh-optivem#390). Wired to the
// MARK_IN_REFINEMENT node at the start of prepare-business-needs, before any agent
// work, so a lost claim stops the run with the ticket unchanged.
func (a actions) moveToInRefinement(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-refinement: issue-handle not in Context")}
	}
	if err := a.guardRegression(handle, tracker.StatusSelected); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-refinement: %w", err)}
	}
	if err := a.deps.Tracker.Claim(context.Background(), handle, tracker.StatusSelected, tracker.StatusBusinessNeedsInPreparation); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-refinement: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Claimed the card: moved it from "+tracker.StatusSelected+" to "+tracker.StatusBusinessNeedsInPreparation+".")
	return statemachine.Outcome{}
}

// heldMoves are the moves of the refine-ticket processes, by service task: a
// claim takes a story from a queue, and from the status that holds it, it goes
// on to the next queue or back to the one it came from.
var heldMoves = map[string]struct{ from, to string }{
	"mark-business-needs-prepared": {tracker.StatusBusinessNeedsInPreparation, tracker.StatusBusinessNeedsPrepared},
	"return-to-selected":           {tracker.StatusBusinessNeedsInPreparation, tracker.StatusSelected},

	"claim-business-needs-discovery":    {tracker.StatusBusinessNeedsPrepared, tracker.StatusBusinessNeedsInDiscovery},
	"mark-business-needs-discovered":    {tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsDiscovered},
	"return-to-business-needs-prepared": {tracker.StatusBusinessNeedsInDiscovery, tracker.StatusBusinessNeedsPrepared},

	"claim-acceptance-criteria":           {tracker.StatusBusinessNeedsDiscovered, tracker.StatusAcceptanceCriteriaInProgress},
	"mark-acceptance-criteria-drafted":    {tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusAcceptanceCriteriaDrafted},
	"return-to-business-needs-discovered": {tracker.StatusAcceptanceCriteriaInProgress, tracker.StatusBusinessNeedsDiscovered},
}

// moveHeld returns the service task step that moves the ticket from from to to. It moves only a ticket that still stands at from,
// so a move a person made meanwhile is never undone.
func (a actions) moveHeld(step, from, to string) statemachine.NodeFn {
	return func(ctx *statemachine.Context) statemachine.Outcome {
		handle := ctx.GetString(CtxKeyIssueHandle)
		if handle == "" {
			return statemachine.Outcome{Err: fmt.Errorf("%s: issue-handle not in Context", step)}
		}
		if err := a.deps.Tracker.Claim(context.Background(), handle, from, to); err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", step, err)}
		}
		fmt.Fprintf(a.deps.Out.Phase, "Moved the card from %s to %s.\n", from, to)
		return statemachine.Outcome{}
	}
}

// moveToReady flips the picked issue's status to "Ready" via
// Tracker.SetStatus. No node uses it until the acceptance
// criteria review is in the flow (optivem/gh-optivem#593).
func (a actions) moveToReady(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-ready: issue-handle not in Context")}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, tracker.StatusReady); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-ready: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Moved card to Ready.")
	return statemachine.Outcome{}
}

// moveToInProgress marks the picked issue in progress, claiming it where the
// side is known (optivem/gh-optivem#390). It is wired to two nodes:
//
//   - implement-ticket's MARK_IN_PROGRESS, before story-stage: a bug or a task
//     is claimed Ready -> Tests In Progress; a story is left alone, its side
//     is not known yet.
//   - claim-story's MARK_STORY_TESTS_IN_PROGRESS, after story-stage: the
//     tests side claims Ready -> Tests In Progress, the code side Tests
//     Approved (or Design Approved) -> Code In Progress. A story whose tests were sent back
//     (Tests In Progress, optivem/gh-optivem#392) is picked up by a "Picked up
//     by" comment (claimSentBack).
//
// A lost claim (tracker.ErrClaimLost) stops the run before any agent work,
// with the ticket unchanged. Reads issue-handle from Context, populated by
// the driver's issue-lookup path (preResolveIssue).
func (a actions) moveToInProgress(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: issue-handle not in Context (requires explicit pre-resolution)")}
	}
	stage := ctx.GetString(CtxKeyStoryStage)
	if stage == "" || stage == "none" {
		story, err := a.isStory(ctx)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w", err)}
		}
		if story {
			fmt.Fprintln(a.deps.Out.Phase, "A story: its claim waits until its side is known.")
			return statemachine.Outcome{}
		}
		return a.claim(handle, tracker.StatusReady, tracker.StatusTestsInProgress)
	}
	fix, _ := ctx.Get(CtxKeyStoryFixRun).(bool)
	switch {
	case stage == prstep.StageTests && !fix:
		return a.claim(handle, tracker.StatusReady, tracker.StatusTestsInProgress)
	case stage == prstep.StageTests:
		// Sent back (optivem/gh-optivem#392): already Tests In
		// Progress, picked up by a comment instead of a move.
		return a.claimSentBack(ctx, handle)
	case stage == prstep.StageCode && !fix:
		from := tracker.StatusTestsApproved
		if approved, _ := ctx.Get(CtxKeyStoryDesignApproved).(bool); approved {
			from = tracker.StatusDesignApproved
		}
		return a.claim(handle, from, tracker.StatusCodeInProgress)
	}
	// The code side has no fix run of its own (optivem/gh-optivem#393, #397:
	// no code PR, no CI fix PR), and done has nothing to claim.
	return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: story stage %q (fix run %v) has nothing to claim", stage, fix)}
}

// claim moves the ticket from -> to with Tracker.Claim, failing (ticket
// unchanged) when it no longer stands at from.
func (a actions) claim(handle, from, to string) statemachine.Outcome {
	if err := a.guardRegression(handle, from); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w", err)}
	}
	if err := a.deps.Tracker.Claim(context.Background(), handle, from, to); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-progress: %w", err)}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Claimed the card: moved it from %s to %s.\n", from, to)
	return statemachine.Outcome{}
}

// guardRegression refuses a claim that starts new story work (from Backlog,
// Selected or Ready) while a regression bug is open (optivem/gh-optivem#395), before
// anything moves. The regression bug itself, sent-back stories and Tests
// Approved -> Code In Progress pass without a read. A tracker that cannot list
// regressions, or a failed read, is an error, never "none open".
func (a actions) guardRegression(handle, from string) error {
	if from != tracker.StatusBacklog && from != tracker.StatusSelected && from != tracker.StatusReady {
		return nil
	}
	open, err := tracker.OpenRegressions(context.Background(), a.deps.Tracker)
	if err != nil {
		return err
	}
	if tracker.BlocksNewWork(from, handle, open) {
		return tracker.RegressionBlockedError(open)
	}
	return nil
}

// isStory reports whether the picked ticket is a story: ticket-kind when it is
// already in Context, else the tracker's classification (a Feature is a story,
// as the ticket-kind binding reads it). A ticket with no type fails: whether
// to claim it cannot be told.
func (a actions) isStory(ctx *statemachine.Context) (bool, error) {
	if kind := ctx.GetString("ticket-kind"); kind != "" {
		return kind == "story", nil
	}
	issue, err := issueFromContext(ctx)
	if err != nil {
		return false, err
	}
	kind, confident, err := a.deps.Tracker.Classify(context.Background(), issue)
	if err != nil {
		return false, fmt.Errorf("classify the ticket: %w", err)
	}
	if !confident || kind == "" {
		return false, fmt.Errorf("issue %s has no ticket type (Feature, Bug or Task): set one and re-run", issue.ID)
	}
	kind = strings.ToLower(kind)
	return kind == "story" || kind == "feature", nil
}

// moveToInAcceptance sets the item status to In Acceptance via
// Tracker.SetStatus. Errors out hard on failure — a missing Status
// option or a permission failure on edit is a misconfiguration the
// operator must fix before re-running.
func (a actions) moveToInAcceptance(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-acceptance: issue-handle not in Context")}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, tracker.StatusInAcceptance); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("move-to-in-acceptance: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Moved card to "+tracker.StatusInAcceptance+".")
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
	tidy, err := a.tidyAcceptanceTestsLabelled(issue)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("parse-ticket: %w", err)}
	}
	ctx.Set(CtxKeyTidyAcceptanceTests, tidy)
	return statemachine.Outcome{}
}

// tidyAcceptanceTestsLabelled reports the `tidy-acceptance-tests` opt-in
// (optivem/gh-optivem#345): true only for a task/test-refactor ticket (exactly
// the subtype:test-refactor label) that carries the TidyAcceptanceTestsLabel
// label. A tracker without labels never opts in.
func (a actions) tidyAcceptanceTestsLabelled(issue tracker.Issue) (bool, error) {
	lr, ok := a.deps.Tracker.(tracker.LabelReader)
	if !ok {
		return false, nil
	}
	labels, err := lr.Labels(context.Background(), issue)
	if err != nil {
		return false, fmt.Errorf("read labels: %w", err)
	}
	if !slices.Contains(labels, TidyAcceptanceTestsLabel) {
		return false, nil
	}
	subs, err := a.deps.Tracker.Subtypes(context.Background(), issue)
	if err != nil {
		return false, fmt.Errorf("read subtype: %w", err)
	}
	return len(subs) == 1 && subs[0] == "test-refactor", nil
}

// stampESCC writes the External System Contract Criteria triple
// (ticket-has-escc, escc-systems, external-system-contract-criteria) the
// contract/stub room reads. Shared by parse-ticket (from the ticket body) and
// the use case stamp (stampUseCase, from the use case's criteria file), so both feed the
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

// ensureCoverLegacyBlocker finds the open cover-legacy Task for useCase next
// to the story (a `legacy-coverage` subtype ticket naming the use case), or
// files one, and links it as blocking the story, through the tracker, so it
// works with every backend. A link already there is left alone, so a re-run
// files and links nothing new. It returns the Task's ref (#N on GitHub, the
// file ID in markdown) and whether it was filed now.
func (a actions) ensureCoverLegacyBlocker(storyHandle, useCase string) (ref string, filed bool, err error) {
	if a.deps.Tracker == nil {
		return "", false, fmt.Errorf("no tracker configured; cannot file a cover-legacy task")
	}
	if storyHandle == "" {
		return "", false, fmt.Errorf("the story's issue handle is not in Context")
	}
	ctx := context.Background()
	task, filed, err := a.deps.Tracker.CreateIssue(ctx, storyHandle, tracker.NewIssue{
		Title:   "Cover " + useCase + " with acceptance tests",
		Body:    coverLegacyBody(useCase, "#"+storyID(storyHandle)),
		Kind:    "Task",
		Subtype: coverLegacySubtype,
		Key:     useCase,
	})
	if err != nil {
		return "", false, fmt.Errorf("file a cover-legacy task for %s: %w", useCase, err)
	}
	ref = task.ID
	if task.URL != "" {
		ref = "#" + task.ID
	}
	if err := a.deps.Tracker.LinkBlocker(ctx, storyHandle, task.Handle); err != nil {
		return ref, filed, fmt.Errorf("link %s as blocking the story: %w", ref, err)
	}
	return ref, filed, nil
}

// storyID is the story's number from a github handle ("owner/repo#N"), or the
// file ID from a markdown handle (its path).
func storyID(handle string) string {
	if _, num, ok := strings.Cut(handle, "#"); ok {
		return num
	}
	return strings.TrimSuffix(filepath.Base(handle), ".md")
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
	return tracker.MentionRE(useCase)
}

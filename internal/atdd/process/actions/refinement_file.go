package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// ctxKeyParsedConcepts holds the path of the ticket's working copy: the file
// the acceptance criteria preparer reads and writes as ${parsed-concepts}.
const ctxKeyParsedConcepts = "parsed_concepts"

const (
	// ctxKeyTicketCriteria is the ticket's Acceptance Criteria section as it
	// was when the working copy was taken: a ticket that differs from it was
	// changed by a person since.
	ctxKeyTicketCriteria = "refinement-ticket-criteria"
	// ctxKeyCriteriaNote is what the next round is told about criteria that
	// changed on the ticket (syncWorkingCopy), until it is in the feedback.
	ctxKeyCriteriaNote = "refinement-criteria-note"
	// ctxKeyConflicts holds the conflicts no round has reported as settled.
	ctxKeyConflicts = "refinement-conflicts"
)

// writeRefinementFile is refine-backlog-item's WRITE_REFINEMENT_FILE service
// task, before the first round: it writes the ticket's body to
// <run_dir>/parsed-concepts.md. The agent writes criteria there, never on the
// ticket; WRITE_AGREED_CRITERIA copies them over once the Three Amigos agree
// (optivem/gh-optivem#569).
func (a actions) writeRefinementFile(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("write-refinement-file: %w", err)}
	}
	dir := ctx.GetString("run_dir")
	if dir == "" {
		return fail(errors.New("run_dir not in Context"))
	}
	issue, err := issueFromContext(ctx)
	if err != nil {
		return fail(err)
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return fail(fmt.Errorf("read the ticket body: %w", err))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail(err)
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	path := filepath.Join(dir, "parsed-concepts.md")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return fail(err)
	}
	ctx.Set(ctxKeyParsedConcepts, path)
	ctx.Set(ctxKeyTicketCriteria, criteriaSection(body))
	return statemachine.Outcome{}
}

func criteriaSection(body string) string {
	return intake.ExtractSection(body, intake.SectionAcceptanceCriteria).Body
}

// readWorkingCopy returns the agent's copy of the ticket.
func readWorkingCopy(ctx *statemachine.Context) (string, error) {
	path := ctx.GetString(ctxKeyParsedConcepts)
	if path == "" {
		return "", errors.New("no refinement file in Context, so whether the acceptance criteria are written cannot be told")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read the acceptance criteria: %w", err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n"), nil
}

// syncWorkingCopy brings the working copy up to date with the ticket and
// reports whether a person changed the ticket's acceptance criteria since the
// copy was taken. The ticket's text then wins: it replaces the copy's, and a
// version the agent wrote goes into the next round's feedback, so neither is
// lost. Otherwise the copy keeps the agent's criteria.
func (a actions) syncWorkingCopy(ctx *statemachine.Context) (changed bool, err error) {
	copied, err := readWorkingCopy(ctx)
	if err != nil {
		return false, err
	}
	base, ok := ctx.Get(ctxKeyTicketCriteria).(string)
	if !ok {
		return false, errors.New("the ticket's acceptance criteria at the start are not in Context, so whether a person changed them cannot be told")
	}
	issue, err := issueFromContext(ctx)
	if err != nil {
		return false, err
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return false, fmt.Errorf("read the ticket body: %w", err)
	}
	fresh := strings.ReplaceAll(body, "\r\n", "\n")
	onTicket, agents := criteriaSection(fresh), criteriaSection(copied)
	changed = onTicket != base && onTicket != agents
	switch {
	case changed && agents != base:
		ctx.Set(ctxKeyCriteriaNote, "A person changed the acceptance criteria on the ticket while you wrote yours. The parsed-concepts file now holds the person's text: work from it. Your version, which is not on the ticket:\n\n"+agents)
	case !changed && agents != onTicket:
		fresh = intake.ReplaceSection(fresh, intake.SectionAcceptanceCriteria, agents)
	}
	if fresh != copied {
		if err := os.WriteFile(ctx.GetString(ctxKeyParsedConcepts), []byte(fresh), 0o644); err != nil {
			return false, err
		}
	}
	ctx.Set(ctxKeyTicketCriteria, onTicket)
	return changed, nil
}

// refinedCriteria returns the acceptance criteria in the working copy, "" when
// it holds no scenario. A copy that cannot be read is an error: whether there
// are criteria cannot be told.
func refinedCriteria(ctx *statemachine.Context) (string, error) {
	copied, err := readWorkingCopy(ctx)
	if err != nil {
		return "", err
	}
	criteria := criteriaSection(copied)
	for line := range strings.SplitSeq(criteria, "\n") {
		if scenarioRE.MatchString(line) {
			return criteria, nil
		}
	}
	return "", nil
}

// recordPreparation is refine-backlog-item's RECORD_PREPARATION service task,
// after each round: it puts the preparer's findings on the ticket (one comment,
// replaced by the next round). A round whose dispatch the person declined
// prepared nothing: the required product-today output is absent, nothing is
// written and CtxKeyRefinementPrepared is false. The round's outputs are
// cleared, so the next round never passes them off as its own, but a conflict
// stays until a round reports it settled.
func (a actions) recordPreparation(ctx *statemachine.Context) statemachine.Outcome {
	p := tracker.Preparation{
		Today:         ctx.GetString("product-today"),
		Changes:       ctx.GetString("story-changes"),
		OpenQuestions: ctx.GetString(CtxKeyOpenQuestions),
		Discovered:    ctx.Get(ctxKeyRefinementDiscovered) == true,
	}
	reported := ctx.GetString("conflicts")
	prepared := strings.TrimSpace(p.Today) != ""
	ctx.Set(CtxKeyRefinementPrepared, prepared)
	for _, k := range []string{"product-today", "story-changes", "conflicts"} {
		ctx.Unset(k)
	}
	if !prepared {
		return statemachine.Outcome{}
	}
	p.Conflicts = unresolvedConflicts(ctx.GetString(ctxKeyConflicts), reported)
	ctx.Set(ctxKeyConflicts, p.Conflicts)
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: errors.New("record-preparation: issue-handle not in Context")}
	}
	if err := tracker.WritePreparation(context.Background(), a.deps.Tracker, handle, p); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("record-preparation: %w", err)}
	}
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the preparation on the ticket.")
	return statemachine.Outcome{}
}

// unresolvedConflicts returns the conflicts still open after a round reported
// its own: what it reported, "" when it said "none", and the earlier ones when
// it reported nothing, since silence settles no conflict.
func unresolvedConflicts(earlier, reported string) string {
	reported = strings.TrimSpace(reported)
	switch strings.ToLower(strings.Trim(reported, "-*. ")) {
	case "":
		return earlier
	case "none":
		return ""
	}
	return reported
}

// writeAgreedCriteria is refine-backlog-item's WRITE_AGREED_CRITERIA service
// task, once the Three Amigos agreed: it replaces the ticket's Acceptance
// Criteria section with the working copy's. The rest of the body is left as it
// is, whatever the agent changed in its copy. A story with no criteria, or with
// criteria that do not parse, is not agreed: it says why and sets
// CtxKeyCriteriaAgreed to false, so the flow asks for the feedback again. A bug
// or a task may have none. Criteria a person changed on the ticket since the
// copy was taken are never overwritten: that is not agreed either.
func (a actions) writeAgreedCriteria(ctx *statemachine.Context) statemachine.Outcome {
	refused, err := a.putCriteria(ctx)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("write-agreed-criteria: %w", err)}
	}
	if refused != "" {
		fmt.Fprintln(a.deps.Stderr, "refine-backlog-item: not approved: "+refused)
	}
	ctx.Set(CtxKeyCriteriaAgreed, refused == "")
	return statemachine.Outcome{}
}

// putCriteria writes the agreed criteria to the ticket, or returns why there is
// nothing to agree on.
func (a actions) putCriteria(ctx *statemachine.Context) (refused string, err error) {
	changed, err := a.syncWorkingCopy(ctx)
	if err != nil {
		return "", err
	}
	if changed {
		return "the acceptance criteria changed on the ticket after the agent's copy was taken, so what was agreed is not what the ticket says. The ticket is left as it is, and the next round works from its text:\n\n" + ctx.GetString(ctxKeyTicketCriteria), nil
	}
	criteria, err := refinedCriteria(ctx)
	if err != nil {
		return "", err
	}
	if criteria == "" {
		story, err := a.isStory(ctx)
		if err != nil || !story {
			return "", err
		}
		return "the story has no acceptance criteria yet. Give the outcome of the Three Amigos' discovery, and they are written up in the next round.", nil
	}
	issue, err := issueFromContext(ctx)
	if err != nil {
		return "", err
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return "", fmt.Errorf("read the ticket body: %w", err)
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if criteriaSection(body) == criteria {
		return "", nil
	}
	updated := intake.ReplaceSection(body, intake.SectionAcceptanceCriteria, criteria)
	if _, err := intake.Parse(updated); err != nil {
		return fmt.Sprintf("the ticket is not valid with the acceptance criteria as written in %s: %v", ctx.GetString(ctxKeyParsedConcepts), err), nil
	}
	if err := a.deps.Tracker.WriteBody(context.Background(), issue, updated); err != nil {
		return "", fmt.Errorf("write the ticket body: %w", err)
	}
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the agreed acceptance criteria to the ticket.")
	return "", nil
}

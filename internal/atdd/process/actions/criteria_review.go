package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// The acceptance criteria review (optivem/gh-optivem#587): a person goes
// through the draft in the /review-acceptance-criteria session, where AI
// revises it, and approves it or asks for changes. Only their approval writes
// the criteria to the ticket's body and leads to Acceptance Criteria Approved.

const (
	// CtxKeyCriteriaAgreed is GATE_CRITERIA_AGREED's binding.
	CtxKeyCriteriaAgreed = "criteria-agreed"
	// CtxKeyChangesRequested is GATE_CHANGES_REQUESTED's binding.
	CtxKeyChangesRequested = "changes-requested"
	// ctxKeyTicketCriteria and ctxKeyDraftComment are the ticket's own criteria
	// and the draft comment as the session got them: one that differs was
	// changed by a person since.
	ctxKeyTicketCriteria = "review-ticket-criteria"
	ctxKeyDraftComment   = "review-draft-comment"
	// ctxKeyReviewMap and ctxKeyReviewUseCase are the example map the session
	// reads and its use case.
	ctxKeyReviewMap     = "review-example-map"
	ctxKeyReviewUseCase = "review-use-case"
)

const changesPrompt = "What should change? The review goes on with it. (Enter: stop here, the story goes back to Acceptance Criteria Drafted) "

// reviewFile is the session's working file: the example map, the criteria on
// the ticket when it has any, and the draft.
func reviewFile(ctx *statemachine.Context, d tracker.CriteriaDraft) error {
	content := ctx.GetString(ctxKeyReviewMap)
	if onTicket := ctx.GetString(ctxKeyTicketCriteria); onTicket != "" {
		content += "## Criteria the Ticket Has Now\n\n" + onTicket + "\n\n"
	}
	return writeWorkingFile(ctx, content+draftSections(d))
}

// loadDraft is review-acceptance-criteria's LOAD_DRAFT service task. A ticket
// with no draft or no example map stops the run before the story is taken.
func (a actions) loadDraft(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("load-acceptance-criteria-draft: %w", err)}
	}
	handle := ctx.GetString(CtxKeyIssueHandle)
	d, comment, err := tracker.ReadCriteriaDraft(context.Background(), a.deps.Tracker, handle)
	if err != nil {
		return fail(err)
	}
	m, err := tracker.ReadExampleMap(context.Background(), a.deps.Tracker, handle)
	if err != nil {
		return fail(err)
	}
	body, err := a.ticketBody(ctx)
	if err != nil {
		return fail(err)
	}
	ctx.Set(ctxKeyReviewMap, mapText(m))
	ctx.Set(ctxKeyReviewUseCase, m.UseCase)
	ctx.Set(ctxKeyTicketCriteria, criteriaSection(body))
	ctx.Set(ctxKeyDraftComment, comment)
	ctx.Unset(CtxKeyRefinementFeedback)
	if err := reviewFile(ctx, d); err != nil {
		return fail(err)
	}
	return statemachine.Outcome{}
}

// keepReview takes the session's draft over to the ticket's draft comment and
// returns it. note is what the next round must know instead: a person changed
// the draft or the ticket's own criteria during the session, whose text then
// wins, or the session's file cannot be read.
func (a actions) keepReview(ctx *statemachine.Context) (d tracker.CriteriaDraft, note string, err error) {
	handle := ctx.GetString(CtxKeyIssueHandle)
	d, malformed, err := readDraft(ctx)
	if err != nil {
		return d, "", err
	}
	theirs, comment, err := tracker.ReadCriteriaDraft(context.Background(), a.deps.Tracker, handle)
	if err != nil {
		return d, "", err
	}
	body, err := a.ticketBody(ctx)
	if err != nil {
		return d, "", err
	}
	var notes []string
	if comment != ctx.GetString(ctxKeyDraftComment) {
		raw, err := os.ReadFile(ctx.GetString(ctxKeyParsedConcepts))
		if err != nil {
			return d, "", err
		}
		notes = append(notes, "A person changed the draft on the ticket during the session. The file now holds the person's draft: work from it. The session's file, which is not on the ticket:\n\n"+strings.TrimSpace(string(raw)))
		ctx.Set(ctxKeyDraftComment, comment)
		d, malformed = theirs, nil
	}
	if onTicket := criteriaSection(body); onTicket != ctx.GetString(ctxKeyTicketCriteria) {
		notes = append(notes, "A person changed the ticket's own acceptance criteria during the session. They are in the file now: take over what the draft lacks.")
		ctx.Set(ctxKeyTicketCriteria, onTicket)
	}
	if malformed != nil {
		return d, strings.Join(append(notes, "The draft in the file cannot be read, so it is not on the ticket: "+malformed.Error()), "\n\n"), nil
	}
	if len(criteriaProblems(d.Criteria)) == 0 {
		if d.Criteria, err = tagCriteria(d.Criteria, ctx.GetString(ctxKeyReviewUseCase)); err != nil {
			return d, "", err
		}
	}
	if d.String() != comment {
		kept, err := tracker.WriteCriteriaDraft(context.Background(), a.deps.Tracker, handle, d, comment)
		if err != nil {
			return d, "", err
		}
		a.sayKept(kept)
		// Read back: the tracker may store the text a little differently.
		if _, comment, err = tracker.ReadCriteriaDraft(context.Background(), a.deps.Tracker, handle); err != nil {
			return d, "", err
		}
		ctx.Set(ctxKeyDraftComment, comment)
	}
	return d, strings.Join(notes, "\n\n"), reviewFile(ctx, d)
}

// writeApprovedCriteria is review-acceptance-criteria's WRITE_APPROVED_CRITERIA
// service task, reached only by a person's "yes": it replaces the ticket's
// Acceptance Criteria section with the draft's and leaves the rest of the body
// as it is. Criteria the ticket had stay on it as a comment. A draft with an
// open question or invalid criteria, or a ticket a person changed during the
// session, is not what they approved: it says why, and the review goes on.
func (a actions) writeApprovedCriteria(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("write-approved-criteria: %w", err)}
	}
	ctx.Set(CtxKeyCriteriaAgreed, false)
	d, refused, err := a.keepReview(ctx)
	if err != nil {
		return fail(err)
	}
	if refused == "" {
		wrong := criteriaProblems(d.Criteria)
		for _, q := range nonEmptyLines(d.OpenQuestions) {
			wrong = append(wrong, "open question: "+q)
		}
		refused = strings.TrimSpace(dashed(wrong))
	}
	if refused == "" {
		if refused, err = a.putCriteria(ctx, d.Criteria); err != nil {
			return fail(err)
		}
	}
	if refused != "" {
		text := "The acceptance criteria are not approved yet:\n" + refused + "\n"
		fmt.Fprint(a.deps.Stderr, text)
		ctx.Set(CtxKeyRefinementFeedback, text)
		return statemachine.Outcome{}
	}
	ctx.Unset(CtxKeyRefinementFeedback)
	ctx.Set(CtxKeyCriteriaAgreed, true)
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the approved acceptance criteria to the ticket.")
	return statemachine.Outcome{}
}

// putCriteria writes the approved criteria to the ticket's body, or returns why
// the ticket cannot take them.
func (a actions) putCriteria(ctx *statemachine.Context, criteria string) (refused string, err error) {
	issue, err := issueFromContext(ctx)
	if err != nil {
		return "", err
	}
	body, err := a.ticketBody(ctx)
	if err != nil {
		return "", err
	}
	old := criteriaSection(body)
	if old == criteria {
		return "", nil
	}
	if line := sectionCutAt(body); line != "" {
		return fmt.Sprintf("the ticket's own acceptance criteria have the line %q, which reads as a heading, so only what is above it would be replaced. Take the # off that line on the ticket", line), nil
	}
	updated := intake.ReplaceSection(body, intake.SectionAcceptanceCriteria, criteria)
	if _, err := intake.Parse(updated); err != nil {
		return "the ticket is not valid with these acceptance criteria: " + err.Error(), nil
	}
	if strings.TrimSpace(old) != "" {
		c, ok := a.deps.Tracker.(tracker.Commenter)
		if !ok {
			return "", errors.New("this tracker has no comments, so the criteria the ticket has now cannot be kept")
		}
		if _, err := c.AddComment(context.Background(), ctx.GetString(CtxKeyIssueHandle), tracker.ReplacedCriteria(old)); err != nil {
			return "", fmt.Errorf("keep the criteria the ticket has now as a comment: %w", err)
		}
	}
	if err := a.deps.Tracker.WriteBody(context.Background(), issue, updated); err != nil {
		return "", fmt.Errorf("write the ticket body: %w", err)
	}
	return "", nil
}

// sectionCutAt is the line starting with a single # that ends the ticket's
// Acceptance Criteria section, a Gherkin comment as a rule: a ticket has no
// heading of that depth. "" when the section ends elsewhere.
func sectionCutAt(body string) string {
	in := false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		text := strings.TrimLeft(line, "#")
		switch depth := len(line) - len(text); {
		case depth == 0:
		case !in:
			in = depth > 1 && strings.EqualFold(strings.TrimSpace(text), intake.SectionAcceptanceCriteria)
		case depth == 1:
			return line
		default:
			return ""
		}
	}
	return ""
}

// askForChanges is review-acceptance-criteria's ASK_FOR_CHANGES service task,
// when the person did not approve: it keeps the session's draft on the ticket
// and asks what should change. No answer ends the review.
func (a actions) askForChanges(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("ask-for-criteria-changes: %w", err)}
	}
	_, note, err := a.keepReview(ctx)
	if err != nil {
		return fail(err)
	}
	if note != "" {
		fmt.Fprintln(a.deps.Stderr, note)
	}
	answer, err := a.deps.Prompter.Ask(changesPrompt)
	if err != nil {
		return fail(fmt.Errorf("read what should change: %w", err))
	}
	answer = strings.TrimSpace(answer)
	ctx.Set(CtxKeyChangesRequested, answer != "")
	if answer != "" {
		ctx.Set(CtxKeyRefinementFeedback, strings.TrimSpace("The person asks for this change: "+answer+"\n\n"+note))
	}
	return statemachine.Outcome{}
}

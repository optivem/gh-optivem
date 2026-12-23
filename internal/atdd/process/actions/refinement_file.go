package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// ctxKeyParsedConcepts holds the path of the agent's working file, its
// ${parsed-concepts}.
const ctxKeyParsedConcepts = "parsed_concepts"

// CtxKeyRefinementFeedback is what a session's next round must take up, its
// ${refinement-feedback-section}.
const CtxKeyRefinementFeedback = "refinement-feedback"

// writeRefinementFile is prepare-business-needs' WRITE_REFINEMENT_FILE service
// task: it writes the ticket's body to <run_dir>/parsed-concepts.md, with the
// preparation an earlier run left on the ticket after it. The agent only reads
// it; nothing it writes there reaches the ticket.
func (a actions) writeRefinementFile(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("write-refinement-file: %w", err)}
	}
	body, err := a.ticketBody(ctx)
	if err != nil {
		return fail(err)
	}
	p, comment, err := tracker.ReadPreparation(context.Background(), a.deps.Tracker, ctx.GetString(CtxKeyIssueHandle))
	if err != nil {
		return fail(err)
	}
	if comment != "" {
		body = strings.TrimRight(body, "\n") + "\n\n" + p.String()
	}
	if err := writeWorkingFile(ctx, body); err != nil {
		return fail(err)
	}
	return statemachine.Outcome{}
}

// sayKept tells the person about a comment that stays on the ticket as replaced,
// "" for none.
func (a actions) sayKept(kept string) {
	if kept != "" {
		fmt.Fprintln(a.deps.Stderr, kept)
	}
}

// ticketBody is the ticket's body, line endings normalized.
func (a actions) ticketBody(ctx *statemachine.Context) (string, error) {
	issue, err := issueFromContext(ctx)
	if err != nil {
		return "", err
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return "", fmt.Errorf("read the ticket body: %w", err)
	}
	return strings.ReplaceAll(body, "\r\n", "\n"), nil
}

// writeWorkingFile writes the agent's working file (ctxKeyParsedConcepts).
func writeWorkingFile(ctx *statemachine.Context, content string) error {
	dir := ctx.GetString("run_dir")
	if dir == "" {
		return errors.New("run_dir not in Context")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, "parsed-concepts.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	ctx.Set(ctxKeyParsedConcepts, path)
	return nil
}

// recordPreparation is prepare-business-needs' RECORD_PREPARATION service task:
// it puts the preparer's findings on the ticket as one comment. A conflict or
// question of an earlier preparation stays until the preparer says none is left
// or reports its own list. The outputs are then cleared: later steps read them
// from the ticket.
func (a actions) recordPreparation(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("record-preparation: %w", err)}
	}
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return fail(errors.New("issue-handle not in Context"))
	}
	p := tracker.Preparation{
		Today:          ctx.GetString("product-today"),
		Changes:        ctx.GetString("story-changes"),
		UseCase:        strings.TrimSpace(ctx.GetString(CtxKeyUseCase)),
		RelatedStories: ctx.GetString(CtxKeyRelatedStories),
		Boundaries:     ctx.GetString(CtxKeyDesignBoundaries),
	}
	if strings.TrimSpace(p.Today) == "" {
		return fail(errors.New("the preparer reported nothing (product-today is empty)"))
	}
	if why := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseWhy)); p.UseCase != "" && why != "" {
		p.UseCase += " - " + why
	}
	earlier, _, err := tracker.ReadPreparation(context.Background(), a.deps.Tracker, handle)
	if err != nil {
		return fail(err)
	}
	p.Conflicts = unsettled(earlier.Conflicts, ctx.GetString("conflicts"))
	p.Rules, p.Answered = earlier.Rules, earlier.Answered
	p.OpenQuestions = unsettled(earlier.OpenQuestions, ctx.GetString(CtxKeyOpenQuestions))
	// Whether a person edited the earlier preparation cannot be told, and its
	// text is replaced: it stays on the ticket unless p is the same.
	kept, err := tracker.WritePreparation(context.Background(), a.deps.Tracker, handle, p, "")
	if err != nil {
		return fail(err)
	}
	a.sayKept(kept)
	for _, k := range []string{"product-today", "story-changes", "conflicts", CtxKeyOpenQuestions, CtxKeyUseCase, CtxKeyUseCaseWhy, CtxKeyRelatedStories, CtxKeyDesignBoundaries} {
		ctx.Unset(k)
	}
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the preparation on the ticket.")
	return statemachine.Outcome{}
}

// unsettled returns what is still open after an agent reported its own list:
// what it reported, "" when it said "none", and the earlier list when it
// reported nothing, since silence settles nothing.
func unsettled(earlier, reported string) string {
	reported = strings.TrimSpace(reported)
	switch strings.ToLower(strings.Trim(reported, "-*. ")) {
	case "":
		return earlier
	case "none":
		return ""
	}
	return reported
}

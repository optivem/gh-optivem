package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// ctxKeyParsedConcepts holds the path of the ticket's working copy: the file
// the acceptance criteria preparer reads and writes as ${parsed-concepts}.
const ctxKeyParsedConcepts = "parsed_concepts"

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
	path := filepath.Join(dir, "parsed-concepts.md")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(body, "\r\n", "\n")), 0o644); err != nil {
		return fail(err)
	}
	ctx.Set(ctxKeyParsedConcepts, path)
	return statemachine.Outcome{}
}

// refinedCriteria returns the acceptance criteria in the working copy, "" when
// it holds no scenario. A copy that cannot be read is an error: whether there
// are criteria cannot be told.
func refinedCriteria(ctx *statemachine.Context) (string, error) {
	path := ctx.GetString(ctxKeyParsedConcepts)
	if path == "" {
		return "", errors.New("no refinement file in Context, so whether the acceptance criteria are written cannot be told")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read the acceptance criteria: %w", err)
	}
	criteria := intake.ExtractSection(strings.ReplaceAll(string(raw), "\r\n", "\n"), intake.SectionAcceptanceCriteria).Body
	for line := range strings.SplitSeq(criteria, "\n") {
		if scenarioRE.MatchString(line) {
			return criteria, nil
		}
	}
	return "", nil
}

// writeAgreedCriteria is refine-backlog-item's WRITE_AGREED_CRITERIA service
// task, once the Three Amigos agreed: it replaces the ticket's Acceptance
// Criteria section with the working copy's. The rest of the body is left as it
// is, whatever the agent changed in its copy.
func (a actions) writeAgreedCriteria(ctx *statemachine.Context) statemachine.Outcome {
	if err := a.putCriteria(ctx); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("write-agreed-criteria: %w", err)}
	}
	return statemachine.Outcome{}
}

func (a actions) putCriteria(ctx *statemachine.Context) error {
	criteria, err := refinedCriteria(ctx)
	if err != nil || criteria == "" {
		return err
	}
	issue, err := issueFromContext(ctx)
	if err != nil {
		return err
	}
	body, err := a.deps.Tracker.ReadBody(context.Background(), issue)
	if err != nil {
		return fmt.Errorf("read the ticket body: %w", err)
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if intake.ExtractSection(body, intake.SectionAcceptanceCriteria).Body == criteria {
		return nil
	}
	updated := intake.ReplaceSection(body, intake.SectionAcceptanceCriteria, criteria)
	if _, err := intake.Parse(updated); err != nil {
		return fmt.Errorf("the ticket with the criteria of %s is not valid: %w", ctx.GetString(ctxKeyParsedConcepts), err)
	}
	if err := a.deps.Tracker.WriteBody(context.Background(), issue, updated); err != nil {
		return fmt.Errorf("write the ticket body: %w", err)
	}
	fmt.Fprintln(a.deps.Out.Phase, "Wrote the agreed acceptance criteria to the ticket.")
	return nil
}

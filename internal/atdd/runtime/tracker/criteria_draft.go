package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// criteriaDraftMarker marks the comment that holds a story's drafted UI mockups
// and acceptance criteria (optivem/gh-optivem#587). They reach the ticket's
// body only when a person approves them.
const criteriaDraftMarker = "<!-- gh-optivem: acceptance-criteria-draft -->"

const criteriaDraftHeading = "### Acceptance criteria draft"

// CriteriaDraft is what the acceptance criteria writer wrote, not approved yet.
type CriteriaDraft struct {
	// Mockups holds the UI mockups in markdown, "" for a story with no UI.
	Mockups string
	// OpenQuestions holds the gaps the writer found, one per line.
	OpenQuestions string
	// Criteria is the Gherkin of the ticket's Acceptance Criteria section.
	Criteria string
}

func (d *CriteriaDraft) parts() []commentPart {
	return []commentPart{
		{"UI mockups", &d.Mockups, false},
		{"Open questions", &d.OpenQuestions, true},
		{"Acceptance criteria", &d.Criteria, false},
	}
}

// gherkinFence keeps the criteria's tags from being read as mentions.
const gherkinFence = "```gherkin\n"

// String is the draft as its comment.
func (d CriteriaDraft) String() string {
	if d.Criteria != "" && !strings.HasPrefix(d.Criteria, "```") {
		d.Criteria = gherkinFence + d.Criteria + "\n```"
	}
	return partsComment(criteriaDraftMarker, criteriaDraftHeading, d.parts())
}

// ReplacedCriteria is the comment that keeps the criteria a ticket had before
// approved ones replaced them.
func ReplacedCriteria(criteria string) string {
	if !strings.HasPrefix(criteria, "```") {
		criteria = gherkinFence + criteria + "\n```"
	}
	return "### Acceptance criteria before the approved ones\n\n" + criteria + "\n"
}

// ReadCriteriaDraft returns the draft on the ticket identified by handle and
// its comment as it is there, which WriteCriteriaDraft takes to replace it. A
// ticket with no draft is an error.
func ReadCriteriaDraft(ctx context.Context, t Tracker, handle string) (d CriteriaDraft, comment string, err error) {
	c, ok, err := readMarked(ctx, t, handle, criteriaDraftMarker)
	if err != nil {
		return CriteriaDraft{}, "", err
	}
	if !ok {
		return CriteriaDraft{}, "", errors.New("the ticket has no acceptance criteria draft: the acceptance criteria writer writes it from the example map")
	}
	if err := parseParts(c.Body, "acceptance criteria draft", d.parts()); err != nil {
		return CriteriaDraft{}, "", err
	}
	if inner, ok := strings.CutPrefix(d.Criteria, gherkinFence); ok {
		d.Criteria = strings.TrimSpace(strings.TrimSuffix(inner, "```"))
	}
	return d, c.Body, nil
}

// WriteCriteriaDraft puts d on the ticket identified by handle. It replaces the
// draft there only when that one still reads known, the comment the caller
// read; any other may hold a person's edits, so it stays on the ticket as a
// replaced draft and d is a new comment. The ticket's body is never touched.
func WriteCriteriaDraft(ctx context.Context, t Tracker, handle string, d CriteriaDraft, known string) error {
	if err := replaceMarked(ctx, t, handle, criteriaDraftMarker, criteriaDraftHeading, d.String(), known); err != nil {
		return fmt.Errorf("write the acceptance criteria draft on the ticket: %w", err)
	}
	return nil
}

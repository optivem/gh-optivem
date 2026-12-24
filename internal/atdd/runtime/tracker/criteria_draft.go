package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// criteriaDraftMarker marks the comment that holds a story's drafted UI prototype
// and acceptance criteria (optivem/gh-optivem#587). They reach the ticket's
// body only when a person approves them.
const criteriaDraftMarker = "<!-- gh-optivem: acceptance-criteria-draft -->"

const criteriaDraftHeading = "### Acceptance criteria draft"

// CriteriaDraft is what the acceptance criteria writer wrote, not approved yet.
type CriteriaDraft struct {
	// Prototype holds the UI prototype in markdown, "" for a story with no UI.
	Prototype string
	// OpenQuestions holds the gaps the writer found, one per line.
	OpenQuestions string
	// Criteria is the Gherkin of the ticket's Acceptance Criteria section.
	Criteria string
}

func (d *CriteriaDraft) parts() []commentPart {
	return []commentPart{
		{"UI prototype", &d.Prototype, false},
		{"Open questions", &d.OpenQuestions, true},
		{"Acceptance criteria", &d.Criteria, false},
	}
}

// gherkinFence keeps the criteria's tags from being read as mentions.
const gherkinFence = "```gherkin\n"

// String is the draft as its comment.
func (d CriteriaDraft) String() string {
	if d.Criteria != "" && !strings.Contains(d.Criteria, "```") {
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
	d, err = parseCriteriaDraft(c.Body)
	return d, c.Body, err
}

// parseCriteriaDraft reads the draft's comment back. The fence around the
// criteria is taken off only when nothing else is there: text a person wrote
// next to it stays with the criteria, whose check then names it.
func parseCriteriaDraft(body string) (d CriteriaDraft, err error) {
	if err := parseParts(body, "acceptance criteria draft", d.parts()); err != nil {
		return CriteriaDraft{}, err
	}
	inner, opened := strings.CutPrefix(d.Criteria, gherkinFence)
	inner, closed := strings.CutSuffix(inner, "```")
	if opened && closed && !strings.Contains(inner, "```") {
		d.Criteria = strings.TrimSpace(inner)
	}
	return d, nil
}

var criteriaDraftKind = markedKind{criteriaDraftMarker, criteriaDraftHeading, func(body string) (string, error) {
	d, err := parseCriteriaDraft(body)
	return d.String(), err
}}

// WriteCriteriaDraft puts d on the ticket identified by handle. It replaces the
// draft there only when that one still reads known, the comment the caller
// read; any other may hold a person's edits, so it stays on the ticket as a
// replaced draft, d is a new comment and kept says so (replaceMarked). The
// ticket's body is never touched.
func WriteCriteriaDraft(ctx context.Context, t Tracker, handle string, d CriteriaDraft, known string) (kept string, err error) {
	if kept, err = replaceMarked(ctx, t, handle, criteriaDraftKind, d.String(), known); err != nil {
		return "", fmt.Errorf("write the acceptance criteria draft on the ticket: %w", err)
	}
	return kept, nil
}

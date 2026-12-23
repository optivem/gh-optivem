package tracker

import (
	"context"
	"fmt"
)

// preparationMarker marks the comment that holds the business needs
// preparation of a ticket (optivem/gh-optivem#569, #587).
const preparationMarker = "<!-- gh-optivem: business-needs-preparation -->"

const preparationHeading = "### Business needs preparation"

// Preparation is what the acceptance criteria preparer found out for the Three
// Amigos: never acceptance criteria.
type Preparation struct {
	// Today is what the product does today, Changes what the story changes.
	Today, Changes string
	// Conflicts and OpenQuestions hold one per line, "" for none.
	Conflicts, OpenQuestions string
	// UseCase is the proposed use case ("UC-012 - why"), RelatedStories the
	// close ready stories and Boundaries the boundaries the story changes, one
	// per line; "" for none. A person confirms all three.
	UseCase, RelatedStories, Boundaries string
	// Rules and Answered are the example map so far of a discovery that is not
	// finished (ExampleMap), "" before one.
	Rules, Answered string
}

func (p *Preparation) parts() []commentPart {
	return []commentPart{
		{"What the product does today", &p.Today, false},
		{"What the story changes", &p.Changes, false},
		{"Conflicts", &p.Conflicts, true},
		{"Open questions", &p.OpenQuestions, true},
		{"Proposed use case", &p.UseCase, true},
		{"Close ready stories", &p.RelatedStories, true},
		{"Boundaries the story changes", &p.Boundaries, true},
		{"Rules and examples so far", &p.Rules, false},
		{"Questions answered so far", &p.Answered, true},
	}
}

// String is the preparation as its comment.
func (p Preparation) String() string {
	return partsComment(preparationMarker, preparationHeading, p.parts())
}

// ReadPreparation returns the preparation on the ticket identified by handle and
// its comment as it is there, which WritePreparation takes to replace it. The
// comment is "" when the ticket has none.
func ReadPreparation(ctx context.Context, t Tracker, handle string) (p Preparation, comment string, err error) {
	c, ok, err := readMarked(ctx, t, handle, preparationMarker)
	if err != nil || !ok {
		return Preparation{}, "", err
	}
	if err := parseParts(c.Body, "preparation", p.parts()); err != nil {
		return Preparation{}, "", err
	}
	return p, c.Body, nil
}

// WritePreparation puts p on the ticket identified by handle. It replaces the
// preparation there only when that one still reads known, the comment the
// caller read or last wrote; any other may hold a person's edits, so it stays on
// the ticket as a replaced preparation, p is a new comment and kept says so
// (replaceMarked). The body is never touched.
func WritePreparation(ctx context.Context, t Tracker, handle string, p Preparation, known string) (kept string, err error) {
	if kept, err = replaceMarked(ctx, t, handle, preparationKind, p.String(), known); err != nil {
		return "", fmt.Errorf("write the preparation on the ticket: %w", err)
	}
	return kept, nil
}

var preparationKind = markedKind{preparationMarker, preparationHeading, func(body string) (string, error) {
	var p Preparation
	err := parseParts(body, "preparation", p.parts())
	return p.String(), err
}}

package tracker

import (
	"context"
	"fmt"
	"strings"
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
}

type preparationPart struct {
	title string
	text  *string
	list  bool // one item per line
}

func (p *Preparation) parts() []preparationPart {
	return []preparationPart{
		{"What the product does today", &p.Today, false},
		{"What the story changes", &p.Changes, false},
		{"Conflicts", &p.Conflicts, true},
		{"Open questions", &p.OpenQuestions, true},
		{"Proposed use case", &p.UseCase, true},
		{"Close ready stories", &p.RelatedStories, true},
		{"Boundaries the story changes", &p.Boundaries, true},
	}
}

const noPart = "None."

// String is the preparation as its comment.
func (p Preparation) String() string {
	var b strings.Builder
	b.WriteString(preparationMarker + "\n" + preparationHeading + "\n")
	for _, part := range p.parts() {
		text := strings.TrimSpace(*part.text)
		if part.list {
			text = bullets(text)
		}
		if text == "" {
			text = noPart
		}
		b.WriteString("\n**" + part.title + "**\n\n" + text + "\n")
	}
	return b.String()
}

// parsePreparation reads a preparation back from its comment. A part that is
// gone (a person edited it out) is an error: its conflicts or questions must
// not count as settled.
func parsePreparation(body string) (Preparation, error) {
	var p Preparation
	parts := p.parts()
	rest := body
	for i, part := range parts {
		_, after, ok := strings.Cut(rest, "\n**"+part.title+"**\n")
		if !ok {
			return Preparation{}, fmt.Errorf("the ticket's preparation comment lacks its part %q", part.title)
		}
		rest = after
		text := after
		if i+1 < len(parts) {
			text, _, _ = strings.Cut(after, "\n**"+parts[i+1].title+"**\n")
		}
		if text = strings.TrimSpace(text); text == noPart {
			text = ""
		}
		if part.list {
			text = strings.Join(items(text), "\n")
		}
		*part.text = text
	}
	return p, nil
}

// items are the lines of text without their list markers, the blank ones left
// out.
func items(text string) []string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*")); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func bullets(lines string) string {
	var out []string
	for _, line := range items(lines) {
		out = append(out, "- "+line)
	}
	return strings.Join(out, "\n")
}

// ReadPreparation returns the preparation on the ticket identified by handle;
// ok is false when it has none.
func ReadPreparation(ctx context.Context, t Tracker, handle string) (p Preparation, ok bool, err error) {
	c, ok, err := readMarked(ctx, t, handle, preparationMarker)
	if err != nil || !ok {
		return Preparation{}, false, err
	}
	p, err = parsePreparation(c.Body)
	return p, err == nil, err
}

// WritePreparation puts p on the ticket identified by handle: it replaces the
// ticket's preparation comment, or adds one when there is none. The body is
// never touched.
func WritePreparation(ctx context.Context, t Tracker, handle string, p Preparation) error {
	if err := writeMarked(ctx, t, handle, preparationMarker, p.String()); err != nil {
		return fmt.Errorf("write the preparation on the ticket: %w", err)
	}
	return nil
}

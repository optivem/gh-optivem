package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// preparationMarker is the first line of the comment that holds the acceptance
// criteria preparation of a ticket (optivem/gh-optivem#569): one comment, edited
// in place by a later round. The line is hidden on GitHub, and it, not the
// heading, tells the comment from one a person wrote.
const preparationMarker = "<!-- gh-optivem: acceptance-criteria-preparation -->"

const preparationHeading = "### Acceptance criteria preparation"

// Preparation is what the acceptance criteria preparer found out for the Three
// Amigos.
type Preparation struct {
	// Today is what the product does today, Changes what the story changes.
	Today, Changes string
	// Conflicts and OpenQuestions hold one per line, "" for none.
	Conflicts, OpenQuestions string
	// Discovered is set once the Three Amigos answered: the story went through
	// discovery, so it is no routine one, whatever is still open.
	Discovered bool
}

// Routine tells whether the criteria may be drafted without a discovery: no
// conflict, no open question.
func (p Preparation) Routine() bool {
	return !p.Discovered && strings.TrimSpace(p.Conflicts) == "" && strings.TrimSpace(p.OpenQuestions) == ""
}

// String is the preparation as its comment.
func (p Preparation) String() string {
	var b strings.Builder
	b.WriteString(preparationMarker + "\n" + preparationHeading + "\n")
	part := func(title, text string) {
		if text = strings.TrimSpace(text); text == "" {
			text = "None."
		}
		b.WriteString("\n**" + title + "**\n\n" + text + "\n")
	}
	part("What the product does today", p.Today)
	part("What the story changes", p.Changes)
	part("Conflicts", bullets(p.Conflicts))
	part("Open questions", bullets(p.OpenQuestions))
	switch {
	case p.Routine():
		b.WriteString("\nRoutine: yes, no conflict and no open question\n")
	case p.Discovered:
		b.WriteString("\nRoutine: no, the Three Amigos discovered it\n")
	default:
		b.WriteString("\nRoutine: no, the Three Amigos discover it first\n")
	}
	return b.String()
}

func bullets(lines string) string {
	var out []string
	for line := range strings.SplitSeq(lines, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*")); line != "" {
			out = append(out, "- "+line)
		}
	}
	return strings.Join(out, "\n")
}

// WritePreparation puts p on the ticket identified by handle: it replaces the
// ticket's preparation comment, or adds one when there is none. The body is
// never touched.
func WritePreparation(ctx context.Context, t Tracker, handle string, p Preparation) error {
	c, ok := t.(Commenter)
	if !ok {
		return errors.New("this tracker has no comments, so the preparation cannot be put on the ticket")
	}
	cs, err := c.Comments(ctx, handle)
	if err != nil {
		return fmt.Errorf("read the ticket's comments: %w", err)
	}
	for _, old := range cs {
		if first, _, _ := strings.Cut(old.Body, "\n"); strings.TrimSpace(first) == preparationMarker {
			if _, err := c.EditComment(ctx, handle, old.ID, p.String()); err != nil {
				return fmt.Errorf("replace the ticket's preparation: %w", err)
			}
			return nil
		}
	}
	if _, err := c.AddComment(ctx, handle, p.String()); err != nil {
		return fmt.Errorf("write the preparation on the ticket: %w", err)
	}
	return nil
}

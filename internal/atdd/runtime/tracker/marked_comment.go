package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// A marked comment is one comment on a ticket that gh optivem owns: its first
// line is a marker, hidden on GitHub, and that line, not the heading, tells the
// comment from one a person wrote. There is one per marker, edited in place.

// readMarked returns the ticket's comment marked with marker, line endings
// normalized; ok is false when there is none.
func readMarked(ctx context.Context, t Tracker, handle, marker string) (c Comment, ok bool, err error) {
	commenter, can := t.(Commenter)
	if !can {
		return Comment{}, false, errors.New("this tracker has no comments")
	}
	cs, err := commenter.Comments(ctx, handle)
	if err != nil {
		return Comment{}, false, fmt.Errorf("read the ticket's comments: %w", err)
	}
	for _, c := range cs {
		if firstLineOf(c.Body) == marker {
			c.Body = strings.ReplaceAll(c.Body, "\r\n", "\n")
			return c, true, nil
		}
	}
	return Comment{}, false, nil
}

// writeMarked puts body, whose first line is marker, on the ticket: it replaces
// the marked comment, or adds one when there is none. The ticket's body and
// every other comment are never touched.
func writeMarked(ctx context.Context, t Tracker, handle, marker, body string) error {
	old, ok, err := readMarked(ctx, t, handle, marker)
	if err != nil {
		return err
	}
	c := t.(Commenter) // readMarked checked it
	if ok {
		_, err = c.EditComment(ctx, handle, old.ID, body)
	} else {
		_, err = c.AddComment(ctx, handle, body)
	}
	return err
}

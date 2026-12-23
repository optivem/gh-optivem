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

// markedKind is one of the comments people edit. render reads a comment of the
// kind into its parts and writes them back: what gh optivem carries over.
type markedKind struct {
	marker, heading string
	render          func(body string) (string, error)
}

// replaceMarked is writeMarked for a comment people edit: it replaces the marked
// comment only when that one still reads known, the text the caller last saw,
// and holds no text outside its parts, which the caller never saw. Any other
// stays on the ticket, marked and headed as replaced, and body is a new
// comment; kept then says so, for the person who runs gh optivem.
func replaceMarked(ctx context.Context, t Tracker, handle string, k markedKind, body, known string) (kept string, err error) {
	old, ok, err := readMarked(ctx, t, handle, k.marker)
	if err != nil {
		return "", err
	}
	now := strings.TrimSpace(old.Body)
	if ok && now != strings.TrimSpace(body) {
		outside := outsideParts(old.Body, k)
		if now != strings.TrimSpace(known) || len(outside) > 0 {
			replaced := strings.Replace(old.Body, k.marker, strings.TrimSuffix(k.marker, " -->")+"-replaced -->", 1)
			replaced = strings.Replace(replaced, k.heading+"\n", k.heading+" (replaced)\n", 1)
			if _, err := t.(Commenter).EditComment(ctx, handle, old.ID, replaced); err != nil {
				return "", err
			}
			kept = fmt.Sprintf("The ticket's earlier comment %q stays on it, headed \"(replaced)\": a person may have edited it.", strings.TrimLeft(k.heading, "# "))
			if len(outside) > 0 {
				kept += " It holds text gh optivem does not carry over:\n" + bullets(strings.Join(outside, "\n"))
			}
		}
	}
	return kept, writeMarked(ctx, t, handle, k.marker, body)
}

// outsideParts are the lines of body that rendering its parts again would drop,
// all of them when the parts cannot be read.
func outsideParts(body string, k markedKind) []string {
	lines := items(body)
	rendered, err := k.render(body)
	if err != nil {
		return lines
	}
	left := map[string]int{}
	for _, line := range items(rendered) {
		left[line]++
	}
	var out []string
	for _, line := range lines {
		if left[line]--; left[line] < 0 {
			out = append(out, line)
		}
	}
	return out
}

// commentPart is one titled part of a marked comment.
type commentPart struct {
	title string
	text  *string
	list  bool // one item per line
}

const noPart = "None."

// partsComment renders a marked comment that holds parts, an empty one as
// "None.".
func partsComment(marker, heading string, parts []commentPart) string {
	var b strings.Builder
	b.WriteString(marker + "\n" + heading + "\n")
	for _, part := range parts {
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

// parseParts reads the parts of a marked comment (what names it) back. A part
// that is gone (a person edited it out) is an error: what it held must not
// count as settled.
func parseParts(body, what string, parts []commentPart) error {
	rest := body
	for i, part := range parts {
		_, after, ok := strings.Cut(rest, "\n**"+part.title+"**\n")
		if !ok {
			return fmt.Errorf("the ticket's %s comment lacks its part %q", what, part.title)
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
	return nil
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

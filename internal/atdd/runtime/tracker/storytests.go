package tracker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A story's tests go to trunk disabled and are reviewed on the ticket
// (optivem/gh-optivem#392): the person approves them by setting the status to
// Tests Approved, or sends them back by commenting and setting the status back
// to Tests In Progress. The run records the story's test names on the ticket
// in one machine-readable comment (FormatStoryTests), edited in place on each
// push; its last edit marks the last push, so the comments after it are the
// person's feedback. A run picks up a sent-back story with a PickedUpBy
// comment; the first one after the last push wins.

// Comment is one comment on a ticket.
type Comment struct {
	ID   string
	Body string
	// Created and Updated are when the comment was written and last edited.
	Created time.Time
	Updated time.Time
}

// Commenter is the optional capability of a backend whose tickets carry
// comments (optivem/gh-optivem#392): the github adapter reads and writes the
// issue's comments, the markdown adapter keeps them in a JSON file per ticket
// next to the board's status folders.
type Commenter interface {
	// Comments returns every comment on the ticket identified by handle,
	// oldest first.
	Comments(ctx context.Context, handle string) ([]Comment, error)
	// AddComment posts body on the ticket and returns the new comment.
	AddComment(ctx context.Context, handle, body string) (Comment, error)
	// EditComment replaces the body of the ticket's comment id and returns
	// the edited comment.
	EditComment(ctx context.Context, handle, id, body string) (Comment, error)
}

// StatusReader is the optional capability of a backend that reads a ticket's
// canonical status (optivem/gh-optivem#392): a story's stage follows its
// status.
type StatusReader interface {
	Status(ctx context.Context, handle string) (string, error)
}

// ClosedReader is the optional capability of a backend whose tickets can be
// closed apart from their status (a closed GitHub issue): Closed reports
// whether the ticket is closed.
type ClosedReader interface {
	Closed(ctx context.Context, handle string) (bool, error)
}

// StoryTestsHeading heads the comment that records a story's tests: the
// fenced block right after it lists the test names, one per line.
const StoryTestsHeading = "### Story tests"

// PickedUpByPrefix starts the comment a run posts to pick up a sent-back
// story: "Picked up by <run>".
const PickedUpByPrefix = "Picked up by "

// PickedUpBy is the comment that picks up a sent-back story for run.
func PickedUpBy(run string) string {
	return PickedUpByPrefix + run
}

// StoryTestSeparator joins a recorded test's class (or file) and its name on
// a Story tests line (optivem/gh-optivem#401): `com.shop.CartTest#place`,
// `Shop.Tests.CartTest#Place`, `tests/cart.spec.ts#adds an item`.
const StoryTestSeparator = "#"

// StoryTest names one recorded test: Class is the Java / C# fully qualified
// class or the Playwright test file (slash-separated), "" for a bare name (a
// comment written before optivem/gh-optivem#401); Name is the method or the
// Playwright title.
type StoryTest struct {
	Class string
	Name  string
}

// String is the test's Story tests line: Class#Name, or Name alone when the
// class is unknown.
func (t StoryTest) String() string {
	if t.Class == "" {
		return t.Name
	}
	return t.Class + StoryTestSeparator + t.Name
}

// ParseStoryTest reads one Story tests line. It is qualified when it holds
// StoryTestSeparator and the part before the first one is non-empty with no
// whitespace (a class or a file path); anything else, e.g. an old bare name
// or a Playwright title such as "order #1", is a bare name.
func ParseStoryTest(line string) StoryTest {
	line = strings.TrimSpace(line)
	i := strings.Index(line, StoryTestSeparator)
	if i <= 0 || strings.ContainsAny(line[:i], " \t") || strings.TrimSpace(line[i+1:]) == "" {
		return StoryTest{Name: line}
	}
	return StoryTest{Class: line[:i], Name: strings.TrimSpace(line[i+1:])}
}

// FormatStoryTests is the Story tests comment of story ticket: the tests
// pushed to trunk disabled at commit, one per line in the fenced block
// ParseStoryTests reads (each a StoryTest line: class or file, then name),
// and what the person does next.
func FormatStoryTests(ticket, commit string, names []string) string {
	var b strings.Builder
	b.WriteString(StoryTestsHeading + "\n\n")
	b.WriteString("```text\n")
	for _, n := range names {
		b.WriteString(strings.TrimSpace(n) + "\n")
	}
	b.WriteString("```\n\n")
	fmt.Fprintf(&b, "The acceptance tests of %s, pushed to trunk disabled (commit %s). Review them with `gh optivem session developer`, which first checks that they break no switched-on test, or comment what to change and set the status back to %s.\n",
		ticket, commit, StatusTestsInProgress)
	return b.String()
}

// ParseStoryTests reads the test names of a Story tests comment: the lines of
// the first fenced block after StoryTestsHeading. ok is false when body is not
// a Story tests comment (its first line is not the heading) or has no closed
// fenced block.
func ParseStoryTests(body string) (names []string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != StoryTestsHeading {
		return nil, false
	}
	in := false
	for _, line := range lines[1:] {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			if in {
				return names, true
			}
			in = true
			continue
		}
		if in && t != "" {
			names = append(names, t)
		}
	}
	return nil, false
}

// FindStoryTests returns the ticket's Story tests comment: the first one, so
// a run edits it in place and never writes a second.
func FindStoryTests(comments []Comment) (Comment, bool) {
	for _, c := range comments {
		if _, ok := ParseStoryTests(c.Body); ok {
			return c, true
		}
	}
	return Comment{}, false
}

// SameStoryTests reports whether the Story tests comment body names exactly
// the tests of names, in any order, each compared by its name (a line with
// its class or file and one without are the same test): a review that
// renamed, added or removed a test makes it stale.
func SameStoryTests(body string, names []string) bool {
	have, ok := ParseStoryTests(body)
	if !ok {
		return false
	}
	set := func(ns []string) map[string]bool {
		m := map[string]bool{}
		for _, n := range ns {
			if n = strings.TrimSpace(n); n != "" {
				m[ParseStoryTest(n).Name] = true
			}
		}
		return m
	}
	a, b := set(have), set(names)
	if len(a) != len(b) {
		return false
	}
	for n := range b {
		if !a[n] {
			return false
		}
	}
	return true
}

// ReleasedByPrefix starts the comment that withdraws a pick-up whose claim
// was lost: "Released by <pick-up text>".
const ReleasedByPrefix = "Released by "

// isRunComment reports whether c was written by a run, not a person: the
// Story tests comment, a pick-up or a release of one.
func isRunComment(c Comment) bool {
	if _, ok := ParseStoryTests(c.Body); ok {
		return true
	}
	b := strings.TrimSpace(c.Body)
	return strings.HasPrefix(b, PickedUpByPrefix) || strings.HasPrefix(b, ReleasedByPrefix)
}

// SentBack is a story's review on the ticket since its last push (the last
// edit of its Story tests comment).
type SentBack struct {
	// Pushed reports that the story's tests were pushed (a Story tests
	// comment exists); Since is its last edit.
	Pushed bool
	Since  time.Time
	// Feedback is the people's comments after the last push, oldest first.
	Feedback []Comment
	// PickedUp is the run of the first live pick-up comment after the last
	// push, "" for none: the run that holds the sent-back story. PickUp is
	// that comment.
	PickedUp string
	PickUp   Comment
	// Stale is the pick-up comments after the last push that are older than
	// the stale limit (optivem/gh-optivem#398): their run crashed or stopped
	// without pushing, so they count as released and hold nothing.
	Stale []Comment
}

// ReadSentBack reads a story's review from its comments (oldest first) at
// now. A pick-up comment created more than staleAfter before now, with no
// push after it, counts as released (optivem/gh-optivem#398): runs leave no
// other liveness trace on the ticket, so a run that posted it and crashed no
// longer holds the story for good. staleAfter <= 0 keeps every pick-up live.
func ReadSentBack(comments []Comment, now time.Time, staleAfter time.Duration) SentBack {
	st, ok := FindStoryTests(comments)
	if !ok {
		return SentBack{}
	}
	sb := SentBack{Pushed: true, Since: st.Updated}
	for _, c := range comments {
		if c.ID == st.ID || !c.Created.After(st.Updated) {
			continue
		}
		body := strings.TrimSpace(c.Body)
		if strings.HasPrefix(body, PickedUpByPrefix) {
			switch {
			case staleAfter > 0 && now.Sub(c.Created) > staleAfter:
				sb.Stale = append(sb.Stale, c)
			case sb.PickedUp == "":
				sb.PickedUp = strings.TrimSpace(strings.TrimPrefix(body, PickedUpByPrefix))
				sb.PickUp = c
			}
			continue
		}
		if isRunComment(c) {
			continue
		}
		sb.Feedback = append(sb.Feedback, c)
	}
	return sb
}

// PickUpHeldError is the claim-lost text for a story a live pick-up holds
// (optivem/gh-optivem#398): it names the blocking comment and how to release
// it, by deleting it or waiting until it counts as stale.
func (sb SentBack) PickUpHeldError(ticket string, staleAfter time.Duration) error {
	release := "delete that comment to release the story"
	if staleAfter > 0 {
		release = fmt.Sprintf("if that run is gone, delete the comment to release the story now, or run again after %s, when it counts as released (stories.pick-up-stale-after %s)",
			sb.PickUp.Created.Add(staleAfter).UTC().Format(time.RFC3339), staleAfter)
	}
	id := ""
	if sb.PickUp.ID != "" {
		id = " (comment " + sb.PickUp.ID + ")"
	}
	return fmt.Errorf("%w: %s was sent back and is held by the comment %q%s posted %s: %s",
		ErrClaimLost, ticket, firstLineOf(sb.PickUp.Body), id, sb.PickUp.Created.UTC().Format(time.RFC3339), release)
}

// firstLineOf is the first line of s, trimmed.
func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// ErrNoRejectionReason is returned (wrapped) for a story sent back to Tests In
// Progress with no comment since its last push: the run asks for the reason.
var ErrNoRejectionReason = errors.New("sent back with no reason")

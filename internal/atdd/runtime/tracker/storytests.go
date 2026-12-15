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
	fmt.Fprintf(&b, "The acceptance tests of %s, pushed to trunk disabled (commit %s). Review them: set the status to %s to approve them, or comment what to change and set the status back to %s.\n",
		ticket, commit, StatusTestsApproved, StatusTestsInProgress)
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

// isRunComment reports whether c was written by a run, not a person: the
// Story tests comment or a pick-up.
func isRunComment(c Comment) bool {
	if _, ok := ParseStoryTests(c.Body); ok {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(c.Body), PickedUpByPrefix)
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
	// PickedUp is the run of the first pick-up comment after the last push,
	// "" for none: the run that holds the sent-back story.
	PickedUp string
}

// ReadSentBack reads a story's review from its comments (oldest first).
func ReadSentBack(comments []Comment) SentBack {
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
			if sb.PickedUp == "" {
				sb.PickedUp = strings.TrimSpace(strings.TrimPrefix(body, PickedUpByPrefix))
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

// ErrNoRejectionReason is returned (wrapped) for a story sent back to Tests In
// Progress with no comment since its last push: the run asks for the reason.
var ErrNoRejectionReason = errors.New("sent back with no reason")

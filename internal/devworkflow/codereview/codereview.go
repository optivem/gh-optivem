// Package codereview is the non-blocking code review after the fact
// (optivem/gh-optivem#396, design point 11 of #387). Code gets no review
// before Done, so a review happens later, on a batch, with nothing waiting
// for it: `gh optivem code-review check` counts what changed since the
// last-code-review tag and, once enough has, opens one review ticket carrying
// an AI first pass (with a test-gaming check). The person handles the ticket;
// when it is closed, the next check moves the tag to the head it recorded.
//
// The git, GitHub and claude sides are interfaces, so tests use fakes. Every
// failed read stops the check: a count that could not be read never counts as
// zero.
package codereview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Tag is the git tag marking the head of the last reviewed code.
const Tag = "last-code-review"

// Label is the label of a review ticket.
const Label = "code-review"

// Git is the repository side of the check.
type Git interface {
	// TagCommit returns the commit the tag points at; found is false when
	// the tag does not exist. Any failed read is an error.
	TagCommit(ctx context.Context, tag string) (sha string, found bool, err error)
	// Head returns the commit HEAD points at.
	Head(ctx context.Context) (string, error)
	// CommitTime returns the committer date of the commit.
	CommitTime(ctx context.Context, sha string) (time.Time, error)
	// ChangedLines returns the added plus deleted lines in base..head.
	ChangedLines(ctx context.Context, base, head string) (int, error)
	// MoveTag points the tag at sha, here and on the remote.
	MoveTag(ctx context.Context, tag, sha string) error
}

// Ticket is a review ticket.
type Ticket struct {
	Number int
	URL    string
	Open   bool
	// Body is the ticket's description; its head marker (see HeadMarker)
	// records the head the review covers.
	Body string
}

// Tracker is the ticket side of the check.
type Tracker interface {
	// StoriesDoneSince counts the stories that reached Done since t.
	StoriesDoneSince(ctx context.Context, t time.Time) (int, error)
	// OpenReview returns an open review ticket, if any.
	OpenReview(ctx context.Context) (Ticket, bool, error)
	// LatestClosedReview returns the most recently created closed review
	// ticket, if any.
	LatestClosedReview(ctx context.Context) (Ticket, bool, error)
	// CreateReview files a review ticket labelled Label.
	CreateReview(ctx context.Context, title, body string) (Ticket, error)
}

// Reviewer writes the AI first pass of a review of base..head (base "" means
// all of history up to head).
type Reviewer interface {
	FirstPass(ctx context.Context, base, head string) (string, error)
}

// Thresholds are the counts at which a review is due; reaching any one is
// enough.
type Thresholds struct {
	Stories int
	Lines   int
	Days    int
}

// Checker runs the check.
type Checker struct {
	Git        Git
	Tracker    Tracker
	Reviewer   Reviewer
	Thresholds Thresholds
	Now        func() time.Time
	Out        io.Writer
}

// Counts are what changed since the tag.
type Counts struct {
	Stories int
	Lines   int
	Days    int
}

// Result is the outcome of one check.
type Result struct {
	// Action is "open" (a review ticket is open: nothing to do),
	// "not-due", or "opened" (a review ticket was filed).
	Action string
	// Ticket is the open or the filed review ticket.
	Ticket Ticket
	// TagMovedTo is the head the tag was moved to, "" when it was not moved.
	TagMovedTo string
	// Base is the tag's commit ("" when there is no tag) and Head the
	// current head.
	Base, Head string
	// Counts are the counts since the tag (zero when there is no tag).
	Counts Counts
	// Reasons name each threshold reached, or "no last-code-review tag".
	Reasons []string
}

// headMarkerRE reads the head a review ticket recorded.
var headMarkerRE = regexp.MustCompile(`<!--\s*code-review-head:\s*([0-9a-fA-F]{7,64})\s*-->`)

// HeadMarker is the hidden line a review ticket's body records its head in.
func HeadMarker(head string) string {
	return "<!-- code-review-head: " + head + " -->"
}

// RecordedHead returns the head a review ticket's body records. The body puts
// the AI first pass (text drawn from the diff) before the real marker, which
// the command writes last, so the last marker wins: a marker echoed from the
// diff can never move the tag.
func RecordedHead(body string) (string, bool) {
	all := headMarkerRE.FindAllStringSubmatch(body, -1)
	if len(all) == 0 {
		return "", false
	}
	return all[len(all)-1][1], true
}

// Check reads the review state and acts on it:
//
//  1. an open review ticket: nothing to do;
//  2. the latest review ticket is closed: move the tag to the head it
//     recorded (when the tag is not there yet);
//  3. no tag: a review is due now; else count stories Done, changed lines
//     and days since the tag, and a review is due when any reaches its
//     threshold (never when the tag is already at HEAD);
//  4. due: run the AI first pass and file the review ticket.
func (c Checker) Check(ctx context.Context) (Result, error) {
	out := c.Out
	if out == nil {
		out = io.Discard
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	var res Result

	open, found, err := c.Tracker.OpenReview(ctx)
	if err != nil {
		return res, fmt.Errorf("code-review: read the open review tickets: %w", err)
	}
	if found {
		res.Action, res.Ticket = "open", open
		fmt.Fprintf(out, "Review ticket open: %s. Nothing to do until it is closed.\n", ticketName(open))
		return res, nil
	}

	base, hasTag, err := c.Git.TagCommit(ctx, Tag)
	if err != nil {
		return res, fmt.Errorf("code-review: read the %s tag: %w", Tag, err)
	}

	closed, found, err := c.Tracker.LatestClosedReview(ctx)
	if err != nil {
		return res, fmt.Errorf("code-review: read the closed review tickets: %w", err)
	}
	if found {
		head, ok := RecordedHead(closed.Body)
		if !ok {
			return res, fmt.Errorf("code-review: the latest closed review ticket %s records no head (%s missing from its body): add it, or reopen the ticket", ticketName(closed), HeadMarker("<sha>"))
		}
		if !hasTag || !sameCommit(base, head) {
			if err := c.Git.MoveTag(ctx, Tag, head); err != nil {
				return res, fmt.Errorf("code-review: move the %s tag to %s (review %s closed): %w", Tag, head, ticketName(closed), err)
			}
			fmt.Fprintf(out, "Review %s is closed: moved the %s tag to %s.\n", ticketName(closed), Tag, head)
			base, hasTag, res.TagMovedTo = head, true, head
		}
	}

	head, err := c.Git.Head(ctx)
	if err != nil {
		return res, fmt.Errorf("code-review: read HEAD: %w", err)
	}
	res.Head = head
	if hasTag {
		res.Base = base
	}

	switch {
	case !hasTag:
		res.Reasons = []string{"no " + Tag + " tag"}
	case sameCommit(base, head):
		res.Action = "not-due"
		fmt.Fprintf(out, "The %s tag is at HEAD (%s): nothing to review.\n", Tag, short(head))
		return res, nil
	default:
		counts, err := c.count(ctx, base, head, now())
		if err != nil {
			return res, err
		}
		res.Counts = counts
		res.Reasons = c.reasons(counts)
		fmt.Fprintf(out, "Since %s (%s): %d stories Done (threshold %d), %d changed lines (threshold %d), %d days (threshold %d).\n",
			Tag, short(base), counts.Stories, c.Thresholds.Stories, counts.Lines, c.Thresholds.Lines, counts.Days, c.Thresholds.Days)
	}
	if len(res.Reasons) == 0 {
		res.Action = "not-due"
		fmt.Fprintln(out, "No review due.")
		return res, nil
	}

	fmt.Fprintf(out, "Review due (%s): running the AI first pass.\n", strings.Join(res.Reasons, ", "))
	pass, err := c.Reviewer.FirstPass(ctx, res.Base, head)
	if err != nil {
		return res, fmt.Errorf("code-review: AI first pass of %s failed, no review ticket filed: %w", rangeText(res.Base, head), err)
	}
	if strings.TrimSpace(pass) == "" {
		return res, errors.New("code-review: the AI first pass returned nothing, no review ticket filed")
	}
	t, err := c.Tracker.CreateReview(ctx, Title(res.Base, head), Body(res, pass))
	if err != nil {
		return res, fmt.Errorf("code-review: file the review ticket: %w", err)
	}
	res.Action, res.Ticket = "opened", t
	fmt.Fprintf(out, "Opened review ticket %s.\n", ticketName(t))
	return res, nil
}

func (c Checker) count(ctx context.Context, base, head string, now time.Time) (Counts, error) {
	since, err := c.Git.CommitTime(ctx, base)
	if err != nil {
		return Counts{}, fmt.Errorf("code-review: read the date of %s (%s): %w", Tag, base, err)
	}
	stories, err := c.Tracker.StoriesDoneSince(ctx, since)
	if err != nil {
		return Counts{}, fmt.Errorf("code-review: count the stories Done since %s: %w", since.Format(time.RFC3339), err)
	}
	lines, err := c.Git.ChangedLines(ctx, base, head)
	if err != nil {
		return Counts{}, fmt.Errorf("code-review: count the changed lines in %s..%s: %w", short(base), short(head), err)
	}
	days := int(now.Sub(since) / (24 * time.Hour))
	if days < 0 {
		days = 0
	}
	return Counts{Stories: stories, Lines: lines, Days: days}, nil
}

func (c Checker) reasons(n Counts) []string {
	var r []string
	if n.Stories >= c.Thresholds.Stories {
		r = append(r, fmt.Sprintf("%d stories Done >= %d", n.Stories, c.Thresholds.Stories))
	}
	if n.Lines >= c.Thresholds.Lines {
		r = append(r, fmt.Sprintf("%d changed lines >= %d", n.Lines, c.Thresholds.Lines))
	}
	if n.Days >= c.Thresholds.Days {
		r = append(r, fmt.Sprintf("%d days >= %d", n.Days, c.Thresholds.Days))
	}
	return r
}

// Title is the review ticket's title.
func Title(base, head string) string {
	if base == "" {
		return "Code review: all code up to " + short(head)
	}
	return "Code review: " + short(base) + ".." + short(head)
}

// Body is the review ticket's description: the commit range and head, why
// the review is due, what the person does with it, and the AI first pass.
func Body(r Result, firstPass string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Code review after the fact (non-blocking): nothing waits for this ticket.\n\n")
	fmt.Fprintf(&b, "- Range: %s\n", rangeText(r.Base, r.Head))
	fmt.Fprintf(&b, "- Head: `%s`\n", r.Head)
	fmt.Fprintf(&b, "- Due because: %s\n\n", strings.Join(r.Reasons, ", "))
	fmt.Fprintf(&b, "Review the range. Turn each real finding into a refactor or bug ticket, then close this ticket: the next `gh optivem code-review check` moves the `%s` tag to the head above.\n\n", Tag)
	fmt.Fprintf(&b, "## AI first pass\n\n%s\n\n%s\n", strings.TrimSpace(firstPass), HeadMarker(r.Head))
	return b.String()
}

func rangeText(base, head string) string {
	if base == "" {
		return "all commits up to `" + head + "` (no " + Tag + " tag yet)"
	}
	return "`" + base + ".." + head + "`"
}

func ticketName(t Ticket) string {
	if t.URL != "" {
		return t.URL
	}
	return fmt.Sprintf("#%d", t.Number)
}

// sameCommit compares two SHAs, allowing one to be an abbreviation.
func sameCommit(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == "" || b == "" {
		return false
	}
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

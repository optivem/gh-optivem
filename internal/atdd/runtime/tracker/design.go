package tracker

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
)

// The optional design step (optivem/gh-optivem#557): a story that changes a
// boundary (a new module or package, a new external dependency, a changed
// public contract, a changed architecture rule) has its design approved
// between its acceptance tests and its code. The Design Note section of the
// ticket's body is both the flag and the note: the acceptance criteria
// drafter proposes it, the person keeps or clears it at the criteria review,
// and a story without it goes straight to its code. The section starts with
// an "Approved: <ADR>" line once a person approved it, so an approved design
// is never reviewed twice.

// The parts of a design note, each a heading.
const (
	DesignBoundaries   = "Boundaries"
	DesignDependencies = "Dependencies"
	DesignTestStrategy = "Test strategy"
)

// DesignStatuses are the statuses only a story that changes a boundary has.
var DesignStatuses = []string{StatusDesignDrafted, StatusDesignInReview, StatusDesignApproved}

// designApprovedPrefix is followed by the ADR's path and a closing backtick.
const designApprovedPrefix = "Approved: `"

// designHeadingRE matches the start of a heading of ## or deeper, as package
// intake reads headings: indented too.
var designHeadingRE = regexp.MustCompile(`(?m)^([ \t]*)#(#+)`)

// NewDesignNote is the note a flagged story starts with: the boundaries it
// changes, its dependencies and test strategy still to be written.
func NewDesignNote(boundaries []string) string {
	var b strings.Builder
	b.WriteString("### " + DesignBoundaries + "\n\n")
	for _, l := range boundaries {
		b.WriteString("- " + strings.TrimLeft(strings.TrimSpace(l), "-* ") + "\n")
	}
	b.WriteString("\n### " + DesignDependencies + "\n\n### " + DesignTestStrategy)
	return b.String()
}

// DesignNote returns the design note of a ticket's body without its approval
// line, and whether the ticket is flagged for the design review at all.
func DesignNote(body string) (note string, flagged bool) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	if !intake.HasSection(body, intake.SectionDesignNote) {
		return "", false
	}
	note = intake.ExtractSection(body, intake.SectionDesignNote).Body
	if first, rest, _ := strings.Cut(note, "\n"); strings.HasPrefix(first, designApprovedPrefix) {
		note = rest
	}
	return strings.TrimSpace(note), true
}

// DesignPending reports whether the ticket's body asks for a design review
// that no person has approved yet.
func DesignPending(body string) bool {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	return intake.HasSection(body, intake.SectionDesignNote) &&
		!strings.HasPrefix(intake.ExtractSection(body, intake.SectionDesignNote).Body, designApprovedPrefix)
}

// SetDesignNote returns body with its design note set to note, approved as the
// ADR at adr ("" while it is not approved).
func SetDesignNote(body, note, adr string) string {
	note = strings.TrimSpace(note)
	if adr != "" {
		note = designApprovedPrefix + adr + "`\n\n" + note
	}
	return intake.ReplaceSection(strings.ReplaceAll(body, "\r\n", "\n"), intake.SectionDesignNote, note)
}

// draftHeadingRE matches a heading line of a draft.
var draftHeadingRE = regexp.MustCompile(`(?m)^[ \t]*#+[ \t]*(.*?)[ \t]*$`)

// FillDesignNote returns note with its empty parts filled from draft, a note an
// agent wrote (optivem/gh-optivem#563). A part that already says something is
// kept as it is, except the Boundaries of a note nobody worked on yet: the
// draft's text goes below the flagged boundaries, if the draft also fills
// another part. Without one the note would still look untouched, and the next
// draft would be added below this one. Only the draft's three parts
// are read and a heading inside them becomes bold text, so a draft can never
// add an approval line or another section to the ticket.
func FillDesignNote(note, draft string) string {
	draft = strings.ReplaceAll(draft, "\r\n", "\n")
	missing := MissingDesignParts(note)
	bare := func(missing []string) bool {
		return slices.Contains(missing, DesignDependencies) && slices.Contains(missing, DesignTestStrategy)
	}
	untouched := bare(missing) && !bare(MissingDesignParts(draft))
	for _, p := range []string{DesignBoundaries, DesignDependencies, DesignTestStrategy} {
		text := intake.ExtractSection(draft, p).Body
		text = strings.TrimSpace(draftHeadingRE.ReplaceAllString(text, "**$1**"))
		if text == "" {
			continue
		}
		switch {
		case slices.Contains(missing, p):
		case p == DesignBoundaries && untouched:
			text = strings.TrimSpace(intake.ExtractSection(note, p).Body) + "\n\n" + text
		default:
			continue
		}
		if intake.HasSection(note, p) {
			note = intake.ReplaceSection(note, p, text)
		} else {
			note = strings.TrimSpace(note) + "\n\n### " + p + "\n\n" + text
		}
	}
	return strings.TrimSpace(note)
}

// MissingDesignParts names the parts of note that are absent or empty.
func MissingDesignParts(note string) []string {
	var missing []string
	for _, p := range []string{DesignBoundaries, DesignDependencies, DesignTestStrategy} {
		if strings.TrimSpace(intake.ExtractSection(note, p).Body) == "" {
			missing = append(missing, p)
		}
	}
	return missing
}

// PromoteHeadings raises the note's headings one level, as an ADR has them;
// DemoteHeadings lowers them back, as the ticket has them.
func PromoteHeadings(note string) string { return designHeadingRE.ReplaceAllString(note, "$1$2") }

// DemoteHeadings is the inverse of PromoteHeadings.
func DemoteHeadings(text string) string { return designHeadingRE.ReplaceAllString(text, "$1##$2") }

// AddDesignBoundaries returns note with the boundaries it does not name yet
// added to its Boundaries part.
func AddDesignBoundaries(note string, boundaries []string) string {
	part := intake.ExtractSection(note, DesignBoundaries).Body
	added := part
	for _, l := range boundaries {
		if l = strings.TrimLeft(strings.TrimSpace(l), "-* "); !strings.Contains(note, l) {
			added += "\n- " + l
		}
	}
	switch {
	case added == part:
		return note
	case intake.HasSection(note, DesignBoundaries):
		return strings.TrimSpace(intake.ReplaceSection(note, DesignBoundaries, added))
	}
	return strings.TrimSpace("### " + DesignBoundaries + "\n\n" + strings.TrimSpace(added) + "\n\n" + note)
}

// RouteToDesign moves a story at Acceptance Tests Approved whose design still
// needs an approval to Design Drafted, and reports whether it did. Any other
// story is left alone.
func RouteToDesign(ctx context.Context, t Tracker, i Issue) (bool, error) {
	body, err := t.ReadBody(ctx, i)
	if err != nil {
		return false, fmt.Errorf("read #%s for its design note: %w", i.ID, err)
	}
	if !DesignPending(body) {
		return false, nil
	}
	if err := t.Claim(ctx, i.Handle, StatusAcceptanceTestsApproved, StatusDesignDrafted); err != nil {
		return false, err
	}
	return true, nil
}

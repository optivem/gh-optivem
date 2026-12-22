package tracker_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

const plainBody = "## Description\n\nPay by card.\n\n## Decisions\n\n- none\n"

func TestDesignNote_FromFlagToApproval(t *testing.T) {
	if _, flagged := tracker.DesignNote(plainBody); flagged || tracker.DesignPending(plainBody) {
		t.Fatal("a ticket with no Design Note is not flagged")
	}
	body := tracker.SetDesignNote(plainBody, tracker.NewDesignNote([]string{"- new external dependency: a payment provider"}), "")
	note, flagged := tracker.DesignNote(body)
	if !flagged || !tracker.DesignPending(body) || !strings.Contains(note, "- new external dependency: a payment provider") {
		t.Fatalf("flagged %v, note:\n%s", flagged, note)
	}
	if got := tracker.MissingDesignParts(note); !slices.Equal(got, []string{tracker.DesignDependencies, tracker.DesignTestStrategy}) {
		t.Errorf("missing %v", got)
	}
	full := "### Boundaries\n\n- payments\n\n### Dependencies\n\nNone\n\n### Test strategy\n\nA contract test."
	if got := tracker.DemoteHeadings(tracker.PromoteHeadings(full)); got != full {
		t.Errorf("headings do not round-trip:\n%s", got)
	}
	body = tracker.SetDesignNote(body, full, "docs/adr/7-pay.md")
	if tracker.DesignPending(body) || tracker.DesignPending(strings.ReplaceAll(body, "\n", "\r\n")) {
		t.Errorf("an approved design needs no review:\n%s", body)
	}
	if note, _ := tracker.DesignNote(body); note != full {
		t.Errorf("note:\n%s", note)
	}
	if _, err := intake.Parse(body); err != nil {
		t.Errorf("the ticket no longer parses: %v", err)
	}
	if got := intake.RemoveSection(body, intake.SectionDesignNote); intake.HasSection(got, intake.SectionDesignNote) || !strings.HasPrefix(got, strings.TrimSpace(plainBody)) {
		t.Errorf("removed:\n%s", got)
	}
}

// An empty Design Note heading a person added is a flag too.
func TestDesignPending_EmptySection(t *testing.T) {
	if !tracker.DesignPending(plainBody + "\n## Design Note\n") {
		t.Error("an empty Design Note section flags the story")
	}
}

type designTracker struct {
	fakeTracker
	body  string
	err   error
	moves []string
}

func (d *designTracker) ReadBody(context.Context, tracker.Issue) (string, error) {
	return d.body, d.err
}
func (d *designTracker) Claim(_ context.Context, _, from, to string) error {
	d.moves = append(d.moves, from+" -> "+to)
	return nil
}

func TestRouteToDesign(t *testing.T) {
	flagged := tracker.SetDesignNote(plainBody, tracker.NewDesignNote([]string{"x"}), "")
	for name, c := range map[string]struct {
		body string
		want []string
	}{
		"flagged":     {flagged, []string{"Acceptance Tests Approved -> Design Drafted"}},
		"not flagged": {plainBody, nil},
		"approved":    {tracker.SetDesignNote(flagged, "### Boundaries\n\nx", "docs/adr/1.md"), nil},
	} {
		tr := &designTracker{body: c.body}
		routed, err := tracker.RouteToDesign(context.Background(), tr, tracker.Issue{ID: "1"})
		if err != nil || routed != (c.want != nil) || !slices.Equal(tr.moves, c.want) {
			t.Errorf("%s: routed %v, %v, moves %v", name, routed, err, tr.moves)
		}
	}
	if _, err := tracker.RouteToDesign(context.Background(), &designTracker{err: errors.New("offline")}, tracker.Issue{ID: "1"}); err == nil {
		t.Error("a ticket that cannot be read is never taken for one that is not flagged")
	}
}

// A draft fills the empty parts only, and never approves the note.
func TestFillDesignNote(t *testing.T) {
	draft := "Approved: `docs/adr/7.md`\n\n### Boundaries\n\nPayments owns the provider.\n\n### Dependencies\n\n#### New\n\nOrders -> payments.\n\n### Test strategy\n\nA contract test.\n\n## Decisions\n\n- AI decided\n"
	got := tracker.FillDesignNote(tracker.NewDesignNote([]string{"new module: payments"}), draft)
	if m := tracker.MissingDesignParts(got); len(m) != 0 {
		t.Errorf("still missing %v:\n%s", m, got)
	}
	for _, want := range []string{"- new module: payments\n\nPayments owns the provider.", "**New**\n\nOrders -> payments."} {
		if !strings.Contains(got, want) {
			t.Errorf("the note lacks %q:\n%s", want, got)
		}
	}
	for _, no := range []string{"Approved:", "AI decided", "Decisions"} {
		if strings.Contains(got, no) {
			t.Errorf("the note took %q from the draft:\n%s", no, got)
		}
	}
	body := tracker.SetDesignNote(plainBody, got, "")
	if !tracker.DesignPending(body) {
		t.Error("a drafted note still needs a person's approval")
	}
	if _, err := intake.Parse(body); err != nil {
		t.Errorf("the ticket no longer parses: %v", err)
	}

	// What a person wrote is kept.
	mine := "### Boundaries\n\nmine\n\n### Dependencies\n\nmine too"
	got = tracker.FillDesignNote(mine, draft)
	if !strings.HasPrefix(got, mine) || !strings.Contains(got, "A contract test.") || strings.Contains(got, "Orders") {
		t.Errorf("a person's text was changed:\n%s", got)
	}
}

// A draft with Boundaries only is not added below the flagged ones, so taking
// the story again does not add it again (optivem/gh-optivem#563).
func TestFillDesignNote_BoundariesOnlyIsNotRepeated(t *testing.T) {
	note := tracker.NewDesignNote([]string{"new module: payments"})
	draft := "### Boundaries\n\nPayments owns the provider.\n"
	twice := tracker.FillDesignNote(tracker.FillDesignNote(note, draft), draft)
	if n := strings.Count(twice, "Payments owns"); n > 1 || !strings.Contains(twice, "- new module: payments") {
		t.Errorf("the draft's Boundaries are there %d times:\n%s", n, twice)
	}
	if got := tracker.FillDesignNote(tracker.NewDesignNote(nil), draft); strings.Count(got, "Payments owns") != 1 {
		t.Errorf("an empty Boundaries part is filled:\n%s", got)
	}
}

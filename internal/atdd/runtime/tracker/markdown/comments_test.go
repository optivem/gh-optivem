package markdown

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

var _ tracker.Commenter = (*Tracker)(nil)
var _ tracker.StatusReader = (*Tracker)(nil)

// Comments live in a JSON file per ticket under the board's .comments folder
// (optivem/gh-optivem#392): added oldest first, edited in place, kept across a
// status move; Status reads the folder that holds the ticket.
func TestComments_AddEditAndStatus(t *testing.T) {
	root := newBoard(t, map[string]string{"acceptance-criteria-approved/001-gift.md": "# Gift\n"})
	tr, err := New(root, newFakeGit(t, root))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	h := filepath.Join(root, "acceptance-criteria-approved", "001-gift.md")
	if s, err := tr.Status(ctx, h); err != nil || s != tracker.StatusReady {
		t.Fatalf("Status = %q, %v, want Acceptance Criteria Approved", s, err)
	}
	first, err := tr.AddComment(ctx, h, "one")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.AddComment(ctx, h, "two"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.EditComment(ctx, h, first.ID, "one, edited"); err != nil {
		t.Fatal(err)
	}
	// Another status folder, same ticket: its comments follow it.
	cs, err := tr.Comments(ctx, filepath.Join(root, "acceptance-tests-in-review", "001-gift.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Body != "one, edited" || cs[1].Body != "two" || cs[0].Updated.Before(cs[0].Created) {
		t.Errorf("comments = %+v, want [one, edited; two]", cs)
	}
	if _, err := tr.EditComment(ctx, h, "9", "x"); err == nil {
		t.Error("editing a missing comment: want an error")
	}
	if _, err := tr.Status(ctx, filepath.Join(root, "acceptance-criteria-approved", "nope.md")); err == nil {
		t.Error("a ticket in no status folder: want an error")
	}
}

// TestWritePreparation: the preparation is one comment of a markdown ticket,
// replaced by the next round; the file is not touched (optivem/gh-optivem#569).
func TestWritePreparation(t *testing.T) {
	ctx := context.Background()
	const file = "# Pay\n"
	board := newBoard(t, map[string]string{"selected/001-pay.md": file})
	tr, err := New(board, newFakeGit(t, board))
	if err != nil {
		t.Fatal(err)
	}
	i, err := tr.FindIssue(ctx, "001-pay")
	if err != nil {
		t.Fatal(err)
	}
	for _, today := range []string{"first round", "second round"} {
		_, known, err := tracker.ReadPreparation(ctx, tr, i.Handle)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tracker.WritePreparation(ctx, tr, i.Handle, tracker.Preparation{Today: today}, known); err != nil {
			t.Fatal(err)
		}
	}
	cs, err := tr.Comments(ctx, i.Handle)
	if err != nil || len(cs) != 1 || !strings.Contains(cs[0].Body, "second round") || strings.Contains(cs[0].Body, "first round") {
		t.Errorf("comments %+v, %v", cs, err)
	}
	if body, err := tr.ReadBody(ctx, i); err != nil || body != file {
		t.Errorf("body %q, %v", body, err)
	}
}

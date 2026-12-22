package markdown

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// A board made before the design review (optivem/gh-optivem#557) has no design
// folders: it still passes Verify, an unflagged story still goes to its code,
// and the first flagged story creates the folder it needs.
func TestDesignFolders_AreOptional(t *testing.T) {
	root := newBoard(t, map[string]string{
		"acceptance-tests-approved/1.md": "# Plain\n\n## Description\n\nx\n",
		"acceptance-tests-approved/2.md": "# Flagged\n\n## Design Note\n\nA new module.\n",
	})
	for _, d := range []string{"design-drafted", "design-in-review", "design-approved"} {
		if err := os.Remove(filepath.Join(root, d)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	tr, err := New(root, newFakeGit(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Verify(ctx); err != nil {
		t.Errorf("Verify = %v, want an older board accepted", err)
	}
	if is, err := tr.ListByStatus(ctx, tracker.StatusDesignApproved); err != nil || len(is) != 0 {
		t.Errorf("ListByStatus = %v, %v, want an empty column", is, err)
	}
	for id, want := range map[string]bool{"1": false, "2": true} {
		i := tracker.Issue{ID: id, Handle: filepath.Join(root, "acceptance-tests-approved", id+".md")}
		if routed, err := tracker.RouteToDesign(ctx, tr, i); err != nil || routed != want {
			t.Errorf("#%s: routed %v, %v, want %v", id, routed, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "design-drafted", "2.md")); err != nil {
		t.Errorf("the flagged story is not in design-drafted/: %v", err)
	}
	if err := tr.Claim(ctx, filepath.Join(root, "acceptance-tests-approved", "1.md"), tracker.StatusAcceptanceTestsApproved, tracker.StatusCodeInProgress); err != nil {
		t.Errorf("claim the unflagged story: %v", err)
	}
	if err := tr.Verify(ctx); err != nil {
		t.Errorf("Verify with one design folder = %v", err)
	}
}

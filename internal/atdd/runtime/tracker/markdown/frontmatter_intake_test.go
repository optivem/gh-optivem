package markdown_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
)

// A ticket file with frontmatter (type + blocked-by) and an H1 title reads
// back through the tracker (title, kind) and parses through intake (body).
func TestFrontmatterTicket_TrackerAndIntake(t *testing.T) {
	board := t.TempDir()
	dir := filepath.Join(board, "acceptance-criteria-approved")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "story-001-add-cart.md")
	content := "---\ntype: Story\nblocked-by: story-000-base\n---\n# Add cart\n\n## Description\n\nLet users add items.\n\n## Acceptance Criteria\n\nScenario: Add\n  Given a cart\n  When I add an item\n  Then it holds one item\n"
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := markdown.New(board, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	issue, err := tr.FindIssue(ctx, file)
	if err != nil {
		t.Fatalf("FindIssue: %v", err)
	}
	if issue.Title != "Add cart" {
		t.Fatalf("Title: got %q, want %q", issue.Title, "Add cart")
	}
	kind, confident, err := tr.Classify(ctx, issue)
	if err != nil || kind != "story" || !confident {
		t.Fatalf("Classify: got (%q, %v, %v), want (story, true, nil)", kind, confident, err)
	}
	body, err := tr.ReadBody(ctx, issue)
	if err != nil {
		t.Fatal(err)
	}
	r, err := intake.Parse(body)
	if err != nil {
		t.Fatalf("intake.Parse: %v", err)
	}
	if r.Description.Body != "Let users add items." || !r.AcceptanceCriteria.Found {
		t.Fatalf("parsed: description %q, AC found %v", r.Description.Body, r.AcceptanceCriteria.Found)
	}
}

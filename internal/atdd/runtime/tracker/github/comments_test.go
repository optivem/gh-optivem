package github

import (
	"context"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

var _ tracker.Commenter = (*Tracker)(nil)
var _ tracker.StatusReader = (*Tracker)(nil)

// The issue's comments are read paginated, posted and edited over REST
// (optivem/gh-optivem#392); Status reads the issue's status as Claim does.
func TestComments_ListAddEdit(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on([]string{"api", "-H", apiVersionHeader, "--paginate", "repos/optivem/shop/issues/42/comments?per_page=100", "--jq", ".[]"},
		[]byte(`{"id":7,"body":"rename shouldA","created_at":"2026-12-14T09:00:00Z","updated_at":"2026-12-14T09:01:00Z"}`+"\n"), nil)
	gh.on([]string{"api", "-H", apiVersionHeader, "-X", "POST", "repos/optivem/shop/issues/42/comments", "-f", "body=Picked up by run-a"},
		[]byte(`{"id":8,"body":"Picked up by run-a","created_at":"2026-12-14T09:02:00Z","updated_at":"2026-12-14T09:02:00Z"}`), nil)
	gh.on([]string{"api", "-H", apiVersionHeader, "-X", "PATCH", "repos/optivem/shop/issues/comments/7", "-f", "body=edited"},
		[]byte(`{"id":7,"body":"edited","created_at":"2026-12-14T09:00:00Z","updated_at":"2026-12-14T09:03:00Z"}`), nil)
	gh.on(getIssueArgs("optivem/shop", 42), issueJSON(42, "status:acceptance-tests-in-review"), nil)
	tr := mustNew(t, repoURL, gh)
	ctx := context.Background()
	cs, err := tr.Comments(ctx, "optivem/shop#42")
	if err != nil || len(cs) != 1 || cs[0].ID != "7" || cs[0].Body != "rename shouldA" || cs[0].Updated.Minute() != 1 {
		t.Fatalf("Comments = %+v, %v", cs, err)
	}
	if c, err := tr.AddComment(ctx, "optivem/shop#42", "Picked up by run-a"); err != nil || c.ID != "8" {
		t.Fatalf("AddComment = %+v, %v", c, err)
	}
	if c, err := tr.EditComment(ctx, "optivem/shop#42", "7", "edited"); err != nil || c.Body != "edited" || c.Updated.Minute() != 3 {
		t.Fatalf("EditComment = %+v, %v", c, err)
	}
	if s, err := tr.Status(ctx, "optivem/shop#42"); err != nil || s != tracker.StatusTestsInReview {
		t.Fatalf("Status = %q, %v, want Tests In Review", s, err)
	}
}

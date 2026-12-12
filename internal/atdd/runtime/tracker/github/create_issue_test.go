package github

import (
	"context"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

var coverTask = tracker.NewIssue{
	Title: "Cover UC-012 with acceptance tests", Body: "B", Kind: "Task",
	Subtype: "legacy-coverage", Key: "UC-012",
}

func listOpenArgs() []string {
	return []string{"api", "repos/optivem/shop/issues?state=open&per_page=100&labels=subtype:legacy-coverage"}
}

func TestCreateIssue_FilesNewIssueNextToNear(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(listOpenArgs(), []byte(`[{"number":30,"title":"Cover UC-0123 with acceptance tests"}]`), nil)
	gh.on([]string{"api", "-X", "POST", "repos/optivem/shop/issues",
		"-f", "title=Cover UC-012 with acceptance tests", "-f", "body=B", "-f", "type=Task", "-f", "labels[]=subtype:legacy-coverage"},
		[]byte(`{"id":900,"number":51,"title":"Cover UC-012 with acceptance tests","html_url":"https://github.com/optivem/shop/issues/51"}`), nil)
	tr, _ := New(repoURL, gh)
	i, created, err := tr.CreateIssue(context.Background(), "optivem/shop#42", coverTask)
	if err != nil || !created {
		t.Fatalf("CreateIssue = %+v, %v, %v", i, created, err)
	}
	if i.ID != "51" || i.Handle != "optivem/shop#51" || i.URL != "https://github.com/optivem/shop/issues/51" {
		t.Errorf("issue = %+v", i)
	}
}

func TestCreateIssue_ReturnsOpenIssueNamingKey(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(listOpenArgs(), []byte(`[{"number":29,"title":"PR","body":"UC-012","pull_request":{}},{"number":33,"title":"t","body":"covers UC-012.2 first","html_url":"https://github.com/optivem/shop/issues/33"}]`), nil)
	tr, _ := New(repoURL, gh)
	i, created, err := tr.CreateIssue(context.Background(), "optivem/shop#42", coverTask)
	if err != nil || created || i.Handle != "optivem/shop#33" {
		t.Fatalf("CreateIssue = %+v, %v, %v; want the open #33, not created", i, created, err)
	}
	if len(gh.calls) != 1 {
		t.Errorf("calls = %v, want only the list", gh.calls)
	}
}

func TestLinkBlocker_LinksOnceByIssueID(t *testing.T) {
	gh := newFakeRunner(t)
	deps := "repos/optivem/shop/issues/42/dependencies/blocked_by"
	gh.on([]string{"api", deps}, []byte(`[{"number":51,"html_url":"https://github.com/other/repo/issues/51"}]`), nil)
	gh.on([]string{"api", "repos/optivem/shop/issues/51"}, []byte(`{"id":900,"number":51}`), nil)
	gh.on([]string{"api", "-X", "POST", deps, "-F", "issue_id=900"}, []byte(`{}`), nil)
	tr, _ := New(repoURL, gh)
	if err := tr.LinkBlocker(context.Background(), "optivem/shop#42", "optivem/shop#51"); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 3 {
		t.Errorf("calls = %v, want list, read, link", gh.calls)
	}

	gh = newFakeRunner(t)
	gh.on([]string{"api", deps}, []byte(`[{"number":51,"html_url":"https://github.com/optivem/shop/issues/51"}]`), nil)
	tr, _ = New(repoURL, gh)
	if err := tr.LinkBlocker(context.Background(), "optivem/shop#42", "optivem/shop#51"); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 1 {
		t.Errorf("an existing link was linked again: %v", gh.calls)
	}
}

func TestLinkBlocker_UnreadableBlockerURLIsAnError(t *testing.T) {
	gh := newFakeRunner(t)
	deps := "repos/optivem/shop/issues/42/dependencies/blocked_by"
	gh.on([]string{"api", deps}, []byte(`[{"number":51,"html_url":""}]`), nil)
	tr, _ := New(repoURL, gh)
	if err := tr.LinkBlocker(context.Background(), "optivem/shop#42", "optivem/shop#51"); err == nil {
		t.Fatal("LinkBlocker: want an error, an unreadable blocker URL is not proof the link exists")
	}
	if len(gh.calls) != 1 {
		t.Errorf("calls = %v, want only the list", gh.calls)
	}
}

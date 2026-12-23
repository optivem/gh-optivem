package markdown

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

var coverTask = tracker.NewIssue{
	Title: "Cover UC-012 with acceptance tests", Body: "## Description\n\nPin UC-012.\n", Kind: "Task",
	Subtype: "legacy-coverage", Key: "UC-012",
}

func TestCreateIssue_FilesInBacklogWithNextNumber(t *testing.T) {
	board := newBoard(t, map[string]string{
		"acceptance-criteria-approved/007-story.md":    "# Story\n",
		"done/012-old-cover.md":                        "---\nsubtype: legacy-coverage\n---\n# Cover UC-012\n",
		"acceptance-criteria-approved/003-other-uc.md": "---\nsubtype: legacy-coverage\n---\n# Cover UC-0123\n",
		"acceptance-tests-in-progress/notes.md":        "# notes\n",
	})
	git := newFakeGit(t, board)
	tr, err := New(board, git)
	if err != nil {
		t.Fatal(err)
	}
	i, created, err := tr.CreateIssue(context.Background(), "", coverTask)
	if err != nil || !created {
		t.Fatalf("CreateIssue = %+v, %v, %v", i, created, err)
	}
	want := filepath.Join(board, "backlog", "013-cover-uc-012-with-acceptance-tests.md")
	if i.Handle != want || i.ID != "013-cover-uc-012-with-acceptance-tests" || i.Title != coverTask.Title {
		t.Errorf("issue = %+v, want handle %s", i, want)
	}
	body, _ := os.ReadFile(want)
	if got := string(body); got != "---\ntype: task\nsubtype: legacy-coverage\n---\n# Cover UC-012 with acceptance tests\n\n## Description\n\nPin UC-012.\n" {
		t.Errorf("file =\n%s", got)
	}
	if !reflect.DeepEqual(git.calls, [][]string{{"add", filepath.Join("backlog", "013-cover-uc-012-with-acceptance-tests.md")}}) {
		t.Errorf("git calls = %v, want the new file staged", git.calls)
	}
	// A re-run finds the open file and files nothing new.
	again, created, err := tr.CreateIssue(context.Background(), "", coverTask)
	if err != nil || created || again.Handle != want {
		t.Errorf("re-run = %+v, %v, %v; want the filed %s, not created", again, created, err, want)
	}
}

func TestLinkBlocker_RecordsBlockedByOnce(t *testing.T) {
	board := newBoard(t, map[string]string{
		"acceptance-criteria-approved/001-story.md": "# Story\n\n## Description\n\nx\n",
		"acceptance-criteria-approved/002-typed.md": "---\ntype: story\nblocked-by: 009-x\n---\n# Typed\n",
		"backlog/005-cover.md":                      "# Cover\n",
	})
	tr, _ := New(board, newFakeGit(t, board))
	blocker := filepath.Join(board, "backlog", "005-cover.md")
	story := filepath.Join(board, "acceptance-criteria-approved", "001-story.md")
	typed := filepath.Join(board, "acceptance-criteria-approved", "002-typed.md")
	for range 2 {
		for _, h := range []string{story, typed} {
			if err := tr.LinkBlocker(context.Background(), h, blocker); err != nil {
				t.Fatal(err)
			}
		}
	}
	b, _ := os.ReadFile(story)
	if got := string(b); got != "---\nblocked-by: 005-cover\n---\n# Story\n\n## Description\n\nx\n" {
		t.Errorf("story =\n%s", got)
	}
	b, _ = os.ReadFile(typed)
	if got := blockedBy(string(b)); !reflect.DeepEqual(got, []string{"009-x", "005-cover"}) || !strings.HasPrefix(string(b), "---\ntype: story\n") {
		t.Errorf("typed blocked-by = %v, file =\n%s", got, b)
	}
}

// Every canonical status has its own folder (optivem/gh-optivem#389, #468).
func TestStatusDirs_OnePerStatus(t *testing.T) {
	want := []string{"backlog", "selection-in-review", "selected",
		"business-needs-in-preparation", "business-needs-prepared",
		"business-needs-in-discovery", "business-needs-discovered",
		"acceptance-criteria-in-progress", "acceptance-criteria-drafted",
		"acceptance-criteria-in-review", "acceptance-criteria-approved",
		"acceptance-tests-in-progress", "acceptance-tests-drafted",
		"acceptance-tests-in-review", "acceptance-tests-blocked",
		"acceptance-tests-fix-in-progress", "acceptance-tests-approved",
		"design-drafted", "design-in-review", "design-approved",
		"code-in-progress", "code-blocked", "code-fix-in-progress",
		"development-done", "in-acceptance-stage", "acceptance-stage-passed",
		"in-qa-stage", "qa-stage-passed", "in-production-stage", "done"}
	if got := StatusDirs(); !reflect.DeepEqual(got, want) {
		t.Errorf("StatusDirs() = %v, want %v", got, want)
	}
	for i, status := range tracker.Statuses {
		if got, err := statusDir(status); err != nil || got != want[i] {
			t.Errorf("statusDir(%q) = %q, %v; want %q", status, got, err, want[i])
		}
	}
}

package actions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
)

// The cover-legacy step goes through the tracker, so it works on the
// markdown tracker too (optivem/gh-optivem#328): it files the Task on the
// board, links it as blocking the story, and a re-run files nothing new.
func TestEnsureCoverLegacyBlocker_MarkdownTracker(t *testing.T) {
	board := t.TempDir()
	story := filepath.Join(board, "acceptance-criteria-approved", "001-story.md")
	if err := os.MkdirAll(filepath.Dir(story), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(story, []byte("# Story\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tk, err := markdown.New(board, noopGit{})
	if err != nil {
		t.Fatal(err)
	}
	a := newActions(Deps{Tracker: tk})
	ref, filed, err := a.ensureCoverLegacyBlocker(story, "UC-012")
	if err != nil || !filed || ref != "002-cover-uc-012-with-acceptance-tests" {
		t.Fatalf("ensureCoverLegacyBlocker = %q, %v, %v", ref, filed, err)
	}
	task, err := os.ReadFile(filepath.Join(board, "backlog", ref+".md"))
	if err != nil || !strings.Contains(string(task), "subtype: legacy-coverage") || !strings.Contains(string(task), "story #001-story") {
		t.Errorf("task file = %q, %v", task, err)
	}
	if ref, filed, err = a.ensureCoverLegacyBlocker(story, "UC-012"); err != nil || filed {
		t.Errorf("re-run = %q, %v, %v; want the open task, not filed", ref, filed, err)
	}
	b, _ := os.ReadFile(story)
	if got := string(b); got != "---\nblocked-by: 002-cover-uc-012-with-acceptance-tests\n---\n# Story\n" {
		t.Errorf("story =\n%s", got)
	}
}

// noopGit is a markdown.GitRunner that runs nothing.
type noopGit struct{}

func (noopGit) Run(context.Context, ...string) ([]byte, error) { return nil, nil }

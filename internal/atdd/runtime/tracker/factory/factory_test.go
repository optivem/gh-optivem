package factory_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestOpen_GitHubProviderRoutes constructs the github adapter for a
// well-formed projectV2 URL.
func TestOpen_GitHubProviderRoutes(t *testing.T) {
	t.Parallel()
	tr, err := factory.Open(context.Background(), projectconfig.Project{
		Provider: projectconfig.ProviderGitHub,
		URL:      "https://github.com/orgs/optivem/projects/20",
	})
	if err != nil {
		t.Fatalf("Open(github): %v", err)
	}
	if tr == nil {
		t.Fatal("Open(github): want non-nil Tracker, got nil")
	}
}

// TestOpen_MarkdownProviderRoutes constructs the markdown adapter for
// a relative directory path. The path doesn't need to exist for New
// to succeed — Verify is the layer that checks layout.
func TestOpen_MarkdownProviderRoutes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tr, err := factory.Open(context.Background(), projectconfig.Project{
		Provider: projectconfig.ProviderMarkdown,
		URL:      dir,
	})
	if err != nil {
		t.Fatalf("Open(markdown): %v", err)
	}
	if tr == nil {
		t.Fatal("Open(markdown): want non-nil Tracker, got nil")
	}
}

// TestOpen_EmptyProviderHintsAtMigrate names both the field and the
// migrate command so a pre-provider config has a one-shot fix path.
func TestOpen_EmptyProviderHintsAtMigrate(t *testing.T) {
	t.Parallel()
	_, err := factory.Open(context.Background(), projectconfig.Project{
		URL: "https://github.com/orgs/optivem/projects/20",
	})
	if err == nil {
		t.Fatal("Open(empty provider): want error, got nil")
	}
	if !strings.Contains(err.Error(), "project.provider is required") {
		t.Errorf("error should mention project.provider, got: %v", err)
	}
	if !strings.Contains(err.Error(), "config migrate") {
		t.Errorf("error should hint at `config migrate`, got: %v", err)
	}
}

// TestOpen_UnknownProviderNamesValue surfaces the bad value so the
// operator sees what to fix.
func TestOpen_UnknownProviderNamesValue(t *testing.T) {
	t.Parallel()
	_, err := factory.Open(context.Background(), projectconfig.Project{
		Provider: "jira",
		URL:      "https://example.atlassian.net/browse/SHOP-7",
	})
	if err == nil {
		t.Fatal("Open(unknown provider): want error, got nil")
	}
	if !strings.Contains(err.Error(), `"jira"`) {
		t.Errorf("error should name the bad value, got: %v", err)
	}
}

// A story child of a batch run runs in a worktree with its own copy of a
// markdown board; with the board env set, both children's moves land on the
// main board and the worktree copies stay untouched
// (optivem/gh-optivem#373).
func TestOpen_MarkdownBoardEnvPointsChildrenAtTheMainBoard(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	root := t.TempDir()
	statuses := []string{"ready", "tests-in-progress", "backlog", "in-refinement", "tests-in-review", "tests-approved", "code-in-progress", "development-done", "in-acceptance", "done"}
	makeBoard := func(dir string) {
		for _, s := range statuses {
			if err := os.MkdirAll(filepath.Join(dir, s), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, id := range []string{"001-a", "002-b"} {
			if err := os.WriteFile(filepath.Join(dir, "ready", id+".md"), []byte("# "+id+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "board"}} {
			if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
	mainBoard, worktreeCopy := filepath.Join(root, "main-board"), filepath.Join(root, "story-worktree-board")
	makeBoard(mainBoard)
	makeBoard(worktreeCopy)
	t.Setenv(factory.EnvBoardDir, mainBoard)
	for _, id := range []string{"001-a", "002-b"} {
		// Each child opens its tracker from project.url, which names the
		// worktree's copy.
		tr, err := factory.Open(context.Background(), projectconfig.Project{Provider: projectconfig.ProviderMarkdown, URL: worktreeCopy})
		if err != nil {
			t.Fatal(err)
		}
		i, err := tr.FindIssue(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if err := tr.SetStatus(context.Background(), i.Handle, "Tests In Progress"); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"001-a", "002-b"} {
		if _, err := os.Stat(filepath.Join(mainBoard, "tests-in-progress", id+".md")); err != nil {
			t.Errorf("%s did not move on the main board: %v", id, err)
		}
		if _, err := os.Stat(filepath.Join(worktreeCopy, "ready", id+".md")); err != nil {
			t.Errorf("%s moved on the worktree's copy: %v", id, err)
		}
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

func TestTheNextVersionIsAnOptionWhereStoriesAreCreated(t *testing.T) {
	root := newUseCaseCmd()
	for path, want := range map[string]bool{"": true, "stories": true, "narrative": false} {
		cmd := root
		if path != "" {
			var err error
			if cmd, _, err = root.Find([]string{path}); err != nil {
				t.Fatal(err)
			}
		}
		if got := cmd.Flags().Lookup(kickoff.NextVersionFlag) != nil; got != want {
			t.Errorf("use-case %s: --%s %v, want %v", path, kickoff.NextVersionFlag, got, want)
		}
	}
}

func TestProjectFileURL(t *testing.T) {
	repo := t.TempDir()
	project := filepath.Join(repo, "my app")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	if got, err := projectFileURL(project, "docs/a.md"); err == nil {
		t.Errorf("without a remote: %q", got)
	}
	git("remote", "add", "origin", "git@github.com:acme/shop.git")
	for dir, want := range map[string]string{repo: "https://github.com/acme/shop/blob/HEAD/docs/a.md", project: "https://github.com/acme/shop/blob/HEAD/my%20app/docs/a.md"} {
		if got, err := projectFileURL(dir, "docs/a.md"); err != nil || got != want {
			t.Errorf("%q %v, want %q", got, err, want)
		}
	}
}

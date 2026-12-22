package orchestrate

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// --trunk replaces origin/HEAD for every trunk use, so a rehearsal runs on
// a rehearsal/** branch without `git remote set-head` (optivem/gh-optivem#570).
func TestTrunk_TheFlagReplacesOriginHEAD(t *testing.T) {
	r := gitRepo(t)
	withOrigin(t, r)
	ctx := context.Background()
	for _, args := range [][]string{{"branch", "-M", "main"}, {"push", "-q", "origin", "main"}, {"remote", "set-head", "origin", "main"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := r.trunk(ctx); err != nil || got != "main" {
		t.Errorf("without --trunk: %q, %v; want origin/HEAD main", got, err)
	}
	r.Trunk = "rehearsal/1-x"
	if got, err := r.trunk(ctx); err != nil || got != "rehearsal/1-x" {
		t.Errorf("with --trunk: %q, %v; want rehearsal/1-x", got, err)
	}
}

// The ticket's work is pushed to the --trunk branch, never to main.
func TestPush_GoesToTheTrunkBranch(t *testing.T) {
	r := gitRepo(t)
	bare := withOrigin(t, r)
	ctx := context.Background()
	for _, args := range [][]string{{"branch", "-M", "main"}, {"push", "-q", "origin", "main"}, {"remote", "set-head", "origin", "main"},
		{"checkout", "-q", "-b", "rehearsal/1-x"}, {"push", "-q", "origin", "rehearsal/1-x"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	r.Trunk = "rehearsal/1-x"
	mainBefore := gitIn(t, bare, "rev-parse", "main")
	write(t, r.Dir, "system/App.java", "code")
	job := &Job{Setting: Setting{Agent: AcceptanceTestsWriter}, Ticket: Ticket{ID: "4"}, MayChange: []string{"system"}, Values: map[string]string{}}
	if err := r.commit(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := r.push(ctx, job); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, bare, "rev-parse", "rehearsal/1-x"); got != job.Values[ValuePushed] {
		t.Errorf("the rehearsal branch is at %s, want the pushed %s", got, job.Values[ValuePushed])
	}
	if got := gitIn(t, bare, "rev-parse", "main"); got != mainBefore {
		t.Errorf("main moved to %s", got)
	}
}

// A --trunk naming no branch on origin fails before any ticket is claimed.
func TestCheckTrunk(t *testing.T) {
	r := gitRepo(t)
	withOrigin(t, r)
	ctx := context.Background()
	for _, args := range [][]string{{"branch", "-M", "main"}, {"push", "-q", "origin", "main"}} {
		if _, err := r.git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.CheckTrunk(ctx); err != nil {
		t.Errorf("no --trunk is no check: %v", err)
	}
	r.Trunk = "main"
	if err := r.CheckTrunk(ctx); err != nil {
		t.Errorf("an existing branch: %v", err)
	}
	r.Trunk = "rehearsal/typo"
	if err := r.CheckTrunk(ctx); err == nil || !strings.Contains(err.Error(), "rehearsal/typo") {
		t.Errorf("a missing branch is an error naming it: %v", err)
	}
}

// gitIn runs git in dir and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

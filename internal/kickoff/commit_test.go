package kickoff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newCommitFlow is a flow in a real git repo whose user has unrelated work:
// one staged file and one changed test.
func newCommitFlow(t *testing.T, out *bytes.Buffer, answers string) (Options, *fakeAgents, string) {
	t.Helper()
	root := t.TempDir()
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "config", "user.name", "tester")
	gitRun(t, root, "config", "user.email", "tester@example.com")
	gitRun(t, root, "config", "commit.gpgsign", "false")
	gitRun(t, root, "config", "core.autocrlf", "false")
	write(t, root, "docs/use-cases/UC-001-greet-user/acceptance-criteria.md", "UC-001.1")
	write(t, root, "system-test/greet.ts", "criteria('UC-001.1')")
	write(t, root, "system-test/own.ts", "one")
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "commit", "-q", "-m", "scaffold")
	write(t, root, "staged.txt", "mine")
	gitRun(t, root, "add", "staged.txt")
	write(t, root, "system-test/own.ts", "two")
	o, fa, _ := newFlowOptions(t, root, out)
	o.Commits = GitCommitter{Root: root}
	o.Interactive = true
	o.Stdin = strings.NewReader(answers)
	return o, fa, root
}

func subjects(t *testing.T, root string) string {
	return gitRun(t, root, "log", "--reverse", "--format=%s")
}

func TestRun_CommitsEachStepOnApprovalAndSaysSoFirst(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\ny\ny\ny\n")
	write(t, root, ProductFile, "An online shop for a small bookstore where customers order books.")
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	want := "scaffold\nKickoff: approve description\nKickoff: approve mockup\nKickoff: approve use-case-diagram\nKickoff: approve use-cases"
	if got := subjects(t, root); got != want {
		t.Fatalf("commits:\n%s\nwant:\n%s", got, want)
	}
	if got := gitRun(t, root, "show", "--format=", "--name-only", "HEAD~3"); got != ProductFile {
		t.Errorf("description commit holds %q", got)
	}
	last := gitRun(t, root, "show", "--format=", "--name-only", "--no-renames", "HEAD")
	for _, f := range []string{"docs/use-cases/UC-001-book.md", "UC-000-greet-user", "UC-001-greet-user", "system-test/greet.ts"} {
		if !strings.Contains(last, f) {
			t.Errorf("use cases commit misses %s:\n%s", f, last)
		}
	}
	// The user's own work is in no commit, and the staged file stays staged.
	if got := gitRun(t, root, "status", "--porcelain", "--", "staged.txt", "system-test"); got != "A  staged.txt\n M system-test/own.ts" {
		t.Errorf("own work was touched: %q", got)
	}
	announced := strings.Index(out.String(), "Committing the approved mockup: ")
	if done := strings.Index(out.String(), `"Kickoff: approve mockup"`); announced < 0 || done < announced {
		t.Errorf("commit not announced first:\n%s", out.String())
	}
}

func TestRun_UnapprovedOutputIsNotCommitted(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\n\n") // approve the description, stop at the mockups
	write(t, root, ProductFile, "An online shop for a small bookstore where customers order books.")
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve description" {
		t.Fatalf("commits:\n%s", got)
	}
}

func TestRun_StopAtDescriptionRunsNoAgent(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "\n")
	write(t, root, ProductFile, "An online shop for a small bookstore where customers order books.")
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold" || len(fa.ran) != 0 {
		t.Fatalf("commits %q, agents %v", got, fa.ran)
	}
}

func TestRun_NonInteractiveCommitsAGivenDescription(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	o.Interactive = false
	o.Description = DescriptionInput{Text: "An online shop for a small bookstore where customers order books."}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve description" {
		t.Fatalf("commits:\n%s", got)
	}
}

func TestRun_FailedCommitIsReported(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\n")
	write(t, root, ProductFile, "An online shop for a small bookstore where customers order books.")
	write(t, root, ".git/index.lock", "")
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "commit the approved description") {
		t.Fatalf("got %v", err)
	}
}

const shopDescription = "An online shop for a small bookstore where customers order books."

func TestRun_NonInteractiveUnapprovedDescriptionStops(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "")
	o.Interactive = false
	write(t, root, ProductFile, shopDescription)
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold" || len(fa.ran) != 0 {
		t.Fatalf("commits %q, agents %v", got, fa.ran)
	}
	if !strings.Contains(out.String(), "--approve") {
		t.Errorf("the stop does not say how to approve:\n%s", out.String())
	}
	// --approve covers the description only, not the mockups made after it.
	o.Approve = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve description" {
		t.Fatalf("commits:\n%s", got)
	}
}

func TestRun_AutopilotStopAtDescriptionNeedsApproval(t *testing.T) {
	for _, interactive := range []bool{true, false} {
		var out bytes.Buffer
		o, _, root := newCommitFlow(t, &out, "\n")
		o.Interactive, o.Autopilot = interactive, true
		write(t, root, ProductFile, shopDescription)
		var na *NeedsApprovalError
		if err := Run(context.Background(), o); !errors.As(err, &na) || na.Gate != string(PhaseDescription) {
			t.Errorf("interactive=%v: got %v", interactive, err)
		}
	}
}

func TestRun_DescriptionEditedAtALaterCheckpointIsAskedAbout(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "y\ny\n\n") // description, mockups, then stop at the edited description
	write(t, root, ProductFile, shopDescription)
	generate := fa.onRun
	fa.onRun = func(name string) {
		generate(name)
		write(t, root, ProductFile, shopDescription+" Edited.")
	}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD"); !strings.HasPrefix(got, "Kickoff: approve mockup") || strings.Contains(got, ProductFile) {
		t.Fatalf("last commit:\n%s", got)
	}
	if got := gitRun(t, root, "status", "--porcelain", "--", ProductFile); got != "M "+ProductFile {
		t.Errorf("the edit must stay uncommitted: %q", got)
	}
}

func TestGitCommitter_CommitsAnAlreadyStagedDeletion(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	gitRun(t, root, "rm", "-q", "system-test/greet.ts")
	if _, err := o.Commits.Commit([]string{"system-test/greet.ts"}, "remove"); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(t, root, "show", "--format=", "--name-status", "HEAD"); got != "D\tsystem-test/greet.ts" {
		t.Fatalf("commit holds %q", got)
	}
}

func TestPhaseFiles_IncludesTheRemovalOfMovedFiles(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	write(t, root, LegacyPrototypeDir+"/index.html", "proto")
	gitRun(t, root, "add", LegacyPrototypeDir)
	gitRun(t, root, "commit", "-q", "-m", "legacy", "--", LegacyPrototypeDir)
	if err := os.Rename(filepath.Join(root, LegacyPrototypeDir), filepath.Join(root, MockupsDir)); err != nil {
		t.Fatal(err)
	}
	files, err := phaseFiles(o, PhaseMockup)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(files, " "); !strings.Contains(got, LegacyPrototypeDir+"/index.html") || !strings.Contains(got, MockupsDir+"/index.html") {
		t.Fatalf("files %q", got)
	}
}

package kickoff

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// withoutContext commits that there is no system context yet.
func withoutContext(t *testing.T, root string) {
	t.Helper()
	gitRun(t, root, "rm", "-q", "--", Layout{}.ContextFile(), ProgressFile)
	gitRun(t, root, "commit", "-q", "-m", "no system context")
}

// newCommitFlow is a flow in a real git repo with an approved system context, whose user has unrelated work:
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
	if err := approved(t, Layout{Root: root}).Save(Layout{Root: root}); err != nil {
		t.Fatal(err)
	}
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

// withDiagram commits an approved use case diagram: the prototype is next.
func withDiagram(t *testing.T, root string) {
	t.Helper()
	l := Layout{Root: root}
	write(t, root, l.DiagramFile(), useCaseDiagram)
	prog := mustLoadProgress(t, l)
	if err := prog.Approve(l, PhaseDiagram, "tester", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", "--", l.DiagramFile(), ProgressFile)
	gitRun(t, root, "commit", "-q", "-m", "diagram", "--", l.DiagramFile(), ProgressFile)
}

func subjects(t *testing.T, root string) string {
	return gitRun(t, root, "log", "--reverse", "--format=%s")
}

func TestRun_CommitsEachStepOnApprovalAndSaysSoFirst(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\ny\ny\n")
	write(t, root, ProductFile, "An online shop for a small bookstore where customers order books.")
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	want := "scaffold\nKickoff: approve description\nKickoff: approve use-case-diagram\nKickoff: approve prototype"
	if got := subjects(t, root); got != want {
		t.Fatalf("commits:\n%s\nwant:\n%s", got, want)
	}
	if got := gitRun(t, root, "show", "--format=", "--name-only", "HEAD~2"); got != ProductFile {
		t.Errorf("description commit holds %q", got)
	}
	last := gitRun(t, root, "show", "--format=", "--name-only", "--no-renames", "HEAD~1")
	if last != "docs/use-cases/use-cases.md\n"+ProgressFile {
		t.Errorf("the diagram's commit holds:\n%s", last)
	}
	// The user's own work is in no commit, and the staged file stays staged.
	if got := gitRun(t, root, "status", "--porcelain", "--", "staged.txt", "system-test"); got != "A  staged.txt\n M system-test/own.ts" {
		t.Errorf("own work was touched: %q", got)
	}
	announced := strings.Index(out.String(), "Committing the approved prototype: ")
	if done := strings.Index(out.String(), `"Kickoff: approve prototype"`); announced < 0 || done < announced {
		t.Errorf("commit not announced first:\n%s", out.String())
	}
}

func TestRun_UnapprovedOutputIsNotCommitted(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\n\n") // approve the description, stop at the diagram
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
	// --approve covers the description only, not the diagram made after it.
	o.Approve = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve description" {
		t.Fatalf("commits:\n%s", got)
	}
}

func TestRun_DescriptionEditedAtALaterCheckpointIsAskedAbout(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "y\ny\n\n") // description, diagram, then stop at the edited description
	write(t, root, ProductFile, shopDescription)
	generate := fa.onRun
	fa.onRun = func(name string) {
		generate(name)
		write(t, root, ProductFile, shopDescription+" Edited.")
	}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD"); !strings.HasPrefix(got, "Kickoff: approve use-case-diagram") || strings.Contains(got, ProductFile) {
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
	write(t, root, LegacyDiagramFile, "old")
	write(t, root, o.Layout.DiagramFile(), "new")
	gitRun(t, root, "add", LegacyDiagramFile)
	gitRun(t, root, "commit", "-q", "-m", "legacy", "--", LegacyDiagramFile)
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(LegacyDiagramFile))); err != nil {
		t.Fatal(err)
	}
	files, err := phaseFiles(o, PhaseDiagram)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(files, " "); !strings.Contains(got, LegacyDiagramFile) || !strings.Contains(got, o.Layout.DiagramFile()) {
		t.Fatalf("files %q", got)
	}
}

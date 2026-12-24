package kickoff

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// between returns the text after the first from, up to the next to.
func between(s, from, to string) string {
	_, s, _ = strings.Cut(s, from)
	s, _, _ = strings.Cut(s, to)
	return s
}

func TestRun_ListsTheFilesBeforeEachAnswer(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "y\ny\ny\ny\n")
	write(t, root, ProductFile, goodDescription)
	generate := fa.onRun
	fa.onRun = func(name string) {
		generate(name)
		if name == AgentPrototyper {
			for _, f := range []string{"a", "b", "c", "img/d"} {
				write(t, root, MockupsDir+"/"+f+".html", "x")
			}
		}
	}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	const list = "Approving commits these files (they are not pushed):\n"
	for subject, want := range map[string]string{
		"the description":      "  docs/product.md\n\n",
		"the mockups":          "  docs/mockups/ (5 files)\n  gh-optivem-progress.yaml\n\n",
		"the use case diagram": "  docs/use-cases/use-cases.md\n  gh-optivem-progress.yaml\n\n",
		"the use cases":        "  docs/use-cases/UC-000-greet-user/acceptance-criteria.md\n  docs/use-cases/UC-001-book.md\n  docs/use-cases/UC-001-greet-user/acceptance-criteria.md\n  gh-optivem-progress.yaml\n  system-test/greet.ts\n\n",
	} {
		before, _, ok := strings.Cut(out.String(), "What do you think of "+subject+"?")
		if i := strings.LastIndex(before, list); !ok || i < 0 || before[i+len(list):] != want {
			t.Errorf("%s: the list before the question is not\n%s\nin:\n%s", subject, want, before)
		}
	}
	if got := gitRun(t, root, "show", "--format=", "--name-only", "--no-renames", "HEAD"); strings.Count(got, "\n") != 4 {
		t.Errorf("the last commit is not the 5 listed files:\n%s", got)
	}
}

func TestRun_FilesChangedDuringTheReviewAreShownAgain(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	write(t, root, ProductFile, goodDescription)
	o.Stdin = &lineReader{lines: []string{"y\n", "y\n", "\n"}, before: func(i int) {
		if i == 1 { // while the mockups are being reviewed
			write(t, root, MockupsDir+"/late.html", "x")
		}
	}}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve description" {
		t.Fatalf("approved files the user had not seen:\n%s", got)
	}
	if !strings.Contains(out.String(), "the files changed while you were reviewing") || !strings.Contains(out.String(), "docs/mockups/late.html") {
		t.Errorf("output:\n%s", out.String())
	}
}

// lineReader gives one line per read, like a terminal.
type lineReader struct {
	lines  []string
	before func(i int)
	i      int
}

func (r *lineReader) Read(p []byte) (int, error) {
	r.before(r.i)
	r.i++
	return copy(p, r.lines[r.i-1]), nil
}

func TestRun_NoCommitThenALaterRunCommitsWhatWaits(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\ny\n\n") // description, mockups, stop at the diagram
	write(t, root, ProductFile, goodDescription)
	o.NoCommit = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := subjects(t, root); got != "scaffold" {
		t.Fatalf("--no-commit committed:\n%s", got)
	}
	if q := between(out.String(), "What do you think", ">"); strings.Contains(q, "commit") || strings.Contains(out.String(), "Approving commits") {
		t.Errorf("the question mentions a commit:\n%s", out.String())
	}
	if got := between(out.String(), "Approved mockup", "What do you think"); !strings.Contains(got, "Files left to commit:\n  docs/mockups/index.html\n  docs/product.md\n  gh-optivem-progress.yaml\n") {
		t.Errorf("the files left to commit are not named:\n%s", got)
	}

	// Without the flag: no question about the description, everything waiting is listed.
	out.Reset()
	o.NoCommit, o.Stdin = false, strings.NewReader("y\n\n")
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "What do you think of the description?") {
		t.Errorf("asked about the approved description again:\n%s", out.String())
	}
	if got := between(out.String(), "Approving commits", "What do you think"); !strings.Contains(got, ProductFile) || !strings.Contains(got, MockupsDir+"/index.html") || !strings.Contains(got, "use-cases.md") {
		t.Errorf("not every waiting file is listed:\n%s", got)
	}
	if got := subjects(t, root); got != "scaffold\nKickoff: approve use-case-diagram" {
		t.Fatalf("commits:\n%s", got)
	}
	if got := gitRun(t, root, "show", "--format=", "--name-only", "HEAD"); !strings.Contains(got, ProductFile) || !strings.Contains(got, MockupsDir) {
		t.Errorf("the commit misses a waiting file:\n%s", got)
	}
}

func TestRun_NoCommitDescriptionChangedAfterApprovalIsAskedAbout(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\n\n")
	write(t, root, ProductFile, goodDescription)
	o.NoCommit = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	write(t, root, ProductFile, goodDescription+" Changed.")
	files, err := phaseFiles(o, PhaseMockup)
	if err != nil || strings.Contains(strings.Join(files, " "), ProductFile) {
		t.Errorf("an unapproved edit would be committed with the mockups: %v (%v)", files, err)
	}
	out.Reset()
	o.Stdin = strings.NewReader("\n")
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "What do you think of the description?") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestRun_NoCommitWithoutATerminal(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "")
	o.Interactive, o.NoCommit = false, true
	write(t, root, ProductFile, goodDescription)
	run := func(approve bool) {
		t.Helper()
		o.Approve = approve
		if err := Run(context.Background(), o); err != nil {
			t.Fatal(err)
		}
	}
	run(false) // an unapproved description still stops the run
	if _, err := os.Stat(filepath.Join(root, ProgressFile)); err == nil || len(fa.ran) != 0 {
		t.Fatalf("went on without an approval: %v", fa.ran)
	}
	run(true) // the description only, then the mockups are made
	if prog := mustLoadProgress(t, o.Layout); prog.Description == nil || len(prog.Approvals) != 0 {
		t.Fatalf("progress %+v", prog)
	}
	run(true)
	run(true)
	run(true)
	if prog := mustLoadProgress(t, o.Layout); len(prog.Approvals) != 3 {
		t.Fatalf("progress %+v", prog)
	}
	if got := subjects(t, root); got != "scaffold" {
		t.Fatalf("--no-commit committed:\n%s", got)
	}
	// No approval is left that could commit them, so a later run names them.
	out.Reset()
	o.NoCommit = false
	run(false)
	if !strings.Contains(out.String(), "Approved, but not committed yet") || subjects(t, root) != "scaffold" {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestStartOver_KeepsTheRecordedDescription(t *testing.T) {
	var out bytes.Buffer
	o, _, _ := newStartOver(t, &out)
	prog := mustLoadProgress(t, o.Layout)
	if err := prog.ApproveDescription(o.Layout, "tester", o.Now()); err != nil {
		t.Fatal(err)
	}
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	o.Yes = true
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if mustLoadProgress(t, o.Layout).Description == nil {
		t.Error("starting over dropped the approval of the description")
	}
}

func TestRun_NoCommitWithAutopilotIsRefused(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newCommitFlow(t, &out, "")
	write(t, root, ProductFile, goodDescription)
	o.NoCommit, o.Autopilot = true, true
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "--no-commit can't be used with --autopilot") {
		t.Fatalf("got %v", err)
	}
	if len(fa.ran) != 0 {
		t.Errorf("agents %v", fa.ran)
	}
}

func TestRun_AutopilotStopsWhileApprovedFilesAreUncommitted(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\ny\ny\ny\n")
	write(t, root, ProductFile, goodDescription)
	o.NoCommit = true
	if err := Run(context.Background(), o); err != nil { // approves everything, creates the stories
		t.Fatal(err)
	}
	var built []string
	o.Implement = func(_ context.Context, s Created) error { built = append(built, s.ID); return nil }
	o.NoCommit, o.Autopilot = false, true
	err := Run(context.Background(), o)
	if err == nil || len(built) != 0 {
		t.Fatalf("autopilot built %v with uncommitted files (error %v)", built, err)
	}
	for _, want := range []string{ProductFile, MockupsDir + "/index.html", ProgressFile, "system-test/greet.ts", "git commit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}

	// Committed by the user, it goes on. Their own later edit of a renumbered
	// test is not called approved.
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "commit", "-q", "-m", "mine")
	write(t, root, "system-test/greet.ts", "criteria('UC-000.1') // my edit")
	out.Reset()
	if err := Run(context.Background(), o); err != nil || len(built) != 2 {
		t.Fatalf("built %v, error %v", built, err)
	}
	if strings.Contains(out.String(), "not committed yet") {
		t.Errorf("named the user's own edit:\n%s", out.String())
	}
}

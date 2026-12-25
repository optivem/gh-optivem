package kickoff

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// earlierKickoff is what a kickoff that still wrote the use cases and stories
// recorded once the use cases were approved.
func earlierKickoff(t *testing.T, l Layout) *Progress {
	t.Helper()
	prog := approved(t, l, PhasePrototype, PhaseDiagram)
	fp, err := legacyUseCasesFingerprint(l)
	if err != nil {
		t.Fatal(err)
	}
	prog.Approvals[legacyUseCases] = Approval{By: "anna", At: "2026-12-01T10:00:00Z", Fingerprint: fp}
	return prog
}

// noTracker fails the test when kickoff asks the tracker anything.
type noTracker struct {
	fakePublisher
	t *testing.T
}

func (p *noTracker) Existing(context.Context) ([]Created, error) {
	p.t.Error("kickoff queried the tracker")
	return nil, nil
}

func (p *noTracker) Open(ctx context.Context) ([]Created, error) { return p.Existing(ctx) }

// A project that an earlier kickoff left at any of its stages goes on where it
// was: no agent runs, no file changes but the approvals, and what was approved
// stays approved.
func TestRun_ContinuesWhatAnEarlierKickoffLeft(t *testing.T) {
	const first, third = "docs/use-cases/UC-001-book.md", "docs/use-cases/UC-003-cancel.md"
	draft := StoriesDraft + "/001-book.md"
	for name, tc := range map[string]struct {
		written, approved, drafts bool
		next                      string
	}{
		"diagram approved":                 {next: "gh optivem use-case UC-001"},
		"use cases written, not approved":  {written: true, next: "gh optivem use-case UC-001"},
		"use cases approved":               {written: true, approved: true, next: "gh optivem use-case stories UC-001"},
		"story drafts, or stories created": {written: true, approved: true, drafts: true, next: "gh optivem use-case stories UC-001"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUseCaseFlow(t)
			f.Publisher = &noTracker{t: t}
			l := f.Layout
			prog := mustLoadProgress(t, l)
			if tc.written {
				write(t, l.Root, first, narrative)
				write(t, l.Root, third, narrativeOf("UC-003"))
			}
			if tc.approved {
				prog = earlierKickoff(t, l)
			}
			if tc.drafts {
				write(t, l.Root, draft, goodStory)
			}
			if err := prog.Save(l); err != nil {
				t.Fatal(err)
			}
			gitRun(t, l.Root, "add", "docs", ProgressFile)
			if tc.written {
				gitRun(t, l.Root, "commit", "-q", "-m", "Kickoff: approve use-cases", "--", "docs", ProgressFile)
			}
			before := treeOf(t, l.Root)

			for range 2 { // the second run says the same
				f.out.Reset()
				if err := Run(context.Background(), f.Options); err != nil {
					t.Fatal(err)
				}
				if !strings.HasSuffix(f.out.String(), "\n    "+tc.next+"\n") || !strings.Contains(f.out.String(), "Kickoff is done.") {
					t.Fatalf("want %q at the end:\n%s", tc.next, f.out.String())
				}
				if got := strings.Contains(f.out.String(), "Commit these files yourself:\n  "+ProgressFile+"\n"); got != tc.approved {
					t.Errorf("names the changed approvals: %v\n%s", got, f.out.String())
				}
			}
			after := treeOf(t, l.Root)
			delete(before, ProgressFile)
			delete(after, ProgressFile)
			if len(f.ran) != 0 || len(before) != len(after) {
				t.Errorf("agents %v, files %v", f.ran, names(after, ""))
			}
			for file, text := range before {
				if after[file] != text {
					t.Errorf("%s changed", file)
				}
			}
			prog = mustLoadProgress(t, l)
			if _, ok := prog.Approvals[legacyUseCases]; ok || len(prog.Approvals) != 3 {
				t.Errorf("approvals %v", prog.Approvals)
			}
			for _, id := range []string{"UC-001", "UC-003"} {
				if a := prog.UseCases[id]; (a.By == "anna") != tc.approved {
					t.Errorf("%s: approval %+v", id, a)
				}
			}
		})
	}
}

// The approval of all use cases of an earlier kickoff survives going back to
// the prototype, and so do the use cases.
func TestRedoPrototype_LeavesTheUseCasesAlone(t *testing.T) {
	for name, scratch := range map[string]bool{"improve them": false, "from scratch": true} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newCommitFlow(t, &out, "")
			l := o.Layout
			write(t, root, ProductFile, goodDescription)
			gitRun(t, root, "add", ProductFile)
			gitRun(t, root, "commit", "-q", "-m", "description", "--", ProductFile)
			write(t, root, PrototypeDir+"/index.html", "proto")
			write(t, root, l.DiagramFile(), "old diagram")
			write(t, root, "docs/use-cases/UC-001-book.md", narrative)
			prog := earlierKickoff(t, l)
			prog.PrototypeGenerated = true
			// Written after that approval, and not approved.
			if _, err := prog.splitUseCases(l); err != nil {
				t.Fatal(err)
			}
			write(t, root, "docs/use-cases/UC-003-cancel.md", narrativeOf("UC-003"))
			if err := prog.Save(l); err != nil {
				t.Fatal(err)
			}
			o.Redo, o.FromScratch, o.Yes, o.Interactive = PhasePrototype, scratch, scratch, false
			run(t, o)
			o.Redo, o.FromScratch, o.Yes, o.Approve = "", false, false, true
			run(t, o) // the prototype, then the diagram is made again
			if got := strings.Join(fa.ran, ","); got != AgentPrototyper+","+AgentDiagramWriter {
				t.Fatalf("agents %s", got)
			}
			const notice = "Check that they still fit the diagram: docs/use-cases/UC-001-book.md, docs/use-cases/UC-003-cancel.md"
			if !strings.Contains(out.String(), notice) {
				t.Errorf("the written use cases are not named:\n%s", out.String())
			}
			out.Reset()
			run(t, o)
			if !strings.HasSuffix(out.String(), "\n    gh optivem use-case UC-003\n") {
				t.Errorf("the end does not name the use case that is not approved:\n%s", out.String())
			}
			prog = mustLoadProgress(t, l)
			if prog.UseCases["UC-001"].By != "anna" || strings.Join(prog.OldPrototype, ",") != "UC-003" || len(prog.Outdated) != 0 {
				t.Errorf("progress %+v", prog)
			}
			assertFiles(t, root, map[string]string{
				"docs/use-cases/UC-001-book.md":   narrative,
				"docs/use-cases/UC-003-cancel.md": narrativeOf("UC-003"),
			})
		})
	}
}

func TestRedoDiagram_LeavesTheUseCasesAlone(t *testing.T) {
	f := newUseCaseFlow(t)
	l := f.Layout
	write(t, l.Root, "docs/use-cases/UC-001-book.md", narrative)
	if err := earlierKickoff(t, l).Save(l); err != nil {
		t.Fatal(err)
	}
	f.onRun = func(string, map[string]string) { write(t, l.Root, l.DiagramFile(), useCaseDiagram+"\nagain\n") }
	f.Redo = PhaseDiagram
	f.Interactive = false
	run(t, f.Options)
	if strings.Join(f.ran, ",") != AgentDiagramWriter || !strings.Contains(f.out.String(), "still fit the diagram: docs/use-cases/UC-001-book.md\n") {
		t.Fatalf("agents %v\n%s", f.ran, f.out.String())
	}
	if !strings.Contains(f.vars["feedback"], "keeps its UC-NNN number") { // the approvals are kept by number
		t.Errorf("the agent may renumber the use cases: %q", f.vars["feedback"])
	}
	if prog := mustLoadProgress(t, l); prog.UseCases["UC-001"].By != "anna" || len(prog.Approvals) != 2 {
		t.Errorf("progress %+v", prog)
	}
}

func TestRun_AtTheEnd(t *testing.T) {
	f := newUseCaseFlow(t)
	f.Interactive = false
	f.Feedback = "show the bank"
	if err := Run(context.Background(), f.Options); err == nil || !strings.Contains(err.Error(), "--redo use-case-diagram --feedback") || !strings.Contains(err.Error(), "gh optivem use-case narrative UC-NNN --feedback") {
		t.Errorf("feedback at the end: %v", err)
	}
	f.Feedback = ""

	write(t, f.Layout.Root, "docs/use-cases/UC-001-book.md", narrative)
	prog := mustLoadProgress(t, f.Layout)
	next, err := NextStep(f.Layout, prog)
	if err != nil || next.Command != "gh optivem use-case UC-003" {
		t.Errorf("one use case written: %+v, %v", next, err)
	}
	write(t, f.Layout.Root, f.Layout.DiagramFile(), "no use case")
	next, err = NextStep(f.Layout, prog)
	if err != nil || next.Command != "gh optivem kickoff --redo use-case-diagram" || !strings.Contains(next.Text, "names no use case") {
		t.Errorf("an empty diagram: %+v, %v", next, err)
	}
	if err := os.Remove(f.Layout.Abs(f.Layout.DiagramFile())); err != nil {
		t.Fatal(err)
	}
	if _, err := NextStep(f.Layout, prog); err == nil {
		t.Error("no diagram: no error")
	}
}

// The sample can go once the first own story, made with the use case command,
// is done.
func TestRemoveSample_AfterAStoryOfTheUseCaseCommand(t *testing.T) {
	root := removeSampleRepo(t)
	stubRemoveSampleSeams(t, root, nil)
	var out bytes.Buffer
	o, _, _ := newFlowOptions(t, root, &out)
	tracker := &fakePublisher{closed: map[string]bool{}}
	o.Publisher, o.Interactive, o.Stdin = tracker, true, strings.NewReader("y\n")
	o.Now = func() time.Time { return time.Unix(0, 0) }
	l := o.Layout
	write(t, root, ProductFile, goodDescription)
	write(t, root, PrototypeDir+"/index.html", "proto")
	write(t, root, l.DiagramFile(), useCaseDiagram)
	if err := approved(t, l, PhasePrototype, PhaseDiagram).Save(l); err != nil {
		t.Fatal(err)
	}
	if err := RunUseCase(context.Background(), o, "UC-001"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	remove := RemoveSampleOptions{Layout: l, Sample: javaMonolith, Publisher: tracker, Stdout: &out}
	if err := RemoveSample(context.Background(), remove); err == nil {
		t.Fatal("removed before a story was done")
	}
	tracker.closed["1"] = true
	if err := RemoveSample(context.Background(), remove); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.Abs("docs/use-cases/UC-000-greet-user")); !os.IsNotExist(err) {
		t.Errorf("the sample is still there: %v", err)
	}
	assertFiles(t, root, map[string]string{"docs/use-cases/UC-001-book.md": narrative})
}

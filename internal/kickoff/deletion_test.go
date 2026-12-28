package kickoff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// While the question is open, a file is added and a committed one is edited:
// the yes was about another list, so nothing is deleted and it is asked again.
func TestADeletionAsksAgainWhenTheFilesChanged(t *testing.T) {
	const index, diagram = PrototypeDir + "/index.html", "docs/use-cases/use-cases.md"
	flows := map[string]func(o Options, out *bytes.Buffer) Options{
		"start the prototype again": func(o Options, _ *bytes.Buffer) Options {
			o.Redo, o.FromScratch = PhasePrototype, true
			return o
		},
		"redo everything": func(o Options, _ *bytes.Buffer) Options {
			o.Finished = finishedWith(Reply{Answer: AnswerRedoEverything}, Reply{Answer: AnswerStop})
			return o
		},
	}
	changes := map[string]func(t *testing.T, root string){
		"a file added":           func(t *testing.T, root string) { write(t, root, PrototypeDir+"/new.html", "new") },
		"a committed one edited": func(t *testing.T, root string) { write(t, root, index, "edited") },
	}
	for flow, start := range flows {
		for name, change := range changes {
			t.Run(flow+", "+name, func(t *testing.T) {
				var out bytes.Buffer
				o, fa, root := opened(t, &out)
				o = start(o, &out)
				asked := 0
				o.Confirm = func(prompt string) (bool, error) {
					if !strings.Contains(prompt, "Delete these files") {
						return false, nil // no own mockups
					}
					if asked++; asked == 1 {
						change(t, root)
						return true, nil
					}
					return false, nil // the user keeps them after all
				}
				run(t, o)
				tree := treeOf(t, root)
				if asked != 2 || tree[index] == "" || tree[diagram] == "" || len(fa.ran) != 0 {
					t.Fatalf("asked %d times, agents %v, left %v\n%s", asked, fa.ran, tree, out.String())
				}
				if name == "a file added" && tree[PrototypeDir+"/new.html"] != "new" || name != "a file added" && tree[index] != "edited" {
					t.Errorf("the change is gone: %v", tree)
				}
				_, again, ok := strings.Cut(out.String(), "Nothing was deleted, because the files changed")
				if !ok || !strings.Contains(again, "can't be restored") {
					t.Errorf("the new list:\n%s", out.String())
				}
				if len(mustLoadProgress(t, o.Layout).Approvals) != 3 {
					t.Error("an approval was dropped")
				}
			})
		}
	}
}

// The questions about the user's own mockups come after the yes, so files can
// change there too. The second yes deletes, with the answers already given.
func TestStartOver_FilesThatChangeAtALaterQuestion(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newStartOver(t, &out)
	o.Interactive = true
	var prompts []string
	o.Confirm = func(prompt string) (bool, error) {
		prompts = append(prompts, prompt)
		if len(prompts) == 2 { // own mockups?
			write(t, root, PrototypeDir+"/late.html", "late")
			return false, nil
		}
		if len(prompts) == 3 && treeOf(t, root)[PrototypeDir+"/late.html"] != "late" {
			t.Error("deleted without being listed")
		}
		return true, nil
	}
	o.Stdin = strings.NewReader("\n")
	run(t, o)
	if len(prompts) != 3 || !strings.Contains(prompts[2], "Delete these files") {
		t.Errorf("asked %q", prompts)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "prototype", "late.html")); !errors.Is(err, os.ErrNotExist) || strings.Join(fa.ran, " ") != AgentPrototyper {
		t.Errorf("after the second yes: %v, agents %v", err, fa.ran)
	}
}

func TestNotApprovedBefore(t *testing.T) {
	var out bytes.Buffer
	o, _, root := opened(t, &out)
	want := func(when string, ph, want Phase) {
		t.Helper()
		if got, err := NotApprovedBefore(o.Layout, o.Commits, ph); err != nil || got != want {
			t.Errorf("%s: %q, %v", when, got, err)
		}
	}
	want("nothing changed", PhasePrototype, "")
	want("nothing changed, every step", "", "")
	diagram := Layout{}.DiagramFile()
	write(t, root, diagram, useCaseDiagram+"edited")
	want("before the prototype", PhasePrototype, PhaseDiagram)
	want("every step", "", PhaseDiagram)
	want("the step itself does not count", PhaseDiagram, "")
	write(t, root, diagram, useCaseDiagram)
	prog := mustLoadProgress(t, o.Layout)
	for _, left := range []bool{true, false} { // left out, or not chosen yet
		prog.FullPrototype = new(bool)
		if !left {
			prog.FullPrototype = nil
		}
		if err := prog.Save(o.Layout); err != nil {
			t.Fatal(err)
		}
		want("without a prototype", "", "")
	}
	write(t, root, ProductFile, goodDescription+" Edited.")
	want("an edited description", PhaseDiagram, PhaseDescription)
}

// The diagram changes after the user sent feedback on the prototype: kickoff asks
// about it first, and only the prototype's agent gets the feedback.
func TestFeedbackReachesOnlyItsOwnStep(t *testing.T) {
	edited := strings.Replace(useCaseDiagram, "Book Class", "Book a Class", -1)
	for name, start := range map[string]func(o Options, root string) Options{
		"a change of a finished kickoff": func(o Options, root string) Options {
			o.Finished = func(context.Context) (Reply, error) {
				write(t, root, Layout{}.DiagramFile(), edited)
				o.Finished = nil
				return Reply{Answer: AnswerReopen, Phase: PhasePrototype, Feedback: "add the bank"}, nil
			}
			return o
		},
		"--redo with --feedback": func(o Options, root string) Options {
			write(t, root, Layout{}.DiagramFile(), edited)
			o.Redo, o.Feedback = PhasePrototype, "add the bank"
			return o
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := opened(t, &out)
			var got []string
			o.Agents = agentFunc(func(agent string, vars map[string]string) error {
				got = append(got, agent+": "+vars["feedback"])
				return fa.Run(context.Background(), agent, vars)
			})
			o = start(o, root)
			o.Stdin = strings.NewReader("y\n\n") // approve the diagram, stop at the prototype
			run(t, o)
			if len(got) != 1 || !strings.HasPrefix(got[0], AgentPrototyper+": ") || !strings.Contains(got[0], "add the bank") {
				t.Errorf("agents got %q\n%s", got, out.String())
			}
			if treeOf(t, root)[Layout{}.DiagramFile()] != edited {
				t.Error("the user's diagram was changed")
			}
		})
	}

	// Stopping before that step says that the feedback was not used.
	var out bytes.Buffer
	o, _, root := opened(t, &out)
	o.Finished = nil
	write(t, root, Layout{}.DiagramFile(), edited)
	o.Redo, o.Feedback, o.Stdin = PhasePrototype, "add the bank", strings.NewReader("\n")
	run(t, o)
	if !strings.Contains(out.String(), "Your feedback on the prototype was not used") {
		t.Errorf("output:\n%s", out.String())
	}
}

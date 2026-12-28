package kickoff

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

const bookTitle, cancelTitle = "Book Class", "Cancel Class"

// drawMockup is a run of the prototype's agent for one use case: a screen of its
// own, linked from what all screens share.
func drawMockup(t *testing.T, root, id, said string) {
	t.Helper()
	title := map[string]string{"UC-001": bookTitle, "UC-003": cancelTitle}[id]
	screen := strings.ToLower(id) + ".html"
	write(t, root, PrototypeDir+"/"+screen, "<h1>"+title+"</h1>"+said)
	write(t, root, PrototypeDir+"/style.css", "/* for "+id+said+" */")
	l := Layout{Root: root}
	routes, err := ReadRoutes(l)
	if errors.Is(err, os.ErrNotExist) {
		routes, err = &Routes{Actors: []RouteActor{{Name: "Member"}}}, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(routes.screensOf(title)) == 0 {
		routes.Actors[0].UseCases = append(routes.Actors[0].UseCases, RouteUseCase{Title: title, Route: []RouteScreen{{Screen: screen}}})
	}
	data, err := json.Marshal(routes)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, RoutesFile, string(data))
}

func readFile(t *testing.T, l Layout, file string) string {
	t.Helper()
	data, err := os.ReadFile(l.Abs(file))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func committed(t *testing.T, root string) string {
	t.Helper()
	return gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD")
}

func TestUseCase_GoesThroughThreeApprovals(t *testing.T) {
	f := newUseCaseFlow(t)
	root := f.Layout.Root
	next := func(agent, commit, file string, not ...string) {
		t.Helper()
		f.ran = nil
		out := f.mustRun(t, RunNarrative, "UC-003", "\n") // made, and stopped at the question
		if strings.Join(f.ran, ",") != agent {
			t.Fatalf("ran %v, want %s\n%s", f.ran, agent, out)
		}
		if _, err := f.run(RunUseCaseStories, "UC-003", ""); err == nil {
			t.Fatalf("stories before the approval of %s", commit)
		}
		f.Approve, f.Interactive = true, false
		f.mustRun(t, RunNarrative, "UC-003", "")
		f.Approve, f.Interactive = false, true
		got := committed(t, root)
		if !strings.HasPrefix(got, "Kickoff: approve UC-003 "+commit+"\n") || !strings.Contains(got, file) {
			t.Errorf("committed:\n%s", got)
		}
		for _, n := range not {
			if strings.Contains(got, n) {
				t.Errorf("the commit of the %s holds %s", commit, n)
			}
		}
	}
	_, err := f.run(RunUseCaseStories, "UC-003", "")
	wantRefusal(t, err, "final narrative of UC-003 is not written yet")

	// Approving goes on to the next step, whose agent runs in the same command.
	f.mustRun(t, RunNarrative, "UC-003", "\n")
	if strings.Join(f.ran, ",") != AgentShortWriter {
		t.Fatalf("ran %v", f.ran)
	}
	f.ran = nil
	out := f.mustRun(t, RunNarrative, "UC-003", "y\ny\ny\n")
	if strings.Join(f.ran, ",") != AgentPrototyper+","+AgentUseCaseWriter {
		t.Fatalf("ran %v\n%s", f.ran, out)
	}
	if !strings.Contains(f.vars["short-path"], shortFileOf("UC-003")) || !strings.Contains(f.vars["mockup"], "docs/prototype/uc-003.html") {
		t.Errorf("the final narrative is not told of the short one and the mockup: %v", f.vars)
	}
	if got := gitRun(t, root, "log", "-3", "--format=%s"); got != "Kickoff: approve UC-003 final narrative\nKickoff: approve UC-003 mockup\nKickoff: approve UC-003 short narrative" {
		t.Errorf("commits:\n%s", got)
	}
	// The full prototype stays approved with the mockup in it.
	if ok, err := mustLoadProgress(t, f.Layout).stillApproved(f.Layout, PhasePrototype); err != nil || !ok {
		t.Errorf("full prototype approved = %v, %v", ok, err)
	}
	f.mustRun(t, RunUseCaseStories, "UC-003", "")
	if len(f.tracker.created) != 2 {
		t.Errorf("created %v", f.tracker.created)
	}

	// One at a time, with --approve, on a new project.
	f = newUseCaseFlow(t)
	root = f.Layout.Root
	next(AgentShortWriter, "short narrative", shortFileOf("UC-003"), PrototypeDir)
	// --approve made the next step already, in the same run.
	f.mustRun(t, RunNarrative, "UC-003", "y\n")
	if got := gitRun(t, root, "log", "-1", "--format=%s"); got != "Kickoff: approve UC-003 mockup" {
		t.Errorf("commit %q", got)
	}
	if got := committed(t, root); !strings.Contains(got, "docs/prototype/uc-003.html") || !strings.Contains(got, "docs/prototype/style.css") || strings.Contains(got, "UC-003-book.md") {
		t.Errorf("committed:\n%s", got)
	}
	if steps, err := UseCaseSteps(f.Layout, "UC-003"); err != nil || !steps[1].Done || steps[2].Done || !steps[2].Written {
		t.Errorf("steps %+v, %v", steps, err)
	}
}

func TestUseCase_WithoutAScreenChangeSkipsTheMockup(t *testing.T) {
	f := newUseCaseFlow(t)
	made := f.onRun
	f.onRun = func(name string, vars map[string]string) {
		made(name, vars)
		if name == AgentShortWriter {
			write(t, f.Layout.Root, shortFileOf("UC-003"), shortOf("UC-003", screensUnchanged+"\n"))
		}
	}
	out := f.mustRun(t, RunNarrative, "UC-003", "y\ny\n")
	if strings.Join(f.ran, ",") != AgentShortWriter+","+AgentUseCaseWriter || !strings.Contains(out, "its mockup is skipped") || f.vars["mockup"] != noMockup {
		t.Errorf("ran %v, mockup %q\n%s", f.ran, f.vars["mockup"], out)
	}
	if steps, err := UseCaseSteps(f.Layout, "UC-003"); err != nil || !steps[1].LeftOut || !steps[2].Done {
		t.Errorf("steps %+v, %v", steps, err)
	}
	if got := readFile(t, f.Layout, "docs/prototype/index.html"); got != "proto" {
		t.Errorf("the prototype changed: %s", got)
	}
}

// A mockup may add screens and extend what all share, but not touch the screen of
// another use case, whether its own mockup made that or the full prototype.
func TestMockup_RefusesAChangeOfAnotherUseCasesScreen(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*testing.T, *useCaseFlow)
		harm    func(l Layout) error
		file    string
	}{
		"changed, of a mockup": {
			func(t *testing.T, f *useCaseFlow) { f.mustRun(t, RunNarrative, "UC-001", "y\ny\n\n") },
			func(l Layout) error { return os.WriteFile(l.Abs("docs/prototype/uc-001.html"), []byte("x"), 0o644) }, "docs/prototype/uc-001.html (UC-001)",
		},
		"deleted, of the full prototype": {
			func(t *testing.T, f *useCaseFlow) {
				write(t, f.Layout.Root, "docs/prototype/classes.html", "classes")
				write(t, f.Layout.Root, RoutesFile, `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"classes.html"}]}]}]}`)
			},
			func(l Layout) error { return os.Remove(l.Abs("docs/prototype/classes.html")) }, "docs/prototype/classes.html (Book Class)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUseCaseFlow(t)
			tc.prepare(t, f)
			before, err := mockupStates(f.Layout.Abs(PrototypeDir))
			if err != nil {
				t.Fatal(err)
			}
			made := f.onRun
			harm := true
			f.onRun = func(name string, vars map[string]string) {
				made(name, vars)
				if name == AgentPrototyper && harm {
					if err := tc.harm(f.Layout); err != nil {
						t.Error(err)
					}
				}
			}
			_, err = f.run(RunNarrative, "UC-003", "y\n")
			wantRefusal(t, err, "the mockup of UC-003 changed screens of other use cases", tc.file, "is refused")
			after, err := mockupStates(f.Layout.Abs(PrototypeDir))
			if err != nil || len(after) != len(before) {
				t.Fatalf("after the refusal: %d files, want %d, %v", len(after), len(before), err)
			}
			for file, data := range before {
				if after[file] != data {
					t.Errorf("%s is not as it was", file)
				}
			}
			if steps, err := UseCaseSteps(f.Layout, "UC-003"); err != nil || !steps[0].Done || steps[1].Written {
				t.Errorf("steps %+v, %v", steps, err)
			}
			harm = false
			f.mustRun(t, RunNarrative, "UC-003", "y\n\n")
			if steps, err := UseCaseSteps(f.Layout, "UC-003"); err != nil || !steps[1].Done {
				t.Errorf("the next run: %+v, %v", steps, err)
			}
		})
	}
}

func TestMockup_RefusesARunWithoutARoute(t *testing.T) {
	f := newUseCaseFlow(t)
	f.onRun = func(name string, vars map[string]string) {
		if name == AgentShortWriter {
			write(t, f.Layout.Root, shortFileOf("UC-003"), shortOf("UC-003", ""))
			return
		}
		drawMockup(t, f.Layout.Root, "UC-001", "") // the wrong one
	}
	_, err := f.run(RunNarrative, "UC-003", "y\n")
	wantRefusal(t, err, RoutesFile, cancelTitle)
}

// Two mockups can be in work at once: each approval commits only its own screens.
func TestMockup_IsCommittedWithoutTheScreensOfAnotherInWork(t *testing.T) {
	f := newUseCaseFlow(t)
	f.mustRun(t, RunNarrative, "UC-001", "y\n\n") // its mockup waits
	f.mustRun(t, RunNarrative, "UC-003", "y\ny\n\n")
	if got := committed(t, f.Layout.Root); !strings.Contains(got, "uc-003.html") || strings.Contains(got, "uc-001.html") {
		t.Errorf("committed:\n%s", got)
	}
	f.mustRun(t, RunNarrative, "UC-001", "y\n\n")
	if got := committed(t, f.Layout.Root); !strings.Contains(got, "uc-001.html") {
		t.Errorf("committed:\n%s", got)
	}
	if ok, err := mustLoadProgress(t, f.Layout).stillApproved(f.Layout, PhasePrototype); err != nil || !ok {
		t.Errorf("full prototype approved = %v, %v", ok, err)
	}
}

// Reopening a step removes its approval and those after it, and the later steps
// are made again only where they no longer fit.
func TestUseCase_ReopeningAStepRemovesTheLaterApprovals(t *testing.T) {
	for _, tc := range []struct {
		step   Phase
		agents string
	}{
		{ShortStep("UC-003"), AgentShortWriter + "," + AgentPrototyper + "," + AgentUseCaseWriter},
		{MockupStep("UC-003"), AgentPrototyper + "," + AgentUseCaseWriter},
		{FinalStep("UC-003"), AgentUseCaseWriter},
	} {
		t.Run(string(tc.step), func(t *testing.T) {
			f := newUseCaseFlow(t)
			f.mustRun(t, RunNarrative, "UC-003", "y\ny\ny\n")
			f.ran = nil
			f.Finished = func(context.Context) (Reply, error) {
				f.Finished = nil
				return Reply{Answer: AnswerReopen, Phase: tc.step, Feedback: "with a fee"}, nil
			}
			f.mustRun(t, RunNarrative, "UC-003", "\n")
			if _, err := f.run(RunUseCaseStories, "UC-003", ""); err == nil {
				t.Error("stories without the final approval")
			}
			steps, err := UseCaseSteps(f.Layout, "UC-003")
			if err != nil {
				t.Fatal(err)
			}
			later := false
			for _, s := range steps {
				later = later || s.Phase == tc.step
				if s.Done == later || later != (s.Approval == nil) {
					t.Errorf("%s: %+v", s.Phase, s)
				}
			}
			f.mustRun(t, RunNarrative, "UC-003", "y\ny\ny\n")
			if got := strings.Join(f.ran, ","); got != tc.agents {
				t.Errorf("ran %s, want %s", got, tc.agents)
			}
		})
	}
}

func TestShortNarrative_RefusesAcceptanceCriteria(t *testing.T) {
	f := newUseCaseFlow(t)
	f.onRun = func(string, map[string]string) {
		write(t, f.Layout.Root, shortFileOf("UC-003"), narrativeOf("UC-003"))
	}
	_, err := f.run(RunNarrative, "UC-003", "y\n")
	wantRefusal(t, err, "short narrative", "acceptance criteria", "--feedback")
}

func TestPrototypeSession_IsOfOneUseCase(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, PrototypeDir+"/index.html", "x")
	write(t, l.Root, ProductFile, goodDescription)
	if err := savePrototypeSession(l, "7b0c8f7e-3d0f-4c39-9a53-0d7a1f1c2b11", "UC-001"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"UC-001": true, "UC-003": false, "": false} {
		if s, why := loadPrototypeSession(l, id); (s != nil) != want || (why == "") != want {
			t.Errorf("%q: %+v, %q", id, s, why)
		}
	}
}

// bothOnClasses is a full prototype with one screen on the routes of two use
// cases, of which UC-001 comes first.
func bothOnClasses(t *testing.T, f *useCaseFlow) {
	t.Helper()
	root := f.Layout.Root
	write(t, root, PrototypeDir+"/classes.html", "classes")
	write(t, root, RoutesFile, `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"classes.html"}]},{"title":"Cancel Class","route":[{"screen":"classes.html"}]}]}]}`)
	prog := mustLoadProgress(t, f.Layout)
	prog.Approvals[string(PhasePrototype)] = approved(t, f.Layout, PhasePrototype).Approvals[string(PhasePrototype)]
	if err := prog.Save(f.Layout); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", "docs", ProgressFile)
	gitRun(t, root, "commit", "-q", "-m", "full prototype", "--", "docs", ProgressFile)
}

// alsoIn lets the mockup's agent of the use case do more in its run.
func (f *useCaseFlow) alsoIn(id string, more func()) {
	made := f.onRun
	f.onRun = func(name string, vars map[string]string) {
		made(name, vars)
		if name == AgentPrototyper && vars[useCaseVar] == id {
			more()
		}
	}
}

func fullPrototypeDone(t *testing.T, l Layout) bool {
	t.Helper()
	st, err := Detect(l, mustLoadProgress(t, l))
	if err != nil {
		t.Fatal(err)
	}
	return st.Status(PhasePrototype).Done
}

func TestMockup_AScreenOnTwoRoutesIsOfTheFirstUseCase(t *testing.T) {
	for id, refused := range map[string]bool{"UC-001": false, "UC-003": true} {
		t.Run(id, func(t *testing.T) {
			f := newUseCaseFlow(t)
			bothOnClasses(t, f)
			f.alsoIn(id, func() { write(t, f.Layout.Root, PrototypeDir+"/classes.html", "changed") })
			_, err := f.run(RunNarrative, id, "y\n\n")
			if refused {
				wantRefusal(t, err, "docs/prototype/classes.html (Book Class)")
				if got := readFile(t, f.Layout, PrototypeDir+"/classes.html"); got != "classes" {
					t.Errorf("not put back: %s", got)
				}
			} else if err != nil {
				t.Error(err)
			}
		})
	}
	// Both can go through it as it is.
	f := newUseCaseFlow(t)
	bothOnClasses(t, f)
	f.mustRun(t, RunNarrative, "UC-003", "y\ny\n\n")
	// A mockup that claimed it wins over the order of the list.
	f = newUseCaseFlow(t)
	bothOnClasses(t, f)
	prog := mustLoadProgress(t, f.Layout)
	prog.setDraft("UC-003", UseCaseDraft{Screens: []string{"classes.html"}})
	if err := prog.Save(f.Layout); err != nil {
		t.Fatal(err)
	}
	f.alsoIn("UC-001", func() { write(t, f.Layout.Root, PrototypeDir+"/classes.html", "changed") })
	_, err := f.run(RunNarrative, "UC-001", "y\n")
	wantRefusal(t, err, "docs/prototype/classes.html (UC-003)")
}

// An approval covers no screen of a mockup that waits for its own, and kickoff
// does not ask about the full prototype only because one waits.
func TestMockup_OneInWorkIsNeverApprovedWithAnother(t *testing.T) {
	f := newUseCaseFlow(t)
	bothOnClasses(t, f)
	l := f.Layout
	f.mustRun(t, RunNarrative, "UC-001", "y\n\n") // its mockup waits
	if !fullPrototypeDone(t, l) {
		t.Error("kickoff asks about the full prototype while a mockup is in work")
	}
	f.mustRun(t, RunNarrative, "UC-003", "y\ny\ny\n")
	if ok, err := mustLoadProgress(t, l).stillApproved(l, PhasePrototype); err != nil || ok {
		t.Errorf("the approval of the full prototype covers a mockup in work: %v, %v", ok, err)
	}
	if !fullPrototypeDone(t, l) {
		t.Error("kickoff asks about the full prototype after the first approval")
	}
	if got := gitRun(t, l.Root, "ls-files", PrototypeDir); strings.Contains(got, "uc-001.html") || !strings.Contains(got, "uc-003.html") {
		t.Errorf("committed:\n%s", got)
	}
	for _, ph := range []Phase{PhaseContext, PhaseDiagram} {
		if files, err := phaseFiles(f.Options, ph); err != nil || strings.Contains(strings.Join(files, " "), "uc-001.html") {
			t.Errorf("kickoff's commit of %s: %v, %v", ph, files, err)
		}
	}
	if left, _, err := LeftToCommit(f.Options); err != nil || strings.Contains(strings.Join(left, " "), PrototypeDir) {
		t.Errorf("left to commit: %v, %v", left, err)
	}
	// What no mockup made is not approved with them.
	write(t, l.Root, PrototypeDir+"/other.html", "by hand")
	if fullPrototypeDone(t, l) {
		t.Error("a screen made by hand counts as approved")
	}
	if err := os.Remove(l.Abs(PrototypeDir + "/other.html")); err != nil {
		t.Fatal(err)
	}
	f.mustRun(t, RunNarrative, "UC-001", "y\n\n")
	if ok, err := mustLoadProgress(t, l).stillApproved(l, PhasePrototype); err != nil || !ok {
		t.Errorf("not renewed with the last approval: %v, %v", ok, err)
	}
}

func TestMockup_AScreenOfAFailedRunIsItsOwn(t *testing.T) {
	f := newUseCaseFlow(t)
	agents, fail := f.Agents, true
	f.Agents = agentFunc(func(name string, vars map[string]string) error {
		if name == AgentPrototyper && !fail {
			return nil // it finds all of it done
		}
		if err := agents.Run(context.Background(), name, vars); err != nil || name != AgentPrototyper {
			return err
		}
		write(t, f.Layout.Root, PrototypeDir+"/full.html", "full") // on no route yet
		return errors.New("no network")
	})
	_, err := f.run(RunNarrative, "UC-003", "y\n")
	wantRefusal(t, err, "no network")
	fail = false
	f.mustRun(t, RunNarrative, "UC-003", "y\n\n")
	if got := gitRun(t, f.Layout.Root, "ls-files", PrototypeDir); !strings.Contains(got, "full.html") {
		t.Errorf("committed:\n%s", got)
	}
	write(t, f.Layout.Root, PrototypeDir+"/full.html", "by hand")
	if held, err := mustLoadProgress(t, f.Layout).draft("UC-003").mockupHolds(f.Layout); err != nil || held {
		t.Errorf("the approval does not cover the screen: %v, %v", held, err)
	}
}

// killed runs the command until the mockup's agent changed its own and another
// use case's screen, and ends there as a killed process does.
func killed(t *testing.T, f *useCaseFlow) {
	t.Helper()
	made := f.onRun
	f.alsoIn("UC-003", func() {
		write(t, f.Layout.Root, PrototypeDir+"/classes.html", "changed")
		panic("killed")
	})
	defer func() {
		if recover() == nil {
			t.Fatal("not killed")
		}
		f.onRun = made
	}()
	_, _ = f.run(RunNarrative, "UC-003", "y\n")
}

func TestMockup_ARunThatWasCutOffKeepsTheScreensOfOthers(t *testing.T) {
	for name, next := range map[string]func(*useCaseFlow) (string, error){
		"use-case": func(f *useCaseFlow) (string, error) { return f.run(RunNarrative, "UC-003", "y\n\n") },
		"another":  func(f *useCaseFlow) (string, error) { return f.run(RunNarrative, "UC-001", "\n") },
		"kickoff": func(f *useCaseFlow) (string, error) {
			return f.run(func(ctx context.Context, o Options, _ string) error { return Run(ctx, o) }, "", "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUseCaseFlow(t)
			bothOnClasses(t, f)
			killed(t, f)
			out, err := next(f)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := readFile(t, f.Layout, PrototypeDir+"/classes.html"); got != "classes" {
				t.Errorf("not put back: %s", got)
			}
			if !strings.Contains(out, "cut off") || !strings.Contains(out, "classes.html") {
				t.Errorf("not said:\n%s", out)
			}
			readFile(t, f.Layout, PrototypeDir+"/uc-003.html") // its own stays
			if there, err := fileExists(f.Layout.Abs(mockupsBefore)); err != nil || there {
				t.Errorf("the copy is still there: %v", err)
			}
			if name == "use-case" {
				if got := gitRun(t, f.Layout.Root, "ls-files", PrototypeDir); !strings.Contains(got, "uc-003.html") {
					t.Errorf("committed:\n%s", got)
				}
			}
		})
	}
	t.Run("the first mockup, without a prototype", func(t *testing.T) {
		f := newUseCaseFlow(t)
		if err := os.RemoveAll(f.Layout.Abs(PrototypeDir)); err != nil {
			t.Fatal(err)
		}
		killed(t, f)
		out := f.mustRun(t, RunNarrative, "UC-003", "y\n\n")
		if !strings.Contains(out, "No screen of another use case was changed") || !strings.Contains(gitRun(t, f.Layout.Root, "ls-files", PrototypeDir), "uc-003.html") {
			t.Errorf("not said, or not committed:\n%s", out)
		}
	})
	t.Run("damaged copy", func(t *testing.T) {
		f := newUseCaseFlow(t)
		bothOnClasses(t, f)
		killed(t, f)
		write(t, f.Layout.Root, mockupsBefore+"/files/classes.html", "damaged")
		_, err := f.run(RunNarrative, "UC-003", "y\n")
		wantRefusal(t, err, mockupsBefore, "Nothing was changed")
		if got := readFile(t, f.Layout, PrototypeDir+"/classes.html"); got != "changed" {
			t.Errorf("changed: %s", got)
		}
	})
}

func TestShortNarrative_WithCriteriaIsRefusedInTheNextRunToo(t *testing.T) {
	f := newUseCaseFlow(t)
	write(t, f.Layout.Root, shortFileOf("UC-003"), narrativeOf("UC-003"))
	_, err := f.run(RunNarrative, "UC-003", "y\n")
	wantRefusal(t, err, "short narrative", "acceptance criteria", "--feedback")
	if mustLoadProgress(t, f.Layout).draft("UC-003").Short != nil {
		t.Error("approved")
	}
}

// cancelFirst is the list of bothOnClasses with the route of UC-003 first.
const cancelFirst = `{"actors":[{"name":"Member","useCases":[{"title":"Cancel Class","route":[{"screen":"classes.html"}]},{"title":"Book Class","route":[{"screen":"classes.html"}]}]}]}`

// The order of the list, which the agent can change, counts only before the first
// mockup of the use case.
func TestMockup_ARouteListedFirstTakesNoScreenOver(t *testing.T) {
	for name, fails := range map[string]bool{"after a first mockup": false, "after a first run that failed": true} {
		t.Run(name, func(t *testing.T) {
			f := newUseCaseFlow(t)
			bothOnClasses(t, f)
			root, agents, first := f.Layout.Root, f.Agents, true
			f.Agents = agentFunc(func(name string, vars map[string]string) error {
				if name != AgentPrototyper || vars[useCaseVar] != "UC-003" {
					return agents.Run(context.Background(), name, vars)
				}
				if !first {
					write(t, root, PrototypeDir+"/classes.html", "changed")
					return nil
				}
				first = false
				write(t, root, RoutesFile, cancelFirst)
				if fails {
					return errors.New("no network")
				}
				return nil
			})
			_, err := f.run(RunNarrative, "UC-003", "y\nagain\n")
			if fails {
				wantRefusal(t, err, "no network")
				_, err = f.run(RunNarrative, "UC-003", "")
			}
			wantRefusal(t, err, "docs/prototype/classes.html (Book Class)", "is refused")
			if got := readFile(t, f.Layout, PrototypeDir+"/classes.html"); got != "classes" {
				t.Errorf("not put back: %s", got)
			}
			// It is still of UC-001, which has no mockup yet.
			f.alsoIn("UC-001", func() { write(t, root, PrototypeDir+"/classes.html", "changed") })
			f.mustRun(t, RunNarrative, "UC-001", "y\n\n")
		})
	}
}

// A screen that a mockup deletes or renames goes with its approval.
func TestMockup_ADeletedOwnScreenIsApprovedAndCommittedWithIt(t *testing.T) {
	f := newUseCaseFlow(t)
	bothOnClasses(t, f)
	l := f.Layout
	var scopes []string
	f.alsoIn("UC-001", func() {
		scopes = append(scopes, f.vars["prototype-scope"])
		if err := os.Remove(l.Abs(PrototypeDir + "/classes.html")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
		write(t, l.Root, RoutesFile, strings.ReplaceAll(cancelFirst, "classes.html", "uc-001.html"))
	})
	f.mustRun(t, RunNarrative, "UC-001", "y\nagain\ny\n\n")
	if len(scopes) != 2 || !strings.Contains(scopes[0], "classes.html") || strings.Contains(scopes[1], "classes.html") {
		t.Errorf("the agent was told of its screens: %q", scopes)
	}
	if strings.Contains(f.vars["mockup"], "classes.html") {
		t.Errorf("the final narrative's agent was told: %s", f.vars["mockup"])
	}
	if got := gitRun(t, l.Root, "ls-files", PrototypeDir); strings.Contains(got, "classes.html") || !strings.Contains(got, "uc-001.html") {
		t.Errorf("committed:\n%s", got)
	}
	prog := mustLoadProgress(t, l)
	if ok, err := prog.stillApproved(l, PhasePrototype); err != nil || !ok {
		t.Errorf("the full prototype's approval is not renewed: %v, %v", ok, err)
	}
	write(t, l.Root, PrototypeDir+"/classes.html", "classes")
	if holds, err := prog.draft("UC-001").mockupHolds(l); err != nil || holds {
		t.Errorf("the approval does not cover the deletion: %v, %v", holds, err)
	}
}

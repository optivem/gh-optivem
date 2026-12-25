package kickoff

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
)

// pageMockups and imageMockups are the user's own; the line endings and the
// missing ids must survive.
var (
	pageMockups = map[string]string{
		"list.html":     "<h1>Classes</h1>\r\n<button>Book</button>\n",
		"sub/done.html": "<h1>Booked</h1><button id=\"print\">Print</button>",
		"help.html":     "<h1>Help</h1>",
		"style.css":     "h1 { color: red }",
	}
	imageMockups = map[string]string{"1-list.png": "\x89PNG one", "2-done.png": "\x89PNG two", "logo.png": "\x89PNG logo"}
)

const (
	pageRoute  = `[{"screen":"list.html","clicks":[{"element":"made-up","label":"Book"}]},{"screen":"sub/done.html","clicks":[{"element":"print","label":"Print"}]}]`
	imageRoute = `[{"screen":"1-list.png","clicks":[{"label":"the button Book"}]},{"screen":"2-done.png"}]`
)

// asIsFlow is a flow with an approved system context whose user has mockups to be
// used as they are. find is what the stand-in agent does.
func asIsFlow(t *testing.T, out *bytes.Buffer, mockups map[string]string, find func(root string) error) (Options, *fakeAgents) {
	t.Helper()
	o, fa, root := newCommitFlow(t, out, "")
	folder := t.TempDir()
	for name, content := range mockups {
		write(t, folder, name, content)
	}
	o.Interactive, o.Description = false, DescriptionInput{Text: goodDescription}
	o.Mockups, o.MockupsAsIs = folder, true
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		if err := fa.Run(context.Background(), name, vars); err != nil || name != AgentRecognizer {
			return err
		}
		return find(root)
	})
	return o, fa
}

func mockupsNow(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for f, content := range treeOf(t, root) {
		if rel, ok := strings.CutPrefix(f, PrototypeDir+"/"); ok {
			out[rel] = content
		}
	}
	return out
}

func leftovers(t *testing.T, l Layout) []string {
	t.Helper()
	entries, err := os.ReadDir(l.Abs(runDataDir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "mockups-") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestTheUseCasesOfOwnMockupsAreRecognized(t *testing.T) {
	for name, tc := range map[string]struct {
		mockups map[string]string
		route   string
		clicks  []RouteClick
		rest    string
	}{
		"HTML":   {pageMockups, pageRoute, []RouteClick{{"", "Book"}, {"print", "Print"}}, "help.html"},
		"images": {imageMockups, imageRoute, []RouteClick{{"", "the button Book"}}, "logo.png"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa := asIsFlow(t, &out, tc.mockups, nil)
			o.Agents = agentFunc(func(name string, vars map[string]string) error {
				if vars["feedback"] != noFeedback || vars["prototype-dir"] != PrototypeDir {
					t.Errorf("vars %v", vars)
				}
				write(t, o.Layout.Root, RoutesFile, routesOf(tc.route))
				return fa.Run(context.Background(), name, vars)
			})
			run(t, o)
			if got := strings.Join(fa.ran, ","); got != AgentRecognizer {
				t.Errorf("agents %s", got)
			}
			now := mockupsNow(t, o.Layout.Root)
			delete(now, "use-cases.json")
			if !maps.Equal(now, tc.mockups) || len(leftovers(t, o.Layout)) != 0 {
				t.Errorf("mockups %v, left %v", now, leftovers(t, o.Layout))
			}
			r, problems, err := CheckedRoutes(o.Layout)
			if err != nil || len(problems) != 0 {
				t.Fatalf("problems %q, %v", problems, err)
			}
			var clicks []RouteClick
			for _, s := range r.Actors[0].UseCases[0].Route {
				clicks = append(clicks, s.Clicks...)
			}
			if !slices.Equal(clicks, tc.clicks) {
				t.Errorf("clicks %+v", clicks)
			}
			if !strings.Contains(out.String(), "Screens in no use case (1): "+tc.rest) || strings.Contains(out.String(), "Not right") {
				t.Errorf("output:\n%s", &out)
			}

			// The same command again finds everything there, and an approval
			// commits the list with the mockups.
			run(t, o)
			o.Mockups, o.MockupsAsIs, o.Approve = "", false, true
			run(t, o)
			if got := gitRun(t, o.Layout.Root, "ls-files", PrototypeDir); strings.Join(fa.ran, ",") != AgentRecognizer+","+AgentDiagramWriter || !strings.Contains(got, RoutesFile) {
				t.Errorf("agents %v, committed %s", fa.ran, got)
			}
		})
	}
}

// With the question on a terminal the mockups come before the system context,
// whose names the agent needs.
func TestTheSearchWaitsForTheSystemContext(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "index.html", "mine")
	var out bytes.Buffer
	o, fa, root := newContextFlow(t, &out, "")
	normal := fa.onRun
	fa.onRun = func(name string) {
		if name == AgentRecognizer {
			if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhaseContext)]; !ok {
				t.Error("the system context is not approved yet")
			}
			write(t, root, RoutesFile, strings.Replace(goodRoutes, "Member", "Courier", 1))
			return
		}
		normal(name)
	}
	run(t, attended(o, &out, folder+"\ny\ny\n\n", true, true))
	if got := strings.Join(fa.ran, ","); got != AgentContextWriter+","+AgentRecognizer {
		t.Errorf("agents %s", got)
	}
	// Its names are checked like any other.
	if !strings.Contains(out.String(), `the user "Courier" (docs/prototype/use-cases.json)`) {
		t.Errorf("output:\n%s", &out)
	}
	if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhasePrototype)]; ok {
		t.Error("approved with a user the system context does not have")
	}
}

func TestARunThatChangesTheMockupsIsRefusedAndUndone(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, root string)
		file   string
		aside  string // what was in its place is kept
	}{
		"changed": {func(t *testing.T, root string) { write(t, root, PrototypeDir+"/list.html", "<button id=x>") }, "list.html", "<button id=x>"},
		"line endings": {func(t *testing.T, root string) {
			write(t, root, PrototypeDir+"/list.html", strings.ReplaceAll(pageMockups["list.html"], "\r\n", "\n"))
		}, "list.html", strings.ReplaceAll(pageMockups["list.html"], "\r\n", "\n")},
		"added": {func(t *testing.T, root string) { write(t, root, PrototypeDir+"/new/notes.md", "mine?") }, "new/notes.md", "mine?"},
		"removed": {func(t *testing.T, root string) {
			if err := os.RemoveAll(Layout{Root: root}.Abs(PrototypeDir + "/sub")); err != nil {
				t.Fatal(err)
			}
		}, "sub/done.html", ""},
		"a folder in its place": {func(t *testing.T, root string) {
			if err := os.Remove(Layout{Root: root}.Abs(PrototypeDir + "/help.html")); err != nil {
				t.Fatal(err)
			}
			write(t, root, PrototypeDir+"/help.html/x.txt", "x")
		}, "help.html/x.txt", "x"},
	} {
		for how, failure := range map[string]error{"done": nil, "failed": errors.New("the usage limit is reached")} {
			t.Run(name+", "+how, func(t *testing.T) {
				var out bytes.Buffer
				o, _ := asIsFlow(t, &out, pageMockups, func(root string) error {
					write(t, root, RoutesFile, routesOf(pageRoute))
					tc.change(t, root)
					return failure
				})
				run(t, o)
				if now := mockupsNow(t, o.Layout.Root); !maps.Equal(now, pageMockups) {
					t.Errorf("mockups %q", now)
				}
				reason, err := NotRecognized(o.Layout)
				if err != nil || !strings.Contains(reason, tc.file) || !strings.Contains(out.String(), reason) || failure != nil && !strings.Contains(reason, failure.Error()) {
					t.Errorf("reason %q, %v\n%s", reason, err, &out)
				}
				left := leftovers(t, o.Layout)
				if tc.aside == "" {
					if len(left) != 0 {
						t.Errorf("left %v", left)
					}
					return
				}
				if len(left) != 1 || !strings.Contains(reason, left[0]) || fileOf(t, o.Layout.Root, runDataDir+"/"+left[0]+"/"+tc.file) != tc.aside {
					t.Errorf("not kept: %v, reason %s", left, reason)
				}
			})
		}
	}
}

// The agent's copy of the mockups is all that can put them back.
func TestMockupsThatCannotBePutBackStopKickoffLoudly(t *testing.T) {
	var out bytes.Buffer
	o, _ := asIsFlow(t, &out, pageMockups, func(root string) error {
		write(t, root, PrototypeDir+"/list.html", "changed")
		write(t, root, mockupsBefore+"/list.html", "changed too")
		return nil
	})
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "MAY NOT BE AS YOU IMPORTED THEM") || !strings.Contains(err.Error(), "list.html") || !strings.Contains(err.Error(), mockupsBefore) {
		t.Fatalf("error %v", err)
	}
	if left := leftovers(t, o.Layout); !slices.Equal(left, []string{"mockups-before"}) {
		t.Errorf("the copy is gone: %v", left)
	}
}

// Ctrl+C on a terminal ends kickoff at once: the next run puts the files back.
func TestASearchThatWasCutOffIsUndoneAtTheNextRun(t *testing.T) {
	var out bytes.Buffer
	o, fa := asIsFlow(t, &out, pageMockups, func(root string) error {
		write(t, root, RoutesFile, routesOf(pageRoute))
		return nil
	})
	o.Mockups, o.MockupsAsIs = "", false
	for name, content := range pageMockups {
		write(t, o.Layout.Root, PrototypeDir+"/"+name, content)
	}
	prog := mustLoadProgress(t, o.Layout)
	prog.PrototypeGenerated = true
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	if _, err := copyMockups(o.Layout); err != nil {
		t.Fatal(err)
	}
	write(t, o.Layout.Root, PrototypeDir+"/list.html", "half")
	write(t, o.Layout.Root, RoutesFile, "{")
	run(t, o)
	now := mockupsNow(t, o.Layout.Root)
	delete(now, "use-cases.json")
	if !maps.Equal(now, pageMockups) || len(fa.ran) != 1 || !strings.Contains(out.String(), "was cut off") {
		t.Errorf("mockups %q, agents %v\n%s", now, fa.ran, &out)
	}
	if left := leftovers(t, o.Layout); len(left) != 1 || fileOf(t, o.Layout.Root, runDataDir+"/"+left[0]+"/list.html") != "half" {
		t.Errorf("left %v", left)
	}
}

func TestAFailedSearchNeverBlocksAndCanBeTriedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		find func(root string) error
		want string
	}{
		"fails":       {func(string) error { return errors.New("the usage\nlimit is reached") }, "the usage limit is reached."},
		"finds none":  {func(root string) error { write(t, root, RoutesFile, `{"actors": []}`); return nil }, "found no use case"},
		"writes none": {func(string) error { return nil }, "wrote no list"},
		"unreadable":  {func(root string) error { write(t, root, RoutesFile, `{"act`); return nil }, "can't be used"},
	} {
		for kind, mockups := range map[string]map[string]string{"HTML": pageMockups, "images": imageMockups} {
			t.Run(name+", "+kind, func(t *testing.T) {
				var out bytes.Buffer
				find := tc.find
				o, fa := asIsFlow(t, &out, mockups, func(root string) error { return find(root) })
				run(t, o)
				if now := mockupsNow(t, o.Layout.Root); !maps.Equal(now, mockups) {
					t.Errorf("mockups %q", now)
				}
				if s := out.String(); !strings.Contains(s, "No use cases were recognized in your mockups: ") || !strings.Contains(s, tc.want) || !strings.Contains(s, "--mockups-as-is again") {
					t.Errorf("output:\n%s", s)
				}
				folder := o.Mockups
				o.Mockups, o.MockupsAsIs = "", false
				run(t, o) // it does not run by itself again
				if len(fa.ran) != 1 {
					t.Errorf("agents %v", fa.ran)
				}

				// On a terminal: try again, which fails and says so, then approve.
				out.Reset()
				at := attended(o, &out, "r\ny\n\n")
				run(t, at)
				if len(fa.ran) != 3 || strings.Count(out.String(), tc.want) != 2 || !strings.Contains(out.String(), "  r            let the agent look") {
					t.Errorf("agents %v\n%s", fa.ran, &out)
				}
				if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhasePrototype)]; !ok {
					t.Errorf("not approved:\n%s", &out)
				}

				// Without a terminal: the same mockups again.
				prog := mustLoadProgress(t, o.Layout)
				prog.Invalidate(PhasePrototype)
				if err := prog.Save(o.Layout); err != nil {
					t.Fatal(err)
				}
				find = func(root string) error { write(t, root, RoutesFile, goodRoutes); return nil }
				out.Reset()
				o.Mockups, o.MockupsAsIs = folder, true
				run(t, o)
				if reason, err := NotRecognized(o.Layout); err != nil || reason != "" || strings.Contains(out.String(), "No use cases were recognized") {
					t.Errorf("still told: %q %v\n%s", reason, err, &out)
				}
				if _, err := ReadRoutes(o.Layout); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// A search that fails after one that worked leaves the earlier list.
func TestAnotherSearchKeepsTheEarlierListWhenItFails(t *testing.T) {
	var out bytes.Buffer
	broken := strings.Replace(goodRoutes, "index.html", "gone.html", 1)
	o, fa := asIsFlow(t, &out, pageMockups, func(root string) error { write(t, root, RoutesFile, broken); return nil })
	run(t, o)
	if !strings.Contains(out.String(), "the screen gone.html is missing.") {
		t.Errorf("a missing screen is not reported:\n%s", &out)
	}
	hint := ""
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		hint = vars["feedback"]
		write(t, o.Layout.Root, RoutesFile, "{")
		return fa.Run(context.Background(), name, vars)
	})
	o.Mockups, o.MockupsAsIs = "", false
	out.Reset()
	run(t, attended(o, &out, "R\n\n"))
	if !strings.Contains(hint, "gone.html is missing") {
		t.Errorf("the agent was not told what was wrong: %s", hint)
	}
	if fileOf(t, o.Layout.Root, RoutesFile) != broken || !strings.Contains(out.String(), "so the earlier list stays") {
		t.Errorf("the earlier list is gone:\n%s", &out)
	}
}

// A list that came with the mockups is one of the user's files.
func TestAListOfTheUserIsNeverWrittenAgain(t *testing.T) {
	var out bytes.Buffer
	mine := map[string]string{"index.html": "mine", "use-cases.json": goodRoutes}
	o, fa := asIsFlow(t, &out, mine, func(string) error { return nil })
	run(t, o)
	if again, err := CanRecognize(o.Layout); err != nil || again || len(fa.ran) != 0 || !maps.Equal(mockupsNow(t, o.Layout.Root), mine) {
		t.Errorf("again %v, %v, agents %v", again, err, fa.ran)
	}
}

// Feedback gives the mockups to the prototype's agent, and the search is over.
func TestAFailedSearchIsForgottenOnceTheAgentWorksOnTheMockups(t *testing.T) {
	var out bytes.Buffer
	o, fa := asIsFlow(t, &out, pageMockups, func(string) error { return errors.New("no") })
	run(t, o)
	o.Mockups, o.MockupsAsIs, o.Feedback = "", false, "make it blue"
	out.Reset()
	run(t, o)
	if got := strings.Join(fa.ran, ","); got != AgentRecognizer+","+AgentPrototyper || strings.Contains(out.String(), "ecognized") || strings.Contains(out.String(), "last search") {
		t.Errorf("agents %s\n%s", got, &out)
	}
}

// Other mockups are searched too, also after a failed search in the ones before.
func TestNewMockupsAreSearchedAgain(t *testing.T) {
	var out bytes.Buffer
	o, fa := asIsFlow(t, &out, pageMockups, func(string) error { return errors.New("no") })
	run(t, o)
	o.Redo, o.FromScratch, o.Yes = PhasePrototype, true, true
	run(t, o)
	if got := strings.Join(fa.ran, ","); got != AgentRecognizer+","+AgentRecognizer {
		t.Errorf("agents %s", got)
	}
}

// The run of the real agent may write the list and nothing else, and has no
// session that a round on the prototype would go on with.
func TestTheRecognizerMayWriteOnlyTheList(t *testing.T) {
	var out bytes.Buffer
	o, _ := asIsFlow(t, &out, pageMockups, nil)
	fc := &fakeClaude{edit: func() { write(t, o.Layout.Root, RoutesFile, goodRoutes); write(t, o.Layout.Root, "own.md", "x") }}
	o.Agents = AgentRunner{Layout: o.Layout, Claude: fc, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	run(t, o)
	if len(fc.settings) != 1 || !strings.Contains(fc.settings[0], `--write \"`+RoutesFile+`\"`) || !strings.Contains(fc.settings[0], clauderun.HookCommandName) {
		t.Errorf("settings %v", fc.settings)
	}
	if !strings.Contains(out.String(), "own.md") { // outside the mockups: named, and the list is refused
		t.Errorf("output:\n%s", &out)
	}
	if _, err := os.Stat(o.Layout.Abs(PrototypeSession)); !os.IsNotExist(err) {
		t.Errorf("a session: %v", err)
	}
}

func TestTheRecognizersExampleIsAListKickoffTakes(t *testing.T) {
	prompt, _, err := RenderAgent(AgentRecognizer, agentVars(Layout{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	_, example, _ := strings.Cut(prompt, "```json\n")
	example, _, _ = strings.Cut(example, "```")
	if _, err := parseRoutes([]byte(example)); err != nil {
		t.Errorf("%v\n%s", err, example)
	}
	if !strings.Contains(prompt, "`"+(Layout{}).ContextFile()+"`") {
		t.Error("it does not read the system context")
	}
}

package kickoff

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
)

// goodRoutes fits any prototype with an index.html.
const goodRoutes = `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"index.html"}]}]}]}`

func routesOf(route string) string {
	return `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":` + route + `}]}]}`
}

func TestCheckedRoutes(t *testing.T) {
	pages := map[string]string{
		"list.html": `<!-- <b id="old"> --><ul class="a > b" ID='classes'></ul><button data-id="no" id=book>Book</button>` +
			`<script>x.innerHTML = '<a id="made">'</script><template><a id="copy"></a></template><i id="a&amp;b"></i>`,
		"sub/done.html": "<h1>Booked</h1>",
		// prototype.js fills the menu, the same on every screen.
		"home.html":    `<nav id="menu"></nav><h1>Home</h1><script src="prototype.js"></script>`,
		"prototype.js": `document.getElementById("menu").innerHTML = '<a id="menu-list" href="list.html">Classes</a>'`,
		"photo.png":    "x",
		"notes.txt":    "x",
	}
	const who = `Member, "Book Class": `
	for name, tc := range map[string]struct {
		route string
		want  []string
	}{
		"fits": {`[{"screen":"list.html?state=full","clicks":[{"element":"classes","label":"a class"},{"element":"a&b","label":"x"},{"element":"book","label":"Book"}]},{"screen":"sub/done.html"}]`, nil},
		"missing screen": {`[{"screen":"List.html","clicks":[{"element":"book","label":"Book"}]},{"screen":"notes.txt"},{"screen":"../mockups/list.html"}]`,
			[]string{who + "the screen List.html is missing.", who + "nothing to click on notes.txt, so the route does not go on to ../mockups/list.html.", who + "the screen notes.txt is missing.", who + "the screen ../mockups/list.html is missing."}},
		"missing element": {`[{"screen":"list.html","clicks":[{"element":"old","label":"Old"},{"element":"made","label":"Made"},{"element":"copy","label":"Copy"},{"element":"no","label":"No"}]},{"screen":"photo.png","clicks":[{"element":"x","label":"X"}]}]`,
			[]string{who + `the screen list.html has no element with the id "old" (Old).`, who + `the screen list.html has no element with the id "made" (Made).`,
				who + `the screen list.html has no element with the id "copy" (Copy).`, who + `the screen list.html has no element with the id "no" (No).`, who + `the screen photo.png has no element with the id "x" (X).`}},
		"shared menu, by its holder": {`[{"screen":"home.html","clicks":[{"element":"menu","label":"Classes"}]},{"screen":"list.html"}]`, nil},
		"shared menu, by the link a script makes": {`[{"screen":"home.html","clicks":[{"element":"menu-list","label":"Classes"}]},{"screen":"list.html"}]`,
			[]string{who + `the screen home.html has no element with the id "menu-list" (Classes).`}},
		"no route": {`[]`, []string{who + "it has no route."}},
	} {
		t.Run(name, func(t *testing.T) {
			l := Layout{Root: t.TempDir()}
			for f, text := range pages {
				write(t, l.Root, PrototypeDir+"/"+f, text)
			}
			write(t, l.Root, RoutesFile, routesOf(tc.route))
			r, problems, err := CheckedRoutes(l)
			if err != nil || r == nil || r.Actors[0].UseCases[0].Title != "Book Class" || !slices.Equal(problems, tc.want) {
				t.Errorf("routes %+v, problems %q, error %v", r, problems, err)
			}
		})
	}
}

func TestReadRoutes_AFileThatCantBeUsedIsAnError(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, PrototypeDir+"/index.html", "x")
	if _, err := ReadRoutes(l); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), RoutesFile) {
		t.Errorf("missing: %v", err)
	}
	if r, problems, err := CheckedRoutes(l); r != nil || problems != nil || err != nil {
		t.Errorf("own mockups without the file: %v %v %v", r, problems, err)
	}
	for content, want := range map[string]string{
		"":              "EOF",
		"{":             "EOF",
		"[]":            "cannot unmarshal",
		"{}":            "no use case",
		`{"actors":[]}`: "no use case",
		`{"actors":[{"name":"Member","useCases":[]}]}`: "no use case",
		goodRoutes + "{}": "more text",
		strings.Replace(goodRoutes, "Member", " ", 1):                    "no name",
		strings.Replace(goodRoutes, "Book Class", "", 1):                 "no title",
		strings.Replace(goodRoutes, "index.html", "", 1):                 "no screen",
		strings.Replace(goodRoutes, `"route"`, `"rout"`, 1):              "rout",
		routesOf(`[{"screen":"index.html","clicks":[{"element":"a"}]}]`): "no label",
		strings.Repeat(" ", maxRoutes+1):                                 "larger",
	} {
		write(t, l.Root, RoutesFile, content)
		if _, err := ReadRoutes(l); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), RoutesFile) {
			t.Errorf("%.80q: error %v, want %q", content, err, want)
		}
		if r, problems, err := CheckedRoutes(l); r != nil || len(problems) != 1 || err != nil {
			t.Errorf("%.80q in a review: %v %q %v", content, r, problems, err)
		}
	}
}

func TestThePrototypeAgentMustLeaveTheUseCases(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	o.Feedback = "make it blue"
	for name, edit := range map[string]func(){
		"missing": func() {
			if err := os.Remove(o.Layout.Abs(RoutesFile)); err != nil {
				t.Error(err)
			}
		},
		"broken": func() { write(t, c.root, RoutesFile, "{") },
	} {
		c.noRoutes, c.edit = true, edit
		if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "left no list of use cases: "+RoutesFile) {
			t.Errorf("%s: error %v", name, err)
		}
		write(t, c.root, RoutesFile, goodRoutes)
	}
}

func TestRouteProblemsAreToldToTheUserAndTheAgent(t *testing.T) {
	const problem = "the screen gone.html is missing."
	broken := strings.Replace(goodRoutes, "index.html", "gone.html", 1)
	o, c, out := newSessionFlow(t)
	c.edit = func() { write(t, c.root, RoutesFile, broken) }
	feedbackRound(t, o, "make it blue")
	if strings.Contains(c.last().Prompt, "routes to fix") {
		t.Error("the agent was told to fix routes that are right")
	}
	if !strings.Contains(out.String(), problem) {
		t.Errorf("the user was not told: %s", out)
	}

	// The next round, in the same session, repairs them.
	c.edit = func() { write(t, c.root, RoutesFile, goodRoutes) }
	out.Reset()
	feedbackRound(t, o, "now green")
	if p := c.last(); p.ResumeSession == "" || !strings.Contains(p.Prompt, problem) {
		t.Errorf("continued round: %+v", p)
	}
	if strings.Contains(out.String(), problem) {
		t.Errorf("still told: %s", out)
	}

	// Without feedback a new session is told too; also that the file is gone.
	for name, tc := range map[string]struct {
		break_ func()
		want   string
	}{
		"broken":  {func() { write(t, c.root, RoutesFile, broken) }, problem},
		"missing": {func() { os.Remove(o.Layout.Abs(RoutesFile)) }, RoutesFile + " is missing"},
	} {
		tc.break_()
		c.edit = func() { write(t, c.root, RoutesFile, goodRoutes) }
		o.Redo, o.Feedback = PhasePrototype, ""
		run(t, o)
		if p := c.last(); p.SessionID == "" || !strings.Contains(p.Prompt, tc.want) {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestTheUseCasesAreApprovedAndCommittedWithThePrototype(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	o.Agents = agentFunc(func(string, map[string]string) error { return nil })
	o.Approve = true
	run(t, o)
	if got := gitRun(t, c.root, "ls-files", PrototypeDir); !strings.Contains(got, RoutesFile) {
		t.Errorf("committed: %s", got)
	}
	write(t, c.root, RoutesFile, strings.Replace(goodRoutes, "Book Class", "Cancel Class", 1))
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := Detect(o.Layout, prog); err != nil || st.Next != PhasePrototype {
		t.Errorf("a changed list keeps the approval: %+v %v", st, err)
	}
}

func TestOwnMockupsAsIsNeedNoUseCases(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	withDiagram(t, root)
	o.Interactive = false
	o.Description = DescriptionInput{Text: goodDescription}
	o.Mockups, o.MockupsAsIs = ownMockupsFolder(t), true
	run(t, o)
	if !strings.Contains(out.String(), "No use cases were recognized") {
		t.Errorf("output: %s", &out)
	}
}

func TestThePromptsUseTheListOfUseCases(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, PrototypeDir+"/index.html", "x")
	for name, wants := range map[string][]string{
		AgentPrototyper: {"Also write `" + RoutesFile + "`", "each screen exists once", "List every use case of the approved list"},
		AgentRecognizer: {"`title` is the title of the approved use case"},
	} {
		prompt, _, err := RenderAgent(name, agentVars(l, ""))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s: no %q", name, want)
			}
		}
		if name != AgentPrototyper {
			continue
		}
		// The example in the prompt is a file kickoff takes.
		_, example, _ := strings.Cut(prompt, "```json\n")
		example, _, _ = strings.Cut(example, "```")
		if _, err := parseRoutes([]byte(example)); err != nil {
			t.Errorf("the example: %v\n%s", err, example)
		}
	}
}

// Each Run is a new kickoff run with only what is on disk.
func TestALostListStaysAnErrorAfterARestart(t *testing.T) {
	for name, own := range map[string]bool{"made by the agent": false, "own, as is, then changed by the agent": true} {
		t.Run(name, func(t *testing.T) {
			o, c, out := newSessionFlow(t)
			if own {
				o.FromScratch, o.Redo, o.Yes = true, PhasePrototype, true
				o.Mockups, o.MockupsAsIs = ownMockupsFolder(t), true
				c.noRoutes, c.edit = true, func() {}
				run(t, o)
				o.FromScratch, o.Redo, o.Yes, o.Mockups, o.MockupsAsIs = false, "", false, "", false
				if len(c.runs) != 2 || !strings.Contains(c.last().Prompt, "Recognize the use cases") {
					t.Fatal("only the agent that looks for the use cases runs on mockups that are used as they are")
				}
			}
			c.noRoutes = true
			c.edit = func() {
				write(t, c.root, PrototypeDir+"/index.html", "blue")
				if err := os.Remove(o.Layout.Abs(RoutesFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Error(err)
				}
			}
			o.Feedback = "make it blue"
			if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "left no list of use cases") {
				t.Fatalf("the round: %v", err)
			}
			o.Feedback = ""

			runs, before := len(c.runs), subjects(t, c.root)
			o.Approve = true
			if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "not approved") || !strings.Contains(err.Error(), RoutesFile+" is missing") {
				t.Errorf("--approve: %v", err)
			}
			if len(c.runs) != runs || subjects(t, c.root) != before {
				t.Errorf("--approve ran the agent %d times, commits:\n%s", len(c.runs)-runs, subjects(t, c.root))
			}

			o.Approve, c.noRoutes = false, false
			out.Reset()
			run(t, o)
			if len(c.runs) != runs+1 || !strings.Contains(c.last().Prompt, "Write "+RoutesFile+" again") || !strings.Contains(out.String(), "use cases of the prototype are lost") {
				t.Errorf("the agent did not write the list again: %d runs\n%s", len(c.runs)-runs, out)
			}
			o.Approve = true
			c.edit = func() { write(t, c.root, o.Layout.DiagramFile(), useCaseDiagram) }
			run(t, o)
			if got := gitRun(t, c.root, "ls-files", PrototypeDir); !strings.Contains(got, RoutesFile) {
				t.Errorf("committed: %s", got)
			}
		})
	}
}

// The list disappears while the user reviews.
func TestAnApprovalNeedsTheListOfTheAgent(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	before := subjects(t, c.root)
	o.Reviewer = reviewFunc(func(Review) Reply {
		write(t, c.root, RoutesFile, "{")
		return Reply{Answer: AnswerApprove}
	})
	o.NoCommit = true // nothing else compares the files with what was shown
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Errorf("error %v", err)
	}
	if got := subjects(t, c.root); got != before {
		t.Errorf("commits:\n%s", got)
	}
}

func TestOwnMockupsStayTheUsersWhenTheAgentChangedNothing(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	o.FromScratch, o.Redo, o.Yes = true, PhasePrototype, true
	o.Mockups, o.MockupsAsIs = ownMockupsFolder(t), true
	run(t, o)
	o.FromScratch, o.Redo, o.Yes, o.Mockups, o.MockupsAsIs = false, "", false, "", false
	o.Feedback = "make it blue"
	o.Agents = agentFunc(func(string, map[string]string) error {
		if !mustLoadProgress(t, o.Layout).PrototypeByAgent {
			t.Error("not noted before the agent runs")
		}
		return errors.New("stopped")
	})
	if err := Run(context.Background(), o); err == nil {
		t.Fatal("the agent did not fail")
	}
	o.Feedback, o.Approve = "", true
	o.Agents = agentFunc(func(string, map[string]string) error { return nil })
	if err := Run(context.Background(), o); err != nil && strings.Contains(err.Error(), "not approved") {
		t.Errorf("own mockups can't be approved: %v", err)
	}
	if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhasePrototype)]; !ok {
		t.Errorf("not approved in %s", c.root)
	}
}

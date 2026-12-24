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

// goodRoutes fits any mockups with an index.html.
const goodRoutes = `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"index.html"}]}]}]}`

func routesOf(route string) string {
	return `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":` + route + `}]}]}`
}

func TestCheckedRoutes(t *testing.T) {
	pages := map[string]string{
		"list.html": `<!-- <b id="old"> --><ul class="a > b" ID='classes'></ul><button data-id="no" id=book>Book</button>` +
			`<script>x.innerHTML = '<a id="made">'</script><template><a id="copy"></a></template><i id="a&amp;b"></i>`,
		"sub/done.html": "<h1>Booked</h1>",
		"photo.png":     "x",
		"notes.txt":     "x",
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
		"no route": {`[]`, []string{who + "it has no route."}},
	} {
		t.Run(name, func(t *testing.T) {
			l := Layout{Root: t.TempDir()}
			for f, text := range pages {
				write(t, l.Root, MockupsDir+"/"+f, text)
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
	write(t, l.Root, MockupsDir+"/index.html", "x")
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

func TestTheMockupAgentMustLeaveTheUseCases(t *testing.T) {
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
		o.Redo, o.Feedback = PhaseMockup, ""
		run(t, o)
		if p := c.last(); p.SessionID == "" || !strings.Contains(p.Prompt, tc.want) {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestTheUseCasesAreApprovedAndCommittedWithTheMockups(t *testing.T) {
	o, c, _ := newSessionFlow(t)
	o.Agents = agentFunc(func(string, map[string]string) error { return nil })
	o.Approve = true
	run(t, o)
	if got := gitRun(t, c.root, "ls-files", MockupsDir); !strings.Contains(got, RoutesFile) {
		t.Errorf("committed: %s", got)
	}
	write(t, c.root, RoutesFile, strings.Replace(goodRoutes, "Book Class", "Cancel Class", 1))
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := Detect(o.Layout, prog); err != nil || st.Next != PhaseMockup {
		t.Errorf("a changed list keeps the approval: %+v %v", st, err)
	}
}

func TestOwnMockupsAsIsNeedNoUseCases(t *testing.T) {
	var out bytes.Buffer
	o, _, _ := newCommitFlow(t, &out, "")
	o.Interactive = false
	o.Description = DescriptionInput{Text: goodDescription}
	o.Mockups, o.MockupsAsIs = ownMockupsFolder(t), true
	run(t, o)
	if !strings.Contains(out.String(), "without a list of use cases") {
		t.Errorf("output: %s", &out)
	}
}

func TestThePromptsUseTheListOfUseCases(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, MockupsDir+"/index.html", "x")
	for name, wants := range map[string][]string{
		AgentPrototyper:    {"Also write `" + RoutesFile + "`", "each screen exists once"},
		AgentDiagramWriter: {"`" + RoutesFile + "`", "**start from it**"},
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

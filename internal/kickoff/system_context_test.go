package kickoff

import (
	"bytes"
	"context"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/spec"
)

const shopLists = "# System context\n\n## Users\n\n- **Customer**: orders books.\n- **Owner**: keeps the stock.\n\n## External systems\n\n- **Payment Provider**: charges the card.\n"

// shopList has a use case that needs the system, and one that needs none.
const shopList = "# Use cases\n\n| Use case | Area | Who | External systems | Screens |\n|---|---|---|---|---|\n| UC-001 Place Order | Orders | Customer | Payment Provider | Cart |\n| UC-002 Change Stock | Stock | Owner | None | Stock |\n"

// newContextFlow is a flow before the system context: only the description is
// approved and committed.
func newContextFlow(t *testing.T, out *bytes.Buffer, answers string) (Options, *fakeAgents, string) {
	t.Helper()
	o, fa, root := newCommitFlow(t, out, answers)
	withoutContext(t, root)
	write(t, root, ProductFile, goodDescription)
	gitRun(t, root, "add", ProductFile)
	gitRun(t, root, "commit", "-q", "-m", "description", "--", ProductFile)
	return o, fa, root
}

func fileOf(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(Layout{Root: root}.Abs(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSystemContext_IsReviewedDrawnAndCommitted(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := newContextFlow(t, &out, "the owner too\ny\n\n") // feedback, approve, stop at the prototype
	agent := fa.onRun
	fa.onRun = func(name string) {
		if name != AgentContextWriter {
			agent(name)
			return
		}
		lists := shopLists
		if len(fa.ran) == 1 {
			lists = strings.Replace(lists, "- **Owner**: keeps the stock.\n", "", 1)
		}
		write(t, root, Layout{}.ContextFile(), lists)
	}
	run(t, o)
	if got := strings.Join(fa.ran, ","); got != AgentContextWriter+","+AgentContextWriter+","+AgentPrototyper {
		t.Fatalf("agents %s\n%s", got, out.String())
	}
	if got := fileOf(t, root, Layout{}.ContextFile()); got != spec.ParseSystemContext(shopLists).Render() || !strings.Contains(got, `user2(["Owner"]) --> system`) {
		t.Errorf("not drawn from the last lists:\n%s", got)
	}
	if got := gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD"); got != "Kickoff: approve system-context\n\ndocs/use-cases/system-context.md\n"+ProgressFile {
		t.Errorf("the commit:\n%s", got)
	}
	if !strings.Contains(out.String(), "What do you think of the system context?") {
		t.Errorf("no question:\n%s", out.String())
	}
}

// The question comes before the step, its agent gets the folder, and the mockups
// are committed with it.
func TestSystemContext_ReadsTheUsersOwnMockups(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, "home.png", "img")
	var out bytes.Buffer
	o, fa, root := newContextFlow(t, &out, "")
	vars := map[string]map[string]string{}
	o.Agents = agentFunc(func(name string, v map[string]string) error {
		vars[name] = v
		return fa.Run(context.Background(), name, v)
	})
	run(t, attended(o, &out, folder+"\ny\n\n", true, false))
	if v := vars[AgentContextWriter]; v["prototype-dir"] != PrototypeDir || v["context-path"] != (Layout{}).ContextFile() || strings.Contains(v["feedback"], "can't be used") {
		t.Errorf("the agent of the system context got %v", v)
	}
	if got := gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD"); !strings.Contains(got, "approve system-context") || !strings.Contains(got, PrototypeDir+"/home.png") {
		t.Errorf("the commit:\n%s", got)
	}
	if got := strings.Join(fa.ran, ","); got != AgentContextWriter+","+AgentPrototyper {
		t.Errorf("agents %s", got)
	}
}

func TestSystemContext_IsDrawnAgainAfterAnyChange(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	draw := func(content string, want bool) string {
		t.Helper()
		write(t, l.Root, l.ContextFile(), content)
		if note, err := Redraw(l, PhaseContext); err != nil || (note != "") != want {
			t.Errorf("note %q, %v, want one: %v", note, err, want)
		}
		return fileOf(t, l.Root, l.ContextFile())
	}
	drawn := draw(shopLists, false)
	if draw(drawn, false) != drawn {
		t.Error("a drawn file changed")
	}
	if got := draw(strings.Replace(drawn, `(["Owner"])`, `(["Admin"])`, 1), true); got != drawn {
		t.Errorf("the diagram changed by hand stays:\n%s", got)
	}
	if got := draw(strings.Replace(drawn, "- **Owner**", "- **Admin**", 1), true); !strings.Contains(got, `user2(["Admin"])`) {
		t.Errorf("the changed list is not drawn:\n%s", got)
	}
	bad := strings.Replace(drawn, "## Users", "## People", 1)
	if draw(bad, false) != bad {
		t.Error("lists that can't be used must stay as they are")
	}
}

func TestSystemContext_AHandDrawnDiagramIsReplacedAndSaid(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newContextFlow(t, &out, "")
	o.Interactive = false
	run(t, o)
	file := Layout{}.ContextFile()
	drawn := fileOf(t, root, file)
	write(t, root, file, strings.Replace(drawn, "system[[", "database[(\"Orders\")]\n  system[[", 1))
	out.Reset()
	o.Approve = true
	run(t, o)
	if fileOf(t, root, file) != drawn || !strings.Contains(out.String(), "drawn again from them") {
		t.Errorf("output:\n%s\nfile:\n%s", out.String(), fileOf(t, root, file))
	}
}

func TestSystemContext_ListsThatCannotBeUsedAreNotApproved(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newContextFlow(t, &out, "")
	o.Interactive = false
	write(t, root, Layout{}.ContextFile(), "## Users\n\n- **Customer**: orders\n- **customer**: orders again\n")
	o.Approve = true
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), `"customer" is in the lists more than once`) || !strings.Contains(err.Error(), "`## External systems` is missing") {
		t.Fatalf("got %v", err)
	}
	if len(mustLoadProgress(t, o.Layout).Approvals) != 0 {
		t.Error("it was approved")
	}
	// The agent is told, together with the feedback.
	o.Approve, o.Feedback = false, "add the owner"
	var told string
	o.Agents = agentFunc(func(_ string, v map[string]string) error {
		told = v["feedback"]
		write(t, root, Layout{}.ContextFile(), shopLists)
		return nil
	})
	run(t, o)
	if !strings.Contains(told, "add the owner") || !strings.Contains(told, "more than once") {
		t.Errorf("the agent got %q", told)
	}
}

// namesFlow is at the review of ph, with the lists of the shop approved.
func namesFlow(t *testing.T, out *bytes.Buffer, ph Phase, change func(root string)) (Options, *fakeAgents) {
	t.Helper()
	o, fa, root := newContextFlow(t, out, "")
	o.Interactive = false
	write(t, root, Layout{}.ContextFile(), shopLists)
	if _, err := Redraw(o.Layout, PhaseContext); err != nil {
		t.Fatal(err)
	}
	write(t, root, PrototypeDir+"/index.html", "<!-- actor: customer, Owner --><!-- external system: Payment Provider -->")
	write(t, root, RoutesFile, strings.Replace(goodRoutes, "Member", "Customer", 1))
	write(t, root, Layout{}.DiagramFile(), shopList)
	change(root)
	phases := []Phase{PhasePrototype}
	if ph == PhasePrototype {
		phases = nil
	}
	prog := approved(t, o.Layout, phases...)
	prog.PrototypeGenerated = true
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	return o, fa
}

func TestNamesOutsideTheSystemContextBlockALaterStep(t *testing.T) {
	for name, tc := range map[string]struct {
		ph     Phase
		file   string
		text   string
		wanted []string
	}{
		"prototype's list": {PhasePrototype, RoutesFile, strings.Replace(goodRoutes, "Member", "Courier", 1), []string{`the user "Courier" (docs/prototype/use-cases.json)`}},
		"prototype's page": {PhasePrototype, PrototypeDir + "/sub/ship.html", "<!-- actor: Courier -->\n<!-- external system: ERP, Payment Provider -->", []string{`the user "Courier" (sub/ship.html)`, `the external system "ERP" (sub/ship.html)`}},
		"use case list":    {PhaseDiagram, Layout{}.DiagramFile(), strings.Replace(shopList, "| Payment Provider |", "| ERP |", 1), []string{`the external system "ERP" (UC-001 Place Order)`}},
		"use case's user":  {PhaseDiagram, Layout{}.DiagramFile(), strings.Replace(shopList, "| Owner |", "| Courier |", 1), []string{`the user "Courier" (UC-002 Change Stock)`}},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa := namesFlow(t, &out, tc.ph, func(root string) { write(t, root, tc.file, tc.text) })
			if _, err := Redraw(o.Layout, tc.ph); err != nil {
				t.Fatal(err)
			}
			before := treeOf(t, o.Layout.Root)
			o.Approve = true
			err := Run(context.Background(), o)
			if err == nil {
				t.Fatalf("approved:\n%s", out.String())
			}
			for _, want := range append(tc.wanted, "--redo system-context") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if !maps.Equal(treeOf(t, o.Layout.Root), before) || len(fa.ran) != 0 {
				t.Error("a refused approval changed files")
			}

			// On the terminal it is said before the question, and yes is refused.
			o.Approve, o.Interactive, o.Stdin = false, true, strings.NewReader("y\n\n")
			out.Reset()
			run(t, o)
			for _, want := range append(tc.wanted, "can't be approved", "Nothing is approved yet") {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
			if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(tc.ph)]; ok {
				t.Error("it was approved")
			}
		})
	}
}

func TestAnUnusedNameIsNamedAndDoesNotBlock(t *testing.T) {
	for _, ph := range []Phase{PhasePrototype, PhaseDiagram} {
		var out bytes.Buffer
		o, _ := namesFlow(t, &out, ph, func(root string) {
			write(t, root, Layout{}.ContextFile(), spec.ParseSystemContext(shopLists+"- **ERP**: has the stock.\n").Render())
		})
		run(t, o)
		if !strings.Contains(out.String(), `not used here: the external system "ERP". That does not stop the approval.`) || strings.Contains(out.String(), "Payment Provider") {
			t.Errorf("%s:\n%s", ph, out.String())
		}
		o.Approve = true
		run(t, o)
		if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(ph)]; !ok {
			t.Errorf("%s is not approved:\n%s", ph, out.String())
		}
	}
}

func TestOwnMockupsThatNameNobodyCannotBeCompared(t *testing.T) {
	var out bytes.Buffer
	o, _ := namesFlow(t, &out, PhasePrototype, func(root string) {
		for _, f := range []string{RoutesFile, PrototypeDir + "/index.html"} {
			if err := os.Remove(Layout{Root: root}.Abs(f)); err != nil {
				t.Fatal(err)
			}
		}
		write(t, root, PrototypeDir+"/home.png", "img")
	})
	check, err := CheckContext(o.Layout, PhasePrototype)
	if err != nil || !check.Unnamed || check.Blocks() != "" || len(check.Unused) != 0 {
		t.Errorf("check %+v, %v", check, err)
	}
}

// Redone, or changed by hand, the system context reopens the steps after it.
func TestAChangedSystemContextReopensTheLaterSteps(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, o *Options){
		"redo": func(t *testing.T, o *Options) { o.Redo, o.Feedback = PhaseContext, "add the owner" },
		"by hand": func(t *testing.T, o *Options) {
			write(t, o.Layout.Root, o.Layout.ContextFile(), strings.Replace(contextFile, "orders", "orders books", 1))
			o.Approve = true
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, _ := opened(t, &out)
			o.Interactive, o.Finished = false, nil
			change(t, &o)
			run(t, o)
			prog := mustLoadProgress(t, o.Layout)
			if _, ok := prog.Approvals[string(PhasePrototype)]; ok || len(prog.Approvals) > 1 {
				t.Errorf("the later approvals stay: %v", prog.Approvals)
			}
			st, err := Detect(o.Layout, prog)
			if err != nil {
				t.Fatal(err)
			}
			want, agents := PhaseContext, AgentContextWriter
			if name == "by hand" {
				want, agents = PhasePrototype, ""
			}
			if st.Next != want || strings.Join(fa.ran, ",") != agents {
				t.Errorf("at %s, agents %v", st.Next, fa.ran)
			}
		})
	}
}

func TestTheAgentsReadTheSystemContext(t *testing.T) {
	path := Layout{UseCases: "specs"}.ContextFile()
	if path != "specs/system-context.md" {
		t.Errorf("path %s", path)
	}
	for _, name := range []string{AgentContextWriter, AgentPrototyper, AgentDiagramWriter, AgentUseCaseWriter, AgentStoryWriter} {
		vars := agentVars(Layout{UseCases: "specs"}, "")
		for _, v := range []string{useCaseVar, "use-case-path", "stories-dir", "existing-use-case"} {
			vars[v] = "x"
		}
		prompt, _, err := RenderAgent(name, vars)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !strings.Contains(prompt, "`"+path+"`") {
			t.Errorf("%s does not read %s", name, path)
		}
	}
}

// contextEdit is a change of the lists by hand that has what the step misses.
func contextEdit(t *testing.T, root string) {
	write(t, root, Layout{}.ContextFile(), spec.ParseSystemContext(shopLists+"- **ERP**: has the stock.\n").Render())
}

func TestASystemContextChangedAtALaterStepIsNotApprovedWithIt(t *testing.T) {
	for _, ph := range []Phase{PhasePrototype, PhaseDiagram} {
		t.Run(string(ph), func(t *testing.T) {
			var out bytes.Buffer
			o, fa := namesFlow(t, &out, ph, func(string) {})
			root, file := o.Layout.Root, Layout{}.ContextFile()
			gitRun(t, root, "add", "docs", ProgressFile)
			gitRun(t, root, "commit", "-q", "-m", "so far", "--", "docs", ProgressFile)
			if ph == PhasePrototype {
				write(t, root, PrototypeDir+"/index.html", "<!-- external system: ERP -->")
			}
			head := gitRun(t, root, "rev-parse", "HEAD")
			o.Interactive = true
			o.Stdin = &lineReader{lines: []string{"y\n", "\n"}, before: func(i int) {
				if i == 0 {
					contextEdit(t, root)
				}
			}}
			run(t, o)
			for _, want := range []string{"Nothing is approved yet: " + file + " changed since you approved it", "approve the system context first"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
			prog := mustLoadProgress(t, o.Layout)
			if _, ok := prog.Approvals[string(ph)]; ok || gitRun(t, root, "rev-parse", "HEAD") != head {
				t.Fatalf("approved or committed: %v\n%s", prog.Approvals, out.String())
			}
			if files, err := phaseFiles(o, ph); err != nil || strings.Contains(strings.Join(files, " "), file) {
				t.Errorf("a commit of %s would have the edit: %v, %v", ph, files, err)
			}

			// The next run asks about the system context, and then goes on.
			o.Interactive, o.Approve = false, true
			run(t, o)
			if got := gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD"); !strings.HasPrefix(got, "Kickoff: approve system-context\n") || !strings.Contains(got, file) {
				t.Errorf("the commit:\n%s", got)
			}
			run(t, o)
			prog = mustLoadProgress(t, o.Layout)
			if _, ok := prog.Approvals[string(PhasePrototype)]; !ok || len(fa.ran) != 0 {
				t.Errorf("the prototype after it: %v, agents %v\n%s", prog.Approvals, fa.ran, out.String())
			}
			if st, err := Detect(o.Layout, prog); err != nil || st.Next == PhaseContext {
				t.Errorf("at the system context again: %v, %v", st.Next, err)
			}
		})
	}
}

// Approved with --no-commit, it goes with the next approval that commits.
func TestAnApprovedSystemContextIsCaughtUp(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newContextFlow(t, &out, "")
	o.Interactive, o.Approve, o.NoCommit = false, true, true
	run(t, o)
	if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhaseContext)]; !ok || strings.Contains(subjects(t, root), "system-context") {
		t.Fatalf("want it approved and not committed:\n%s", out.String())
	}
	o.NoCommit = false
	run(t, o)
	if got := gitRun(t, root, "show", "--format=%s", "--name-only", "HEAD"); !strings.HasPrefix(got, "Kickoff: approve prototype\n") || !strings.Contains(got, Layout{}.ContextFile()) {
		t.Errorf("the commit:\n%s", got)
	}
}

// An entry added at the end of the file is not in a list: it is said, and never
// lost by drawing.
func TestSystemContext_AnEntryAfterTheDiagramIsNotDropped(t *testing.T) {
	lost := func(root string) string {
		return fileOf(t, root, Layout{}.ContextFile()) + "\n- **ERP**: has the stock.\n"
	}
	refused := func(o Options, want string) {
		t.Helper()
		o.Approve = true
		if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "**ERP**: has the stock") {
			t.Errorf("approved: %v", err)
		}
		if got := fileOf(t, o.Layout.Root, Layout{}.ContextFile()); got != want || len(mustLoadProgress(t, o.Layout).Approvals) != 0 {
			t.Errorf("the file, or an approval:\n%s", got)
		}
	}
	var out bytes.Buffer
	o, fa, root := newContextFlow(t, &out, "")
	o.Interactive = false
	agent := fa.onRun
	fa.onRun = func(name string) {
		agent(name)
		write(t, root, Layout{}.ContextFile(), lost(root))
	}
	run(t, o)
	made := fileOf(t, root, Layout{}.ContextFile())
	if !strings.Contains(made, "ERP") {
		t.Fatalf("lost after the agent:\n%s", made)
	}
	refused(o, made)
	write(t, root, Layout{}.ContextFile(), contextFile)
	made = lost(root)
	write(t, root, Layout{}.ContextFile(), made)
	refused(o, made)
}

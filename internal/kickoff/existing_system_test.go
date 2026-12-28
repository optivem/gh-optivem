package kickoff

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/spec"
)

const draftFromCode = "# Page Turner\n\n## What is it, and what problem does it solve?\n\nAn online shop for books.\n\n## Who uses it, and what do they want to achieve?\n\n- **Customer**: orders books.\n- **Owner**: keeps the stock.\n"

// existingDiagram is a use-cases.md as characterize writes it.
const existingDiagram = "# Use cases\n\n| Use case | Who | Entry points |\n|---|---|---|\n| UC-001 Place Order | Customer | `/orders` |\n| UC-005 Change Stock | Owner | `/stock` |\n\n## Shop\n\n```mermaid\nflowchart LR\n  c([Customer]) --> UC-001([\"UC-001 Place Order\"])\n  o([Owner]) --> UC-005([\"UC-005 Change Stock\"])\n```\n\n" + existingSections

const existingSections = "## Use case dependencies\n\n```mermaid\nflowchart LR\n  UC-005[\"Change Stock\"]\n  UC-001[\"Place Order\"]\n  UC-005 -->|\"an order needs stock\"| UC-001\n```\n\n## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n| UC-001 | Place Order | 1 | the core |\n| UC-005 | Change Stock | 2 | feeds orders |\n"

// completedList is what the agent makes of it: the same use cases and a new one.
const completedList = "# Use cases\n\n| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Place Order | Shop | Customer | None |\n| UC-005 Change Stock | Shop | Owner | None |\n| UC-006 Cancel Order | Shop | Customer | None |\n\n" + existingSections

var existingContext = spec.SystemContext{Users: []spec.SystemContextEntry{{Name: "Customer", What: "orders"}, {Name: "Owner", What: "keeps the stock"}}}.Render()

// codeAgents are stand-in agents that write from the code, and note what they got.
type codeAgents struct {
	t    *testing.T
	root string
	ran  []string
	vars map[string]map[string]string // by agent, of its last run
	list string                       // what the agent of the diagram writes
}

func (a *codeAgents) Run(_ context.Context, name string, vars map[string]string) error {
	a.ran = append(a.ran, name)
	a.vars[name] = vars
	switch name {
	case AgentDescriber:
		write(a.t, a.root, DescriptionDraft, draftFromCode)
	case AgentContextWriter:
		write(a.t, a.root, Layout{}.ContextFile(), existingContext)
	case AgentDiagramWriter:
		write(a.t, a.root, Layout{}.DiagramFile(), a.list)
	case AgentShortWriter:
		write(a.t, a.root, shortFileOf(vars[useCaseVar]), shortOf(vars[useCaseVar], screensUnchanged+"\n"))
	case AgentUseCaseWriter:
		write(a.t, a.root, "docs/use-cases/UC-006-cancel.md", strings.ReplaceAll(narrative, "UC-001", "UC-006"))
	}
	return nil
}

func existingFlow(t *testing.T, out *bytes.Buffer, answers string) (Options, *codeAgents) {
	t.Helper()
	root := t.TempDir()
	o, _, _ := newFlowOptions(t, root, out)
	a := &codeAgents{t: t, root: root, vars: map[string]map[string]string{}, list: completedList}
	o.Agents, o.Code = a, []string{"backend", "frontend"}
	o.Interactive, o.Stdin = answers != "", strings.NewReader(answers)
	return o, a
}

// atDiagram is an existing system whose description and system context are
// approved; diagram is what use-cases.md holds, "" for none.
func atDiagram(t *testing.T, out *bytes.Buffer, diagram string) (Options, *codeAgents) {
	t.Helper()
	o, a := existingFlow(t, out, "")
	if diagram != "" {
		write(t, a.root, Layout{}.DiagramFile(), diagram)
	}
	yes := true
	o.ExistingSystem = &yes
	write(t, a.root, ProductFile, goodDescription)
	write(t, a.root, Layout{}.ContextFile(), existingContext)
	prog := &Progress{Approvals: map[string]Approval{}}
	if err := prog.Approve(o.Layout, PhaseContext, "tester", o.Now()); err != nil {
		t.Fatal(err)
	}
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	return o, a
}

func TestKickoff_AsksOnceWhatItStartsFrom(t *testing.T) {
	for name, tc := range map[string]struct {
		answers  string
		existing bool
	}{
		"new":      {"what?\nn\n", false},
		"existing": {"E\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, _ := existingFlow(t, &out, tc.answers)
			_ = Run(context.Background(), o) // the input ends at the description
			prog := mustLoadProgress(t, o.Layout)
			if prog.ExistingSystem == nil || *prog.ExistingSystem != tc.existing {
				t.Fatalf("remembered %v\n%s", prog.ExistingSystem, out.String())
			}
			if !strings.HasPrefix(out.String(), StartQuestion) {
				t.Errorf("it is not the first thing asked:\n%s", out.String())
			}
			out.Reset()
			_ = Run(context.Background(), o)
			if strings.Contains(out.String(), StartQuestion) {
				t.Errorf("asked again:\n%s", out.String())
			}
		})
	}
	t.Run("a stop records nothing", func(t *testing.T) {
		var out bytes.Buffer
		o, a := existingFlow(t, &out, "\n")
		run(t, o)
		if prog := mustLoadProgress(t, o.Layout); prog.ExistingSystem != nil || len(a.ran) != 0 || !strings.Contains(out.String(), "Stopped.") {
			t.Errorf("%v %v\n%s", prog.ExistingSystem, a.ran, out.String())
		}
	})
	t.Run("without a terminal", func(t *testing.T) {
		var out bytes.Buffer
		o, a := existingFlow(t, &out, "")
		o.Description.Text = goodDescription
		run(t, o)
		if !strings.Contains(out.String(), "taken as a new product. For an existing system, add --existing-system") || a.vars[AgentContextWriter][fromCodeVar] != "" {
			t.Errorf("vars %v\n%s", a.vars, out.String())
		}
		if prog := mustLoadProgress(t, o.Layout); prog.ExistingSystem != nil {
			t.Error("nobody answered, so nothing is remembered")
		}
	})
}

func TestExistingSystem_DescriptionIsDraftedFromTheCodeAndCompletedByTheUser(t *testing.T) {
	var out bytes.Buffer
	o, a := existingFlow(t, &out, "e\n\nPhone orders took too long.\n\nReviews.\n\n")
	run(t, o)
	want := strings.Replace(draftFromCode, "for books.\n", "for books.\n\nPhone orders took too long.\n", 1) + "\n## What is out of scope?\n\nReviews.\n"
	if got := fileOf(t, a.root, ProductFile); got != want {
		t.Errorf("the description:\n%s\n%s", got, out.String())
	}
	if got := a.vars[AgentDescriber]; !strings.Contains(got[fromCodeVar], "`backend`, `frontend`") {
		t.Errorf("the agent got %v", got)
	}
	if _, err := os.Stat(o.Layout.Abs(DescriptionDraft)); !os.IsNotExist(err) {
		t.Errorf("the draft is still there: %v", err)
	}
	if got := a.vars[AgentContextWriter][fromCodeVar]; !strings.Contains(got, "external systems from the clients") {
		t.Errorf("the system context is not drafted from the code: %q", got)
	}
}

func TestExistingSystem_TheDraftWaitsForTheUser(t *testing.T) {
	var out bytes.Buffer
	o, a := existingFlow(t, &out, "")
	yes := true
	o.ExistingSystem = &yes
	run(t, o)
	if _, there, _ := readDescription(o.Layout); there || !strings.Contains(out.String(), "--description-file "+DescriptionDraft) {
		t.Fatalf("there %v\n%s", there, out.String())
	}
	// The same draft, now with somebody to ask, who stops at first.
	o.Interactive = true
	run(t, o)
	if !strings.Contains(out.String(), "The draft is kept") {
		t.Errorf("output:\n%s", out.String())
	}
	o.Stdin = strings.NewReader("Because.\n\n\n")
	run(t, o)
	if text := fileOf(t, a.root, ProductFile); !strings.Contains(text, "Because.") || strings.Contains(text, "out of scope") {
		t.Errorf("the description:\n%s", text)
	}
	if n := strings.Count(strings.Join(a.ran, ","), AgentDescriber); n != 1 {
		t.Errorf("drafted %d times", n)
	}
}

func TestExistingSystem_ADraftThatCannotBeUsedIsMadeAgain(t *testing.T) {
	var out bytes.Buffer
	o, a := existingFlow(t, &out, "e\n")
	write(t, a.root, DescriptionDraft, "a shop")
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "it was removed") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(o.Layout.Abs(DescriptionDraft)); !os.IsNotExist(err) {
		t.Errorf("the draft is still there: %v", err)
	}
}

func TestExistingSystem_UseCasesThereAreCompletedFromTheCode(t *testing.T) {
	var out bytes.Buffer
	o, a := atDiagram(t, &out, existingDiagram)
	run(t, o)
	told := a.vars[AgentDiagramWriter]
	for _, want := range []string{"entry points", "- UC-001 Place Order (priority 1; depends on UC-005)\n", "- UC-005 Change Stock (priority 2)\n", "numbers after UC-005"} {
		if !strings.Contains(told[fromCodeVar], want) {
			t.Errorf("the agent was not told %q:\n%s", want, told[fromCodeVar])
		}
	}
	if !strings.Contains(told["feedback"], "The table has no column `Area`") {
		t.Errorf("the feedback: %s", told["feedback"])
	}
	if !strings.Contains(out.String(), "existed before kickoff, and stay as they are: UC-001 Place Order, UC-005 Change Stock\n") {
		t.Errorf("output:\n%s", out.String())
	}
	text := fileOf(t, a.root, Layout{}.DiagramFile())
	if !strings.HasSuffix(text, existingSections) || !strings.Contains(text, "UC-006([\"UC-006 Cancel Order\"])") {
		t.Errorf("the diagram:\n%s", text)
	}
	if ids, err := ExistingUseCases(o.Layout); err != nil || strings.Join(ids, ",") != "UC-001,UC-005" {
		t.Errorf("existing: %v, %v", ids, err)
	}
	// It is there now, so the agent doesn't run again, and it is approved as ever.
	o.Approve = true
	run(t, o)
	prog := mustLoadProgress(t, o.Layout)
	if _, ok := prog.Approvals[string(PhaseDiagram)]; !ok || len(a.ran) != 1 {
		t.Errorf("approved %v, ran %v\n%s", ok, a.ran, out.String())
	}
}

func TestExistingSystem_ARunThatChangesOrDropsAUseCaseIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, want string }{
		"dropped":            {"| UC-005 Change Stock | Shop | Owner | None |\n", "", "UC-005 Change Stock was there before kickoff, and is missing"},
		"renamed":            {"UC-001 Place Order | Shop", "UC-001 Buy Books | Shop", `its title "Place Order" is now "Buy Books"`},
		"other priority":     {"Place Order | 1 |", "Place Order | 3 |", "UC-001 Place Order was there before kickoff, and has to stay as it is: its priority 1 is now 3"},
		"dropped dependency": {"  UC-005 -->|\"an order needs stock\"| UC-001\n", "", "its dependency on UC-005 is gone"},
		"new in between":     {"UC-006 Cancel Order", "UC-003 Cancel Order", "UC-003 Cancel Order is new, so its number has to come after UC-005"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, a := atDiagram(t, &out, existingDiagram)
			a.list = strings.Replace(completedList, tc.from, tc.to, 1)
			if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v", err)
			}
			if got := fileOf(t, a.root, Layout{}.DiagramFile()); got != existingDiagram {
				t.Errorf("the file was not put back:\n%s", got)
			}
			// The next run has it made again.
			a.list = completedList
			run(t, o)
			if len(a.ran) != 2 {
				t.Errorf("ran %v", a.ran)
			}
			// Nor is such a change by hand approved.
			file := Layout{}.DiagramFile()
			write(t, a.root, file, strings.Replace(fileOf(t, a.root, file), tc.from, tc.to, 1))
			o.Approve = true
			if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("a change by hand: %v", err)
			}
		})
	}
}

// A use case that is only written, without a diagram, counts too.
func TestExistingSystem_WrittenUseCasesAreKeptToo(t *testing.T) {
	var out bytes.Buffer
	o, a := atDiagram(t, &out, "")
	write(t, a.root, "docs/use-cases/UC-001-book.md", narrative)
	a.list = strings.Replace(completedList, existingSections, "", 1) // has Place Order
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "UC-001 Book Class") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(o.Layout.Abs(Layout{}.DiagramFile())); !os.IsNotExist(err) {
		t.Errorf("the refused file is still there: %v", err)
	}
}

func TestExistingSystem_NarrativesAreDraftedFromTheCode(t *testing.T) {
	for name, existing := range map[string]bool{"existing system": true, "new product": false} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, a := atDiagram(t, &out, "")
			o.ExistingSystem = &existing
			o.Approve = true
			run(t, o)
			o.ExistingSystem, o.Approve, o.Interactive, o.Stdin = nil, false, true, strings.NewReader("y\ny\n")
			if err := RunNarrative(context.Background(), o, "UC-006"); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			for agent, want := range map[string]string{AgentShortWriter: "screens: unchanged", AgentUseCaseWriter: "rules, limits, defaults"} {
				if got := a.vars[agent][fromCodeVar]; strings.Contains(got, want) != existing || strings.Contains(got, "`backend`") != existing {
					t.Errorf("%s got %q", agent, got)
				}
			}
			if slices.Contains(a.ran, AgentPrototyper) {
				t.Errorf("no screen changes, so no mockup: %v", a.ran)
			}
		})
	}
}

// The start-over keeps the answer and the use cases.
func TestExistingSystem_IsRememberedAfterANewPrototype(t *testing.T) {
	yes := true
	was := &Progress{Approvals: map[string]Approval{}, ExistingSystem: &yes, UseCasesToDraft: true, ExistingUseCases: map[string]spec.ExistingUseCase{"UC-001": {Title: "Place Order"}}}
	next, err := was.withNewPrototype(Layout{Root: t.TempDir()}, false)
	if err != nil || !next.existing() || !next.UseCasesToDraft || len(next.ExistingUseCases) != 1 {
		t.Errorf("%+v, %v", next, err)
	}
}

func TestExistingSystem_ADeletedDiagramIsWrittenWithItsSections(t *testing.T) {
	var out bytes.Buffer
	o, _ := atDiagram(t, &out, existingDiagram)
	prog := mustLoadProgress(t, o.Layout)
	if err := recordStart(o, prog, true); err != nil {
		t.Fatal(err)
	}
	if note, err := prog.existingNote(o.Layout); err != nil || strings.Contains(note, "The file was deleted") {
		t.Errorf("%q, %v", note, err)
	}
	if err := os.Remove(o.Layout.Abs(o.Layout.DiagramFile())); err != nil {
		t.Fatal(err)
	}
	if note, err := prog.existingNote(o.Layout); err != nil || !strings.Contains(note, "The file was deleted") {
		t.Errorf("%q, %v", note, err)
	}
}

func TestDescriptionDrafter_LeavesOutWhatTheCodeCannotTell(t *testing.T) {
	prompt, _, err := RenderAgent(AgentDescriber, agentVars(Layout{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"`" + DescriptionDraft + "`", "Leave out why it exists", "## " + questionWhat, "## " + questionUsers} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

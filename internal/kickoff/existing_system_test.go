package kickoff

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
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
	o.ExistingSystem, o.Agents = nil, a
	for _, name := range []string{"backend", "frontend"} {
		o.Code = append(o.Code, CodeFolder{Tier: "system." + name, Repo: "acme/shop", Clone: root, Path: name})
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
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
		if !strings.Contains(out.String(), "taken as a new product. For an existing system, run `gh optivem kickoff --existing-system`") || a.vars[AgentContextWriter][fromCodeVar] != "" {
			t.Errorf("vars %v\n%s", a.vars, out.String())
		}
		if prog := mustLoadProgress(t, o.Layout); prog.ExistingSystem == nil || *prog.ExistingSystem {
			t.Error("it is not remembered")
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
	if got := a.vars[AgentDescriber]; !strings.Contains(got[fromCodeVar], "- `system.backend`: `backend`, in the repo acme/shop\n- `system.frontend`: `frontend`, in the repo acme/shop\n") {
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
			for _, want := range []string{"## Suspicious behaviour", "## External System Contract Criteria", "External System: ERP"} {
				if got := a.vars[AgentUseCaseWriter][fromCodeVar]; strings.Contains(got, want) != existing {
					t.Errorf("the final narrative's agent: %q asked for = %v, want %v", want, !existing, existing)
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

// The code of a multi-repo project is in other repos beside this one.
func TestExistingSystem_CodeInAnotherRepo(t *testing.T) {
	var out bytes.Buffer
	o, a := existingFlow(t, &out, "")
	yes := true
	clone := filepath.Join(t.TempDir(), "shop-backend")
	o.ExistingSystem, o.Code = &yes, []CodeFolder{{Tier: "system.backend", Repo: "acme/shop-backend", Clone: clone, Path: "src"}}
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), filepath.ToSlash(clone)+"/src") || !strings.Contains(err.Error(), "`gh repo clone acme/shop-backend") || len(a.ran) != 0 {
		t.Fatalf("got %v, ran %v", err, a.ran)
	}
	if err := os.MkdirAll(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "correct `system.backend` in gh-optivem.yaml") || strings.Contains(err.Error(), "gh repo clone") {
		t.Fatalf("got %v", err)
	}
	write(t, clone, "src/main.go", "package main")

	// The agent can read it, and a change there is refused.
	claude := &readingClaude{t: t, layout: o.Layout}
	o.Agents = AgentRunner{Layout: o.Layout, Claude: claude, Stdout: &out, Stderr: &out, Snapshot: func(root string) (map[string]string, error) {
		if root == clone {
			return map[string]string{"src/main.go": claude.state}, nil
		}
		return map[string]string{}, nil
	}}
	run(t, o)
	if !slices.Equal(claude.opts.ReadDirs, []string{clone}) || !strings.Contains(claude.opts.Prompt, "- `system.backend`: `"+filepath.ToSlash(clone)+"/src`, in the repo acme/shop-backend\n") {
		t.Errorf("read %v\n%s", claude.opts.ReadDirs, claude.opts.Prompt)
	}
	if err := os.Remove(o.Layout.Abs(DescriptionDraft)); err != nil {
		t.Fatal(err)
	}
	claude.changes = true
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "shop-backend/src/main.go") {
		t.Errorf("a change in the other repo: %v", err)
	}
}

// readingClaude stands in for the claude CLI that drafts the description.
type readingClaude struct {
	t       *testing.T
	layout  Layout
	opts    clauderun.RunOpts
	state   string // of the file in the other repo
	changes bool
}

func (c *readingClaude) Run(_ context.Context, opts clauderun.RunOpts) (clauderun.RunResult, error) {
	c.opts = opts
	write(c.t, c.layout.Root, DescriptionDraft, draftFromCode)
	if c.changes {
		c.state = "changed"
	}
	return clauderun.RunResult{}, nil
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

// A description from before the question does not answer it.
func TestKickoff_AsksAlsoWhenTheDescriptionIsThere(t *testing.T) {
	var out bytes.Buffer
	o, a := existingFlow(t, &out, "e\n")
	write(t, a.root, ProductFile, goodDescription)
	write(t, a.root, Layout{}.DiagramFile(), existingDiagram)
	_ = Run(context.Background(), o)
	prog := mustLoadProgress(t, o.Layout)
	if !prog.existing() || len(prog.ExistingUseCases) != 2 {
		t.Errorf("%+v\n%s", prog, out.String())
	}
}

func TestKickoff_NobodyToAsk(t *testing.T) {
	for name, file := range map[string]string{
		"the list":       Layout{}.DiagramFile(),
		"a written one":  "docs/use-cases/UC-001-book.md",
		"an unread form": Layout{}.DiagramFile(),
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, a := existingFlow(t, &out, "")
			o.ExistingSystem = nil
			write(t, a.root, ProductFile, goodDescription)
			write(t, a.root, file, map[string]string{"the list": existingDiagram, "a written one": narrative, "an unread form": "See UC-004.\n"}[name])
			err := Run(context.Background(), o)
			if err == nil || !strings.Contains(err.Error(), "`--existing-system`") || !strings.Contains(err.Error(), "`--existing-system=false`") || len(a.ran) != 0 {
				t.Errorf("got %v, ran %v\n%s", err, a.ran, out.String())
			}
			if prog := mustLoadProgress(t, o.Layout); prog.ExistingSystem != nil {
				t.Error("an answer was recorded")
			}
		})
	}
	t.Run("nothing there", func(t *testing.T) {
		var out bytes.Buffer
		o, a := existingFlow(t, &out, "")
		o.ExistingSystem = nil
		write(t, a.root, ProductFile, goodDescription)
		run(t, o)
		if prog := mustLoadProgress(t, o.Layout); prog.ExistingSystem == nil || *prog.ExistingSystem || !strings.Contains(out.String(), "taken as a new product") {
			t.Errorf("%v\n%s", prog.ExistingSystem, out.String())
		}
	})
}

// Every use case the file names is kept, whatever form it has, or kickoff stops.
func TestExistingSystem_EveryUseCaseOfTheFileIsRecorded(t *testing.T) {
	text := "# Use cases\n\n## Orders\n\n| Use case | Actor |\n|---|---|\n| [UC-001 Place Order (express)](UC-001.md) | Customer |\n| **UC-002** Cancel Order | Customer |\n\n## Stock\n\n- **UC-003: Change Stock**\n1. UC-004 - Count Stock\n\n### UC-005 Order From Supplier\n\nOnce a week.\n"
	var out bytes.Buffer
	o, a := atDiagram(t, &out, text)
	a.list = "nothing usable"
	_ = Run(context.Background(), o)
	var got []string
	prog := mustLoadProgress(t, o.Layout)
	for _, id := range prog.existingIDs() {
		got = append(got, id+" "+prog.ExistingUseCases[id].Title)
	}
	if want := "UC-001 Place Order (express)|UC-002 Cancel Order|UC-003 Change Stock|UC-004 Count Stock|UC-005 Order From Supplier"; strings.Join(got, "|") != want {
		t.Errorf("recorded %q\n%s", got, out.String())
	}

	out.Reset()
	o, a = atDiagram(t, &out, text+"\nUC-007 comes later. See also UC-008.\n")
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "UC-007, UC-008") || !strings.Contains(err.Error(), "`- UC-007 Place Order`") || len(a.ran) != 0 {
		t.Errorf("got %v, ran %v", err, a.ran)
	}
	if prog := mustLoadProgress(t, o.Layout); prog.ExistingSystem != nil {
		t.Error("the answer was recorded without its use cases")
	}
}

const columnsDiagram = "# Use cases\n\n| Use case | Who | Priority | Depends on | Entry points |\n|---|---|---|---|---|\n| UC-001 Place Order | Customer | High | UC-005 | `/orders` |\n| UC-005 Change Stock | Owner | 2 | the warehouse | `/stock` |\n\nEvery screen is in German.\n\n## Glossary\n\n- Stock: books on the shelf.\n"

func TestExistingSystem_PrioritiesAndDependenciesOfTheTable(t *testing.T) {
	var out bytes.Buffer
	o, a := atDiagram(t, &out, columnsDiagram)
	a.list = strings.Replace(completedList, existingSections, "", 1) // it dropped them
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "its priority High is gone") || !strings.Contains(err.Error(), "its dependency on UC-005 is gone") {
		t.Fatalf("got %v", err)
	}
	if told := a.vars[AgentDiagramWriter][fromCodeVar]; !strings.Contains(told, "(priority High; depends on UC-005)") || !strings.Contains(told, "| Use case | Title | Priority | Why |") || !strings.Contains(told, "UC-001 -->|\"why\"| UC-002") {
		t.Errorf("the agent was not told where they go:\n%s", told)
	}
	a.list = strings.Replace(completedList, "Place Order | 1 |", "Place Order | High |", 1)
	run(t, o)
	for _, want := range []string{`"the warehouse"`, `"Entry points"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("not said before the approval: %s\n%s", want, out.String())
		}
	}
	text := fileOf(t, a.root, Layout{}.DiagramFile())
	for _, want := range []string{"\nEvery screen is in German.\n", "\n## Glossary\n\n- Stock: books on the shelf.\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q was dropped:\n%s", want, text)
		}
	}
	// It stays through the next round, and can be approved.
	o.Feedback = "again"
	run(t, o)
	if now := fileOf(t, a.root, Layout{}.DiagramFile()); now != text {
		t.Errorf("another round changed it:\n%s", now)
	}
	o.Feedback, o.Approve = "", true
	run(t, o)
	if prog := mustLoadProgress(t, o.Layout); prog.Approvals[string(PhaseDiagram)].By == "" {
		t.Errorf("not approved\n%s", out.String())
	}
}

// refusedFile is the file kickoff put a refused list in.
func refusedFile(t *testing.T, l Layout, said string) string {
	t.Helper()
	files, err := filepath.Glob(l.Abs(".gh-optivem/kickoff/use-cases-refused-*.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("refused files: %v, %v", files, err)
	}
	if !strings.Contains(said, filepath.Base(files[0])) {
		t.Errorf("%s is not named in %s", files[0], said)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestExistingSystem_AFailedRunLosesNoUseCase(t *testing.T) {
	const half = "# Use cases\n\n| Use case |\n|---|\n| UC-001 Place Order |\n"
	var out bytes.Buffer
	o, a := atDiagram(t, &out, existingDiagram)
	a.list = half
	next := o.Agents
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		return errors.Join(next.Run(context.Background(), name, vars), errors.New("the limit was reached"))
	})
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "the limit was reached") || !strings.Contains(err.Error(), "UC-005 Change Stock was there before kickoff, and is missing") {
		t.Fatalf("got %v", err)
	}
	if got := fileOf(t, a.root, Layout{}.DiagramFile()); got != existingDiagram {
		t.Errorf("the file was not put back:\n%s", got)
	}
	if got := refusedFile(t, o.Layout, err.Error()); got != half {
		t.Errorf("kept aside: %s", got)
	}
}

// A later round leaves the other text of the file to kickoff, which puts it back
// only after a run that went well.
func TestExistingSystem_AFailedLaterRunLosesNoOtherText(t *testing.T) {
	var out bytes.Buffer
	o, a := atDiagram(t, &out, existingDiagram+"\n## Release notes\n\nOnly in German.\n")
	run(t, o)
	done := fileOf(t, a.root, Layout{}.DiagramFile())
	if !strings.Contains(done, "Only in German.") {
		t.Fatalf("the first round lost it:\n%s", done)
	}
	next := o.Agents
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		return errors.Join(next.Run(context.Background(), name, vars), errors.New("the limit was reached"))
	})
	o.Feedback = "shorter"
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "the limit was reached") || !strings.Contains(err.Error(), "is as it was before") {
		t.Fatalf("got %v", err)
	} else if refusedFile(t, o.Layout, err.Error()) == "" {
		t.Error("nothing was kept aside")
	}
	if got := fileOf(t, a.root, Layout{}.DiagramFile()); got != done {
		t.Errorf("the file was not put back:\n%s", got)
	}
}

// killed is what the next start finds after a run that was cut off.
func TestExistingSystem_ACutOffRunLosesNoUseCase(t *testing.T) {
	var out bytes.Buffer
	o, a := atDiagram(t, &out, existingDiagram)
	next := o.Agents
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		write(t, a.root, Layout{}.DiagramFile(), "half")
		panic("cut off")
	})
	func() {
		defer func() { _ = recover() }()
		_ = Run(context.Background(), o)
	}()
	if got := fileOf(t, a.root, Layout{}.DiagramFile()); got != "half" {
		t.Fatalf("the test did not cut it off: %s", got)
	}
	o.Agents = agentFunc(func(name string, vars map[string]string) error {
		if got := fileOf(t, a.root, Layout{}.DiagramFile()); got != existingDiagram {
			t.Errorf("not put back at the next start:\n%s", got)
		}
		return next.Run(context.Background(), name, vars)
	})
	run(t, o)
	if got := refusedFile(t, o.Layout, out.String()); got != "half" || len(a.ran) != 1 {
		t.Errorf("kept aside: %s, ran %v", got, a.ran)
	}
}

// The old diagram below the table does not hide a row that is gone, and a title
// is compared with its brackets.
func TestExistingSystem_ATitleIsComparedInFull(t *testing.T) {
	const drawn = "# Use cases\n\n```mermaid\nflowchart LR\n  c([Customer]) --> UC-001([\"UC-001 Place Order (by <phone>)\"])\n  c --> UC-002([\"UC-002 Pay [Card]\"])\n```\n"
	list := "# Use cases\n\n| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Place Order | Shop | Customer | None |\n| UC-002 Pay [Card] | Shop | Customer | None |\n"
	var out bytes.Buffer
	o, a := atDiagram(t, &out, drawn)
	a.list = list
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), `its title "Place Order (by <phone>)" is now "Place Order"`) {
		t.Fatalf("got %v", err)
	}
	if told := a.vars[AgentDiagramWriter][fromCodeVar]; !strings.Contains(told, "- UC-001 Place Order (by phone)\n") {
		t.Errorf("the title to write:\n%s", told)
	}
	a.list = strings.Replace(list, "Place Order", "Place Order (by phone)", 1)
	run(t, o)

	// A later round drops a row, and leaves the diagram of kickoff below it.
	text := fileOf(t, a.root, Layout{}.DiagramFile())
	a.list = strings.Replace(text, "| UC-002 Pay [Card] | Shop | Customer | None |\n", "", 1)
	o.Feedback = "shorter"
	if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "UC-002 Pay [Card] was there before kickoff, and is missing") {
		t.Fatalf("got %v", err)
	}
}

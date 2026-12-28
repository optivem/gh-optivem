package kickoff

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
)

// The use cases come before the screens, and the full prototype is a choice.

func TestTheStepsAreInOrder(t *testing.T) {
	if want := []Phase{PhaseDescription, PhaseContext, PhaseDiagram, PhasePrototype}; !slices.Equal(Phases, want) {
		t.Errorf("steps %v", Phases)
	}
}

func TestTheUserChoosesTheFullPrototypeAfterTheDiagram(t *testing.T) {
	for name, yes := range map[string]bool{"yes": true, "no": false} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newContextFlow(t, &out, "")
			var asked []string
			o = attended(o, &out, "y\ny\ny\n")
			o.Confirm = func(prompt string) (bool, error) {
				asked = append(asked, prompt)
				if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhaseDiagram)]; !ok {
					t.Error("asked before the diagram is approved")
				}
				return yes && prompt == FullPrototypeQuestion, nil // no mockups of their own
			}
			run(t, o)
			agents, last, state := []string{AgentContextWriter, AgentDiagramWriter}, "Kickoff: leave out the full prototype", "[-] prototype (left out)\n"
			if yes {
				agents, last, state = append(agents, AgentPrototyper), "Kickoff: approve prototype", "[x] prototype\n"
			}
			if !slices.Equal(fa.ran, agents) || asked[0] != FullPrototypeQuestion || !yes && len(asked) != 1 {
				t.Errorf("agents %v, asked %q", fa.ran, asked)
			}
			if got := subjects(t, root); !strings.HasSuffix(got, "\nKickoff: approve system-context\nKickoff: approve use-case-diagram\n"+last) {
				t.Errorf("commits:\n%s", got)
			}
			st, err := Detect(o.Layout, mustLoadProgress(t, o.Layout))
			if err != nil || st.Next != "" || !strings.HasSuffix(st.Describe(), "[x] use-case-diagram\n"+state) {
				t.Errorf("status (%v):\n%s", err, st.Describe())
			}
			if !strings.Contains(out.String(), "Kickoff is done.") || strings.Contains(out.String(), "Commit these files yourself") {
				t.Errorf("not complete:\n%s", out.String())
			}
			// The next run asks nothing again.
			before := len(asked)
			run(t, o)
			if len(asked) != before || len(fa.ran) != len(agents) {
				t.Errorf("asked again %q, agents %v", asked, fa.ran)
			}
		})
	}
}

// leftOut is a finished kickoff without a full prototype.
func leftOut(t *testing.T, out *bytes.Buffer) (Options, *fakeAgents, string) {
	t.Helper()
	o, fa, root := newContextFlow(t, out, "")
	run(t, attended(o, out, "y\ny\n", false))
	fa.ran = nil
	out.Reset()
	return o, fa, root
}

func TestALeftOutPrototypeIsAddedLater(t *testing.T) {
	var out bytes.Buffer
	o, fa, root := leftOut(t, &out)
	o.Redo = PhasePrototype
	run(t, attended(o, &out, "y\n", false))
	if got := strings.Join(fa.ran, ","); got != AgentPrototyper || !strings.HasSuffix(subjects(t, root), "\nKickoff: approve prototype") {
		t.Errorf("agents %s\n%s", got, out.String())
	}
}

func TestTheChoiceIsAskedAgainForOtherUseCases(t *testing.T) {
	var out bytes.Buffer
	o, fa, _ := leftOut(t, &out)
	o.Redo = PhaseDiagram
	run(t, attended(o, &out, "y\n", false))
	if got := strings.Join(fa.ran, ","); got != AgentDiagramWriter || !strings.Contains(out.String(), FullPrototypeQuestion) {
		t.Errorf("agents %s\n%s", got, out.String())
	}
}

// Reopening a step reopens the ones that depend on it, and keeps the ones before
// it. What the later steps made stays as it is.
func TestReopeningEachStep(t *testing.T) {
	for ph, want := range map[Phase][]Phase{
		PhaseDescription: {},
		PhaseContext:     {},
		PhaseDiagram:     {PhaseContext},
		PhasePrototype:   {PhaseContext, PhaseDiagram},
	} {
		t.Run(string(ph), func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := opened(t, &out, Reply{Answer: AnswerReopen, Phase: ph, Feedback: goodDescription + " And gift cards."})
			o.Stdin = strings.NewReader("\n")
			run(t, o)
			var agents, left []string
			if ph != PhaseDescription {
				agents = []string{agentFor(ph)}
			}
			prog := mustLoadProgress(t, o.Layout)
			for _, p := range approvalPhases {
				if _, ok := prog.Approvals[string(p)]; ok {
					left = append(left, string(p))
				}
			}
			if !slices.Equal(fa.ran, agents) || strings.Join(left, ", ") != joinPhases(want) {
				t.Errorf("agents %v, still approved %v", fa.ran, left)
			}
			if st, err := Detect(o.Layout, prog); err != nil || st.Next != ph {
				t.Errorf("at %q, %v", st.Next, err)
			}
			if treeOf(t, root)[PrototypeDir+"/index.html"] != "proto" {
				t.Error("the prototype did not stay")
			}
			// Approving goes through the steps in order, and runs no other agent.
			run(t, func() Options {
				o.Finished, o.Stdin = nil, strings.NewReader("y\ny\ny\ny\n")
				return o
			}())
			if st, err := Detect(o.Layout, mustLoadProgress(t, o.Layout)); err != nil || st.Next != "" || !slices.Equal(fa.ran, agents) {
				t.Errorf("then at %q, %v, agents %v\n%s", st.Next, err, fa.ran, out.String())
			}
		})
	}
}

func TestTheTicketSaysThatThePrototypeIsLeftOut(t *testing.T) {
	var out bytes.Buffer
	o, _, _ := newContextFlow(t, &out, "")
	f := &fakeTickets{}
	o = attended(o, &out, "y\ny\n", false)
	o.Ticket = &ProgressTicket{Tracker: f}
	if err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := f.tickets[0]; got.Open || !strings.Contains(got.Body, "- [x] Use case diagram: done\n- Full prototype: optional, left out\n") {
		t.Errorf("open %v:\n%s", got.Open, got.Body)
	}
}

// With nobody to ask about the full prototype, a finished kickoff stays finished.
func TestAFinishedKickoffWithNobodyToAskLeavesItsTicketAlone(t *testing.T) {
	var out bytes.Buffer
	o, _, _ := newContextFlow(t, &out, "")
	f := &fakeTickets{}
	o.Approve = true
	run(t, nextRun(o, f, "")) // the system context
	run(t, nextRun(o, f, "")) // the use case diagram
	o.Approve, f.history = false, nil
	for range 2 {
		out.Reset()
		run(t, nextRun(o, f, ""))
		wantHistory(t, f)
		if !strings.Contains(out.String(), "Kickoff is done.") {
			t.Errorf("not complete:\n%s", out.String())
		}
	}
}

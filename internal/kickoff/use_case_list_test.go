package kickoff

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The agent writes only the list; the diagrams of the areas are drawn, and drawn
// again after each round.
func TestUseCaseDiagram_IsDrawnFromTheListOfTheAgent(t *testing.T) {
	var out bytes.Buffer
	o, fa := namesFlow(t, &out, PhaseDiagram, func(root string) {
		if err := os.Remove(Layout{Root: root}.Abs(Layout{}.DiagramFile())); err != nil {
			t.Fatal(err)
		}
	})
	root := o.Layout.Root
	fa.onRun = func(string) {
		list := shopList
		if len(fa.ran) == 2 {
			list = strings.Replace(list, "| Owner | None |", "| Owner | Payment Provider |", 1)
		}
		write(t, root, Layout{}.DiagramFile(), list)
	}
	run(t, o)
	first := fileOf(t, root, Layout{}.DiagramFile())
	if !strings.HasPrefix(first, shopList) || strings.Contains(first, "UC-002 --> ") || !strings.Contains(first, "## Stock\n\n```mermaid") {
		t.Fatalf("after the first run:\n%s", first)
	}
	o.Feedback = "the stock is paid too"
	out.Reset()
	run(t, o)
	if second := fileOf(t, root, Layout{}.DiagramFile()); !strings.Contains(second, "UC-002 --> actor2") || strings.Join(fa.ran, ",") != AgentDiagramWriter+","+AgentDiagramWriter {
		t.Errorf("after the feedback:\n%s\nagents %v", second, fa.ran)
	}
	if strings.Contains(out.String(), "drawn again") {
		t.Errorf("only a change by hand is said:\n%s", out.String())
	}
}

func TestUseCaseDiagram_AChangeByHandIsReplacedAndSaid(t *testing.T) {
	var out bytes.Buffer
	o, _ := namesFlow(t, &out, PhaseDiagram, func(string) {})
	run(t, o)
	root, file := o.Layout.Root, Layout{}.DiagramFile()
	drawn := fileOf(t, root, file)
	write(t, root, file, strings.Replace(drawn, "actor1 --> UC-001", "actor2 --> UC-001", 1)+"\n## Notes\n\nmine\n")
	out.Reset()
	o.Approve = true
	run(t, o)
	if fileOf(t, root, file) != drawn || !strings.Contains(out.String(), "the diagrams were drawn again from the list") {
		t.Errorf("output:\n%s\nfile:\n%s", out.String(), fileOf(t, root, file))
	}
	if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhaseDiagram)]; !ok {
		t.Error("it is not approved")
	}

	// A list changed by hand is drawn as well.
	write(t, root, file, strings.Replace(drawn, "Change Stock", "Update Stock", 1))
	if note, err := Redraw(o.Layout, PhaseDiagram); err != nil || note == "" || strings.Count(fileOf(t, root, file), "UC-002 Update Stock") != 2 {
		t.Errorf("note %q, %v:\n%s", note, err, fileOf(t, root, file))
	}
}

func TestUseCaseDiagram_AListThatCannotBeUsedIsNotApproved(t *testing.T) {
	var out bytes.Buffer
	bad := strings.Replace(shopList, "| UC-002 Change Stock | Stock |", "| UC-001 Change Stock | |", 1)
	o, _ := namesFlow(t, &out, PhaseDiagram, func(root string) { write(t, root, Layout{}.DiagramFile(), bad) })
	o.Approve = true
	err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "UC-001 is in the table more than once") || !strings.Contains(err.Error(), "UC-001 has no area") {
		t.Fatalf("got %v", err)
	}
	if fileOf(t, o.Layout.Root, Layout{}.DiagramFile()) != bad {
		t.Error("the file must stay as it is")
	}
	// The agent is told.
	o.Approve, o.Feedback = false, "shorter titles"
	var told string
	o.Agents = agentFunc(func(_ string, v map[string]string) error {
		told = v["feedback"]
		write(t, o.Layout.Root, Layout{}.DiagramFile(), shopList)
		return nil
	})
	run(t, o)
	if !strings.Contains(told, "shorter titles") || !strings.Contains(told, "UC-001 has no area") {
		t.Errorf("the agent got %q", told)
	}
}

// The characterize flow still has its agent draw the diagrams.
func TestOnlyTheKickoffAgentWritesAList(t *testing.T) {
	kickoffPrompt, _, err := RenderAgent(AgentDiagramWriter, agentVars(Layout{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := os.ReadFile(filepath.FromSlash("../atdd/assets/runtime/agents/atdd/legacy-use-case-diagram-writer.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| Use case | Area | Who | External systems | Screens |", "Do NOT draw a diagram", "by their title", "`index.html` and `screens.html` are not part of the product, so leave them out"} {
		if !strings.Contains(kickoffPrompt, want) {
			t.Errorf("the kickoff prompt lacks %q", want)
		}
	}
	for _, want := range []string{"| Use case | Who |", "one `## <Area>` heading per area", "in exactly one area", "`## External systems`", "not per area", "mermaid"} {
		if !strings.Contains(string(legacy), want) {
			t.Errorf("the characterize prompt lacks %q", want)
		}
	}
}

// A row or a column kickoff can't put into the list is said, and never dropped
// by drawing: neither after the agent's run nor after a change by hand.
func TestUseCaseDiagram_NothingOfTheListIsDropped(t *testing.T) {
	for name, tc := range map[string]struct{ list, want string }{
		"row after a blank line": {strings.Replace(shopList, "| UC-002", "\n| UC-002", 1), "| UC-002 Change Stock | Stock | Owner | None | Stock |"},
		"unknown column":         {"| Use case | Area | Who | External systems | Screens | Priority |\n|---|---|---|---|---|---|\n| UC-001 Place Order | Orders | Customer | Payment Provider | Cart | 1 |\n", "Priority"},
	} {
		for _, byAgent := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, agent %v", name, byAgent), func(t *testing.T) {
				var out bytes.Buffer
				o, fa := namesFlow(t, &out, PhaseDiagram, func(string) {})
				file := Layout{}.DiagramFile()
				run(t, o) // drawn, not approved
				if byAgent {
					fa.onRun = func(string) { write(t, o.Layout.Root, file, tc.list) }
					o.Feedback = "again"
					run(t, o)
					o.Feedback = ""
				} else {
					write(t, o.Layout.Root, file, tc.list)
				}
				o.Approve = true
				if err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("approved: %v", err)
				}
				if got := fileOf(t, o.Layout.Root, file); got != tc.list {
					t.Errorf("the file changed:\n%s", got)
				}
				if _, ok := mustLoadProgress(t, o.Layout).Approvals[string(PhaseDiagram)]; ok {
					t.Error("it is approved")
				}
			})
		}
	}
}

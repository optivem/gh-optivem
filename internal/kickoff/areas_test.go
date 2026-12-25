package kickoff

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const areasDiagram = "| Use case | Who | Screens |\n|---|---|---|\n| UC-001 Book Class | Member | Classes |\n\n" +
	"## Booking\n\n```mermaid\nflowchart LR\n  a([UC-001 Book Class])\n```\n\n## Planning\n\n```mermaid\nflowchart LR\n  a([UC-004 Plan Class])\n```\n\n" +
	"## Use case dependencies\n\n```mermaid\nflowchart LR\n  UC-009[\"Only here\"]\n```\n"

func TestKickoffReadsTheUseCasesOfAllAreas(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	write(t, l.Root, l.DiagramFile(), areasDiagram)
	ids, err := diagramUseCases(l)
	if err != nil || strings.Join(ids, " ") != "UC-001 UC-004" {
		t.Errorf("use cases %v, %v", ids, err)
	}
	write(t, l.Root, "docs/use-cases/UC-001-book.md", narrative)
	if next, err := NextStep(l, &Progress{}); err != nil || next.Command != "gh optivem use-case UC-004" {
		t.Errorf("next %+v, %v", next, err)
	}
}

func TestTheReviewNamesUseCasesInNoAreaOrInTwo(t *testing.T) {
	l := Layout{Root: t.TempDir()}
	say := func(diagram string) string {
		var out bytes.Buffer
		write(t, l.Root, l.DiagramFile(), diagram)
		if err := sayWrittenUseCases(Options{Layout: l, Stdout: &out}, PhaseDiagram); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := say(areasDiagram); got != "" {
		t.Errorf("a good diagram: %q", got)
	}
	bad := strings.Replace(areasDiagram, "UC-004 Plan Class", "UC-001 Book Class", 1) + "\n## Notes\n"
	bad = strings.Replace(bad, "| UC-001 Book Class |", "| UC-002 Cancel Class | Member | Classes |\n| UC-001 Book Class |", 1)
	if got := say(bad); !strings.Contains(got, "UC-001 is in more than one area: Booking, Planning") || !strings.Contains(got, "UC-002 is in no area") {
		t.Errorf("a bad diagram: %q", got)
	}
}

func TestBothDiagramAgentsWriteAreas(t *testing.T) {
	kickoffPrompt, _, err := RenderAgent(AgentDiagramWriter, agentVars(Layout{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := os.ReadFile(filepath.FromSlash("../atdd/assets/runtime/agents/atdd/legacy-use-case-diagram-writer.md"))
	if err != nil {
		t.Fatal(err)
	}
	for name, prompt := range map[string]string{"kickoff": kickoffPrompt, "characterize": string(legacy)} {
		for _, want := range []string{"| Use case | Who |", "one `## <Area>` heading per area", "in exactly one area", "not per area"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("the %s prompt lacks %q", name, want)
			}
		}
	}
	if strings.Contains(kickoffPrompt, "## External systems") || !strings.Contains(string(legacy), "`## External systems`") {
		t.Error("only the characterize flow lists the external systems in the diagram's file")
	}
	for _, want := range []string{"by their title", "`index.html` and `screens.html` are not part of the product, so leave them out"} {
		if !strings.Contains(kickoffPrompt, want) {
			t.Errorf("the kickoff prompt lacks %q", want)
		}
	}
}

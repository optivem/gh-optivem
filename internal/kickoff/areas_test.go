package kickoff

import (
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

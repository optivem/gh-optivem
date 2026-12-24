package ui

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// The page gets the diagram of the stand-in agent as one part
// per area and list.
func TestTheDiagramIsShownByArea(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.toDiagram()
	if len(v.Pages) != 1 || v.Pages[0].Name != "Classes" || strings.Join(v.Pages[0].UseCases, " ") != "UC-001" || len(v.Problems) != 0 {
		t.Errorf("pages %+v, problems %q", v.Pages, v.Problems)
	}
	got := diagramPagesOf("| Use case | Who |\n|---|---|\n| UC-001 Book Class | Member |\n| UC-002 Lost | Member |\n\n" + diagram +
		"\n## Planning\n\n```mermaid\nflowchart LR\n  a([UC-004 Plan Class])\n```\n\n## External systems\n\nNone.\n")
	var names []string
	for _, page := range got.Pages {
		names = append(names, page.Name+"="+strings.Join(page.UseCases, "+"))
	}
	if strings.Join(names, ", ") != "=, Classes=UC-001, Planning=UC-004, External systems=" {
		t.Errorf("pages: %q", names)
	}
	if len(got.Problems) != 1 || !strings.Contains(got.Problems[0], "UC-002 is in no area") {
		t.Errorf("problems: %q", got.Problems)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, kickoff.Phase(""))
}

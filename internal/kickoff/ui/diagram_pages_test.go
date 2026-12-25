package ui

import (
	"net/http"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The page has the list of use cases with their actors, the users and the
// external systems with their use cases, and one part per area.
func TestTheDiagramIsShownByAreaWithThreeLists(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.toDiagram()
	var names []string
	for _, page := range v.Pages {
		names = append(names, page.Name+"="+strings.Join(page.UseCases, "+"))
	}
	if got := strings.Join(names, ", "); got != "=, Users (primary actors)=, External systems (secondary actors)=, Classes=UC-001" {
		t.Fatalf("pages: %s", got)
	}
	if !strings.Contains(v.Pages[0].Text, "| UC-001 Book Class | Classes | Member | None | Classes |") || !strings.Contains(v.Pages[1].Text, "| Member | books classes | UC-001 Book Class |") || v.Pages[2].Text != "None." {
		t.Errorf("lists: %+v", v.Pages[:3])
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, kickoff.Phase(""))
}

func TestEachActorHasItsUseCases(t *testing.T) {
	c := spec.SystemContext{Users: []spec.SystemContextEntry{{Name: "Customer", What: "orders"}, {Name: "Guest", What: "looks | asks"}},
		ExternalSystems: []spec.SystemContextEntry{{Name: "Payment Provider", What: "charges"}}}
	list := "| Use case | Area | Who | External systems | Screens |\n|---|---|---|---|---|\n| UC-001 Place Order | Orders | customer | Payment Provider | Cart |\n| UC-002 See Orders | Orders | Customer | None | Orders |\n"
	pages := diagramPagesOf(list, c).Pages
	if want := "| Customer | orders | UC-001 Place Order, UC-002 See Orders |\n| Guest | looks \\| asks | None |\n"; !strings.HasSuffix(pages[1].Text, want) {
		t.Errorf("users:\n%s\nwant at the end:\n%s", pages[1].Text, want)
	}
	if want := "| Payment Provider | charges | UC-001 Place Order |\n"; !strings.HasSuffix(pages[2].Text, want) {
		t.Errorf("external systems:\n%s", pages[2].Text)
	}
}

// A use case with a name the system context lacks can't be approved, and a
// change by hand of a drawn diagram is replaced.
func TestTheUseCaseListIsCheckedOnThePage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.toDiagram()
	const file = "docs/use-cases/use-cases.md"
	write(t, p.root, file, strings.Replace(useCaseList, "| Member |", "| Trainer |", 1))
	b.refresh()
	if code, body := b.answer(answerApprove, ""); code == http.StatusNoContent {
		t.Fatalf("approved: %s", body)
	}
	v := b.refresh()
	if v.Context == nil || len(v.Context.Missing) != 1 || v.Context.Missing[0].String() != `the user "Trainer" (UC-001 Book Class)` {
		t.Fatalf("missing: %+v", v.Context)
	}
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "Trainer") || !strings.Contains(body, "UC-001 Book Class") {
		t.Errorf("approved: %d %s", code, body)
	}
	write(t, p.root, file, diagram)
	b.refresh()
	b.answer(answerApprove, "") // shows the file as it is now
	b.refresh()
	write(t, p.root, file, strings.Replace(diagram, "actor1 -->", "actor9 -->", 1))
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "drawn again from the list") {
		t.Errorf("a diagram changed by hand: %d %s", code, body)
	}
	if fileOf(t, p, file) != diagram {
		t.Errorf("the file:\n%s", fileOf(t, p, file))
	}
	b.refresh()
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
}

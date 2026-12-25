package spec

import (
	"strings"
	"testing"
)

const listDoc = `# Use cases

| Use case | Area | Who | External systems | Screens |
|---|---|---|---|---|
| UC-001 Place Order | Orders | Customer, Owner | Payment Provider | Cart, Checkout |
| UC-002 Change Stock | Stock | Owner | None | Stock |
| UC-003 Cancel Order | orders | Customer | payment provider | Orders |
`

func TestTheDiagramsAreDrawnFromTheList(t *testing.T) {
	c := ParseSystemContext(contextDoc)
	l := ParseUseCaseList(strings.ReplaceAll(listDoc, "\n", "\r\n"))
	if len(l.Problems) != 0 || len(l.Rows) != 3 || l.Rest != "" || l.Rows[0].Title != "Place Order" || strings.Join(l.Rows[0].Who, "|") != "Customer|Owner" || l.Rows[0].Screens != "Cart, Checkout" || l.Rows[2].Area != "Orders" {
		t.Fatalf("list %+v", l)
	}
	drawn := l.Render(c)
	want := "## Orders\n\n```mermaid\nflowchart LR\n  actor1([\"Customer\"])\n  actor2([\"Owner\"])\n  actor3[\"Payment Provider\"]\n  subgraph area [\"Orders\"]\n" +
		"    UC-001([\"UC-001 Place Order\"])\n    UC-003([\"UC-003 Cancel Order\"])\n  end\n  actor1 --> UC-001\n  actor2 --> UC-001\n  actor1 --> UC-003\n  UC-001 --> actor3\n  UC-003 --> actor3\n```\n\n## Stock\n"
	if !strings.Contains(drawn, want) {
		t.Errorf("drawn:\n%s\nwant in it:\n%s", drawn, want)
	}
	// Every other command reads it as before, and drawing it again changes nothing.
	d := ParseUseCaseDiagram(drawn)
	if strings.Join(d.UseCases(), " ") != "UC-001 UC-002 UC-003" || len(d.Problems()) != 0 || !d.HasDiagram {
		t.Errorf("read as a diagram: %v, %q", d.UseCases(), d.Problems())
	}
	if again := ParseUseCaseList(drawn); again.Render(c) != drawn || again.Rest != l.Diagrams(c) {
		t.Errorf("drawn again:\n%s", again.Render(c))
	}
	// An actor on both sides is one node.
	both := ParseUseCaseList(strings.Replace(listDoc, "| Owner | None |", "| Payment Provider | Payment Provider |", 1)).Render(c)
	if stock := both[strings.Index(both, "## Stock"):]; strings.Count(stock, `["Payment Provider"]`) != 1 || !strings.Contains(stock, "actor1 --> UC-002") || !strings.Contains(stock, "UC-002 --> actor1") {
		t.Errorf("an actor on both sides:\n%s", stock)
	}
}

func TestUseCaseListProblems(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, want string }{
		"no table":           {listDoc, "# Use cases\n", "There is no table"},
		"no column":          {"| Area |", "| Part |", "no column `Area`"},
		"no use case":        {listDoc, "| Use case | Area | Who | External systems | Screens |\n|---|---|---|---|---|\n", "no use case in the table"},
		"no number":          {"UC-002 Change", "Change", `"Change Stock" does not start with the number`},
		"no title":           {"UC-002 Change Stock", "UC-002", "UC-002 has no title"},
		"no area":            {"| Stock | Owner", "| | Owner", "UC-002 has no area"},
		"no user":            {"| Stock | Owner", "| Stock | None", "UC-002 has no user who starts it"},
		"no screen":          {"| None | Stock |", "| None | |", "UC-002 has no screen"},
		"twice":              {"UC-003", "UC-001", "UC-001 is in the table more than once"},
		"row too short":      {"| None | Stock |", "| None |", "has 4 columns, not 5"},
		"after a blank line": {"| UC-003", "\n| UC-003", "\"| UC-003 Cancel Order | orders"},
		"without a pipe":     {"| UC-003", "UC-003", "\"UC-003 Cancel Order | orders"},
		"before the table":   {"# Use cases\n", "# Use cases\n\n- UC-004 Refund Order\n", `"- UC-004 Refund Order" is outside the table`},
		"after the diagrams": {listDoc, ParseUseCaseList(listDoc).Render(SystemContext{}) + "\n| UC-004 Refund Order | Orders | Owner | None | Orders |\n", `"| UC-004 Refund Order | Orders | Owner | None | Orders |" is outside`},
		"unknown column":     {"| Screens |", "| Screens | Priority |", `a column "Priority" that is not part of the list`},
		"column twice":       {"| Who |", "| Who | Who |", `a column "Who" that is not part`},
		"bad title":          {"Change Stock", `Change "Stock"`, "can't be used"},
		"bad area":           {"| Stock | Owner", "| Use case priorities | Owner", "an area can't be called"},
	} {
		if !strings.Contains(listDoc, tc.old) {
			t.Fatalf("%s: nothing to replace", name)
		}
		if got := strings.Join(ParseUseCaseList(strings.Replace(listDoc, tc.old, tc.new, 1)).Problems, "\n"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q, want %q", name, got, tc.want)
		}
	}
}

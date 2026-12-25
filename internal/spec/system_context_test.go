package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const contextDoc = `# System context

## Users

- **Customer**: looks for books and orders them.
* Owner:  keeps the prices
  
## External systems

- **Payment Provider**: charges the customer's card.
`

func TestSystemContextIsDrawnFromItsLists(t *testing.T) {
	c := ParseSystemContext(strings.ReplaceAll(contextDoc, "\n", "\r\n"))
	if len(c.Problems) != 0 || len(c.Users) != 2 || c.Users[1] != (SystemContextEntry{"Owner", "keeps the prices"}) || len(c.ExternalSystems) != 1 || c.Drawn != "" {
		t.Fatalf("parsed: %+v", c)
	}
	drawn := c.Render()
	want := "```mermaid\nflowchart LR\n  system[[\"The system\"]]\n  user1([\"Customer\"]) --> system\n  user2([\"Owner\"]) --> system\n  system --> external1[\"Payment Provider\"]\n```\n"
	if !strings.HasSuffix(drawn, want) || !strings.Contains(drawn, "- **Owner**: keeps the prices\n") {
		t.Errorf("drawn:\n%s", drawn)
	}
	again := ParseSystemContext(drawn)
	if again.Render() != drawn || again.Drawn != c.Diagram() {
		t.Errorf("drawing it again must change nothing:\n%s", again.Render())
	}
	none := ParseSystemContext("## Users\n- Owner: everything\n## External systems\nNone.\n")
	if len(none.Problems) != 0 || !strings.Contains(none.Render(), "## External systems\n\nNone.\n") {
		t.Errorf("no external system: %+v\n%s", none, none.Render())
	}
}

func TestSystemContextProblems(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"empty":           {"", "The heading `## Users` is missing."},
		"no systems":      {"## Users\n- A: b\n", "The heading `## External systems` is missing."},
		"no user":         {"## Users\nNone.\n## External systems\nNone.\n", "There is no user."},
		"another section": {contextDoc + "## Modules\n- Orders: x\n", "`## Modules` is not part"},
		"heading twice":   {contextDoc + "## Users\n", "`## Users` is there twice"},
		"text":            {strings.Replace(contextDoc, "- **C", "**C", 1), "is no list entry"},
		"no line on it":   {strings.Replace(contextDoc, ": charges the customer's card.", "", 1), `"Payment Provider" under`},
		"name twice":      {strings.Replace(contextDoc, "Payment Provider", "customer", 1), `"customer" is in the lists more than once`},
		"bad character":   {strings.Replace(contextDoc, "Owner", "Owner, Clerk", 1), `"Owner, Clerk" can't be used`},
		"no name":         {strings.Replace(contextDoc, "Owner", "", 1), "has no name"},
		"outside":         {"hello\n" + contextDoc, `"hello" is in neither list`},
	} {
		if got := strings.Join(ParseSystemContext(tc.content).Problems, "\n"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems %q, want %q", name, got, tc.want)
		}
	}
}

func TestSplitNames(t *testing.T) {
	if got := strings.Join(SplitNames(" **Customer**,  Shop   Owner; None, (none), -, `ERP`"), "|"); got != "Customer|Shop Owner|ERP" {
		t.Errorf("names %q", got)
	}
	if !SameName("shop  Owner", "Shop owner") || SameName("Owner", "Owners") {
		t.Error("only case and spaces make no difference")
	}
}

// The system context is beside the use cases, and is none of them.
func TestLoadDirLeavesOutTheSystemContext(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, SystemContextFile), []byte(contextDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	if ucs, err := LoadDir(dir); err != nil || len(ucs) != 0 {
		t.Errorf("use cases %v, %v", ucs, err)
	}
}

func TestUseCaseRowsNameTheActors(t *testing.T) {
	d := ParseUseCaseDiagram("| Use case | Who | External systems | Screens |\n|---|---|---|---|\n| UC-001 Place Order | Customer, Owner | Payment Provider | Cart |\n| UC-002 See Orders | Owner | None | Orders |\n")
	if len(d.Rows) != 2 || d.Rows[0].ID != "UC-001" || strings.Join(d.Rows[0].Who, "|") != "Customer|Owner" || strings.Join(d.Rows[0].Systems, "|") != "Payment Provider" || len(d.Rows[1].Systems) != 0 {
		t.Errorf("rows %+v", d.Rows)
	}
}

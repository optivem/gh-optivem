package spec

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

const keptSections = "## Use case dependencies\n\n```mermaid\nflowchart LR\n  UC-001[\"Register Product\"]\n  UC-002[\"Place Order\"]\n  UC-001 -->|\"orders need a product\"| UC-002\n```\n\n## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n| UC-001 | Register Product | 2 | first data |\n| UC-002 | Place Order | 1 | the core |\n"

func TestParseExistingUseCases(t *testing.T) {
	want := map[string]ExistingUseCase{
		"UC-001": {Title: "Register Product", Priority: "2"},
		"UC-002": {Title: "Place Order", Priority: "1", Needs: []string{"UC-001"}},
	}
	drawing := "```mermaid\nflowchart LR\n  c([Customer])\n  UC-001([\"UC-001 Register Product\"])\n  UC-002[UC-002: Place Order]\n  c --> UC-002\n```\n\n"
	for name, content := range map[string]string{
		"the table of characterize":  "# X\n\n| Use case | Who | Entry points |\n|---|---|---|\n| UC-001 Register Product | Owner | `/p` |\n| UC-002 Place Order | Customer | `/o` |\n\n" + keptSections,
		"a column for the number":    "| ID | Title |\n|---|---|\n| UC-001 | Register Product |\n| UC-002 | Place Order |\n\n" + keptSections,
		"only a diagram":             "# X\n\n" + drawing + keptSections,
		"with Windows line endings":  strings.ReplaceAll("# X\n\n"+drawing+keptSections, "\n", "\r\n"),
		"the sections before a list": keptSections + "\n## Shop\n\n" + drawing,
	} {
		if got := ParseExistingUseCases(content); !reflect.DeepEqual(got.UseCases, want) || len(got.Unread)+len(got.Conflicts) > 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := ParseExistingUseCases("no use cases"); len(got.UseCases)+len(got.Unread) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestExistingUseCase_Changed(t *testing.T) {
	was := ExistingUseCase{Title: "Place `Order`", Priority: "1", Needs: []string{"UC-001"}}
	for name, tc := range map[string]struct {
		now  ExistingUseCase
		want string
	}{
		"as it was":        {was, ""},
		"unusable letters": {ExistingUseCase{"Place Order", "1", []string{"UC-001"}}, ""},
		"more is known":    {ExistingUseCase{"Place Order", "1", []string{"UC-001", "UC-003"}}, ""},
		"title":            {ExistingUseCase{"Order", "1", []string{"UC-001"}}, "its title"},
		"priority":         {ExistingUseCase{"Place Order", "3", []string{"UC-001"}}, "its priority 1 is now 3"},
		"no priority":      {ExistingUseCase{"Place Order", "", []string{"UC-001"}}, "its priority 1 is gone"},
		"dependency":       {ExistingUseCase{"Place Order", "1", nil}, "its dependency on UC-001 is gone"},
	} {
		if got := was.Changed(tc.now); tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The priorities and dependencies are not in the list, and drawing keeps them.
func TestUseCaseList_KeepsPrioritiesAndDependencies(t *testing.T) {
	table := "| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Register Product | Shop | Owner | None |\n| UC-002 Place Order | Shop | Customer | None |\n"
	l := ParseUseCaseList(table + "\n" + keptSections)
	if len(l.Problems) != 0 || l.Rest != "" || l.Kept != strings.TrimSpace(keptSections) {
		t.Fatalf("%+v", l)
	}
	text := l.Render(SystemContext{})
	again := ParseUseCaseList(text)
	if len(again.Problems) != 0 || again.Render(SystemContext{}) != text || again.Rest != l.Diagrams(SystemContext{}) || !strings.HasSuffix(text, keptSections) {
		t.Errorf("%v\n%s", again.Problems, text)
	}
	if d := ParseUseCaseDiagram(text); strings.Join(d.UseCases(), ",") != "UC-001,UC-002" || len(d.Problems()) != 0 {
		t.Errorf("%v %v", d.UseCases(), d.Problems())
	}
}

func TestParseExistingUseCases_Forms(t *testing.T) {
	for line, want := range map[string]string{
		"| **UC-001** Place Order |":                        "Place Order",
		"| [UC-001](a.md) | Place Order |":                  "", // no column says that this is the title
		"- [UC-001 Place Order](UC-001-place-order.md)":     "Place Order",
		"- **UC-001 Place Order**: every day":               "Place Order",
		"* [ ] UC-001: Place Order (express)":               "Place Order (express)",
		"2) UC-001 – Place Order":                           "Place Order",
		"#### `UC-001` Place Order":                         "Place Order",
		"> - __UC-001__ Place Order":                        "Place Order",
		"UC-001 Place Order":                                "Place Order",
		"UC-001 is not decided yet.":                        "",
		"- UC-001 and UC-002 belong together":               "",
		"See [the order](UC-001-place-order.md)":            "",
		"- UC-001.1 Place Order":                            "",
		"```mermaid\nUC-001([\"Place Order [Card]\"])\n```": "Place Order [Card]",
		"```mermaid\na[\"UC-001<br/>Place Order\"]\n```":    "Place Order",
		"```mermaid\nUC-001[Place Order]\n```":              "Place Order",
	} {
		got := ParseExistingUseCases(line + "\n")
		if got.UseCases["UC-001"].Title != want || slices.Contains(got.Unread, "UC-001") != (want == "") {
			t.Errorf("%q: %+v", line, got)
		}
	}
	got := ParseExistingUseCases("- UC-001 Place Order\n- UC-001 Order Books\n")
	if len(got.Conflicts) != 1 || !strings.Contains(got.Conflicts[0], `"Place Order" and "Order Books"`) {
		t.Errorf("two titles: %+v", got)
	}
}

func TestParseExistingUseCases_PrioritiesAndDependencies(t *testing.T) {
	const list = "- UC-001 A\n- UC-002 B\n- UC-003 C\n\n"
	for name, tc := range map[string]struct{ content, want, note string }{
		"other headings":      {strings.NewReplacer("## Use case dependencies", "### Use Case Dependencies", "## Use case priorities", "# USE CASE PRIORITIES").Replace(keptSections), "2|1 UC-001|", ""},
		"arrows without text": {"## Use case dependencies\n```mermaid\nflowchart LR\nUC-001 --> UC-002 --> UC-003\n```\n", "| UC-001| UC-002", ""},
		"in words":            {"## Use case dependencies\n- UC-003 depends on UC-001 and UC-002.\n", "|| UC-001,UC-002", ""},
		"unread words":        {"## Use case dependencies\n- UC-003 comes last\n", "||", `"- UC-003 comes last"`},
		"unread arrow":        {"## Use case dependencies\n```mermaid\nflowchart LR\nUC-001 & UC-002 --> UC-003\n```\n", "||", `"UC-001 & UC-002 --> UC-003"`},
		"unread priority":     {"## Use case priorities\n- UC-001 first\n", "||", `"UC-001 first"`},
		"unread rank column":  {"## Use case priorities\n| Use case | Title | Rank |\n|---|---|---|\n| UC-001 | A | 1 |\n| UC-002 | B | 2 |\n", "||", `"| UC-001 | A | 1 |"`},
		"unread from and to":  {"## Use case dependencies\n| From | To |\n|---|---|\n| UC-001 | UC-002 |\n", "||", `"| UC-001 | UC-002 |"`},
		"columns":             {"| ID | Title | Prio | Needs |\n|---|---|---|---|\n| UC-002 | B | low | UC-001; UC-003 |\n| UC-001 | A | - | none |\n", "|low UC-001,UC-003|", ""},
	} {
		got := ParseExistingUseCases(list + tc.content)
		var said []string
		for _, id := range []string{"UC-001", "UC-002", "UC-003"} {
			u := got.UseCases[id]
			s := u.Priority
			if len(u.Needs) > 0 {
				s += " " + strings.Join(u.Needs, ",")
			}
			said = append(said, s)
		}
		notes := strings.Join(got.Notes, "\n")
		if strings.Join(said, "|") != tc.want || (tc.note == "") != (notes == "") || !strings.Contains(notes, tc.note) {
			t.Errorf("%s: %q, notes %q", name, strings.Join(said, "|"), notes)
		}
	}
}

func TestOtherContent(t *testing.T) {
	const old = "# Use cases\n\nWritten in 2019.\n\n| Use case | Actor |\n|---|---|\n| UC-001 Place Order | Customer |\n\n## Shop\n\nOnly in German.\n\n```mermaid\nflowchart LR\n  UC-001[\"UC-001 Place Order\"]\n```\n\n## Tests of UC-001 Place Order\n\n| Use case | Test |\n|---|---|\n| UC-001 Place Order | A |\n\n```mermaid\nsequenceDiagram\n  A->>B: UC-001\n```\n\n"
	const want = "Written in 2019.\n\n## Shop\n\nOnly in German.\n\n\n## Tests of UC-001 Place Order\n\n| Use case | Test |\n|---|---|\n| UC-001 Place Order | A |\n\n```mermaid\nsequenceDiagram\n  A->>B: UC-001\n```"
	other := OtherContent(old + keptSections)
	if squeeze(other) != squeeze(want) {
		t.Fatalf("got:\n%s", other)
	}
	if notes := ParseExistingUseCases(old).Notes; len(notes) != 1 || !strings.Contains(notes[0], `"Actor"`) {
		t.Errorf("notes: %q", notes)
	}
	list := "| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Place Order | Shop | Customer | None |\n\n"
	text := WithOtherContent(list+keptSections, other)
	l := ParseUseCaseList(text)
	if len(l.Problems) != 0 {
		t.Fatalf("%q", l.Problems)
	}
	drawn := l.Render(SystemContext{})
	if OtherContent(drawn) != other || ParseUseCaseList(drawn).Render(SystemContext{}) != drawn || !strings.Contains(drawn, keptSections) {
		t.Errorf("not stable:\n%s", drawn)
	}
	// An agent that drops it, or writes its sections after it, loses nothing.
	if again := WithOtherContent(list+"\n"+otherMarker+"\n\nchanged\n\n"+keptSections, other); again != text {
		t.Errorf("put back:\n%s", again)
	}
	d := ParseUseCaseDiagram(drawn)
	var areas []string
	for _, s := range d.Sections {
		if s.IsArea() {
			areas = append(areas, s.Name)
		}
	}
	if strings.Join(areas, ",") != "Shop" || strings.Contains(d.Sections[len(d.Sections)-1].Text, otherMarker) {
		t.Errorf("areas %v", areas)
	}
	if other := OtherContent(ParseUseCaseList(list).Render(SystemContext{})); other != "" {
		t.Errorf("kickoff's own file has %q", other)
	}
}

func squeeze(text string) string { return strings.Join(strings.Fields(text), " ") }

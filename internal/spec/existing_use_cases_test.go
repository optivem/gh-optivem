package spec

import (
	"reflect"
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
		if got := ParseExistingUseCases(content); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := ParseExistingUseCases("no use cases"); len(got) != 0 {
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

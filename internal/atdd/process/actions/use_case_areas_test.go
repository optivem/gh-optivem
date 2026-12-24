package actions

import (
	"strings"
	"testing"
)

// areasOf renders a use-cases.md with one area per argument, each a list of
// use cases, a priority row per use case, and a dependencies section.
func areasOf(areas ...string) string {
	var b strings.Builder
	b.WriteString("| Use case | Who | Entry points |\n|---|---|---|\n| UC-001 First | Customer | GET /x |\n")
	rows := map[string]bool{}
	var table []string
	for i, ids := range areas {
		b.WriteString("\n## Area " + string(rune('A'+i)) + "\n\n```mermaid\nflowchart LR\n")
		for _, id := range strings.Fields(ids) {
			b.WriteString("    " + id + "([" + id + " Title])\n")
			if !rows[id] {
				rows[id] = true
				table = append(table, "| "+id+" | Title | 1 | why |")
			}
		}
		b.WriteString("```\n")
	}
	b.WriteString("\n" + useCasePrioritiesHeading + "\n\n" + strings.Join(table, "\n") + "\n")
	b.WriteString("\n" + UseCaseDependenciesHeading + "\n\n```mermaid\nflowchart LR\n    UC-001[\"First\"]\n    UC-002[\"Second\"]\n    UC-001 -->|\"needs it\"| UC-002\n```\n")
	return b.String()
}

func TestPrioritiesReadTheUseCasesOfAllAreas(t *testing.T) {
	ps, err := ParseUseCasePriorities(areasOf("UC-001", "UC-002 UC-003"))
	if err != nil || len(ps) != 3 {
		t.Fatalf("priorities %+v, %v", ps, err)
	}
	// A use case of a later area without a priority is still missed.
	_, err = ParseUseCasePriorities(strings.Replace(areasOf("UC-001", "UC-002 UC-003"), "| UC-003 | Title | 1 | why |", "", 1))
	if err == nil || !strings.Contains(err.Error(), "UC-003 of the use case diagram have no row") {
		t.Errorf("no priority: %v", err)
	}
}

func TestPrioritiesRefuseAUseCaseInNoAreaOrInTwo(t *testing.T) {
	for content, want := range map[string]string{
		areasOf("UC-001 UC-002", "UC-002"): "UC-002 is in more than one area: Area A, Area B",
		areasOf("UC-002", "UC-003"):        "UC-001 is in no area",
	} {
		if _, err := ParseUseCasePriorities(content); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

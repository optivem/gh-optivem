package actions

import (
	"fmt"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// useCaseDiagram renders a use-cases.md whose diagram declares each use case
// and whose priorities table gives each "UC-NNN=P" its priority P.
func useCaseDiagram(prios ...string) string {
	var rows []string
	var ids []string
	for _, p := range prios {
		id, prio, _ := strings.Cut(p, "=")
		ids = append(ids, id)
		rows = append(rows, fmt.Sprintf("| %s | Use case %s | %s | because |", id, id, prio))
	}
	return diagramWith(ids, rows)
}

// diagramWith renders a use-cases.md whose mermaid diagram declares ids and
// whose priorities table holds rows verbatim.
func diagramWith(ids, rows []string) string {
	var b strings.Builder
	b.WriteString("# Use cases\n\n| Entry point | Use case |\n|---|---|\n| GET /x | UC-099 |\n\n```mermaid\nflowchart LR\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "    %s([%s Title])\n", id, id)
	}
	b.WriteString("```\n\n## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n")
	for _, r := range rows {
		b.WriteString(r + "\n")
	}
	b.WriteString("\n## Notes\n\n| UC-009 | Not a priority row | 1 | ignored |\n")
	return b.String()
}

func TestParseUseCasePriorities(t *testing.T) {
	ps, err := ParseUseCasePriorities(useCaseDiagram("UC-001=2", "UC-002=1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0] != (UseCasePriority{ID: "UC-001", Title: "Use case UC-001", Priority: 2}) || ps[1].Priority != 1 {
		t.Errorf("priorities = %+v", ps)
	}
	for name, c := range map[string]struct{ content, wantErr string }{
		"no section":  {"# Use cases\n", "no \"## Use case priorities\" section"},
		"empty table": {"## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n", "lists no use case"},
		"duplicate":   {useCaseDiagram("UC-001=1", "UC-001=2"), "UC-001 is listed twice"},
		"no diagram":  {"## Use case priorities\n\n| UC-001 | T | 1 | x |\n", "no use case diagram"},
		// Cross-check against the diagram.
		"missing from table": {diagramWith([]string{"UC-001", "UC-002"}, []string{"| UC-001 | T | 1 | x |"}), "UC-002 of the use case diagram have no row"},
		"not in diagram":     {diagramWith([]string{"UC-001"}, []string{"| UC-001 | T | 1 | x |", "| UC-003 | T | 2 | x |"}), "UC-003 is in the"},
	} {
		if _, err := ParseUseCasePriorities(c.content); err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: err = %v, want %q", name, err, c.wantErr)
		}
	}
}

// A use case row that does not parse is an error naming the row, never
// skipped (a skipped row would drop its use case from the baseline).
func TestParseUseCasePriorities_BadRowIsAnError(t *testing.T) {
	for _, prio := range []string{"P1", "high", "1.5", "", "0", "-1"} {
		row := "| UC-002 | Place Order | " + prio + " | why |"
		content := diagramWith([]string{"UC-001", "UC-002"}, []string{"| UC-001 | Browse | 1 | why |", row})
		_, err := ParseUseCasePriorities(content)
		if err == nil || !strings.Contains(err.Error(), row) {
			t.Errorf("priority %q: err = %v, want an error naming the row %q", prio, err, row)
		}
	}
}

// Without a dependency diagram (optivem/gh-optivem#305) the use cases come
// from the priorities table: every not-done one by priority, ties by UC
// number; a done one is left out.
func TestOrderUseCasesByPriority_NoDependencyDiagram(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=3", "UC-002=1", "UC-003=2", "UC-004=2"))
	ctx := statemachine.NewContext()
	if out := loopActions(root).orderUseCasesByPriority(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyUseCaseOrder); got != "UC-002, UC-003, UC-004, UC-001" {
		t.Errorf("use-case-order = %q", got)
	}

	// UC-001 done (tagged, no criteria): left out.
	writeRepoFile(t, root, "system-test/at/UC001Test.java", taggedJavaTest("UC001Test", map[string]string{"shouldUC001": "UC-001.1"}))
	ctx = statemachine.NewContext()
	if out := loopActions(root).orderUseCasesByPriority(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyUseCaseOrder); got != "UC-002, UC-003, UC-004" {
		t.Errorf("use-case-order with UC-001 done = %q", got)
	}

	// The reorder of a use case finds no dependency: never deferred.
	ctx.Set(CtxKeyUseCaseID, "UC-002")
	if out := loopActions(root).reorderUseCases(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if d, _ := ctx.Get(CtxKeyUseCaseDeferred).(bool); d {
		t.Error("deferred without a dependency diagram")
	}
}

// A dependency diagram (written while the specs find dependencies) puts a
// use case after the not-done use cases it depends on, whatever their priority.
func TestOrderUseCasesByPriority_DependenciesFirst(t *testing.T) {
	// UC-003 needs UC-001 and UC-002, UC-004 needs UC-003, UC-005 needs UC-006.
	root := orderRepo(t, dependencyDiagram(defaultEdges...))
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=6", "UC-002=5", "UC-003=2", "UC-004=1", "UC-005=3", "UC-006=4"))
	ctx := statemachine.NewContext()
	if out := loopActions(root).orderUseCasesByPriority(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyUseCaseOrder); got != "UC-002, UC-001, UC-003, UC-004, UC-006, UC-005" {
		t.Errorf("use-case-order = %q", got)
	}
}

func TestOrderUseCasesByPriority_Errors(t *testing.T) {
	root := useCaseRepo(t)
	if out := loopActions(root).orderUseCasesByPriority(statemachine.NewContext()); out.Err == nil || !strings.Contains(out.Err.Error(), "use-cases.md not found") {
		t.Errorf("no diagram: err = %v", out.Err)
	}
	// A use case file the priorities table does not list.
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1"))
	if out := loopActions(root).orderUseCasesByPriority(statemachine.NewContext()); out.Err == nil || !strings.Contains(out.Err.Error(), "UC-002") {
		t.Errorf("undeclared use case: err = %v", out.Err)
	}
}

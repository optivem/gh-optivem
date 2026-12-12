package actions

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// dependencyDiagram renders a dependencies.md over UC-001..UC-006 with the
// given edges ("UC-A>UC-B": B needs data A creates).
func dependencyDiagram(edges ...string) string {
	var b strings.Builder
	b.WriteString("# Use case dependencies\n\n```mermaid\nflowchart LR\n")
	for _, n := range []string{"UC-001", "UC-002", "UC-003", "UC-004", "UC-005", "UC-006"} {
		b.WriteString("    " + n + "[\"Use case " + n + "\"]\n")
	}
	for _, e := range edges {
		from, to, _ := strings.Cut(e, ">")
		b.WriteString("    " + from + " -->|\"" + to + " needs data " + from + " creates\"| " + to + "\n")
	}
	b.WriteString("```\n")
	return b.String()
}

// orderRepo holds the dependency diagram; each id in done gets a tagged
// acceptance test and no use case file (its criteria deleted), so it is done.
// UC-001's file is the criteria-free useCaseWithoutESCC and UC-002's the one
// with a criterion: UC-001 is done once tagged, UC-002 never is.
func orderRepo(t *testing.T, diagram string, done ...string) string {
	t.Helper()
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/dependencies.md", diagram)
	for _, id := range done {
		writeRepoFile(t, root, "system-test/at/"+strings.ReplaceAll(id, "-", "")+"Test.java",
			taggedJavaTest(strings.ReplaceAll(id, "-", "")+"Test", map[string]string{"should" + strings.ReplaceAll(id, "-", ""): id + ".1"}))
	}
	return root
}

// Default graph: UC-003 needs UC-001 and UC-002, UC-004 needs UC-003, UC-005
// needs UC-006.
var defaultEdges = []string{"UC-002>UC-003", "UC-001>UC-003", "UC-003>UC-004", "UC-006>UC-005"}

func TestReorderUseCases_NewDependencyDefersCurrent(t *testing.T) {
	// UC-003's spec added UC-006 --> UC-003, and UC-006 is not covered: the
	// call ends after UC-003's spec.
	root := orderRepo(t, dependencyDiagram(append(defaultEdges, "UC-006>UC-003")...), "UC-001", "UC-002")
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, "UC-003")
	if out := loopActions(root).reorderUseCases(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if v, _ := ctx.Get(CtxKeyUseCaseDeferred).(bool); !v {
		t.Error("use-case-deferred = false, want true")
	}
}

func TestReorderUseCases_DependenciesCoveredGoesOn(t *testing.T) {
	root := orderRepo(t, dependencyDiagram(defaultEdges...), "UC-001", "UC-002")
	a := loopActions(root)
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, "UC-003")
	if out := a.reorderUseCases(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if v, ok := ctx.Get(CtxKeyUseCaseDeferred).(bool); !ok || v {
		t.Errorf("use-case-deferred = %v, want false", ctx.Get(CtxKeyUseCaseDeferred))
	}
	if out := a.reorderUseCases(statemachine.NewContext()); out.Err == nil {
		t.Error("no current use case must error")
	}
}

func TestReorderUseCases_DiagramErrors(t *testing.T) {
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, "UC-001")
	cycle := orderRepo(t, dependencyDiagram("UC-001>UC-002", "UC-002>UC-001"))
	if out := loopActions(cycle).reorderUseCases(ctx); out.Err == nil || !strings.Contains(out.Err.Error(), "cycle") {
		t.Errorf("cycle: err = %v", out.Err)
	}
}

package actions

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// withDependencies appends the use case diagram's dependencies section
// (optivem/gh-optivem#307) with the given edges ("UC-A>UC-B": B needs data A
// creates), declaring each use case an edge names.
func withDependencies(diagram string, edges ...string) string {
	var b strings.Builder
	b.WriteString(diagram)
	b.WriteString("\n" + UseCaseDependenciesHeading + "\n\n```mermaid\nflowchart LR\n")
	seen := map[string]bool{}
	for _, e := range edges {
		from, to, _ := strings.Cut(e, ">")
		for _, n := range []string{from, to} {
			if !seen[n] {
				seen[n] = true
				b.WriteString("    " + n + "[\"Use case " + n + "\"]\n")
			}
		}
	}
	for _, e := range edges {
		from, to, _ := strings.Cut(e, ">")
		b.WriteString("    " + from + " -->|\"" + to + " needs data " + from + " creates\"| " + to + "\n")
	}
	b.WriteString("```\n")
	return b.String()
}

// specFile is a minimal spec of use case id.
func specFile(id string) string {
	return "---\nid: " + id + "\ntitle: Use case " + id + "\n---\n\n## Narrative\n\nIt does things.\n"
}

func nextDependency(t *testing.T, root, cur string, prev string) (string, bool, error) {
	t.Helper()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, cur)
	if prev != "" {
		ctx.Set(CtxKeyDependencyToSpec, prev)
	}
	out := loopActions(root).nextUnspeccedDependency(ctx)
	left, _ := ctx.Get(CtxKeyDependencyToSpecLeft).(bool)
	return ctx.GetString(CtxKeyDependencyToSpec), left, out.Err
}

// optivem/gh-optivem#307: the use cases the current one transitively depends
// on that have no spec yet are specced in the same call, one at a time; a
// use case without dependencies has none to spec.
func TestNextUnspeccedDependency(t *testing.T) {
	root := useCaseRepo(t)
	// UC-002 needs UC-003, which needs UC-004; UC-001 needs nothing.
	writeRepoFile(t, root, "docs/use-cases/use-cases.md",
		withDependencies(useCaseDiagram("UC-001=1", "UC-002=2", "UC-003=3", "UC-004=4"), "UC-003>UC-002", "UC-004>UC-003"))

	if dep, left, err := nextDependency(t, root, "UC-001", ""); err != nil || left || dep != "" {
		t.Errorf("UC-001 = %q, %v, %v; want none left", dep, left, err)
	}
	dep, left, err := nextDependency(t, root, "UC-002", "")
	if err != nil || !left || dep != "UC-003" {
		t.Fatalf("UC-002 = %q, %v, %v; want UC-003", dep, left, err)
	}
	// The spec writer did not write UC-003's spec: loud, not a loop.
	if _, _, err := nextDependency(t, root, "UC-002", "UC-003"); err == nil || !strings.Contains(err.Error(), "still has no spec") {
		t.Errorf("unwritten dependency spec: err = %v", err)
	}
	writeRepoFile(t, root, "docs/use-cases/UC-003-x/acceptance-criteria.md", specFile("UC-003"))
	if dep, left, err := nextDependency(t, root, "UC-002", "UC-003"); err != nil || !left || dep != "UC-004" {
		t.Errorf("after UC-003's spec = %q, %v, %v; want UC-004", dep, left, err)
	}
	writeRepoFile(t, root, "docs/use-cases/UC-004-y/acceptance-criteria.md", specFile("UC-004"))
	if dep, left, err := nextDependency(t, root, "UC-002", "UC-004"); err != nil || left || dep != "" {
		t.Errorf("all specced = %q, %v, %v; want none left", dep, left, err)
	}
	if _, _, err := nextDependency(t, root, "", ""); err == nil {
		t.Error("no current use case must error")
	}
}

func TestUseCaseDependencies_Errors(t *testing.T) {
	for name, c := range map[string]struct {
		edges []string
		want  string
	}{
		"cycle":           {[]string{"UC-001>UC-002", "UC-002>UC-001"}, "cycle"},
		"undeclared edge": {[]string{"UC-009>UC-001"}, "UC-009"},
	} {
		t.Run(name, func(t *testing.T) {
			root := useCaseRepo(t)
			writeRepoFile(t, root, "docs/use-cases/use-cases.md", withDependencies(useCaseDiagram("UC-001=1", "UC-002=2"), c.edges...))
			if _, _, err := loopActions(root).useCaseDependencies(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want it to name %s", err, c.want)
			}
		})
	}
}

// optivem/gh-optivem#340: a use case whose spec is committed (an earlier spec
// PR specced it as a dependency) is not specced again; an uncommitted or
// changed spec, or the use case's own spec review branch, is specced.
func TestCheckUseCaseSpecced(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1", "UC-003=2"))
	commitAll(t, root, "diagram")
	a := loopActions(root)
	check := func(id string) bool {
		t.Helper()
		ctx := statemachine.NewContext()
		ctx.Set("ticket-id", "characterize")
		ctx.Set(CtxKeyUseCaseID, id)
		if o := a.checkUseCaseSpecced(ctx); o.Err != nil {
			t.Fatal(o.Err)
		}
		v, _ := ctx.Get(CtxKeyUseCaseSpecced).(bool)
		return v
	}
	if check("UC-003") {
		t.Error("UC-003 has no spec file, want not specced")
	}
	writeRepoFile(t, root, "docs/use-cases/UC-003-x/acceptance-criteria.md", specFile("UC-003"))
	if check("UC-003") {
		t.Error("UC-003's spec is not committed (this call wrote it), want not specced")
	}
	commitAll(t, root, "UC-002 spec with its dependency UC-003")
	if !check("UC-003") {
		t.Error("UC-003's spec is committed, want specced")
	}
	runGit(t, root, "switch", "-c", prstep.BranchName("characterize", CharacterizeSpecUnitPrefix+"UC-003"))
	if check("UC-003") {
		t.Error("on UC-003's own spec review branch, want not specced (the unit's own work)")
	}
	if o := a.checkUseCaseSpecced(statemachine.NewContext()); o.Err == nil {
		t.Error("no use case in State: want an error")
	}
}

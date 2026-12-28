package actions

import (
	"bytes"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// optivem/gh-optivem#382: a repo with partial coverage reads into one model:
// UC-001 has a narrative, UC-002 one and tagged tests, UC-003 only its diagram
// entry, and UC-004 a narrative the diagram does not list yet.
func TestReadCoverageBaseline_PartialCoverage(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1", "UC-003=3"))
	writeRepoFile(t, root, "docs/use-cases/UC-004-cancel-order.md", strings.ReplaceAll(useCaseWithoutESCC, "UC-001", "UC-004"))
	tagUseCase(t, root, "UC-002")
	out := &bytes.Buffer{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: out})
	ctx := statemachine.NewContext()
	if o := a.readCoverageBaseline(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	m, err := a.loadCoverageModel()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.UseCases) != 4 {
		t.Fatalf("use cases = %+v, want 4", m.UseCases)
	}
	uc := func(id string) CoveredUseCase {
		u, _ := m.UseCase(id)
		return u
	}
	if u := uc("UC-001"); !u.InDiagram || u.Priority != 2 || u.SpecFile == "" || u.Covered() {
		t.Errorf("UC-001 = %+v, want in the diagram (priority 2), with a narrative, not covered", u)
	}
	if u := uc("UC-002"); !u.InDiagram || u.Priority != 1 || u.SpecFile == "" || !u.Covered() {
		t.Errorf("UC-002 = %+v, want in the diagram (priority 1), with a narrative, covered", u)
	}
	if u := uc("UC-003"); !u.InDiagram || u.SpecFile != "" || u.Covered() {
		t.Errorf("UC-003 = %+v, want only in the diagram", u)
	}
	if u := uc("UC-004"); u.InDiagram || u.SpecFile == "" {
		t.Errorf("UC-004 = %+v, want a spec, not in the diagram", u)
	}
	for _, want := range []string{"4 use case(s), 1 covered by tagged tests", "UC-004 Browse Products: not in the diagram"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
}

// A repo with nothing yet is no error.
func TestReadCoverageBaseline_NothingYet(t *testing.T) {
	root := gitRepo(t, map[string]string{"README.md": "x\n"})
	out := &bytes.Buffer{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: out})
	if o := a.readCoverageBaseline(statemachine.NewContext()); o.Err != nil {
		t.Fatal(o.Err)
	}
	if !strings.Contains(out.String(), "yet.") {
		t.Errorf("output = %q, want that there is nothing yet", out.String())
	}
}

package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// optivem/gh-optivem#382: a repo with partial coverage reads into one model:
// UC-001 has a spec, UC-002 a spec and tagged tests, UC-003 only its diagram
// entry, and UC-004 a spec the diagram does not list yet.
func TestReadCoverageBaseline_PartialCoverage(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1", "UC-003=3"))
	writeRepoFile(t, root, "docs/use-cases/UC-004-cancel-order/acceptance-criteria.md", strings.ReplaceAll(useCaseWithoutESCC, "UC-001", "UC-004"))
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
	if got, want := m.IDs(), []string{"UC-001", "UC-002", "UC-003", "UC-004"}; !slices.Equal(got, want) {
		t.Fatalf("use cases = %q, want %q", got, want)
	}
	uc := func(id string) CoveredUseCase {
		u, _ := m.UseCase(id)
		return u
	}
	if u := uc("UC-001"); !u.InDiagram || u.Priority != 2 || u.SpecFile == "" || u.Covered() {
		t.Errorf("UC-001 = %+v, want in the diagram (priority 2), specced, not covered", u)
	}
	if u := uc("UC-002"); !u.InDiagram || u.Priority != 1 || u.SpecFile == "" || !u.Covered() {
		t.Errorf("UC-002 = %+v, want in the diagram (priority 1), specced, covered", u)
	}
	if u := uc("UC-003"); !u.InDiagram || u.SpecFile != "" || u.Covered() {
		t.Errorf("UC-003 = %+v, want only in the diagram", u)
	}
	if u := uc("UC-004"); u.InDiagram || u.SpecFile == "" {
		t.Errorf("UC-004 = %+v, want a spec, not in the diagram", u)
	}
	if got := ctx.GetString(CtxKeyCoverageBaselineUseCases); got != "UC-001,UC-002,UC-003,UC-004" {
		t.Errorf("%s = %q", CtxKeyCoverageBaselineUseCases, got)
	}
	baseline := ctx.GetString(CtxKeyCoverageBaseline)
	if !strings.Contains(baseline, "4 use case(s), 1 covered by tagged tests") || !strings.Contains(out.String(), baseline) {
		t.Errorf("baseline = %q, output %q; want the model rendered and printed", baseline, out.String())
	}
}

// A repo with nothing yet is a blank slate, not an error.
func TestReadCoverageBaseline_BlankSlate(t *testing.T) {
	root := gitRepo(t, map[string]string{"README.md": "x\n"})
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}})
	ctx := statemachine.NewContext()
	if o := a.readCoverageBaseline(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if got := ctx.GetString(CtxKeyCoverageBaseline); !strings.Contains(got, "blank slate") {
		t.Errorf("baseline = %q, want a blank slate", got)
	}
}

// A hand-written diagram with no priorities table: its UC-NNN ids are read
// without priorities, and the model says why.
func TestReadCoverageBaseline_HandWrittenDiagram(t *testing.T) {
	root := gitRepo(t, map[string]string{
		"docs/use-cases/use-cases.md": "# Use cases\n\n- UC-001 Browse products\n- UC-002 Place order\n",
	})
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}})
	m, err := a.loadCoverageModel()
	if err != nil {
		t.Fatal(err)
	}
	if got := m.IDs(); !slices.Equal(got, []string{"UC-001", "UC-002"}) {
		t.Errorf("use cases = %q", got)
	}
	if m.DiagramNote == "" || !strings.Contains(m.Render(), "can't be used (no \"## Use case priorities\" section)") {
		t.Errorf("render = %q, want the note on the missing priorities", m.Render())
	}
}

// optivem/gh-optivem#382: a manual use case doc outside ${use-cases-path}
// (docs/use-cases.md) is moved there with git mv on the first run, with a
// message, and read as the baseline's diagram.
func TestReadCoverageBaseline_MovesManualDocWithGitMv(t *testing.T) {
	root := gitRepo(t, map[string]string{
		"docs/use-cases.md": useCaseDiagram("UC-001=1"),
	})
	out := &bytes.Buffer{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: out})
	ctx := statemachine.NewContext()
	if o := a.readCoverageBaseline(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "use-cases", "use-cases.md")); err != nil {
		t.Fatalf("the doc is not in the use cases folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "use-cases.md")); !os.IsNotExist(err) {
		t.Errorf("the old doc is still there: %v", err)
	}
	status := runGit(t, root, "status", "--porcelain")
	if !strings.Contains(status, "R  docs/use-cases.md -> docs/use-cases/use-cases.md") {
		t.Errorf("git status = %q, want the move staged as a rename (git mv)", status)
	}
	if !strings.Contains(out.String(), "Moved the use case diagram from docs/use-cases.md to docs/use-cases/use-cases.md") {
		t.Errorf("output = %q, want the move's message", out.String())
	}
	if got := ctx.GetString(CtxKeyCoverageBaselineUseCases); got != "UC-001" {
		t.Errorf("baseline use cases = %q, want the moved diagram's UC-001", got)
	}

	// A second run: nothing to move.
	out.Reset()
	if o := a.readCoverageBaseline(statemachine.NewContext()); o.Err != nil {
		t.Fatal(o.Err)
	}
	if strings.Contains(out.String(), "Moved") {
		t.Errorf("second run output = %q, want no move", out.String())
	}
}

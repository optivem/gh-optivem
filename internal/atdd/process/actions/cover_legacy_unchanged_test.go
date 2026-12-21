package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// unchangedRepo is a repo with existing coverage committed: the diagram
// (UC-001, UC-002), UC-001's and UC-002's specs and UC-002's tagged test.
func unchangedRepo(t *testing.T) string {
	t.Helper()
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	tagUseCase(t, root, "UC-002")
	commitAll(t, root, "existing coverage")
	return root
}

func checkUnchanged(t *testing.T, root string, set func(*statemachine.Context)) error {
	t.Helper()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyCoverageBaselineUseCases, "UC-001,UC-002")
	if set != nil {
		set(ctx)
	}
	return newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}}).checkExistingCoverageUnchanged(ctx).Err
}

func readRepoFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// optivem/gh-optivem#384: a gap round that only adds (a new diagram node and
// priority row, a new spec) keeps existing coverage byte for byte: the check
// passes.
func TestCheckExistingCoverageUnchanged_AddingTheGapPasses(t *testing.T) {
	root := unchangedRepo(t)
	d := readRepoFile(t, root, "docs/use-cases/use-cases.md")
	d = strings.Replace(d, "```\n\n## Use case priorities", "    UC-003([UC-003 Title])\n```\n\n## Use case priorities", 1)
	d += "| UC-003 | Use case UC-003 | 3 | new behaviour |\n"
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", d)
	writeRepoFile(t, root, "docs/use-cases/UC-003-cancel-order/acceptance-criteria.md", strings.ReplaceAll(useCaseWithoutESCC, "UC-001", "UC-003"))
	if err := checkUnchanged(t, root, nil); err != nil {
		t.Errorf("adding the gap: %v", err)
	}
}

// An existing diagram entry changed (UC-001's priority renumbered) fails the
// step, naming the line.
func TestCheckExistingCoverageUnchanged_ChangedDiagramEntryFails(t *testing.T) {
	root := unchangedRepo(t)
	d := readRepoFile(t, root, "docs/use-cases/use-cases.md")
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", strings.Replace(d, "| UC-001 | Use case UC-001 | 2 |", "| UC-001 | Use case UC-001 | 3 |", 1))
	err := checkUnchanged(t, root, nil)
	if err == nil || !strings.Contains(err.Error(), "| UC-001 | Use case UC-001 | 2 | because |") {
		t.Errorf("err = %v, want the changed UC-001 line named", err)
	}
}

// Another use case's existing spec changed fails; the use case being specced
// may be written.
func TestCheckExistingCoverageUnchanged_ExistingSpecChanged(t *testing.T) {
	root := unchangedRepo(t)
	file := "docs/use-cases/UC-001-browse-products/acceptance-criteria.md"
	writeRepoFile(t, root, file, readRepoFile(t, root, file)+"\nedited\n")
	if err := checkUnchanged(t, root, nil); err == nil || !strings.Contains(err.Error(), "the spec of UC-001 is changed") {
		t.Errorf("err = %v, want UC-001's spec named", err)
	}
	if err := checkUnchanged(t, root, func(ctx *statemachine.Context) { ctx.Set(CtxKeyUseCaseID, "UC-001") }); err != nil {
		t.Errorf("UC-001 is the use case being specced: %v", err)
	}
}

// An existing test file changed fails the step.
func TestCheckExistingCoverageUnchanged_ExistingTestChanged(t *testing.T) {
	root := unchangedRepo(t)
	file := "system-test/at/UC002Test.java"
	writeRepoFile(t, root, file, readRepoFile(t, root, file)+"\n// edited\n")
	if err := checkUnchanged(t, root, nil); err == nil || !strings.Contains(err.Error(), "an existing test file is changed") {
		t.Errorf("err = %v, want the test file named", err)
	}
}

// A manual diagram just moved in with git mv (read-coverage-baseline) is
// compared with its old path's committed version: unchanged passes.
func TestCheckExistingCoverageUnchanged_MovedDiagram(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	commitAll(t, root, "manual doc")
	runGit(t, root, "mv", "docs/use-cases.md", "docs/use-cases/use-cases.md")
	if err := checkUnchanged(t, root, nil); err != nil {
		t.Errorf("moved, unchanged: %v", err)
	}
	d := readRepoFile(t, root, "docs/use-cases/use-cases.md")
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", strings.Replace(d, "UC-002([UC-002 Title])", "UC-002([Renamed])", 1))
	if err := checkUnchanged(t, root, nil); err == nil || !strings.Contains(err.Error(), "UC-002([UC-002 Title])") {
		t.Errorf("err = %v, want the renamed UC-002 node named", err)
	}
}

// optivem/gh-optivem#526: a dependencies.md an earlier run left in the use
// cases folder is existing coverage like the diagram: a new dependency line
// passes, a changed or removed line naming a baseline use case fails.
func TestCheckExistingCoverageUnchanged_LegacyDependenciesFile(t *testing.T) {
	root := unchangedRepo(t)
	file := "docs/use-cases/dependencies.md"
	writeRepoFile(t, root, file, "# Use case dependencies\n\n- UC-002 depends on UC-001\n")
	commitAll(t, root, "legacy dependencies")
	writeRepoFile(t, root, file, readRepoFile(t, root, file)+"- UC-003 depends on UC-001\n")
	if err := checkUnchanged(t, root, nil); err != nil {
		t.Errorf("adding a dependency: %v", err)
	}
	writeRepoFile(t, root, file, "# Use case dependencies\n\n- UC-003 depends on UC-001\n")
	err := checkUnchanged(t, root, nil)
	if err == nil || !strings.Contains(err.Error(), "dependencies.md: the line \"- UC-002 depends on UC-001\" is changed or removed") {
		t.Errorf("err = %v, want the removed UC-002 dependency named", err)
	}
}

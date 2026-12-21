package actions

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The writers add only the gap (optivem/gh-optivem#384, part of
// optivem/gh-optivem#368): the use case diagram writer and the spec writer
// add the use cases the coverage baseline misses and leave what exists byte
// for byte. check-existing-coverage-unchanged runs right after each of them,
// before the safety gate and the review PR, over their uncommitted output
// (the working tree against HEAD):
//
//   - the use case diagram: every line of its committed version that names a
//     baseline use case (an entry point row, a diagram node or link, a
//     priority row, a dependency) is still in it, unchanged; new lines are
//     fine. A diagram just moved in with git mv (read-coverage-baseline) is
//     compared with its old path's committed version. A dependencies.md an
//     earlier run left in the use cases folder (spec.DependencyDiagramFile,
//     optivem/gh-optivem#526) is checked the same way;
//   - the spec files of the baseline use cases, other than the use case being
//     specced (use-case-id, dependency-to-spec), are not modified or deleted;
//   - no committed acceptance test file is modified or deleted.
//
// Any of them fails the step, naming what changed. The baseline use cases
// are read-coverage-baseline's (State coverage-baseline-use-cases), read
// before any unit, so a gap round's own new use cases can still be revised
// on feedback.

// ActionCheckExistingCoverageUnchanged is the writers' guard.
const ActionCheckExistingCoverageUnchanged = "check-existing-coverage-unchanged"

func (a actions) checkExistingCoverageUnchanged(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckExistingCoverageUnchanged, err)}
	}
	changed, err := a.existingCoverageChanges(ctx)
	if err != nil {
		return fail(err)
	}
	if len(changed) > 0 {
		return fail(fmt.Errorf("the writer changed existing coverage; it may only add the gap's use cases and must keep the existing diagram entries, specs and tests byte for byte:\n  - %s", strings.Join(changed, "\n  - ")))
	}
	return statemachine.Outcome{}
}

// existingCoverageChanges lists each change to existing coverage in the
// working tree against HEAD.
func (a actions) existingCoverageChanges(ctx *statemachine.Context) ([]string, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return nil, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	root := a.deps.RepoPath
	if root == "" {
		root = "."
	}
	_, specDir, err := a.loadUseCases()
	if err != nil {
		return nil, err
	}
	rel := func(p string) string {
		if filepath.IsAbs(p) {
			if r, err := filepath.Rel(root, p); err == nil {
				p = r
			}
		}
		return strings.TrimSuffix(filepath.ToSlash(filepath.Clean(p)), "/")
	}
	specRel := rel(specDir)
	diagramRel := path.Join(specRel, spec.UseCaseDiagramFile)
	dependenciesRel := path.Join(specRel, spec.DependencyDiagramFile)
	testRoots, err := ResolveLayerPaths([]string{"at-test"}, cfg)
	if err != nil {
		return nil, err
	}
	for i, r := range testRoots {
		testRoots[i] = rel(r)
	}
	baseline := map[string]bool{}
	for id := range strings.SplitSeq(ctx.GetString(CtxKeyCoverageBaselineUseCases), ",") {
		if id = strings.TrimSpace(id); id != "" {
			baseline[id] = true
		}
	}
	writing := map[string]bool{
		strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID)):        true,
		strings.TrimSpace(ctx.GetString(CtxKeyDependencyToSpec)): true,
	}

	out, err := a.gitIn(a.deps.RepoPath, "diff", "-M", "--name-status", "HEAD", "--")
	if err != nil {
		return nil, fmt.Errorf("git diff HEAD: %w", err)
	}
	var changed []string
	for line := range strings.SplitSeq(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		status := fields[0]
		old, cur := fields[1], fields[len(fields)-1]
		if strings.HasPrefix(status, "A") {
			continue
		}
		if lineFile := lineGuardedFile(old, cur, diagramRel, dependenciesRel); lineFile != "" {
			lost, err := a.lostDiagramLines(old, cur, status, baseline)
			if err != nil {
				return nil, err
			}
			for _, l := range lost {
				changed = append(changed, fmt.Sprintf("%s: the line %q is changed or removed", lineFile, l))
			}
			continue
		}
		// A rename names both paths; the first that is existing coverage
		// is reported, once.
		for _, p := range []string{old, cur} {
			msg := ""
			if underDir(p, specRel) {
				if id := useCaseID.FindString(p); id != "" && baseline[id] && !writing[id] {
					msg = fmt.Sprintf("%s: the spec of %s is changed (%s)", p, id, status)
				}
			} else if underAny(p, testRoots) {
				msg = fmt.Sprintf("%s: an existing test file is changed (%s)", p, status)
			}
			if msg != "" {
				changed = append(changed, msg)
				break
			}
		}
	}
	return changed, nil
}

// lostDiagramLines returns the lines of the diagram's committed version (at
// old) that name a baseline use case and are missing from the working tree's
// version (at cur; deleted: every one).
func (a actions) lostDiagramLines(old, cur, status string, baseline map[string]bool) ([]string, error) {
	committed, err := a.gitIn(a.deps.RepoPath, "show", "HEAD:"+old)
	if err != nil {
		return nil, fmt.Errorf("git show HEAD:%s: %w", old, err)
	}
	now := map[string]int{}
	if !strings.HasPrefix(status, "D") {
		data, err := os.ReadFile(filepath.Join(a.deps.RepoPath, filepath.FromSlash(cur)))
		if err != nil {
			return nil, err
		}
		for l := range strings.SplitSeq(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			now[l]++
		}
	}
	var lost []string
	for l := range strings.SplitSeq(strings.ReplaceAll(string(committed), "\r\n", "\n"), "\n") {
		named := false
		for _, id := range useCaseID.FindAllString(l, -1) {
			if baseline[id] {
				named = true
				break
			}
		}
		if !named {
			continue
		}
		if now[l] > 0 {
			now[l]--
			continue
		}
		lost = append(lost, l)
	}
	return lost, nil
}

// lineGuardedFile returns the guarded file (the use case diagram or the
// legacy dependencies file) a diff entry from old to cur touches, "" for any
// other file.
func lineGuardedFile(old, cur string, files ...string) string {
	for _, f := range files {
		if cur == f || old == f {
			return f
		}
	}
	return ""
}

func underDir(p, dir string) bool {
	return dir != "" && dir != "." && (p == dir || strings.HasPrefix(p, dir+"/"))
}

func underAny(p string, dirs []string) bool {
	for _, d := range dirs {
		if underDir(p, d) {
			return true
		}
	}
	return false
}

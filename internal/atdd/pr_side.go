package atdd

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// PR side check (optivem/gh-optivem#292), the CI layer of scope enforcement:
// the hook guards the agent's edits, check-phase-scope the step's commit, and
// this check each PR, also catching work done outside the orchestrator. A
// story's tests PR (label `tests`) changes only the test side; its code PR
// (label `code`) changes no test-side file except the pending list. Every
// path comes from the repo's gh-optivem config, never a hard-coded layout.

// PR labels the side check reads (prstep.StoryTests / prstep.StoryCode).
const (
	PRSideTests = "tests"
	PRSideCode  = "code"
)

// PendingTestsFile is the expected-to-fail list (runner.PendingTestsFile,
// optivem/gh-optivem#288): the one test-side file a code PR changes, when the
// story's tests go green.
const PendingTestsFile = "system-test/pending-tests.txt"

// TestSidePaths returns the repo-relative test-side folders from cfg: the
// system-test tier's own folder (when it is a subfolder of the repo), every
// system-test.paths: entry except the use cases and guidelines folders, and
// the external systems' stub and simulator folders. Sorted, cleaned, unique.
func TestSidePaths(cfg *projectconfig.Config) []string {
	set := map[string]bool{}
	add := func(p string) {
		p = path.Clean(strings.TrimPrefix(strings.TrimSpace(p), "./"))
		if p == "" || p == "." || p == "/" {
			return
		}
		set[p] = true
	}
	if cfg == nil {
		return nil
	}
	add(cfg.SystemTest.Path)
	for key, p := range cfg.SystemTest.Paths {
		if key == projectconfig.UseCasesPathKey || key == projectconfig.GuidelinesPathKey {
			continue
		}
		add(p)
	}
	for key := range ExternalRegistryPathKeysInScope {
		if ps, ok := cfg.ExternalRegistryPaths(key); ok {
			for _, p := range ps {
				add(p)
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// PRSideViolations returns the changed files a PR labelled label may not
// change: for `tests`, every file outside the test side, the use cases
// folder (a story's criteria are merged into the use cases with its tests)
// and the pending list (it may sit above the system-test tier's folder);
// for `code`, every test-side file except the pending list. Any other label
// is not checked (nil). An error means the config gives no test side to
// check against.
func PRSideViolations(cfg *projectconfig.Config, label string, changed []string) ([]string, error) {
	if label != PRSideTests && label != PRSideCode {
		return nil, nil
	}
	side := TestSidePaths(cfg)
	if len(side) == 0 {
		return nil, fmt.Errorf("gh-optivem.yaml names no test-side path (system-test.path / system-test.paths:); the PR side check has nothing to check against")
	}
	useCases := []string{path.Clean(cfg.UseCasesPath())}
	var out []string
	for _, f := range changed {
		f = path.Clean(strings.TrimPrefix(strings.TrimSpace(f), "./"))
		if f == "" || f == "." {
			continue
		}
		testSide := under(f, side)
		switch label {
		case PRSideTests:
			if !testSide && !under(f, useCases) && !isPendingList(f) {
				out = append(out, f)
			}
		case PRSideCode:
			if testSide && !isPendingList(f) {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func under(f string, dirs []string) bool {
	for _, d := range dirs {
		if f == d || strings.HasPrefix(f, d+"/") {
			return true
		}
	}
	return false
}

func isPendingList(f string) bool {
	return f == PendingTestsFile || strings.HasSuffix(f, "/"+PendingTestsFile)
}

package actions

import (
	"fmt"
	"path/filepath"

	"github.com/optivem/gh-optivem/internal/atdd/process/verify/testcheck"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// ActionCheckWeakAssertions is the weak-assertion check on a use case's new
// acceptance tests once they pass (optivem/gh-optivem#287). Characterize runs
// it right after its acceptance tests verify green; the story flow can run it
// after its test side. The check itself is internal/atdd/process/verify/testcheck.
const ActionCheckWeakAssertions = "check-weak-assertions"

// testCheckInputs resolves the testcheck Inputs from the live context: the
// system-test language and the at-test roots (under the repo) from the
// config, the new tests from `test-names`.
func (a actions) testCheckInputs(ctx *statemachine.Context) (testcheck.Inputs, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return testcheck.Inputs{}, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	names := splitTestNames(ctx.GetString("test-names"))
	if len(names) == 0 {
		return testcheck.Inputs{}, fmt.Errorf("test-names is empty; the acceptance-test writer reports every test it added or modified, so it is empty only if that output was lost")
	}
	roots, err := ResolveLayerPaths([]string{"at-test"}, cfg)
	if err != nil {
		return testcheck.Inputs{}, err
	}
	if len(roots) == 0 {
		return testcheck.Inputs{}, fmt.Errorf("no at-test path configured")
	}
	for i, r := range roots {
		if !filepath.IsAbs(r) && a.deps.RepoPath != "" {
			roots[i] = filepath.Join(a.deps.RepoPath, r)
		}
	}
	return testcheck.Inputs{Lang: cfg.SystemTest.Lang, Roots: roots, Names: names}, nil
}

// checkWeakAssertions is the check-weak-assertions service task: it fails
// naming each new test that asserts no outcome, or only success / no error
// (State weak-assertion-tests lists them).
func (a actions) checkWeakAssertions(ctx *statemachine.Context) statemachine.Outcome {
	return testcheck.WeakAssertionsNode(a.testCheckInputs, a.deps.Out.Phase)(ctx)
}

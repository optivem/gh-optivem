package actions

import (
	"fmt"
	"path/filepath"
	"strings"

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

// The test checks' gate bindings on characterize (optivem/gh-optivem#358):
// false when the check found a weak (or not live) test, true when it passed.
const (
	CtxKeyWeakAssertionsOK = "weak-assertions-ok"
	CtxKeyTestsLive        = "tests-live"
)

// checkWeakAssertions is the check-weak-assertions service task: it fails
// naming each new test that asserts no outcome, or only success / no error
// (State weak-assertion-tests lists them). On characterize the finding goes
// to the weak-assertions-ok gate instead (gateTestCheck).
func (a actions) checkWeakAssertions(ctx *statemachine.Context) statemachine.Outcome {
	return gateTestCheck(ctx, testcheck.WeakAssertionsNode(a.testCheckInputs, a.deps.Out.Phase), testcheck.CtxKeyWeakAssertionTests, CtxKeyWeakAssertionsOK)
}

// gateTestCheck runs a test check and stamps okKey: false when it found a bad
// test (findingsKey names them), true when it passed. On characterize
// (optivem/gh-optivem#358) a finding does not fail the step: the finding
// becomes verify_failure_output (the fixer's input and the hand-off's
// failure) and the flow's gate routes it to one fixer retry, then a person.
// Elsewhere (the story flow) a finding fails the step as before. An error
// that is not a finding (no inputs, an unreadable file, a runner with no
// verdict) always fails the step.
func gateTestCheck(ctx *statemachine.Context, check statemachine.NodeFn, findingsKey, okKey string) statemachine.Outcome {
	ctx.Unset(findingsKey)
	ctx.Unset(okKey)
	out := check(ctx)
	if out.Err == nil {
		ctx.Set(okKey, true)
		return out
	}
	if strings.TrimSpace(ctx.GetString(findingsKey)) == "" {
		return out
	}
	ctx.Set(okKey, false)
	if on, _ := ctx.Get("characterize").(bool); on {
		ctx.Set("verify_failure_output", out.Err.Error())
		return statemachine.Outcome{}
	}
	return out
}

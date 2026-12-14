package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/verify/testcheck"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// ActionCheckTestsLive is the flipped-value liveness check on a use case's
// new acceptance tests once they pass (optivem/gh-optivem#310): characterize
// runs it after check-weak-assertions. The check itself is
// internal/atdd/process/verify/testcheck; its inputs come from
// testCheckInputs (testcheck_weak.go).
const ActionCheckTestsLive = "check-tests-live"

// checkTestsLive is the check-tests-live service task: each new test is run
// with its expected value flipped (the flipped tests of one file in one run),
// and the step fails naming each test that still passes (State
// not-live-tests). The system is still running from the verify. On
// characterize the finding goes to the tests-live gate instead
// (gateTestCheck, optivem/gh-optivem#358).
func (a actions) checkTestsLive(ctx *statemachine.Context) statemachine.Outcome {
	return gateTestCheck(ctx, testcheck.LivenessNode(a.liveCheckInputs, liveTestRunner{a: a}, a.deps.Out.Phase), testcheck.CtxKeyNotLiveTests, CtxKeyTestsLive)
}

// liveEnumLayers are the layers the liveness check also scans for enum
// declarations, so an enum expectation (often a DSL type) can be flipped
// (optivem/gh-optivem#336).
var liveEnumLayers = []string{"dsl-port", "dsl-core"}

// liveCheckInputs is testCheckInputs plus the DSL roots as SourceRoots; a
// DSL layer that is not configured is skipped.
func (a actions) liveCheckInputs(ctx *statemachine.Context) (testcheck.Inputs, error) {
	in, err := a.testCheckInputs(ctx)
	if err != nil {
		return in, err
	}
	for _, layer := range liveEnumLayers {
		paths, err := ResolveLayerPaths([]string{layer}, a.deps.Config)
		if err != nil {
			continue
		}
		for _, p := range paths {
			if !filepath.IsAbs(p) && a.deps.RepoPath != "" {
				p = filepath.Join(a.deps.RepoPath, p)
			}
			in.SourceRoots = append(in.SourceRoots, p)
		}
	}
	return in, nil
}

// liveTestRunner is the liveness check's real testcheck.TestRunner: a batch
// of acceptance tests in one `gh optivem system-test run`, judged on the same
// evidence as a verify run (classifyShellErr, then this run's test reports
// through classifyRedShape), and stricter: the reports are removed before the
// run, and a failed run must have a failing case for a requested test in the
// report it wrote. Only a test that ran and failed reads as failed; a runner
// that never started, a crash, a build failure (the flipped source does not
// compile) or a report with no failing case for any requested test is an
// error, never a failed test: otherwise a broken stack would count every test
// as live.
type liveTestRunner struct {
	a actions
}

func (r liveTestRunner) RunTests(_ context.Context, _ string, names []string) (map[string]bool, error) {
	name := strings.Join(names, ",")
	// Only this run's report may judge it: an earlier run's report (the
	// previous flipped test's) is removed first, so a run that writes none
	// has no verdict.
	if err := r.clearReports(); err != nil {
		return nil, fmt.Errorf("run %s: %w", name, err)
	}
	cmd := "gh optivem system-test run --suite=acceptance --test=" + shellEscape(name)
	started := time.Now()
	result, err := r.a.runShell(cmd)
	if err == nil {
		return map[string]bool{}, nil
	}
	failed := map[string]bool{}
	class, label := classifyShellErr(string(result.Stderr), err, false)
	if class != classInfra {
		ev, evErr := runner.FailuresInReports(r.a.deps.TestsConfig, r.a.deps.TestsCwd, r.a.verifySuiteIDs("acceptance"), started)
		switch {
		case evErr != nil:
			class, label = classInfra, "test report unreadable: "+evErr.Error()
		default:
			for _, n := range names {
				if failedCase(ev.Failures, n) {
					failed[n] = true
				}
			}
		}
		switch {
		case class == classInfra:
		case len(failed) == 0:
			class, label = classInfra, "this run's test report records no failing case for the tests (a build failure, a crash, or no report)"
		default:
			class, label = classifyRedShape(ev, string(result.Stdout)+"\n"+string(result.Stderr))
		}
	}
	if class == classInfra {
		return nil, fmt.Errorf("run %s: no verdict (%s): %w", name, label, err)
	}
	return failed, nil
}

// clearReports removes the acceptance suites' report files before a run.
func (r liveTestRunner) clearReports() error {
	tc := r.a.deps.TestsConfig
	if tc == nil {
		return nil
	}
	for _, id := range r.a.verifySuiteIDs("acceptance") {
		suite := tc.FindSuite(id)
		if suite == nil || suite.TestCountPath == "" {
			continue
		}
		dir := r.a.deps.TestsCwd
		if suite.Path != "" && suite.Path != "." {
			dir = filepath.Join(dir, suite.Path)
		}
		files, err := filepath.Glob(filepath.Join(dir, suite.TestCountPath))
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove the earlier report %s: %w", f, err)
			}
		}
	}
	return nil
}

// failedCase reports whether a failing case is the requested test (its name,
// or a qualified or parameterised form of it).
func failedCase(failures []runner.FailedTestCase, name string) bool {
	for _, f := range failures {
		if f.Name == name || containsName(f.Name, name) {
			return true
		}
	}
	return false
}

// containsName reports whether name occurs in s as a whole identifier: a
// qualified or decorated case name (Class.shouldX, shouldX(), "suite > shouldX")
// matches, but shouldPlaceOrderWithCoupon never matches shouldPlaceOrder.
func containsName(s, name string) bool {
	if name == "" {
		return false
	}
	for i := 0; ; {
		j := strings.Index(s[i:], name)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(name)
		if (start == 0 || !isIdentByte(s[start-1])) && (end == len(s) || !isIdentByte(s[end])) {
			return true
		}
		i = start + 1
	}
}

func isIdentByte(b byte) bool {
	return b == '_' || b == '$' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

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
// with its expected value flipped, and the step fails naming each test that
// still passes (State not-live-tests). The system is still running from the
// verify.
func (a actions) checkTestsLive(ctx *statemachine.Context) statemachine.Outcome {
	return testcheck.LivenessNode(a.testCheckInputs, liveTestRunner{a: a}, a.deps.Out.Phase)(ctx)
}

// liveTestRunner is the liveness check's real testcheck.TestRunner: one
// acceptance test through `gh optivem system-test run`, judged on the same
// evidence as a verify run (classifyShellErr, then this run's test reports
// through classifyRedShape), and stricter: the reports are removed before the
// run, and a failed run must have a failing case for the requested test in
// the report it wrote. Only a test that ran and failed reads as failed; a
// runner that never started, a crash, a build failure (the flipped source does
// not compile) or a report with no failing case for the test is an error,
// never a failed test: otherwise a broken stack would count every test as
// live.
type liveTestRunner struct {
	a actions
}

func (r liveTestRunner) RunTest(_ context.Context, _ string, name string) (bool, error) {
	// Only this run's report may judge it: an earlier run's report (the
	// previous flipped test's) is removed first, so a run that writes none
	// has no verdict.
	if err := r.clearReports(); err != nil {
		return false, fmt.Errorf("run %s: %w", name, err)
	}
	cmd := "gh optivem system-test run --suite=acceptance --test=" + shellEscape(name)
	started := time.Now()
	result, err := r.a.runShell(cmd)
	if err == nil {
		return true, nil
	}
	class, label := classifyShellErr(string(result.Stderr), err, false)
	if class != classInfra {
		ev, evErr := runner.FailuresInReports(r.a.deps.TestsConfig, r.a.deps.TestsCwd, r.a.verifySuiteIDs("acceptance"), started)
		switch {
		case evErr != nil:
			class, label = classInfra, "test report unreadable: "+evErr.Error()
		case !failedCase(ev.Failures, name):
			class, label = classInfra, "this run's test report records no failing case for the test (a build failure, a crash, or no report)"
		default:
			class, label = classifyRedShape(ev, string(result.Stdout)+"\n"+string(result.Stderr))
		}
	}
	if class == classInfra {
		return false, fmt.Errorf("run %s: no verdict (%s): %w", name, label, err)
	}
	return false, nil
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
		if f.Name == name || strings.Contains(f.Name, name) {
			return true
		}
	}
	return false
}

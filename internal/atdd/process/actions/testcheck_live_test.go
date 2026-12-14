package actions

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// optivem/gh-optivem#310: check-tests-live resolves the new tests from
// test-names and the at-test root under the repo, runs each with its expected
// value flipped and fails naming a test that still passes.
func TestCheckTestsLiveAction(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, "system-test", "acceptance")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "class OrderTest {\n    @Test\n    void shouldPlaceOrder() {\n        scenario.when().placeOrder().then().order().hasTotal(\"100.00\");\n    }\n}\n"
	file := filepath.Join(dir, "OrderTest.java")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Lang = projectconfig.LangJava
	cfg.SystemTest.Paths = map[string]string{"at-test": filepath.Join("system-test", "acceptance")}
	// The run passes (exit 0) whatever the test expects: not live.
	sh := &fakeShell{}
	a := newActions(Deps{Config: cfg, RepoPath: repo, Shell: sh, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	ctx := statemachine.NewContext()
	ctx.Set("test-names", []string{"shouldPlaceOrder"})
	o := a.checkTestsLive(ctx)
	if o.Err != nil {
		t.Errorf("a finding: err = %v, want none (the gate routes it)", o.Err)
	}
	if got := ctx.GetString("verify_failure_output"); !strings.Contains(got, "shouldPlaceOrder") {
		t.Errorf("a test that passes whatever it expects: verify_failure_output = %q, want it named", got)
	}
	if got := ctx.GetString("not-live-tests"); got != "shouldPlaceOrder" {
		t.Errorf("not-live-tests = %q", got)
	}
	if want := "gh optivem system-test run --suite=acceptance --test=shouldPlaceOrder"; len(sh.calls) != 1 || sh.calls[0] != want {
		t.Errorf("commands = %q, want [%q]", sh.calls, want)
	}
	if b, _ := os.ReadFile(file); string(b) != src {
		t.Errorf("the test file is not restored:\n%s", b)
	}
}

// optivem/gh-optivem#310: the liveness check's real runner runs one test; only
// a run whose fresh report records a failing case for that test reads as "the
// test failed". A runner that never started, a crash, a stale report or a
// failed run with no failing case in its report (a build failure) is an
// error, so a broken stack never counts a test as live.
func TestLiveTestRunner(t *testing.T) {
	const failedReport = `{"suites":[{"specs":[{"title":"shouldX","tests":[{"results":[{"status":"failed","error":{"message":"Error: expect(received).toBe(expected)"}}]}]}]}]}`
	for _, tc := range []struct {
		name       string
		exitErr    error
		stderr     string
		report     string // written by this run
		stale      string // on disk before the run
		wantPassed bool
		wantErr    bool
	}{
		{name: "passes", wantPassed: true},
		{name: "fails at its assertion", exitErr: errors.New("exit 1"), stderr: "1 failed", report: failedReport},
		{name: "harness not installed", exitErr: errors.New("exit 1"), stderr: "Could not resolve all dependencies", report: failedReport, wantErr: true},
		{name: "build failure, no report", exitErr: errors.New("exit 1"), stderr: "error: ';' expected", wantErr: true},
		{name: "crash", exitErr: errors.New("exit 1"), stderr: "1 failed", report: `{"suites":[{"specs":[{"title":"shouldX","tests":[{"results":[{"status":"failed","error":{"message":"connect ECONNREFUSED 127.0.0.1:8080"}}]}]}]}]}`, wantErr: true},
		{name: "stale report of the previous test", exitErr: errors.New("exit 1"), stderr: "1 failed", stale: failedReport, wantErr: true},
		{name: "another test failed", exitErr: errors.New("exit 1"), stderr: "1 failed", report: strings.ReplaceAll(failedReport, "shouldX", "shouldY"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			report := filepath.Join(dir, "results.json")
			if tc.stale != "" {
				if err := os.WriteFile(report, []byte(tc.stale), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// The acceptance group of a one-channel (api) project.
			cfg := &runner.TestsConfig{Suites: []runner.Suite{
				{ID: "acceptance-parallel-api", Name: "acceptance-parallel-api", Path: ".", TestCountPath: "results.json"},
				{ID: "acceptance-isolated-api", Name: "acceptance-isolated-api", Path: ".", TestCountPath: "isolated.json"},
			}}
			sh := &reportShell{fakeShell: fakeShell{stderr: []byte(tc.stderr), err: tc.exitErr}}
			if tc.report != "" {
				sh.onRun = func() {
					if err := os.WriteFile(report, []byte(tc.report), 0o644); err != nil {
						t.Error(err)
					}
				}
			}
			if tc.exitErr != nil {
				sh.exitCode = 1
			}
			a := newActions(Deps{Shell: sh, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, TestsConfig: cfg, TestsCwd: dir, Config: &projectconfig.Config{Channels: []string{"api"}}})
			failed, err := liveTestRunner{a: a}.RunTests(context.Background(), "java", []string{"shouldX"})
			if passed := err == nil && !failed["shouldX"]; passed != tc.wantPassed || (err != nil) != tc.wantErr {
				t.Errorf("RunTests = %v, %v; want passed %v, error %v", failed, err, tc.wantPassed, tc.wantErr)
			}
			if want := "gh optivem system-test run --suite=acceptance --test=shouldX"; len(sh.calls) != 1 || sh.calls[0] != want {
				t.Errorf("commands = %q, want [%q]", sh.calls, want)
			}
		})
	}
}

// reportShell runs the run's side effects (its report) before answering.
type reportShell struct {
	fakeShell
	onRun func()
}

func (g *reportShell) Run(ctx context.Context, cmd string) (ShellResult, error) {
	if g.onRun != nil {
		g.onRun()
	}
	return g.fakeShell.Run(ctx, cmd)
}

// optivem/gh-optivem#336: the flipped tests of one file run in one batch; the
// run's report tells which of them failed (live) and which still passed.
func TestLiveTestRunnerBatch(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "results.json")
	const batchReport = `{"suites":[{"specs":[{"title":"shouldX","tests":[{"results":[{"status":"failed","error":{"message":"Error: expect(received).toBe(expected)"}}]}]},{"title":"shouldY","tests":[{"results":[{"status":"passed"}]}]}]}]}`
	cfg := &runner.TestsConfig{Suites: []runner.Suite{
		{ID: "acceptance-parallel-api", Name: "acceptance-parallel-api", Path: ".", TestCountPath: "results.json"},
	}}
	sh := &reportShell{fakeShell: fakeShell{stderr: []byte("1 failed"), err: errors.New("exit 1"), exitCode: 1}, onRun: func() {
		if err := os.WriteFile(report, []byte(batchReport), 0o644); err != nil {
			t.Error(err)
		}
	}}
	a := newActions(Deps{Shell: sh, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, TestsConfig: cfg, TestsCwd: dir, Config: &projectconfig.Config{Channels: []string{"api"}}})
	failed, err := liveTestRunner{a: a}.RunTests(context.Background(), "java", []string{"shouldX", "shouldY"})
	if err != nil {
		t.Fatal(err)
	}
	if !failed["shouldX"] || failed["shouldY"] {
		t.Errorf("failed = %v, want only shouldX", failed)
	}
	if want := "gh optivem system-test run --suite=acceptance --test=shouldX,shouldY"; len(sh.calls) != 1 || sh.calls[0] != want {
		t.Errorf("commands = %q, want [%q]", sh.calls, want)
	}
}

// A failing case only counts for the test it names as a whole identifier, so
// a failing shouldPlaceOrderWithCoupon never makes shouldPlaceOrder look live.
func TestFailedCaseMatchesWholeNames(t *testing.T) {
	failures := []runner.FailedTestCase{{Name: "OrderTest.shouldPlaceOrderWithCoupon()"}}
	if failedCase(failures, "shouldPlaceOrder") {
		t.Error("shouldPlaceOrder matched shouldPlaceOrderWithCoupon")
	}
	for _, name := range []string{"shouldPlaceOrderWithCoupon", "OrderTest.shouldPlaceOrderWithCoupon()"} {
		if !failedCase(failures, name) {
			t.Errorf("%s did not match its own failure", name)
		}
	}
	if !failedCase([]runner.FailedTestCase{{Name: "orders > shouldPlaceOrder"}}, "shouldPlaceOrder") {
		t.Error("a suite-qualified name did not match")
	}
}

// verify_redshape.go — "is this non-zero test run a real red?" check.
//
// classifyShellErr (verify_classify.go) only recognises a runner that never
// started. A runner that started but whose tests then CRASHED — a browser that
// cannot launch (missing Chromium libs → Playwright TargetClosedError), a test
// host abort, a worker OOM, the SUT refusing connections — still exits
// non-zero, and used to read as test-outcome=fail. verify-tests-fail then
// accepted it as the expected red ("Tests Fail Verified") without a single
// test having reached its assertion. This file closes that hole: a non-zero
// run counts as red only when the evidence shows tests executed and failed for
// a test-level reason. Anything else is reclassified infra, which both
// verify-tests-* processes already route to TESTS_INFRA_HALT.
//
// Evidence, strongest first:
//
//  1. Structured: the selected suites' machine-readable reports (TestCountPath:
//     JUnit XML / TRX / Playwright JSON) written by THIS run. Red requires at
//     least one failed test case, no run-level global error, and no failed
//     case whose detail carries a crash signature.
//  2. Fallback (no tests.yaml wired, or a selected suite lacks TestCountPath and
//     the fresh reports show no failure): scan the captured stdout+stderr for
//     the same crash signatures.
//
// "Test-level reason" is deliberately broader than a literal assertion type:
// the expected red of an acceptance test is often an unimplemented DSL or
// System Driver stub exception, not an AssertionError, so requiring an
// assertion exception class would reject every legitimate red. The story's
// test side is stricter per criterion: see classifyRightRed below.
package actions

import (
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/build/runner"
)

// crashPatterns are failure signatures that mean the test could not reach its
// assertion because the environment broke — never a statement about the SUT's
// behaviour. Order only affects which label surfaces.
var crashPatterns = []infraPattern{
	{
		label: "browser could not launch / crashed (Playwright target closed) — check the browser and its system dependencies are installed",
		re: regexp.MustCompile(`(?i)(TargetClosedError|TargetClosedException|target page, context or browser has been closed|` +
			`host system is missing dependencies|browserType\.launch|executable doesn't exist at|error while loading shared libraries|failed to launch (the )?browser)`),
	},
	{
		label: "test process crashed or was aborted before reporting a verdict",
		re: regexp.MustCompile(`(?i)(worker process exited unexpectedly|test host process crashed|the active test run was aborted|` +
			`process 'gradle test executor \d+' finished with non-zero exit value|OutOfMemoryError|JavaScript heap out of memory)`),
	},
	{
		label: "system under test unreachable (connection refused) — is the system running?",
		re: regexp.MustCompile(`(?i)(ECONNREFUSED|connection refused|java\.net\.ConnectException|actively refused it|` +
			`net::ERR_(CONNECTION_(REFUSED|RESET|TIMED_OUT|CLOSED)|NAME_NOT_RESOLVED|ADDRESS_UNREACHABLE)|` +
			`ECONNRESET|connection reset|ENOTFOUND|UnknownHostException|SocketTimeoutException)`),
	},
}

func matchCrash(s string) (string, bool) {
	for _, p := range crashPatterns {
		if p.re.MatchString(s) {
			return p.label, true
		}
	}
	return "", false
}

// Labels for the structured "no verdict" cases.
const (
	labelNoReport  = "tests did not run — no test report was written by this run (crash, build error, or runner abort), so the failure is not a red"
	labelNoFailure = "test run failed but its report records no failing test — the failure is outside any test (crash, teardown, or runner error), so it is not a red"
	labelGlobalErr = "test run aborted with a run-level error (e.g. global setup) before per-test verdicts — not a red"
)

// classifyRedShape decides whether a non-zero test run (already judged not
// infra by classifyShellErr) is a genuine red. It returns (classRed, "") or
// (classInfra, label). output is the captured stdout+stderr, used only by the
// fallback path.
func classifyRedShape(ev runner.ReportFailures, output string) (failureClass, string) {
	if len(ev.GlobalErrors) > 0 {
		if label, ok := firstCrash(ev.GlobalErrors); ok {
			return classInfra, label
		}
		return classInfra, labelGlobalErr
	}
	if len(ev.Failures) > 0 {
		return classifyFailures(ev.Failures)
	}
	if ev.Complete {
		return classInfra, completeNoFailureLabel(ev)
	}
	if label, ok := matchCrash(output); ok {
		return classInfra, label
	}
	return classRed, ""
}

// firstCrash returns the label of the first string matching a crash pattern.
func firstCrash(details []string) (string, bool) {
	for _, d := range details {
		if label, ok := matchCrash(d); ok {
			return label, true
		}
	}
	return "", false
}

// classifyFailures judges a run whose report records failing tests.
func classifyFailures(failures []runner.FailedTestCase) (failureClass, string) {
	// Conservative: one crashed case taints the run. A crashed channel
	// (e.g. UI) would otherwise hide behind a legitimate red on another
	// (e.g. API), leaving that channel's red unverified.
	for _, f := range failures {
		if label, ok := matchCrash(f.Detail); ok {
			return classInfra, label
		}
	}
	return classRed, ""
}

// completeNoFailureLabel labels a complete report set that records no failing
// test: no fresh report at all, or reports with no failure in them.
func completeNoFailureLabel(ev runner.ReportFailures) string {
	if ev.FreshReports == 0 {
		return labelNoReport
	}
	return labelNoFailure
}

// ---- Right red per criterion (optivem/gh-optivem#286) -----------------------
//
// classifyRedShape accepts a stub exception as red on purpose: the per-layer
// cascades (cover-system-behavior, the --target slices) verify red while a
// `TODO: DSL` or `TODO: System Driver` stub is still pending. The story's test
// side writes the tests, the DSL and every touched driver adapter in one go,
// so after it each new criterion must fail because the BEHAVIOUR is missing:
// an assertion failure, or a response showing it (404, an unknown UI element).
// check-story-criteria-not-passing (story_criteria.go) runs classifyRightRed on
// the failure detail of each failing test the runner's report links to a story
// criterion. This is the acceptance-level stand-in for mutation testing.

// brokenTestSidePattern is one row of the broken-test-side table: the
// languages it is written for (documentation only: the exception names do not
// collide, so every row is tried on every report), the reason the check
// prints, and the match.
type brokenTestSidePattern struct {
	langs  string
	reason string
	re     *regexp.Regexp
}

// brokenTestSidePatterns is the short list of failure signatures that mean
// the test side is broken, not that the behaviour is missing (decision of
// 2026-12-12: classify from the runner's report, per language). Anything else
// a failing test reports (an assertion error, a 404, a locator that finds no
// element) is the right red. The crash signatures of crashPatterns are checked
// too (brokenTestSide).
var brokenTestSidePatterns = []brokenTestSidePattern{
	{
		langs:  "all (the stub markers the writer agents leave)",
		reason: "a stub was reached (the test side is unfinished)",
		re:     regexp.MustCompile(`TODO: (DSL|System Driver)`),
	},
	{
		langs:  "java, dotnet, typescript",
		reason: "a not-implemented exception was thrown (the test side is unfinished)",
		re:     regexp.MustCompile(`\b(UnsupportedOperationException|NotImplemented(Exception|Error))\b`),
	},
	{
		// A 5xx answer means the system is down or erroring, not that the
		// behaviour is missing (that is a 404 or an unknown UI element).
		// Status-code shapes only, so a bare number in a message never matches.
		langs:  "all",
		reason: "the system answered with a server error (5xx), not missing behaviour",
		re: regexp.MustCompile(`(?i)(\b5\d\d (Internal Server Error|Not Implemented|Bad Gateway|Service Unavailable|Gateway Time-?out)\b|` +
			`\b(Internal Server Error|Bad Gateway|Service Unavailable|Gateway Time-?out)\b|` +
			`\b(HTTP|status( code)?)[ :=/]*5\d\d\b|\bbut (was|got|received)[ :<]*5\d\d\b|\bReceived:\s*5\d\d\b)`),
	},
	{
		langs:  "java",
		reason: "the test code does not compile or link",
		re:     regexp.MustCompile(`(Unresolved compilation problem|\bNoClassDefFoundError\b|\bNoSuchMethodError\b|\bNoSuchFieldError\b|\bClassNotFoundException\b|\bAbstractMethodError\b)`),
	},
	{
		langs:  "dotnet",
		reason: "the test code does not compile or link",
		re:     regexp.MustCompile(`(\berror CS\d{4}\b|\bTypeLoadException\b|\bMissingMethodException\b|\bMissingFieldException\b|Could not load (file or assembly|type))`),
	},
	{
		langs:  "typescript",
		reason: "the test code does not compile or load",
		re:     regexp.MustCompile(`(\berror TS\d{4}\b|\bSyntaxError\b|\bReferenceError\b|\bis not a function\b)`),
	},
	{
		langs:  "java",
		reason: "the test code crashed",
		re:     regexp.MustCompile(`(\bNullPointerException\b|\bClassCastException\b|\bStackOverflowError\b|\b(Array)?IndexOutOfBoundsException\b)`),
	},
	{
		langs:  "dotnet",
		reason: "the test code crashed",
		re:     regexp.MustCompile(`(\bNullReferenceException\b|\bInvalidCastException\b|\bStackOverflowException\b|\bIndexOutOfRangeException\b)`),
	},
	{
		langs:  "typescript",
		reason: "the test code crashed",
		re:     regexp.MustCompile(`(\bTypeError\b|\bRangeError\b)`),
	},
}

// classifyRightRed reports whether one failing test's detail (failure type,
// message and body from the runner's report) is the right red. When it is not,
// reason names why, with the matched text. An empty detail (a bare
// <failure/>: a killed runner, a truncated report) is indeterminate, so it
// is not the right red either.
func classifyRightRed(detail string) (ok bool, reason string) {
	if strings.TrimSpace(detail) == "" {
		return false, "the failure report has no detail, so it can't show the right red"
	}
	for _, p := range brokenTestSidePatterns {
		if m := p.re.FindString(detail); m != "" {
			return false, p.reason + " (" + m + ")"
		}
	}
	if label, crashed := matchCrash(detail); crashed {
		return false, label
	}
	return true, ""
}

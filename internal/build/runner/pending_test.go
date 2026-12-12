package runner

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParsePendingTests(t *testing.T) {
	got, err := ParsePendingTests("# header\n\nshouldA #12 2026-12-01\nShouldB optivem/shop#7 2026-12-02\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "shouldA" || got[0].Issue != "#12" || got[1].Issue != "optivem/shop#7" {
		t.Fatalf("got %+v", got)
	}
	if got[1].String() != "ShouldB optivem/shop#7 2026-12-02" {
		t.Fatalf("String() = %q", got[1].String())
	}
	for _, bad := range []string{"shouldA 2026-12-01", "shouldA 12 2026-12-01", "shouldA #12 12/01/2026"} {
		if _, err := ParsePendingTests(bad); err == nil {
			t.Errorf("ParsePendingTests(%q): want error", bad)
		}
	}
	round, err := ParsePendingTests(FormatPendingTests(got))
	if err != nil || len(round) != 2 {
		t.Fatalf("round trip: %v %+v", err, round)
	}
}

func TestPendingTestMatches(t *testing.T) {
	for _, c := range []struct {
		name, caseName string
		want           bool
	}{
		{"shouldA", "shouldA", true},
		{"shouldA", "shouldA() [Channel: UI]", true},
		{"shouldA", "Shop.Tests.OrderTest.ShouldA(channel: \"API\")", true},
		{"should apply fee", "should apply fee", true},
		{"should apply fee", "should apply fee_$channel", true},
		{"shouldA", "shouldAB", false},
		{"shouldA", "shouldB", false},
	} {
		if got := PendingTestMatches(c.name, c.caseName); got != c.want {
			t.Errorf("PendingTestMatches(%q, %q) = %v, want %v", c.name, c.caseName, got, c.want)
		}
	}
}

func TestJudgePending(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	pending := []PendingTest{
		{Name: "shouldA", Issue: "#1", Added: now.AddDate(0, 0, -2)},
		{Name: "shouldB", Issue: "#2", Added: now.AddDate(0, 0, -15)},
	}
	v := JudgePending(pending, []string{"shouldA()", "shouldB()"}, map[string]bool{"shouldA": true, "shouldB": true}, now)
	if !v.OnlyPendingFailed || len(v.Passing) != 0 {
		t.Fatalf("listed failures: %+v", v)
	}
	if len(v.Stale) != 1 || v.Stale[0].Name != "shouldB" {
		t.Fatalf("stale = %+v", v.Stale)
	}
	if err := v.Err(); err == nil || !strings.Contains(err.Error(), "shouldB (#2)") || !strings.Contains(err.Error(), "more than 14 days") {
		t.Fatalf("stale error = %v", err)
	}

	v = JudgePending(pending[:1], nil, map[string]bool{"shouldA": true}, now)
	if err := v.Err(); err == nil || !strings.Contains(err.Error(), "shouldA (#1) now passes: remove it from the pending list") {
		t.Fatalf("passing error = %v", err)
	}

	v = JudgePending(pending[:1], []string{"shouldA", "shouldC"}, map[string]bool{"shouldA": true, "shouldC": true}, now)
	if v.OnlyPendingFailed || len(v.Unlisted) != 1 || v.Unlisted[0] != "shouldC" {
		t.Fatalf("unlisted failure: %+v", v)
	}
}

func TestFindPendingTestsFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(root, "system-test", "java")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := FindPendingTestsFile(cwd); got != "" {
		t.Fatalf("no list: got %q", got)
	}
	list := filepath.Join(root, "system-test", "pending-tests.txt")
	if err := os.WriteFile(list, []byte("shouldA #1 2026-12-01\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindPendingTestsFile(cwd); got != list {
		t.Fatalf("got %q, want %q", got, list)
	}
}

// pendingRun sets up a repo whose one suite writes report and exits with the
// given command, and a pending list naming listed tests added daysAgo.
func pendingRun(t *testing.T, command, report, listed string, daysAgo int) (*TestsConfig, string) {
	t.Helper()
	root := t.TempDir()
	cwd := filepath.Join(root, "system-test")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "TEST-results.xml"), []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	if listed != "" {
		added := time.Now().AddDate(0, 0, -daysAgo).Format("2006-01-02")
		if err := os.WriteFile(filepath.Join(cwd, "pending-tests.txt"), []byte(listed+" #9 "+added+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &TestsConfig{Suites: []Suite{{
		ID: "acc", Name: "acc", Command: command, Path: ".", TestCountPath: "TEST-results.xml",
	}}}, cwd
}

const failingCommand = "go no-such-subcommand"

func junitWith(failing string) string {
	return `<testsuite name="s" tests="2"><testcase name="shouldPass()" classname="c"/>` +
		`<testcase name="` + failing + `()" classname="c"><failure message="boom"/></testcase></testsuite>`
}

func TestRunTestsListedFailureIsExpected(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err != nil {
		t.Fatalf("a listed test that fails must not fail the build, got: %v", err)
	}
}

func TestRunTestsUnlistedFailureStillFails(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldOther", 1)
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err == nil {
		t.Fatal("an unlisted failure must fail the build")
	}
}

func TestRunTestsListedPassingTestFails(t *testing.T) {
	tests, cwd := pendingRun(t, "go version", `<testsuite name="s" tests="1"><testcase name="shouldPass()" classname="c"/></testsuite>`, "shouldPass", 1)
	err := RunTests(nil, tests, cwd, cwd, TestOptions{})
	if err == nil || !strings.Contains(err.Error(), "shouldPass (#9) now passes: remove it from the pending list") {
		t.Fatalf("want the remove-from-pending-list failure, got: %v", err)
	}
}

func TestRunTestsStalePendingTestFails(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 15)
	err := RunTests(nil, tests, cwd, cwd, TestOptions{})
	if err == nil || !strings.Contains(err.Error(), "shouldFail (#9)") || !strings.Contains(err.Error(), "more than 14 days") {
		t.Fatalf("want the stale failure naming test and issue, got: %v", err)
	}
}

func TestRunTestsNamedRunIgnoresPendingList(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	tests.TestFilter = "<test>"
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{Test: []string{"shouldFail"}}); err == nil {
		t.Fatal("a named (verify) run reports the raw red, pending or not")
	}
}

// A failed full run is excused only when every suite wrote a fresh report: a
// suite whose report is stale (it crashed before writing) hides its failure
// even when another suite's report shows only listed failures.
func TestRunTestsStaleSuiteReportIsNotExcused(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	stale := filepath.Join(cwd, "TEST-crashed.xml")
	if err := os.WriteFile(stale, []byte(`<testsuite name="s" tests="1"><testcase name="old()" classname="c"/></testsuite>`), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	tests.Suites = append([]Suite{{ID: "crash", Name: "crash", Command: failingCommand, Path: ".", TestCountPath: "TEST-crashed.xml"}}, tests.Suites...)
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err == nil {
		t.Fatal("a suite with a stale report must not be excused by another suite's pending failures")
	}
}

// A run with a suite that wrote no report at all is not excused either.
func TestRunTestsMissingSuiteReportIsNotExcused(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	tests.Suites = append(tests.Suites, Suite{ID: "noreport", Name: "noreport", Command: failingCommand, Path: ".", TestCountPath: "TEST-never.xml"})
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err == nil {
		t.Fatal("a suite with no report must not be excused")
	}
}

// An interrupted run is never excused, whatever the reports say.
func TestRunTestsInterruptedRunIsNotExcused(t *testing.T) {
	t.Cleanup(resetInterrupt)
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	Interrupt(syscall.SIGINT)
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err == nil {
		t.Fatal("an interrupted run must fail")
	}
}

// Every suite fresh with only listed failures: excused.
func TestRunTestsAllSuitesFreshWithPendingFailuresIsExcused(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	second := filepath.Join(cwd, "TEST-second.xml")
	if err := os.WriteFile(second, []byte(junitWith("shouldFail")), 0o644); err != nil {
		t.Fatal(err)
	}
	tests.Suites = append(tests.Suites, Suite{ID: "acc2", Name: "acc2", Command: failingCommand, Path: ".", TestCountPath: "TEST-second.xml"})
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err != nil {
		t.Fatalf("every suite fresh with only listed failures must be excused, got: %v", err)
	}
}

// A suite that exited non-zero while its own fresh report shows no failure (a
// crash after the report was written) is never excused by another suite's
// pending failures.
func TestRunTestsFailedSuiteWithoutListedFailureIsNotExcused(t *testing.T) {
	tests, cwd := pendingRun(t, failingCommand, junitWith("shouldFail"), "shouldFail", 1)
	clean := filepath.Join(cwd, "TEST-clean.xml")
	if err := os.WriteFile(clean, []byte(`<testsuite name="s" tests="1"><testcase name="shouldPass()" classname="c"/></testsuite>`), 0o644); err != nil {
		t.Fatal(err)
	}
	tests.Suites = append(tests.Suites, Suite{ID: "crashed-late", Name: "crashed-late", Command: failingCommand, Path: ".", TestCountPath: "TEST-clean.xml"})
	if err := RunTests(nil, tests, cwd, cwd, TestOptions{}); err == nil {
		t.Fatal("a failed suite with no listed failure in its report must not be excused")
	}
}

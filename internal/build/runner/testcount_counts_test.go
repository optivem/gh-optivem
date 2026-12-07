package runner

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCountsReport(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// captureStdout runs fn with os.Stdout redirected and returns what it wrote.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		var b bytes.Buffer
		_, _ = io.Copy(&b, r)
		done <- b.String()
	}()
	defer func() { os.Stdout = orig }()
	fn()
	w.Close()
	os.Stdout = orig
	return <-done
}

func TestReadTestCountsPerFormat(t *testing.T) {
	dir := t.TempDir()
	cutoff := time.Now().Add(-time.Minute)
	cases := []struct {
		name, file, body string
		want             TestCounts
	}{
		{"trx", "r.trx",
			`<TestRun><ResultSummary><Counters total="12" executed="10" passed="5" failed="2" error="1" timeout="1" aborted="1" notExecuted="2"/></ResultSummary></TestRun>`,
			TestCounts{Passed: 5, Failed: 5, Skipped: 2}},
		{"junit bare", "r.xml",
			`<testsuite tests="10" failures="2" errors="1" skipped="3"></testsuite>`,
			TestCounts{Passed: 4, Failed: 3, Skipped: 3}},
		{"junit wrapped", "w.xml",
			`<testsuites><testsuite tests="4" failures="1" skipped="1"/><testsuite tests="3" errors="1"/></testsuites>`,
			TestCounts{Passed: 4, Failed: 2, Skipped: 1}},
		{"playwright", "r.json",
			`{"stats":{"expected":6,"unexpected":2,"flaky":1,"skipped":3}}`,
			TestCounts{Passed: 7, Failed: 2, Skipped: 3, Flaky: 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(dir, c.file)
			writeCountsReport(t, p, c.body)
			got, ok, reason, err := readTestCounts(p, cutoff)
			if err != nil || !ok {
				t.Fatalf("readTestCounts: ok=%v reason=%q err=%v", ok, reason, err)
			}
			if got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestReadTestCountsJUnitDirSumsFreshFilesOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "results")
	writeCountsReport(t, filepath.Join(dir, "A.xml"), `<testsuite tests="3" failures="1"/>`)
	writeCountsReport(t, filepath.Join(dir, "B.xml"), `<testsuite tests="2" skipped="1"/>`)
	old := filepath.Join(dir, "Old.xml")
	writeCountsReport(t, old, `<testsuite tests="50" failures="50"/>`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	got, ok, _, err := readTestCounts(dir, time.Now().Add(-time.Minute))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if want := (TestCounts{Passed: 3, Failed: 1, Skipped: 1}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestReadTestCountsStaleOrMissingIsUnavailable(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "r.xml")
	if _, ok, reason, err := readTestCounts(p, time.Now()); err != nil || ok || !strings.Contains(reason, "no report at") {
		t.Fatalf("missing: ok=%v reason=%q err=%v", ok, reason, err)
	}
	writeCountsReport(t, p, `<testsuite tests="9"/>`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, past, past); err != nil {
		t.Fatal(err)
	}
	if _, ok, reason, err := readTestCounts(p, time.Now().Add(-time.Minute)); err != nil || ok || !strings.Contains(reason, "older than this run") {
		t.Fatalf("stale: ok=%v reason=%q err=%v", ok, reason, err)
	}
}

func TestTestCountsString(t *testing.T) {
	if got := (TestCounts{Passed: 3, Failed: 1, Skipped: 2}).String(); got != "passed 3, failed 1, skipped 2" {
		t.Errorf("got %q", got)
	}
	if got := (TestCounts{Passed: 3, Flaky: 1}).String(); got != "passed 3, failed 0, skipped 0 (flaky 1)" {
		t.Errorf("got %q", got)
	}
}

// TestRunTestsPrintsPerSuiteCountsAndTotals: each suite ends with its counts
// line (also a failed suite), a suite without a fresh report prints
// "counts unavailable (...)", and the closing table has Passed / Failed /
// Skipped columns and a Total row.
func TestRunTestsPrintsPerSuiteCountsAndTotals(t *testing.T) {
	dir := t.TempDir()
	writeCountsReport(t, filepath.Join(dir, "ok.xml"), `<testsuite tests="4" skipped="1"/>`)
	writeCountsReport(t, filepath.Join(dir, "bad.xml"), `<testsuite tests="3" failures="2"/>`)
	stale := filepath.Join(dir, "stale.xml")
	writeCountsReport(t, stale, `<testsuite tests="99"/>`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	tests := &TestsConfig{Suites: []Suite{
		{ID: "ok", Name: "ok-suite", Command: "go version", Path: ".", TestCountPath: "ok.xml"},
		{ID: "bad", Name: "bad-suite", Command: "go no-such-subcommand", Path: ".", TestCountPath: "bad.xml"},
		{ID: "stale", Name: "stale-suite", Command: "go no-such-subcommand", Path: ".", TestCountPath: "stale.xml"},
		{ID: "none", Name: "none-suite", Command: "go version", Path: "."},
	}}
	var runErr error
	out := captureStdout(t, func() { runErr = RunTests(nil, tests, dir, dir, TestOptions{}) })
	if runErr == nil {
		t.Fatal("want the failed suite's error")
	}
	for _, want := range []string{
		"ok-suite: passed 3, failed 0, skipped 1\n",
		"bad-suite: passed 1, failed 2, skipped 0\n",
		"stale-suite: counts unavailable (report at " + stale + " is older than this run)\n",
		"none-suite: counts unavailable (no testCountPath in tests.yaml)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n%s", want, out)
		}
	}
	table := out[strings.Index(out, "Suite Results:"):]
	header := strings.Fields(strings.Split(table, "\n")[2])
	if strings.Join(header, " ") != "Suite Status Passed Failed Skipped Duration" {
		t.Errorf("header = %v", header)
	}
	var totalRow []string
	for _, line := range strings.Split(table, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "Total" {
			totalRow = f
		}
	}
	if len(totalRow) != 7 || totalRow[1] != "(partial)" || totalRow[2] != "FAILED" || totalRow[3] != "4" || totalRow[4] != "2" || totalRow[5] != "1" {
		t.Errorf("Total row = %v, want Total (partial) FAILED 4 2 1 <dur>", totalRow)
	}
	if !strings.Contains(table, "stale-suite") || !strings.Contains(table, " -  ") {
		t.Errorf("unavailable counts must show '-' in the table\n%s", table)
	}
}

func totalRowOf(t *testing.T, results []SuiteResult) []string {
	t.Helper()
	out := captureStdout(t, func() { printSummary(results) })
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == "Total" {
			return f
		}
	}
	t.Fatalf("no Total row in\n%s", out)
	return nil
}

// TestPrintSummaryTotalRow: "-" when no suite has counts, a plain Total when
// every suite has them.
func TestPrintSummaryTotalRow(t *testing.T) {
	none := totalRowOf(t, []SuiteResult{{Name: "a", Status: "PASSED"}, {Name: "b", Status: "PASSED"}})
	if strings.Join(none[:5], " ") != "Total PASSED - - -" {
		t.Errorf("no counts: %v", none)
	}
	all := totalRowOf(t, []SuiteResult{
		{Name: "a", Status: "PASSED", CountsOK: true, Counts: TestCounts{Passed: 2}},
		{Name: "b", Status: "PASSED", CountsOK: true, Counts: TestCounts{Passed: 1, Skipped: 1}},
	})
	if strings.Join(all[:5], " ") != "Total PASSED 3 0 1" {
		t.Errorf("all counts: %v", all)
	}
}

// TestSuiteCountsFallsBackToMachineReadableReportPath: without testCountPath a
// suite's testReportPath is used when it is XML/TRX/JSON; an HTML report says
// why counts are unavailable.
func TestSuiteCountsFallsBackToMachineReadableReportPath(t *testing.T) {
	dir := t.TempDir()
	writeCountsReport(t, filepath.Join(dir, "r.xml"), `<testsuite tests="3" failures="1"/>`)
	counts, ok, reason := suiteCounts(Suite{TestReportPath: "r.xml"}, dir, time.Now().Add(-time.Minute))
	if !ok || counts.Passed != 2 || counts.Failed != 1 {
		t.Fatalf("got %+v ok=%v reason=%q", counts, ok, reason)
	}
	_, ok, reason = suiteCounts(Suite{TestReportPath: "index.html"}, dir, time.Now())
	if ok || !strings.Contains(reason, "not a machine-readable report") {
		t.Fatalf("ok=%v reason=%q", ok, reason)
	}
}

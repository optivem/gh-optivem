package runner

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Expected-to-fail list (optivem/gh-optivem#288).
//
// A story's tests PR merges before the system code exists, so its new
// acceptance tests fail on purpose. Instead of an annotation inside each test
// file, they are listed in system-test/pending-tests.txt, one line per test:
//
//	<test-name> <issue> <YYYY-MM-DD>
//
// e.g. `shouldApplyGiftWrapFee #123 2026-12-12`. Blank lines and `#`-comment
// lines are ignored. A full (unfiltered) test run treats a listed test as
// expected to fail: a listed test that fails is fine; one that passes fails
// the build ("remove it from the pending list"); one listed for more than
// PendingMaxAge fails the build, naming the test and its issue. The system
// side removes its story's entries once its tests are green.

// PendingTestsFile is the expected-to-fail list, relative to the root of the
// repository that holds the system tests.
const PendingTestsFile = "system-test/pending-tests.txt"

// PendingMaxAge is how long a test may stay on the pending list.
const PendingMaxAge = 14 * 24 * time.Hour

// pendingDateLayout is the date-added format of a pending entry.
const pendingDateLayout = "2006-01-02"

// PendingTest is one entry of the pending list.
type PendingTest struct {
	Name  string
	Issue string
	Added time.Time
}

// String renders the entry as its pending-list line.
func (p PendingTest) String() string {
	return fmt.Sprintf("%s %s %s", p.Name, p.Issue, p.Added.Format(pendingDateLayout))
}

var pendingIssueRE = regexp.MustCompile(`^(?:[\w.-]+/[\w.-]+)?#\d+$`)

// ParsePendingTests parses the content of a pending list.
func ParsePendingTests(content string) ([]PendingTest, error) {
	var out []PendingTest
	sc := bufio.NewScanner(strings.NewReader(content))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			return nil, fmt.Errorf("%s line %d: want `<test-name> <issue> <YYYY-MM-DD>`, got %q", PendingTestsFile, n, line)
		}
		if !pendingIssueRE.MatchString(f[1]) {
			return nil, fmt.Errorf("%s line %d: issue %q is not `#<number>` or `<owner>/<repo>#<number>`", PendingTestsFile, n, f[1])
		}
		added, err := time.Parse(pendingDateLayout, f[2])
		if err != nil {
			return nil, fmt.Errorf("%s line %d: date added %q is not YYYY-MM-DD", PendingTestsFile, n, f[2])
		}
		out = append(out, PendingTest{Name: f[0], Issue: f[1], Added: added})
	}
	return out, sc.Err()
}

// FormatPendingTests renders entries as a pending list, with a header comment.
func FormatPendingTests(entries []PendingTest) string {
	var b strings.Builder
	b.WriteString("# Expected-to-fail acceptance tests: <test-name> <issue> <date added>.\n")
	b.WriteString("# A listed test may fail; one that passes, or is listed for more than 14 days, fails the build.\n")
	for _, e := range entries {
		b.WriteString(e.String())
		b.WriteString("\n")
	}
	return b.String()
}

// ReadPendingTests reads the pending list at path. A missing file is an empty
// list.
func ReadPendingTests(path string) ([]PendingTest, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return ParsePendingTests(string(data))
}

// FindPendingTestsFile returns the pending list that governs the tests run
// from testsCwd: the nearest `system-test/pending-tests.txt` in testsCwd or one
// of its ancestors, stopping at the repository root (a directory holding
// `.git`). It returns "" when there is none.
func FindPendingTestsFile(testsCwd string) string {
	dir, err := filepath.Abs(testsCwd)
	if err != nil {
		return ""
	}
	for {
		candidate := filepath.Join(dir, filepath.FromSlash(PendingTestsFile))
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// PendingTestMatches reports whether a report's test-case name is the pending
// test name: an exact match, the case's leading method identifier, a
// class-qualified name ending in `.<name>`, or a parameterised decoration
// (`name [Channel: UI]`, `name(channel)`), compared case-insensitively.
func PendingTestMatches(name, caseName string) bool {
	n, c := strings.ToLower(strings.TrimSpace(name)), strings.ToLower(strings.TrimSpace(caseName))
	if n == "" || c == "" {
		return false
	}
	if c == n || strings.ToLower(bareMethod(caseName)) == n {
		return true
	}
	if i := strings.LastIndexByte(c, '.'); i >= 0 && bareMethodLower(c[i+1:]) == n {
		return true
	}
	for _, sep := range []string{" ", "(", "[", "_$"} {
		if strings.HasPrefix(c, n+sep) {
			return true
		}
	}
	return false
}

func bareMethodLower(s string) string { return strings.ToLower(bareMethod(s)) }

// PendingVerdict is what a full run's reports say against the pending list.
type PendingVerdict struct {
	// OnlyPendingFailed is true when the run had failures and every one of
	// them is a listed test (so the failing suites are expected to fail).
	OnlyPendingFailed bool
	// Unlisted are the failed test cases that are not on the list.
	Unlisted []string
	// Passing are the listed tests that executed and did not fail.
	Passing []PendingTest
	// Stale are the listed tests older than PendingMaxAge.
	Stale []PendingTest
}

// JudgePending compares a run's failed and executed test-case names with the
// pending list, as of now.
func JudgePending(pending []PendingTest, failed []string, executed map[string]bool, now time.Time) PendingVerdict {
	var v PendingVerdict
	listed := func(caseName string) bool {
		return slices.ContainsFunc(pending, func(p PendingTest) bool { return PendingTestMatches(p.Name, caseName) })
	}
	for _, f := range failed {
		if !listed(f) {
			v.Unlisted = append(v.Unlisted, f)
		}
	}
	v.OnlyPendingFailed = len(failed) > 0 && len(v.Unlisted) == 0
	for _, p := range pending {
		ran := false
		for e := range executed {
			if PendingTestMatches(p.Name, e) {
				ran = true
				break
			}
		}
		failedHere := slices.ContainsFunc(failed, func(f string) bool { return PendingTestMatches(p.Name, f) })
		if ran && !failedHere {
			v.Passing = append(v.Passing, p)
		}
		if now.Sub(p.Added) > PendingMaxAge {
			v.Stale = append(v.Stale, p)
		}
	}
	return v
}

// Err is the build failure the verdict calls for, or nil.
func (v PendingVerdict) Err() error {
	var msgs []string
	for _, p := range v.Passing {
		msgs = append(msgs, fmt.Sprintf("pending test %s (%s) now passes: remove it from the pending list (%s)", p.Name, p.Issue, PendingTestsFile))
	}
	for _, p := range v.Stale {
		msgs = append(msgs, fmt.Sprintf("pending test %s (%s) has been on the pending list since %s, more than 14 days: finish issue %s or remove the test", p.Name, p.Issue, p.Added.Format(pendingDateLayout), p.Issue))
	}
	if len(msgs) == 0 {
		return nil
	}
	return errors.New(strings.Join(msgs, "\n"))
}

// reconcilePending applies the pending list to a finished full run. It
// returns handled=true when the list decides the run's outcome (the only
// failures were listed tests, or a listed test passed or went stale), with
// the run's error (nil when every failure was expected).
func reconcilePending(path string, tests *TestsConfig, testsCwd string, suites []Suite, start time.Time, tally *suiteTally) (bool, error) {
	pending, err := ReadPendingTests(path)
	if err != nil {
		return true, err
	}
	if len(pending) == 0 {
		return false, nil
	}
	ids := make([]string, 0, len(suites))
	for _, s := range suites {
		ids = append(ids, s.ID)
	}
	report, err := FailuresInReports(tests, testsCwd, ids, start)
	if err != nil {
		return true, err
	}
	executed, err := NamesInReport(tests, testsCwd, ids)
	if err != nil {
		return true, err
	}
	failed := make([]string, 0, len(report.Failures))
	for _, f := range report.Failures {
		failed = append(failed, f.Name)
	}
	v := JudgePending(pending, failed, executed, time.Now())
	pendingErr := v.Err()
	if tally.firstErr != nil {
		// Only a run that was not interrupted, where every selected suite
		// wrote a fresh report and no run-level error occurred, can prove
		// that every failure is a listed one: a suite that crashed or failed
		// to compile with no (or a stale) report hides its failure.
		fresh, err := everySuiteFresh(tests, testsCwd, ids, start)
		if err != nil {
			return true, errors.Join(tally.firstErr, err)
		}
		// Every suite that exited non-zero must show a listed failure in its
		// own report: one that failed with none (a crash after its report
		// was written) is a real failure, whatever the other suites show.
		explained, err := failedSuitesShowPending(tests, testsCwd, tally.failedIDs, pending, start)
		if err != nil {
			return true, errors.Join(tally.firstErr, err)
		}
		if Interrupted() != nil || !fresh || !explained || !v.OnlyPendingFailed || !report.Complete || len(report.GlobalErrors) > 0 {
			return true, errors.Join(tally.firstErr, pendingErr)
		}
		fmt.Fprintf(os.Stdout, "Expected to fail (listed in %s): %s\n", PendingTestsFile, strings.Join(failed, ", "))
		return true, pendingErr
	}
	if pendingErr != nil {
		return true, pendingErr
	}
	return false, nil
}

// everySuiteFresh reports whether each selected suite wrote a report of its
// own since start (a suite with no declared report path never proves it).
func everySuiteFresh(tests *TestsConfig, testsCwd string, ids []string, start time.Time) (bool, error) {
	for _, id := range ids {
		r, err := FailuresInReports(tests, testsCwd, []string{id}, start)
		if err != nil {
			return false, err
		}
		if !r.Complete || r.FreshReports == 0 {
			return false, nil
		}
	}
	return len(ids) > 0, nil
}

// failedSuitesShowPending reports whether each suite whose command failed has
// at least one listed (pending) failure in its own fresh report.
func failedSuitesShowPending(tests *TestsConfig, testsCwd string, failedIDs []string, pending []PendingTest, start time.Time) (bool, error) {
	for _, id := range failedIDs {
		r, err := FailuresInReports(tests, testsCwd, []string{id}, start)
		if err != nil {
			return false, err
		}
		listed := false
		for _, f := range r.Failures {
			if slices.ContainsFunc(pending, func(p PendingTest) bool { return PendingTestMatches(p.Name, f.Name) }) {
				listed = true
				break
			}
		}
		if !listed {
			return false, nil
		}
	}
	return true, nil
}

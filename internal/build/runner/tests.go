package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/build/stacklock"
	"github.com/optivem/gh-optivem/internal/kernel/pathx"
)

// testNamePlaceholder is the token in a suite's TestFilter that
// applyTestFilter substitutes with the concrete test name(s).
const testNamePlaceholder = "<test>"

// TestOptions narrows or modifies a tests run.
type TestOptions struct {
	// Suite, when non-empty, limits the run to the suites with these ids.
	// Order in the run follows tests.json declaration order, not slice
	// order, so two invocations with the same ids run in the same order
	// regardless of how the user typed them.
	Suite []string
	// Test, when non-empty, narrows execution to the given test names.
	// Injected into the suite's Command via TestsConfig.TestFilter and
	// joined per TestsConfig.TestFilterJoin.
	Test []string
	// Sample, when true, uses each suite's sampleTest field as the test
	// name (if both Sample is set and Test is non-empty, Test wins).
	Sample bool
	// UseCase, when active, narrows every selected suite to the tests tagged
	// with these use cases via the per-stack filter (see UseCaseSelection).
	// Mutually exclusive with Test and Sample. A use-case run must include at
	// least one suite with a TestCountPath, and fails if the selected suites
	// together execute zero tests.
	UseCase UseCaseSelection
	// MembershipProbeSuites is the universe of acceptance suite ids the
	// membership safety net may run to decide whether a requested --test that
	// executed in NONE of the selected suites nonetheless exists elsewhere (a
	// benign cross-channel skip) versus nowhere (a typo → fail loud). The CLI
	// populates it with the project's acceptance suite set; empty disables the
	// net (back-compat: a missing name fails loud as before). Only consulted on
	// a named run whose selection overlaps this set — see classifyMissingNames.
	// The CLI sets it only for the hidden --membership-probe flag (passed by
	// the ATDD verify runs), so a manual --suite never runs other suites.
	MembershipProbeSuites []string
	// ResultFiles, when set, lists the JUnit XML result files other tools read
	// (spec.yaml `results`). A filtered run (--test / --sample / --use-case)
	// snapshots them first and merges the earlier results back afterwards
	// (by test case, the newer result wins) instead of letting the narrower
	// run replace them. Nil disables the merge.
	ResultFiles func() ([]string, error)
	// Health overrides default HTTP-probe parameters used by the pre-run
	// probe (every entry in systems.yaml must be responding before any suite
	// runs).
	Health HealthOptions
}

// SuiteResult records the outcome of one suite — used to print the summary
// table at the end of a run, even when one suite failed mid-way.
type SuiteResult struct {
	Name     string
	Status   string // "PASSED" | "FAILED"
	Duration time.Duration
	// Counts is the passed/failed/skipped tally read from the suite's fresh
	// report; CountsOK is false when no fresh report was available.
	Counts   TestCounts
	CountsOK bool
}

// RunTests iterates suites in tests:
//
//  1. Filters suites per opts.Suite (a set; empty means all). Errors out
//     with the available ids if any requested id doesn't match.
//  2. If sys is non-nil, probes the systems those suites need (their
//     `system:` labels, or every entry when not all declare one) and errors
//     out if any isn't responding to its health probe (caller must have
//     already started the system via `gh optivem system start`).
//  3. Runs each remaining suite. After all suites run (regardless of
//     individual failures), prints a summary table.
//
// testsCwd is tests.json's dir (setupCommands and suite.path resolve against
// it). systemCwd is unused today but retained in the signature so callers don't
// need a per-call branch on whether sys is supplied.
//
// setupCommands are not run by this verb — invoke `gh optivem system-test setup` (or
// runner.RunSetup) explicitly before tests. This mirrors mainstream
// service-lifecycle CLIs where each phase is a separate verb.
//
// Returns the first failure or nil. The summary table is printed regardless,
// so the user always sees per-suite status.
func RunTests(sys *SystemConfig, tests *TestsConfig, systemCwd, testsCwd string, opts TestOptions) error {
	_ = systemCwd
	suites, err := selectSuites(tests, opts.Suite)
	if err != nil {
		return err
	}
	if sys != nil {
		probed, err := probedSystems(sys, suites)
		if err != nil {
			return err
		}
		if err := requireSystemsUp(probed, opts); err != nil {
			return err
		}
		exportKeycloakURLs(sys)
		exportCheckoutURLs(sys)
	}
	// `|` is alternation in a --test value: "A|B" asks for A and B, so the
	// filter and the "never executed" check both see them as two names.
	opts.Test = splitAlternation(opts.Test)
	if opts.UseCase.Active() {
		if suites, err = applyUseCaseToSuites(suites, opts); err != nil {
			return err
		}
	}

	results := make([]SuiteResult, 0, len(suites))
	defer func() {
		printSummary(results)
	}()

	if filteredRun(opts) && opts.ResultFiles != nil {
		files, err := opts.ResultFiles()
		if err != nil {
			return fmt.Errorf("list result files to merge: %w", err)
		}
		defer mergeBackResults(snapshotResults(files), testsCwd)
	}

	// Track executed-test counts across the suites that opted into the count
	// guard (TestCountPath set). A selection that runs every suite to a clean
	// exit yet executes zero tests is the empty-selection hole: the filter
	// resolved to nothing, so a verify would green (or spin a fixer) without
	// exercising a single test. We fail the run below so it routes to the same
	// infra halt as the non-zero-exit runners.
	var tally suiteTally

	// Presence check for named verifies. A category like `acceptance` fans
	// out to partitioned sub-suites (isolated vs non-isolated, API vs UI), and
	// a named test lives in only the partition matching its tags/channel — so
	// the other sub-suites legitimately match nothing. We therefore do NOT
	// fail per-suite on an empty slice; instead we union the executed method
	// names across all sub-suites and require every requested --test to have
	// run somewhere. anyNamed gates this so a config with no TestCountPath
	// can't false-fail (back-compat: no report source → no presence enforcement).
	wantNames := len(opts.Test) > 0
	tally.executedNames = map[string]bool{}

	// firstErr holds the first suite command failure. The runner continues
	// running all remaining suites rather than aborting on the first failure
	// so that every partition writes its report to disk — validate-channels-
	// registered reads those reports after the runner exits, and an early
	// abort leaves the isolated partitions' reports absent (plan 20260629-1726).

	runStart := time.Now()
	results = runSuites(suites, tests, testsCwd, opts, wantNames, &tally, results)

	// A full run honours the expected-to-fail list (optivem/gh-optivem#288).
	// Filtered runs (the orchestrator's named verifies, --sample, --use-case)
	// report the raw result: a listed test that fails there is a red.
	if !filteredRun(opts) {
		if path := FindPendingTestsFile(testsCwd); path != "" {
			if handled, err := reconcilePending(path, tests, testsCwd, suites, runStart, &tally); handled {
				return err
			}
		}
	}

	return checkRunOutcome(tests, testsCwd, opts, &tally, wantNames)
}

// mergeBackResults merges the results a filtered run would have overwritten
// back into the result files, newer results winning.
func mergeBackResults(snap resultSnapshot, testsCwd string) {
	n, err := snap.mergeInto(testsCwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: merging earlier results back: %v\n", err)
	}
	if n > 0 {
		fmt.Fprintf(os.Stdout, "Filtered run: merged earlier results into %d result file(s) (newer results win).\n", n)
	}
}

// runSuites runs every suite in order, appending each outcome to results and
// recording it in tally. It stops early when the run is interrupted.
func runSuites(suites []Suite, tests *TestsConfig, testsCwd string, opts TestOptions, wantNames bool, tally *suiteTally, results []SuiteResult) []SuiteResult {
	for _, suite := range suites {
		if Interrupted() != nil {
			if tally.firstErr == nil {
				tally.firstErr = errInterrupted()
			}
			break
		}
		start := time.Now()
		executed, counted, names, err := runOneSuite(suite, tests.TestFilter, tests.TestFilterJoin, testsCwd, opts)
		dur := time.Since(start)
		status := "PASSED"
		if err != nil {
			status = "FAILED"
		}
		counts, countsOK := printSuiteCounts(suite, testsCwd, start)
		results = append(results, SuiteResult{
			Name:     suite.Name,
			Status:   status,
			Duration: dur,
			Counts:   counts,
			CountsOK: countsOK,
		})
		tally.record(suite, executed, counted, names, err, wantNames)
	}
	return results
}

// checkRunOutcome turns the tally of a finished run into its error, if any.
func checkRunOutcome(tests *TestsConfig, testsCwd string, opts TestOptions, tally *suiteTally, wantNames bool) error {
	// A suite command failure (e.g. RED verify) takes priority over the
	// presence and zero-count checks, which are only meaningful for a clean run.
	if tally.firstErr != nil {
		return tally.firstErr
	}

	// For a named run with an observable report, the presence check subsumes
	// the zero-count guard: if every requested name ran, tests executed by
	// definition. A requested name that ran in NO partition is a wiring/typo/
	// gated-off fault, not a red — surfaced with a fixed prefix the verify
	// classifier routes to the infra halt.
	if wantNames && tally.anyNamed {
		missing := missingNames(opts.Test, tally.executedNames)
		if len(missing) == 0 {
			return nil
		}
		// A requested name that executed in NONE of the selected suites is
		// either registered for another channel/suite (a benign cross-channel
		// skip — the rehearsal-#76 shape: an API-only test reached by the UI
		// verify) or a typo that exists nowhere (a real fault). The membership
		// safety net (plan 20260619-1139 Step 2) disambiguates run-based
		// (decision #6): run the complementary acceptance suites filtered to the
		// missing names and read what executed — names that ran elsewhere are a
		// clean skip (exit 0), names that ran nowhere fail loud with the same
		// marker the verify classifier routes to the infra halt. The net is in
		// force only for acceptance/channel runs (the selection overlaps
		// opts.MembershipProbeSuites); any other selection (or an empty probe
		// universe) keeps the original fail-loud behaviour.
		skipped, nowhere, err := classifyMissingNames(tests, testsCwd, missing, opts.Suite, opts.MembershipProbeSuites)
		if err != nil {
			return err
		}
		if len(nowhere) > 0 {
			return fmt.Errorf("requested test(s) never executed: %s — not found in any selected suite; check the test name and that it compiled", strings.Join(nowhere, ", "))
		}
		fmt.Fprintf(os.Stdout, "Skipped — requested test(s) %s are not registered for the selected suite(s) but exist in another channel/suite; nothing to verify here.\n", strings.Join(skipped, ", "))
		return nil
	}

	if opts.UseCase.Active() && tally.totalExecuted == 0 {
		return fmt.Errorf("0 tests executed for the given selection — --use-case %s matched no tagged test on any selected suite; check the use-case IDs and that the tests carry their criterion tags", strings.Join(opts.UseCase.UseCases, ","))
	}
	if tally.anyCounted && tally.totalExecuted == 0 {
		return fmt.Errorf("0 tests executed for the given selection — the suite/test filter matched nothing on any selected suite; check --suite / --test against the available tests")
	}
	return nil
}

// applyUseCaseToSuites returns a copy of suites with the use-case filter merged
// into each Command (the input may alias tests.Suites, which must stay
// untouched). It rejects combining --use-case with --test / --sample and a
// selection where no suite declares a TestCountPath: without a count report the
// empty-selection guard cannot tell a narrowed run from one that ran nothing.
func applyUseCaseToSuites(suites []Suite, opts TestOptions) ([]Suite, error) {
	if len(opts.Test) > 0 || opts.Sample {
		return nil, errors.New("--use-case cannot be combined with --test or --sample; narrow by use case or by test name, not both")
	}
	out := make([]Suite, len(suites))
	counted := false
	for i, s := range suites {
		cmd, err := applyUseCaseFilter(s.Command, opts.UseCase)
		if err != nil {
			return nil, fmt.Errorf("suite %s: %w", s.Name, err)
		}
		s.Command = cmd
		out[i] = s
		if s.TestCountPath != "" {
			counted = true
		}
	}
	if !counted {
		return nil, errors.New("--use-case needs at least one selected suite with a testCountPath in tests.yaml, so a selection that runs zero tests fails loud; select an acceptance suite (e.g. --suite acceptance)")
	}
	return out, nil
}

// suiteTally accumulates per-suite outcomes across a RunTests loop.
type suiteTally struct {
	anyCounted    bool
	totalExecuted int
	anyNamed      bool
	executedNames map[string]bool
	firstErr      error
	// failedIDs are the suites whose command failed, in run order.
	failedIDs []string
}

// record folds one suite's result into the tally. A failed suite only records
// the first error; counts and names are taken from clean suites.
func (t *suiteTally) record(suite Suite, executed int, counted bool, names map[string]bool, err error, wantNames bool) {
	if err != nil {
		if t.firstErr == nil {
			t.firstErr = fmt.Errorf("suite %s: %w", suite.Name, err)
		}
		t.failedIDs = append(t.failedIDs, suite.ID)
		return
	}
	if counted {
		t.anyCounted = true
		t.totalExecuted += executed
	}
	if wantNames && suite.TestCountPath != "" {
		t.anyNamed = true
		for n := range names {
			t.executedNames[n] = true
		}
	}
}

// probedSystems is the part of sys the selected suites need: when every suite
// declares its `system:` label, only those systems (so a stub-only start
// passes an acceptance run); otherwise every system, as before. A suite label
// that matches no system is an error naming the available labels.
func probedSystems(sys *SystemConfig, suites []Suite) (*SystemConfig, error) {
	labels, ok := SuiteSystems(suites)
	if !ok {
		return sys, nil
	}
	limited, err := sys.Limit(labels)
	if err != nil {
		return nil, fmt.Errorf("tests.yaml system: label: %w", err)
	}
	return limited, nil
}

// requireSystemsUp errors if any system does not answer its health probe.
func requireSystemsUp(sys *SystemConfig, opts TestOptions) error {
	for _, s := range sys.Systems {
		if !IsAnyURLUp(s, opts.Health) {
			return fmt.Errorf("system %s is not running — start it first with `gh optivem system start`", s.Label)
		}
	}
	return nil
}

// filteredRun reports whether the run narrows suites to some of their tests
// (by name, sample or use case), i.e. whether it writes partial results.
func filteredRun(opts TestOptions) bool {
	return len(opts.Test) > 0 || opts.Sample || opts.UseCase.Active()
}

// splitAlternation splits every value on a top-level `|` (alternation) into
// separate, trimmed, non-empty names, keeping order and dropping duplicates. A
// `|` inside (), [] or {} belongs to a regex group (Playwright --grep
// `place(Order|Cart)`) and is not split.
func splitAlternation(values []string) []string {
	if len(values) == 0 {
		return values
	}
	var out []string
	seen := map[string]bool{}
	for _, v := range values {
		for _, alt := range splitTopLevelPipe(v) {
			alt = strings.TrimSpace(alt)
			if alt == "" || seen[alt] {
				continue
			}
			seen[alt] = true
			out = append(out, alt)
		}
	}
	return out
}

// splitTopLevelPipe splits s on `|` characters outside (), [] and {} (a
// backslash escapes the next character).
func splitTopLevelPipe(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case '|':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, s[start:])
}

// missingNames returns the requested names that did not execute.
func missingNames(wanted []string, executed map[string]bool) []string {
	var missing []string
	for _, want := range wanted {
		if !nameExecuted(want, executed) {
			missing = append(missing, want)
		}
	}
	return missing
}

// NamesExecutedIn runs the given suite ids (resolved against tests) filtered to
// testNames and returns the union of bare method names that executed across
// them. It is the run-based channel-membership primitive (plan 20260619-1139,
// decision #6): there is no static per-suite test-name listing — suite ids are
// known up front but method names only post-run — so a membership question
// ("does any of these tests run in acceptance-ui?") is answered by running those
// suites filtered to the names and reading what executed, with no per-stack
// forChannels(...) text parsing.
//
// Only suites declaring a TestCountPath contribute names (others write no
// observable report and are skipped). Each suite runs via the same runOneSuite
// path as RunTests, so install/filter/report semantics are identical, and an
// acceptance partition the names don't belong to runs zero tests and exits
// cleanly — contributing nothing (the same per-partition-empty tolerance the
// presence check relies on). Callers are responsible for the system being up;
// the health probe is RunTests's job and is not repeated here.
//
// Limitation: membership is read from a clean (zero-exit) run, so a probed test
// that EXECUTES BUT FAILS surfaces as an error (runOneSuite returns the non-zero
// exit) rather than a "present" signal. That is acceptable for the membership
// safety net's backstop role — the in-cycle GATE_CHANNEL_TOUCHED guard (Step 3)
// avoids probing an untouched channel in the first place — and it fails loud
// rather than silently mis-deciding.
//
// Returns the empty set for empty testNames without running anything.
func NamesExecutedIn(tests *TestsConfig, testsCwd string, suiteIDs, testNames []string) (map[string]bool, error) {
	union := map[string]bool{}
	if len(testNames) == 0 {
		return union, nil
	}
	suites, err := selectSuites(tests, suiteIDs)
	if err != nil {
		return nil, err
	}
	opts := TestOptions{Test: testNames}
	for _, suite := range suites {
		if suite.TestCountPath == "" {
			continue
		}
		_, _, names, err := runOneSuite(suite, tests.TestFilter, tests.TestFilterJoin, testsCwd, opts)
		if err != nil {
			return nil, fmt.Errorf("membership probe suite %s: %w", suite.Name, err)
		}
		for n := range names {
			union[n] = true
		}
	}
	return union, nil
}

// NamesInReport reads the on-disk test report(s) for the given suite ids and
// returns the union of bare method names recorded in them, WITHOUT running
// anything. It is the artifact-read twin of NamesExecutedIn (plan 20260619-1139,
// decision #6): the in-cycle GATE_CHANNEL_TOUCHED guard (resolve-channel action)
// must answer "did any of the ticket's tests register for channel <ch>?" at a
// point where the ticket's new acceptance test is still RED — so a live run is
// impossible (NamesExecutedIn surfaces a failing test as a runOneSuite error).
// The earlier RED acceptance verify already wrote one report per acceptance-<ch>
// partition, and a failing test still appears as a <testcase> in it, so
// membership is read straight off the file: RED-tolerant by construction.
//
// Skipped testcases are excluded (see executedTestNames): a test skipped on a
// channel did not execute there, so that channel reads as not touched. This is
// the report-read counterpart of the run-side cross-channel skip net in
// RunTests. Pending (expected-to-fail) tests stay counted: they carry no
// annotation, so they execute (and fail) rather than skip.
//
// Only suites the project actually declares AND that carry a TestCountPath
// contribute names; an unknown id (or a TestCountPath-less suite) is skipped,
// and a report file that does not exist contributes the empty set — the same
// per-partition-empty tolerance executedTestNames provides. An untouched
// channel's filtered RED run wrote no report, which correctly reads as "not
// touched". A report that exists but is malformed IS an error.
//
// The suite-dir resolution mirrors runOneSuite exactly (cwd, then suite.Path,
// then TestCountPath) so the path read here is the same file the RED run wrote.
func NamesInReport(tests *TestsConfig, testsCwd string, suiteIDs []string) (map[string]bool, error) {
	union := map[string]bool{}
	for _, id := range suiteIDs {
		suite := tests.FindSuite(id)
		if suite == nil || suite.TestCountPath == "" {
			continue
		}
		suiteDir := testsCwd
		if suite.Path != "" && suite.Path != "." {
			suiteDir = filepath.Join(testsCwd, suite.Path)
		}
		names, err := executedTestNames(filepath.Join(suiteDir, suite.TestCountPath))
		if err != nil {
			return nil, fmt.Errorf("read report for suite %s: %w", suite.Name, err)
		}
		for n := range names {
			union[n] = true
		}
	}
	return union, nil
}

// classifyMissingNames splits the requested names that ran in none of the
// selected suites into those that exist elsewhere (a clean cross-channel skip)
// and those that exist nowhere (fail loud). It runs the complement of
// probeUniverse \ selected (restricted to suites the project actually declares)
// filtered to the missing names and reads what executed there.
//
// The net is in force only when probeUniverse is non-empty AND the selection
// overlaps it (an acceptance/channel run). Otherwise — a non-acceptance
// selection, an empty probe universe, or no declared complement — every missing
// name is returned as nowhere, preserving the original fail-loud behaviour.
func classifyMissingNames(tests *TestsConfig, testsCwd string, missing, selected, probeUniverse []string) (skipped, nowhere []string, err error) {
	var elsewhere map[string]bool
	if len(probeUniverse) > 0 && anyIn(selected, probeUniverse) {
		probeIDs := declaredSuites(tests, complementSuites(probeUniverse, selected))
		if len(probeIDs) > 0 {
			fmt.Fprintf(os.Stdout, "Membership probe: running %s filtered to %s to check whether the test(s) not found in the selected suite(s) exist in another channel/suite.\n", strings.Join(probeIDs, ", "), strings.Join(missing, ", "))
			elsewhere, err = NamesExecutedIn(tests, testsCwd, probeIDs, missing)
			if err != nil {
				return nil, nil, fmt.Errorf("membership probe for %s: %w", strings.Join(missing, ", "), err)
			}
		}
	}
	for _, want := range missing {
		if nameExecuted(want, elsewhere) {
			skipped = append(skipped, want)
		} else {
			nowhere = append(nowhere, want)
		}
	}
	return skipped, nowhere, nil
}

// complementSuites returns the universe ids not present in selected, preserving
// universe order — the suites a named run did NOT already execute, so the
// membership probe never re-runs a suite the selection already covered.
func complementSuites(universe, selected []string) []string {
	sel := make(map[string]bool, len(selected))
	for _, s := range selected {
		sel[s] = true
	}
	var out []string
	for _, u := range universe {
		if !sel[u] {
			out = append(out, u)
		}
	}
	return out
}

// declaredSuites keeps only ids the tests config actually declares, so a probe
// universe that names a partition this project doesn't define (e.g. the {api,ui}
// fallback against a single-channel project) can't turn a skip decision into a
// "suite(s) not found" error.
func declaredSuites(tests *TestsConfig, ids []string) []string {
	var out []string
	for _, id := range ids {
		if tests.FindSuite(id) != nil {
			out = append(out, id)
		}
	}
	return out
}

// anyIn reports whether any value appears in universe.
func anyIn(values, universe []string) bool {
	set := make(map[string]bool, len(universe))
	for _, u := range universe {
		set[u] = true
	}
	for _, v := range values {
		if set[v] {
			return true
		}
	}
	return false
}

// nameExecuted reports whether a requested --test token ran. It is satisfied
// by an exact method-name match or by the token appearing as a substring of an
// executed name (which includes class-qualified names, so a token such as
// "PlaceOrderTest.shouldPlaceOrder" matches), mirroring the runners' own filter semantics (gradle matches
// the bare method; dotnet `~` and playwright `--grep` are substring). The
// tolerance keeps a manual partial filter (e.g. `--test=Cancel`) from
// false-failing while still catching a token that matched nothing at all.
// The comparison is case-insensitive: dotnet's `~` filter matches regardless
// of case, so a camelCase token (as written for Java/TS) runs the PascalCase
// .NET method and must not be reported as "never executed".
func nameExecuted(requested string, executed map[string]bool) bool {
	if executed[requested] {
		return true
	}
	want := strings.ToLower(requested)
	if anyExecuted(executed, func(e string) bool { return strings.Contains(strings.ToLower(e), want) }) {
		return true
	}
	// A .NET filter expression such as
	// `(FullyQualifiedName~A|FullyQualifiedName~B)` is satisfied when any of
	// its operands (`~` substring, `=` exact) matches an executed name.
	if terms := dotnetFilterTerms(requested); len(terms) > 0 {
		return anyExecuted(executed, func(e string) bool {
			for _, t := range terms {
				if t.matches(e) {
					return true
				}
			}
			return false
		})
	}
	// A Java/Gradle wildcard such as `Foo*` is a glob, not a regex: `*` is
	// any run of characters and everything else is literal.
	if isGlobToken(requested) {
		// Executed names are bare methods, so a class-qualified pattern is
		// matched on the method part after its last dot.
		pattern := requested
		if i := strings.LastIndexByte(pattern, '.'); i >= 0 {
			pattern = pattern[i+1:]
		}
		return anyMatchesRegexp("(?i)^"+globToRegexp(pattern)+"$", executed)
	}
	// A token with regex syntax (a Playwright --grep such as
	// `place(Order|Cart)`) is matched the way the runner did: as a
	// case-insensitive regular expression.
	if strings.ContainsAny(requested, `()[]{}*+?^$\`) {
		return anyMatchesRegexp("(?i)"+requested, executed)
	}
	return false
}

// anyExecuted reports whether match holds for any executed name.
func anyExecuted(executed map[string]bool, match func(string) bool) bool {
	for e := range executed {
		if match(e) {
			return true
		}
	}
	return false
}

// anyMatchesRegexp reports whether the pattern matches any executed name; a
// pattern that does not compile matches nothing.
func anyMatchesRegexp(pattern string, executed map[string]bool) bool {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false
	}
	return anyExecuted(executed, re.MatchString)
}

// dotnetTerm is one `Property~value` (substring) or `Property=value` (exact)
// operand of a dotnet test --filter expression.
type dotnetTerm struct {
	exact bool
	value string
}

// matches reports whether an executed name satisfies the operand. executed
// holds bare method names and, where the report has class info, qualified
// `Namespace.Class.Method` / `Class.Method` entries, so a `~` operand naming a
// class, a qualified method or a bare method is a substring of some entry.
// With only bare names (no class info) a dotted operand falls back to its last
// segment against the method name.
func (t dotnetTerm) matches(name string) bool {
	lname, lval := strings.ToLower(name), strings.ToLower(t.value)
	if t.exact {
		if lname == lval {
			return true
		}
		return !strings.Contains(lname, ".") && strings.HasSuffix(lval, "."+lname)
	}
	if strings.Contains(lname, lval) {
		return true
	}
	if i := strings.LastIndexByte(lval, '.'); i >= 0 && !strings.Contains(lname, ".") {
		return strings.Contains(lname, lval[i+1:])
	}
	return false
}

// dotnetTermRE starts at a word boundary so a longer property such as
// `ClassName~x` or `TestName=x` is not read as its `Name` suffix. The `&` of a
// filter is deliberately read as OR here, and `=` keeps its last-segment
// fallback: reports without class info give only bare method names, so a
// stricter reading would report a test that ran as "never executed". Both only
// widen this after-the-fact check; what the runner executes is dotnet's own.
var dotnetTermRE = regexp.MustCompile(`\b(?:FullyQualifiedName|Name|DisplayName)\s*(~|=)\s*([^|&()!]+)`)

// dotnetFilterTerms returns the operands of a dotnet filter expression, or nil
// when the token is not one (no `Property~`/`Property=` operand).
func dotnetFilterTerms(token string) []dotnetTerm {
	var terms []dotnetTerm
	for _, m := range dotnetTermRE.FindAllStringSubmatch(token, -1) {
		if v := strings.TrimSpace(m[2]); v != "" {
			terms = append(terms, dotnetTerm{exact: m[1] == "=", value: v})
		}
	}
	return terms
}

// isGlobToken reports whether the token is a wildcard (`*`) with no other
// regex syntax, i.e. a Java/Gradle pattern such as `Foo*` or `*Test.place*`.
func isGlobToken(token string) bool {
	return strings.Contains(token, "*") && !strings.ContainsAny(token, `()[]{}+?^$\|`) && !strings.Contains(token, ".*")
}

// globToRegexp converts a `*` wildcard pattern to a regular expression body.
func globToRegexp(glob string) string {
	parts := strings.Split(glob, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return strings.Join(parts, ".*")
}

// SetupLockDir returns where the setup locks live. The CLI points it at the
// user-level gh-optivem state dir (beside the stack locks), so nothing is
// written into the tests working tree; internal/build may not import
// userstate, hence the injection. Nil runs setup without a lock.
var SetupLockDir func() (string, error)

// setupLockKey keys the setup lock by the tests dir's absolute path: its base
// name for readability plus a hash of the full path.
func setupLockKey(testsCwd string) string {
	abs, err := filepath.Abs(testsCwd)
	if err != nil {
		abs = testsCwd
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return "setup-" + filepath.Base(abs) + "-" + hex.EncodeToString(sum[:6])
}

// setupLockTimeout bounds how long RunSetup waits for another setup in the
// same tests dir before failing.
var setupLockTimeout = 15 * time.Minute

// RunSetup runs every entry in tests.SetupCommands in testsCwd. Used by the
// `gh optivem system-test setup` verb. Each failure halts the run with a wrapped
// error naming the failing command.
func RunSetup(tests *TestsConfig, testsCwd string) error {
	// Two setups at once in one tests dir corrupt its build output, so a
	// second one waits for the first (and fails after setupLockTimeout).
	release := func() { /* no lock taken: nothing to release */ }
	var lockDir string
	var err error
	if SetupLockDir != nil {
		lockDir, err = SetupLockDir()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: setup lock disabled: %v\n", err)
		err = nil // no state dir: run setup unlocked, as before the lock existed
	} else if lockDir != "" {
		release, err = stacklock.Acquire(lockDir, []string{setupLockKey(testsCwd)}, stacklock.Holder{
			Pid:     os.Getpid(),
			Started: time.Now(),
			Command: "gh optivem system-test setup",
			Cwd:     testsCwd,
		}, stacklock.Options{Wait: true, Timeout: setupLockTimeout})
	}
	if err != nil {
		return fmt.Errorf("system-test setup: %w", err)
	}
	defer release()
	for _, sc := range tests.SetupCommands {
		fmt.Fprintf(os.Stdout, "\n--- Setup: %s ---\n", sc.Name)
		if err := runShell(sc.Command, testsCwd, sc.Env); err != nil {
			return fmt.Errorf("setup %q: %w", sc.Name, err)
		}
	}
	return nil
}

func selectSuites(tests *TestsConfig, suiteIDs []string) ([]Suite, error) {
	if len(suiteIDs) == 0 {
		return tests.Suites, nil
	}
	want := make(map[string]bool, len(suiteIDs))
	for _, id := range suiteIDs {
		want[id] = true
	}
	var missing []string
	for _, id := range suiteIDs {
		if tests.FindSuite(id) == nil {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("suite(s) not found: %s. Available: %s",
			strings.Join(missing, ", "), strings.Join(tests.SuiteIDs(), ", "))
	}
	var picked []Suite
	for _, s := range tests.Suites { // preserve declaration order
		if want[s.ID] {
			picked = append(picked, s)
		}
	}
	return picked, nil
}

// runOneSuite runs a single suite. It returns the number of tests that
// executed and whether that count is meaningful (counted): counted is true
// only when the suite declares a TestCountPath and the run exited cleanly, so
// the caller can distinguish "ran zero tests" from "opted out of counting".
// When a name filter is active (opts.Test non-empty) and the suite declares a
// TestCountPath, names carries the bare method names that executed in this
// suite, so RunTests can assert every requested test ran somewhere across the
// partitioned sub-suites; otherwise names is nil. On any error, it returns
// (0, false, nil, err).
func runOneSuite(suite Suite, testFilter, testFilterJoin, cwd string, opts TestOptions) (executed int, counted bool, names map[string]bool, err error) {
	suiteDir := cwd
	if suite.Path != "" && suite.Path != "." {
		suiteDir = filepath.Join(cwd, suite.Path)
	}

	for _, ic := range suite.TestInstallCommands {
		fmt.Fprintf(os.Stdout, "Installing test dependencies: %s\n", ic)
		if err := runShell(ic, suiteDir, nil); err != nil {
			return 0, false, nil, fmt.Errorf("install %q: %w", ic, err)
		}
	}

	if err := requireLocalPlaywright(suite, suiteDir, cwd); err != nil {
		return 0, false, nil, err
	}

	cmd := applyTestFilter(suite.Command, testFilter, testFilterJoin, pickFilterValue(suite, opts))

	fmt.Fprintf(os.Stdout, "\n--- Running %s ---\n", suite.Name)
	if err := runShell(cmd, suiteDir, suite.Env); err != nil {
		if suite.TestReportPath != "" {
			report := filepath.Join(suiteDir, suite.TestReportPath)
			if _, statErr := os.Stat(report); statErr == nil {
				fmt.Fprintf(os.Stdout, "Test report: %s\n", report)
			}
		}
		return 0, false, nil, err
	}
	if suite.TestReportPath != "" {
		fmt.Fprintf(os.Stdout, "Test report: %s\n", filepath.Join(suiteDir, suite.TestReportPath))
	}
	if suite.TestCountPath != "" {
		countPath := filepath.Join(suiteDir, suite.TestCountPath)
		// For a full (unnamed) run, every selected suite is expected to execute
		// its whole set and write its report. A missing report here is not a
		// legitimate empty partition — that only happens for named --test runs,
		// where a test lives in one partition and the others run nothing — but a
		// real anomaly (the runner wrote nowhere, or crashed before reporting).
		// Fail loud naming the resolved path, rather than letting
		// countExecutedTests fold it into a 0 that masquerades downstream as an
		// empty selection. Named runs keep tolerating the per-partition empty
		// (the presence check guarantees the name ran somewhere).
		// A use-case run is partitioned the same way (a UC may have no
		// isolated tests), so it tolerates the per-partition empty too; the
		// use-case zero-count guard in RunTests covers the whole selection.
		if len(opts.Test) == 0 && !opts.UseCase.Active() {
			if _, statErr := os.Stat(countPath); os.IsNotExist(statErr) {
				return 0, false, nil, fmt.Errorf("test count report not found at %s after suite %q ran — check testCountPath in tests.yaml resolves to the report the runner writes", countPath, suite.Name)
			}
		}
		n, err := countExecutedTests(countPath)
		if err != nil {
			return 0, false, nil, fmt.Errorf("counting executed tests: %w", err)
		}
		// Collect executed method names from the same report only for named
		// runs — the presence check is the sole consumer, and unfiltered runs
		// would parse every report for nothing.
		var nm map[string]bool
		if len(opts.Test) > 0 {
			nm, err = executedTestNamesQualified(countPath)
			if err != nil {
				return 0, false, nil, fmt.Errorf("reading executed test names: %w", err)
			}
		}
		return n, true, nm, nil
	}
	return 0, false, nil, nil
}

func pickFilterValue(suite Suite, opts TestOptions) []string {
	if len(opts.Test) > 0 {
		return opts.Test
	}
	if opts.Sample && suite.SampleTest != "" {
		return []string{suite.SampleTest}
	}
	return nil
}

// applyTestFilter substitutes the supplied test names into testFilter and
// merges the result into command. join controls multi-value semantics:
//
//	"" / "or"     — join names with "|" and substitute once. Works for runners
//	                that already treat "|" as alternation in their filter
//	                syntax at the value level (playwright/jest `--grep`).
//	"repeat"      — substitute the whole testFilter once per name and append
//	                each result independently. Required when the flag itself
//	                must repeat (e.g. gradle's `--tests T1 --tests T2`).
//	"fragment-or" — for "&"-prefixed injection fragments only. Substitute the
//	                template once per name, join the substituted fragments
//	                with "|", wrap in "(...)", and inject as one expression.
//	                Required for `dotnet test --filter` where "|" only ORs
//	                full property terms, not bare values
//	                (`&(DisplayName~T1|DisplayName~T2)`).
//
// Returns command unchanged when names is empty or testFilter is empty.
func applyTestFilter(command, testFilter, join string, names []string) string {
	if len(names) == 0 || testFilter == "" {
		return command
	}
	if join == "repeat" {
		for _, name := range names {
			expr := strings.ReplaceAll(testFilter, testNamePlaceholder, name)
			command = appendTestFilter(command, expr)
		}
		return command
	}
	if join == "fragment-or" {
		if !strings.HasPrefix(testFilter, "&") {
			fmt.Fprintf(os.Stderr, "testFilterJoin: fragment-or requires testFilter to begin with '&'; got %q — leaving command unchanged\n", testFilter)
			return command
		}
		body := strings.TrimPrefix(testFilter, "&")
		fragments := make([]string, len(names))
		for i, name := range names {
			fragments[i] = strings.ReplaceAll(body, testNamePlaceholder, name)
		}
		expr := "&(" + strings.Join(fragments, "|") + ")"
		return appendTestFilter(command, expr)
	}
	expr := strings.ReplaceAll(testFilter, testNamePlaceholder, strings.Join(names, "|"))
	return appendTestFilter(command, expr)
}

// filterInjectionRE matches "--filter '<existing-fragment>" so we can inject
// an "&Category=..." style fragment inside the existing single-quoted value
// rather than appending a new flag.
var filterInjectionRE = regexp.MustCompile(`(--filter\s+'[^']*)`)

// appendTestFilter is the runner-side equivalent of the PS1 Append-TestFilter
// helper. Two cases:
//
//   - filterExpression starts with "&" — it's an expression fragment (dotnet
//     style); inject inside the existing --filter '...' arg.
//   - otherwise — it's a full flag (typescript "--grep '...'"); append as a
//     new argument.
func appendTestFilter(command, filterExpression string) string {
	if strings.HasPrefix(filterExpression, "&") {
		return filterInjectionRE.ReplaceAllString(command, "${1}"+filterExpression)
	}
	return command + " " + filterExpression
}

// runShell executes a command string with optional env overlay. Output is
// streamed to the user's terminal and the last 16 KB are mirrored into the
// returned error so a failure's wrap is self-contained (the live stream may
// have scrolled off or been redirected to a log file). The command is parsed
// via the same quote-aware splitter used elsewhere in this codebase to avoid
// `sh -c` and the platform-specific shell quoting it brings.
func runShell(command, cwd string, env map[string]string) error {
	parts, err := splitCommand(command)
	if err != nil {
		return fmt.Errorf("invalid command %q: %w", command, err)
	}
	if len(parts) == 0 {
		return errors.New("empty command")
	}
	cmd := newChildCmd(currentInterruptCtx(), pathx.NormalizeExe(parts[0]), parts[1:]...)
	cmd.Dir = cwd
	tail := &tailWriter{cap: 16 * 1024}
	cmd.Stdout = io.MultiWriter(os.Stdout, tail)
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	if len(env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), env)
	}
	// On Windows, args destined for .bat/.cmd targets need to survive cmd.exe's
	// metacharacter parsing (|, &, <, >, etc.) before the batch file's CRT
	// sees them. No-op on non-Windows.
	applyCmdExeQuoting(cmd, parts)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w\nstderr tail:\n%s", command, err, tail.String())
	}
	return nil
}

// mergeEnv returns base with any matching keys in overlay overwritten, and
// any new keys appended.
func mergeEnv(base []string, overlay map[string]string) []string {
	out := make([]string, 0, len(base)+len(overlay))
	overridden := make(map[string]bool, len(overlay))
	for k := range overlay {
		overridden[k] = true
	}
	for _, kv := range base {
		eq := strings.IndexByte(kv, '=')
		if eq > 0 && overridden[kv[:eq]] {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overlay {
		out = append(out, k+"="+v)
	}
	return out
}

// countReportPath is the report the per-suite counts are read from: the
// suite's TestCountPath, else its TestReportPath when that is itself a
// machine-readable report (.xml, .trx, .json). An HTML report cannot be
// counted, so then the path is empty and reason says what to set.
func countReportPath(suite Suite) (path, reason string) {
	if suite.TestCountPath != "" {
		return suite.TestCountPath, ""
	}
	switch strings.ToLower(filepath.Ext(suite.TestReportPath)) {
	case ".xml", ".trx", ".json":
		return suite.TestReportPath, ""
	}
	if suite.TestReportPath == "" {
		return "", "no testCountPath in tests.yaml"
	}
	return "", "no testCountPath in tests.yaml and testReportPath " + suite.TestReportPath + " is not a machine-readable report"
}

// suiteCounts reads the suite's passed/failed/skipped tally from its
// TestCountPath report, counting only a report written since the suite started
// (passed or failed alike), so an earlier run's numbers never show. When no
// count is available, ok is false and reason says why.
func suiteCounts(suite Suite, testsCwd string, start time.Time) (counts TestCounts, ok bool, reason string) {
	reportPath, reason := countReportPath(suite)
	if reportPath == "" {
		return TestCounts{}, false, reason
	}
	suiteDir := testsCwd
	if suite.Path != "" && suite.Path != "." {
		suiteDir = filepath.Join(testsCwd, suite.Path)
	}
	counts, ok, reason, err := readTestCounts(filepath.Join(suiteDir, reportPath), start.Add(-reportFreshnessSlack))
	if err != nil {
		return TestCounts{}, false, err.Error()
	}
	return counts, ok, reason
}

// PrintSuiteCounts prints the per-suite tally line for a suite of another
// runner (component-test): countPath is its testCountPath and reportPath its
// testReportPath (the fallback), both relative to suiteDir; start is when the
// suite started, so only a report written by this run counts. Prints
// "<name>: passed N, failed M, skipped K" or "<name>: counts unavailable
// (<reason>)" and returns the counts and whether they were available.
func PrintSuiteCounts(name, countPath, reportPath, suiteDir string, start time.Time) (TestCounts, bool) {
	return printSuiteCounts(Suite{Name: name, TestCountPath: countPath, TestReportPath: reportPath}, suiteDir, start)
}

// printSuiteCounts prints the one-line per-suite tally
// "<suite>: passed N, failed M, skipped K" (or "counts unavailable (...)") and
// returns the counts for the summary table.
func printSuiteCounts(suite Suite, testsCwd string, start time.Time) (TestCounts, bool) {
	counts, ok, reason := suiteCounts(suite, testsCwd, start)
	if ok {
		fmt.Fprintf(os.Stdout, "%s: %s\n", suite.Name, counts)
	} else {
		fmt.Fprintf(os.Stdout, "%s: counts unavailable (%s)\n", suite.Name, reason)
	}
	return counts, ok
}

// printSummary prints the closing Suite Results table: one row per suite with
// its status, Passed / Failed / Skipped counts ("-" when unavailable) and
// duration, then a Total row summing the available counts and durations
// ("-" when no suite has counts, "Total (partial)" when only some have).
func printSummary(results []SuiteResult) {
	if len(results) == 0 {
		return
	}
	const rowFmt = "  %-45s %-8s %7s %7s %8s  %s\n"
	width := 95
	fmt.Fprintln(os.Stdout)
	fmt.Fprintln(os.Stdout, "Suite Results:")
	fmt.Fprintln(os.Stdout, strings.Repeat("-", width))
	fmt.Fprintf(os.Stdout, rowFmt, "Suite", "Status", "Passed", "Failed", "Skipped", "Duration")
	fmt.Fprintln(os.Stdout, strings.Repeat("-", width))
	var total TestCounts
	var totalDur time.Duration
	totalStatus := "PASSED"
	withCounts := 0
	for _, r := range results {
		p, f, sk := "-", "-", "-"
		if r.CountsOK {
			p, f, sk = fmt.Sprint(r.Counts.Passed), fmt.Sprint(r.Counts.Failed), fmt.Sprint(r.Counts.Skipped)
			total = total.Add(r.Counts)
			withCounts++
		}
		if r.Status != "PASSED" {
			totalStatus = "FAILED"
		}
		totalDur += r.Duration
		fmt.Fprintf(os.Stdout, rowFmt, r.Name, r.Status, p, f, sk, formatDur(r.Duration))
	}
	fmt.Fprintln(os.Stdout, strings.Repeat("-", width))
	// The Total sums the suites that have counts: "-" when none has, and
	// marked "(partial)" when only some have.
	tp, tf, tsk, label := "-", "-", "-", "Total"
	if withCounts > 0 {
		tp, tf, tsk = fmt.Sprint(total.Passed), fmt.Sprint(total.Failed), fmt.Sprint(total.Skipped)
	}
	if withCounts > 0 && withCounts < len(results) {
		label = "Total (partial)"
	}
	fmt.Fprintf(os.Stdout, rowFmt, label, totalStatus, tp, tf, tsk, formatDur(totalDur))
	fmt.Fprintln(os.Stdout, strings.Repeat("-", width))
}

func formatDur(d time.Duration) string {
	d = d.Round(time.Millisecond)
	mins := int(d / time.Minute)
	secs := int(d/time.Second) % 60
	ms := int(d/time.Millisecond) % 1000
	return fmt.Sprintf("%02d:%02d.%03d", mins, secs, ms)
}

// splitCommand splits a command string on whitespace, respecting single and
// double quotes. The shell package has the same helper for its purposes;
// duplicated here so the runner package has no shell dependency.
func splitCommand(s string) ([]string, error) {
	var parts []string
	var current strings.Builder
	inQuote := false
	quoteChar := byte(0)

	flush := func() {
		if current.Len() > 0 {
			parts = append(parts, current.String())
			current.Reset()
		}
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote && c == quoteChar:
			inQuote = false
		case inQuote:
			current.WriteByte(c)
		case c == '"' || c == '\'':
			inQuote = true
			quoteChar = c
		case c == ' ' || c == '\t':
			flush()
		default:
			current.WriteByte(c)
		}
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated %c quote", quoteChar)
	}
	flush()
	return parts, nil
}

// exportKeycloakURLs sets KEYCLOAK_URL_<LABEL> for every system that declares a
// Keycloak component, so system tests acquire tokens exactly as they do under
// the pipeline workflows (which set the same variables on the job). Token
// acquisition is opt-in on this variable: without it the tests call the
// authenticated API anonymously and fail with 401. A value already present in
// the environment wins, so CI and manual overrides are respected.
func exportKeycloakURLs(sys *SystemConfig) {
	for _, s := range sys.Systems {
		for _, c := range s.Components {
			if !strings.EqualFold(c.Name, "keycloak") || c.URL == "" {
				continue
			}
			u, err := url.Parse(c.URL)
			if err != nil || u.Scheme == "" || u.Host == "" {
				continue
			}
			key := "KEYCLOAK_URL_" + strings.ToUpper(nonAlnum.ReplaceAllString(s.Label, "_"))
			if os.Getenv(key) == "" {
				os.Setenv(key, u.Scheme+"://"+u.Host)
			}
		}
	}
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]+`)

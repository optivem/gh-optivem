package runner

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/spec"
)

func TestSplitAlternation(t *testing.T) {
	got := splitAlternation([]string{"A|B", " C ", "B", "|", "D||E"})
	want := []string{"A", "B", "C", "D", "E"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if splitAlternation(nil) != nil {
		t.Fatal("nil in, nil out")
	}
}

func TestSplitAlternationKeepsRegexGroups(t *testing.T) {
	got := splitAlternation([]string{"place(Order|Cart)|cancel[A|B]", `x\|y`})
	want := []string{"place(Order|Cart)", "cancel[A|B]", `x\|y`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// TestRunTestsRegexGroupAlternationPasses: a Playwright grep regex with a
// grouped alternation is one token, matched as a regex by the presence check.
func TestRunTestsRegexGroupAlternationPasses(t *testing.T) {
	dir := t.TempDir()
	tests := &TestsConfig{Suites: []Suite{
		stageSuite(t, dir, "acc", `<testsuite tests="2"><testcase name="placeOrder"/><testcase name="placeCart"/></testsuite>`),
	}}
	if err := RunTests(nil, tests, dir, dir, TestOptions{Test: []string{"place(Order|Cart)"}}); err != nil {
		t.Fatalf("place(Order|Cart) must count as executed, got: %v", err)
	}
	if err := RunTests(nil, tests, dir, dir, TestOptions{Test: []string{"place(Ghost|Phantom)"}}); err == nil {
		t.Fatal("a regex that matched nothing must still fail")
	}
}

// TestRunTestsAlternationPasses: a passing `--test "A|B"` run is not reported
// as "never executed" — each alternative is checked on its own.
func TestRunTestsAlternationPasses(t *testing.T) {
	dir := t.TempDir()
	tests := &TestsConfig{Suites: []Suite{
		stageSuite(t, dir, "acc", `<testsuite tests="2"><testcase name="alpha [Channel: API]"/><testcase name="beta [Channel: API]"/></testsuite>`),
	}}
	if err := RunTests(nil, tests, dir, dir, TestOptions{Test: []string{"alpha|beta"}}); err != nil {
		t.Fatalf("A|B where both ran must pass, got: %v", err)
	}
}

func TestRunTestsAlternationNamesTheMissingAlternative(t *testing.T) {
	dir := t.TempDir()
	tests := &TestsConfig{Suites: []Suite{
		stageSuite(t, dir, "acc", `<testsuite tests="1"><testcase name="alpha"/></testsuite>`),
	}}
	err := RunTests(nil, tests, dir, dir, TestOptions{Test: []string{"alpha|ghost"}})
	if err == nil || !strings.Contains(err.Error(), "requested test(s) never executed: ghost —") {
		t.Fatalf("want only ghost reported, got: %v", err)
	}
}

func TestApplyTestFilterAfterAlternationSplit(t *testing.T) {
	names := splitAlternation([]string{"T1|T2"})
	if got := applyTestFilter("dotnet test --filter 'Category=X'", "&DisplayName~<test>", "fragment-or", names); got != "dotnet test --filter 'Category=X&(DisplayName~T1|DisplayName~T2)'" {
		t.Errorf("fragment-or: %q", got)
	}
	if got := applyTestFilter("gradle test", "--tests '*.<test>'", "repeat", names); got != "gradle test --tests '*.T1' --tests '*.T2'" {
		t.Errorf("repeat: %q", got)
	}
	if got := applyTestFilter("npx playwright test", "--grep '<test>'", "or", names); got != "npx playwright test --grep 'T1|T2'" {
		t.Errorf("or: %q", got)
	}
}

// TestRunTestsDotNetClassQualifiedName: a .NET token "Class.Method" matches the
// fully qualified TRX test name.
func TestRunTestsDotNetClassQualifiedName(t *testing.T) {
	dir := t.TempDir()
	trx := `<TestRun><ResultSummary><Counters executed="1" passed="1"/></ResultSummary>
<TestDefinitions><UnitTest id="u1"><TestMethod className="Shop.SystemTests.PlaceOrderTest" name="ShouldPlaceOrder"/></UnitTest></TestDefinitions>
<Results><UnitTestResult testId="u1" testName="Shop.SystemTests.PlaceOrderTest.ShouldPlaceOrder(channel: &quot;API&quot;)" outcome="Passed"/></Results></TestRun>`
	if err := os.WriteFile(filepath.Join(dir, "r.trx"), []byte(trx), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := &TestsConfig{Suites: []Suite{{ID: "acc", Name: "acc", Command: "go version", Path: ".", TestCountPath: "r.trx"}}}
	for _, tok := range []string{"PlaceOrderTest.ShouldPlaceOrder", "ShouldPlaceOrder", "SystemTests.PlaceOrderTest"} {
		if err := RunTests(nil, tests, dir, dir, TestOptions{Test: []string{tok}}); err != nil {
			t.Errorf("token %q must count as executed, got: %v", tok, err)
		}
	}
	if err := RunTests(nil, tests, dir, dir, TestOptions{Test: []string{"OtherTest.ShouldPlaceOrder"}}); err == nil {
		t.Error("a different class must not match")
	}
}

func TestExecutedTestNamesQualifiedJUnit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "r.xml")
	if err := os.WriteFile(p, []byte(`<testsuite><testcase classname="com.shop.PlaceOrderTest" name="shouldPlace [Channel: API]"/><testcase classname="com.shop.X" name="skippedOne"><skipped/></testcase></testsuite>`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := executedTestNamesQualified(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got["shouldPlace"] || !got["com.shop.PlaceOrderTest.shouldPlace"] || got["com.shop.X.skippedOne"] {
		t.Fatalf("got %v", got)
	}
	bare, _ := executedTestNames(p)
	if bare["com.shop.PlaceOrderTest.shouldPlace"] {
		t.Fatal("executedTestNames (NamesInReport) must stay bare")
	}
}

// TestRunTestsManualSuiteDoesNotProbeOtherSuites: without a probe universe
// (no --membership-probe), --suite never runs a suite outside the selection.
func TestRunTestsManualSuiteDoesNotProbeOtherSuites(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	tests := &TestsConfig{Suites: []Suite{
		stageSuite(t, dir, "acc-ui", `<testsuite tests="0"></testsuite>`),
		// Would write other/go.mod if it ran.
		{ID: "acc-api", Name: "acc-api", Command: "go mod init probe", Path: "other", TestCountPath: "r.xml"},
	}}
	err := RunTests(nil, tests, dir, dir, TestOptions{Suite: []string{"acc-ui"}, Test: []string{"apiOnly"}})
	if err == nil || !strings.Contains(err.Error(), "never executed: apiOnly") {
		t.Fatalf("want fail-loud, got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "go.mod")); err == nil {
		t.Fatal("a suite outside --suite ran")
	}
}

func TestMergeJUnitAddsEarlierCasesNewerWins(t *testing.T) {
	old := []byte(`<testsuite name="s" tests="2"><testcase classname="C" name="a"><failure message="old"/></testcase><testcase classname="C" name="b &amp; c"/></testsuite>`)
	cur := []byte(`<testsuite name="s" tests="1"><testcase classname="C" name="a"/></testsuite>`)
	merged, ok, err := mergeJUnit(old, cur)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	cases, err := junitCases(merged)
	if err != nil {
		t.Fatalf("merged XML must parse: %v\n%s", err, merged)
	}
	if len(cases) != 2 || cases[0].attr("name") != "a" || strings.Contains(cases[0].raw, "failure") || cases[1].attr("name") != "b & c" {
		t.Fatalf("got %+v\n%s", cases, merged)
	}
	if _, ok, _ := mergeJUnit(cur, cur); ok {
		t.Fatal("nothing to add must report ok=false")
	}
	selfClosing := []byte(`<testsuites><testsuite name="s" tests="0"/></testsuites>`)
	merged, ok, err = mergeJUnit(old, selfClosing)
	if err != nil || !ok {
		t.Fatalf("self-closing: ok=%v err=%v", ok, err)
	}
	if cases, err := junitCases(merged); err != nil || len(cases) != 2 {
		t.Fatalf("self-closing merge: %v %d\n%s", err, len(cases), merged)
	}
}

// TestFilteredRerunKeepsOtherResultsForSpecStatus: a full run writes results for
// two suites; a --test rerun of one test rewrites one file with only that test
// and deletes another (a runner cleaning its results dir). After the merge,
// spec's JUnit reader still sees every test, with the rerun's newer result.
func TestFilteredRerunKeepsOtherResultsForSpecStatus(t *testing.T) {
	dir := t.TempDir()
	apiRes := filepath.Join(dir, "results", "api.xml")
	uiRes := filepath.Join(dir, "results", "ui.xml")
	if err := os.MkdirAll(filepath.Dir(apiRes), 0o755); err != nil {
		t.Fatal(err)
	}
	full := map[string]string{
		apiRes: `<testsuite name="api"><testcase classname="Api" name="one"><failure message="red"/></testcase><testcase classname="Api" name="two"/></testsuite>`,
		uiRes:  `<testsuite name="ui"><testcase classname="Ui" name="three"/></testsuite>`,
	}
	for p, body := range full {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The test classes still exist in the tests tree.
	for _, src := range []string{"Api.java", "Ui.java"} {
		if err := os.WriteFile(filepath.Join(dir, src), []byte("class X {}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The "runner": rewrites api.xml with only `one` (now passing) and deletes
	// ui.xml, then the count report says `one` ran.
	script := filepath.Join(dir, "rerun.go")
	if err := os.WriteFile(script, []byte(`package main
import "os"
func main() {
	os.WriteFile("results/api.xml", []byte("<testsuite name=\"api\"><testcase classname=\"Api\" name=\"one\"/></testsuite>"), 0o644)
	os.Remove("results/ui.xml")
	os.WriteFile("count.xml", []byte("<testsuite tests=\"1\"><testcase name=\"one\"/></testsuite>"), 0o644)
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := &TestsConfig{Suites: []Suite{{ID: "acc", Name: "acc", Command: "go run rerun.go", Path: ".", TestCountPath: "count.xml"}}}
	opts := TestOptions{
		Test:        []string{"one"},
		ResultFiles: func() ([]string, error) { return []string{apiRes, uiRes}, nil },
	}
	if err := RunTests(nil, tests, dir, dir, opts); err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	got, err := spec.ReadJUnitFiles([]string{apiRes, uiRes})
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]spec.Status{}
	for _, tc := range got {
		status[tc.Class+"."+tc.Method] = tc.Status()
	}
	want := map[string]spec.Status{"Api.one": spec.StatusPassed, "Api.two": spec.StatusPassed, "Ui.three": spec.StatusPassed}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("spec sees %v, want %v", status, want)
	}
}

// TestUnfilteredRunDoesNotMerge: a full run replaces results as before.
func TestUnfilteredRunDoesNotMerge(t *testing.T) {
	if filteredRun(TestOptions{Suite: []string{"smoke"}}) {
		t.Fatal("a --suite-only run is not filtered")
	}
	for _, o := range []TestOptions{{Test: []string{"x"}}, {Sample: true}} {
		if !filteredRun(o) {
			t.Fatalf("%+v must be a filtered run", o)
		}
	}
}

// TestMergeDoesNotRestoreStaleFileOfDeletedClass: a result file the filtered
// run deleted comes back only when its test class still exists in the tests
// tree; a renamed or deleted class's file stays gone.
func TestMergeDoesNotRestoreStaleFileOfDeletedClass(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "TEST-Live.xml")
	stale := filepath.Join(dir, "TEST-Gone.xml")
	for p, class := range map[string]string{live: "com.shop.LiveTest", stale: "com.shop.GoneTest"} {
		body := `<testsuite name="s"><testcase classname="` + class + `" name="a"/></testsuite>`
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "LiveTest.java"), []byte("class LiveTest {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := snapshotResults([]string{live, stale})
	os.Remove(live)
	os.Remove(stale)
	n, err := snap.mergeInto(dir)
	if err != nil || n != 1 {
		t.Fatalf("restored %d, err %v", n, err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("live file must be restored: %v", err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatal("stale file must stay deleted")
	}
}

// TestMergeJUnitPutsCasesInOwnSuiteAndFixesCounters: with several suites
// (Playwright), an earlier case lands in the suite of the same name, not the
// last one, and the counters match the case list; prefixes survive.
func TestMergeJUnitPutsCasesInOwnSuiteAndFixesCounters(t *testing.T) {
	old := []byte(`<testsuites><testsuite name="a" tests="2" failures="1" skipped="0"><testcase classname="A" name="x"/><testcase classname="A" name="y"><failure message="m"/></testcase></testsuite>` +
		`<testsuite name="b" tests="1" failures="0"><x:testcase xmlns:x="urn:x" classname="B" name="z"/></testsuite></testsuites>`)
	cur := []byte(`<testsuites><testsuite name="a" tests="1" failures="0" skipped="0"><testcase classname="A" name="x"/></testsuite>` +
		`<testsuite name="b" tests="0" failures="0"></testsuite></testsuites>`)
	merged, ok, err := mergeJUnit(old, cur)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	doc, err := parseJUnit(merged)
	if err != nil {
		t.Fatalf("merged XML must parse: %v\n%s", err, merged)
	}
	if len(doc.suites) != 2 || len(doc.suites[0].cases) != 2 || len(doc.suites[1].cases) != 1 {
		t.Fatalf("cases in wrong suites: %s", merged)
	}
	out := string(merged)
	if !strings.Contains(out, `name="a" tests="2" failures="1"`) || !strings.Contains(out, `name="b" tests="1"`) {
		t.Fatalf("counters not updated: %s", out)
	}
	if !strings.Contains(out, `<x:testcase xmlns:x="urn:x"`) {
		t.Fatalf("namespace prefix dropped: %s", out)
	}
}

func mergeStaleFixture(t *testing.T, classname string, sources map[string]string) (restored bool) {
	t.Helper()
	dir := t.TempDir()
	res := filepath.Join(dir, "TEST-X.xml")
	body := `<testsuite name="s"><testcase classname="` + classname + `" name="a"/></testsuite>`
	if err := os.WriteFile(res, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, content := range sources {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap := snapshotResults([]string{res})
	os.Remove(res)
	if _, err := snap.mergeInto(dir); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(res)
	return err == nil
}

// TestMergeStaleDoubtMeansRestore: nothing is dropped unless the tests tree has
// sources and none of the file's classes is in them.
func TestMergeStaleDoubtMeansRestore(t *testing.T) {
	if !mergeStaleFixture(t, "com.shop.FooTest", nil) {
		t.Error("no sources at all: must restore")
	}
	if !mergeStaleFixture(t, "com.shop.FooTest", map[string]string{"src/test/kotlin/FooTest.kt": "class FooTest"}) {
		t.Error(".kt source: must restore")
	}
	if !mergeStaleFixture(t, "com.shop.FooTest", map[string]string{"src/main/out/FooTest.java": "class FooTest {}"}) {
		t.Error("source under a package folder named out: must restore")
	}
	if !mergeStaleFixture(t, "com.shop.FooTest", map[string]string{"src/Other.cs": "class Other {} class FooTest {}"}) {
		t.Error("class defined in a differently named file: must restore")
	}
	if !mergeStaleFixture(t, "tests/odd.spec.xyz", map[string]string{"A.java": "x"}) {
		t.Error("unsupported path extension: must restore")
	}
	if !mergeStaleFixture(t, "tests/place.spec.ts", map[string]string{"tests/place.spec.ts": ""}) {
		t.Error("playwright path classname: must restore")
	}
	if mergeStaleFixture(t, "com.shop.GoneTest", map[string]string{"src/LiveTest.java": "class LiveTest {}"}) {
		t.Error("class absent from every source: must stay deleted")
	}
}

// TestMergeJUnitAddsSuiteMissingFromCur: an earlier suite the new file lacks
// (another spec file in Playwright JUnit) is added whole under <testsuites>,
// not folded into the last suite.
func TestMergeJUnitAddsSuiteMissingFromCur(t *testing.T) {
	old := []byte(`<testsuites><testsuite name="a.spec.ts" tests="1"><testcase classname="a.spec.ts" name="x"/></testsuite>` +
		`<testsuite name="b.spec.ts" tests="1" failures="1"><testcase classname="b.spec.ts" name="y"><failure message="m"><![CDATA[<failure>]]></failure></testcase></testsuite></testsuites>`)
	cur := []byte(`<testsuites><testsuite name="a.spec.ts" tests="1"><testcase classname="a.spec.ts" name="x"/></testsuite></testsuites>`)
	merged, ok, err := mergeJUnit(old, cur)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	doc, err := parseJUnit(merged)
	if err != nil || len(doc.suites) != 2 {
		t.Fatalf("err=%v suites=%d\n%s", err, len(doc.suites), merged)
	}
	if len(doc.suites[0].cases) != 1 || doc.suites[1].name != "b.spec.ts" || len(doc.suites[1].cases) != 1 {
		t.Fatalf("case in the wrong suite:\n%s", merged)
	}
	if doc.suites[1].cases[0].failure != 1 {
		t.Fatalf("failure child must be counted once")
	}
	if !strings.Contains(string(merged), `name="a.spec.ts" tests="1"`) {
		t.Fatalf("suite a must be untouched:\n%s", merged)
	}
}

// TestMergeStalePathDerivedNamesMatchOnlyFileStems: a renamed Playwright spec
// stays gone even when another source merely contains the word "place".
func TestMergeStalePathDerivedNamesMatchOnlyFileStems(t *testing.T) {
	if mergeStaleFixture(t, "tests/place.spec.ts", map[string]string{"tests/order.spec.ts": "// place the order"}) {
		t.Error("renamed spec must stay deleted")
	}
}

// TestMergeStaleIndexDoubtRestores: a source file over the size cap or a
// directory that cannot be indexed is doubt, so the result file is restored.
func TestMergeStaleIndexDoubtRestores(t *testing.T) {
	big := strings.Repeat("x", maxSourceBytes+1)
	if !mergeStaleFixture(t, "com.shop.GoneTest", map[string]string{"src/Huge.java": big, "src/Live.java": "class Live {}"}) {
		t.Error("oversized source: must restore")
	}
	idx := indexSources(filepath.Join(t.TempDir(), "missing"))
	if idx.doubt == "" {
		t.Error("unreadable root must be doubt")
	}
}

// TestMergeJUnitIntoEmptyTestsuites: an empty or self-closing <testsuites>
// takes every earlier suite whole, with counters recounted to the cases added.
func TestMergeJUnitIntoEmptyTestsuites(t *testing.T) {
	old := []byte(`<testsuites><testsuite name="a" tests="3" failures="2"><testcase classname="A" name="x"/><testcase classname="A" name="y"/></testsuite></testsuites>`)
	for _, cur := range []string{`<testsuites></testsuites>`, `<testsuites/>`, `<testsuites name="r" />`} {
		merged, ok, err := mergeJUnit(old, []byte(cur))
		if err != nil || !ok {
			t.Fatalf("%s: ok=%v err=%v", cur, ok, err)
		}
		doc, err := parseJUnit(merged)
		if err != nil || len(doc.suites) != 1 || len(doc.suites[0].cases) != 2 {
			t.Fatalf("%s: err=%v%s%s", cur, err, "\n", merged)
		}
		if !strings.Contains(string(merged), `tests="2" failures="0"`) {
			t.Fatalf("%s: counters not recounted:%s%s", cur, "\n", merged)
		}
	}
}

// Describe-title classnames (jest-junit, Mocha, vitest) are no class names: the
// lookup cannot decide, so the result file is restored, never dropped.
func TestClassStemNonIdentifierIsDoubt(t *testing.T) {
	for _, cn := range []string{"Place order", "v1.2 orders", "orders: place"} {
		if _, _, ok := classStem(cn); ok {
			t.Errorf("classStem(%q) ok = true, want false (doubt)", cn)
		}
	}
	if stem, _, ok := classStem("Shop.Tests.Repo`1"); !ok || stem != "Repo" {
		t.Errorf("classStem(generic) = %q, %v, want Repo, true", stem, ok)
	}
}

func TestDeclREFindsModifiedAndOtherLanguageDeclarations(t *testing.T) {
	src := "enum class Color\nrecord struct Point\npublic sealed class Orders\nPublic Class VbTests\nmodule FsTests =\nexport class PlaceOrder {}"
	got := map[string]bool{}
	for _, m := range declRE.FindAllStringSubmatch(src, -1) {
		got[m[1]] = true
	}
	for _, want := range []string{"Color", "Point", "Orders", "VbTests", "FsTests", "PlaceOrder"} {
		if !got[want] {
			t.Errorf("declRE missed %q (got %v)", want, got)
		}
	}
}

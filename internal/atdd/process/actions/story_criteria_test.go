package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// writeCriteriaProjectConfig writes a gh-optivem.yaml whose typescript
// system-test at results/ puts the JUnit results under results/junit-results/.
func writeCriteriaProjectConfig(t *testing.T, root string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "gh-optivem.yaml"), []byte("system-test:\n  path: results\n  lang: typescript\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// appendSpecSection appends a spec: section holding settings (one key per
// line) to root's gh-optivem.yaml, creating it when missing.
func appendSpecSection(t *testing.T, root, settings string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(root, "gh-optivem.yaml"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("spec:\n  " + settings + "\n"); err != nil {
		t.Fatal(err)
	}
}

// criteriaRepo builds a repo with the two-criterion use case, a gh-optivem.yaml
// with a spec: section and a JUnit file with the given <testcase> elements.
func criteriaRepo(t *testing.T, cases string) string {
	t.Helper()
	root := mergeRepo(t, mergeTestUseCase)
	writeCriteriaProjectConfig(t, root)
	appendSpecSection(t, root, "threshold: 100")
	dir := filepath.Join(root, "results", "junit-results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.xml"), []byte("<testsuite name=\"s\">"+cases+"</testsuite>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func junitCase(name, tag, body string) string {
	return `<testcase name="` + name + `" classname="c"><properties><property name="tag" value="` + tag + `"/></properties>` + body + `</testcase>`
}

func criteriaCtx(suite, merged string) *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Params["suite"] = suite
	ctx.Set(CtxKeyMergedCriteria, merged)
	return ctx
}

const failedBody = `<failure message="x"/>`
const skippedBody = `<skipped/>`

func TestCheckStoryCriteriaNotPassing(t *testing.T) {
	cases := []struct {
		name    string
		cases   string
		wantErr string // empty = pass
	}{
		{"failing and in-progress pass", junitCase("t1", "UC-001.1", failedBody) + junitCase("t2", "UC-001.2", failedBody), ""},
		{"verified fails", junitCase("t1", "UC-001.1", failedBody) + junitCase("t2", "UC-001.2", ""), "UC-001.2 is Verified"},
		{"no test is planned", junitCase("t1", "UC-001.1", failedBody), "UC-001.2 is Planned (no passing or failing test found)"},
		{"skipped only is planned", junitCase("t1", "UC-001.1", failedBody) + junitCase("t2", "UC-001.2", skippedBody), "UC-001.2 is Planned (no passing or failing test found)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newActions(Deps{RepoPath: criteriaRepo(t, c.cases)})
			out := a.checkStoryCriteriaNotPassing(criteriaCtx("acceptance", "UC-001.1, UC-001.2"))
			assertCriteriaOutcome(t, out, c.wantErr)
		})
	}
}

func TestCheckStoryCriteriaVerified(t *testing.T) {
	cases := []struct {
		name    string
		cases   string
		wantErr string
	}{
		{"all passing", junitCase("t1", "UC-001.1", "") + junitCase("t2", "UC-001.2", ""), ""},
		{"failing names criterion and state", junitCase("t1", "UC-001.1", "") + junitCase("t2", "UC-001.2", failedBody), "UC-001.2 is Failing"},
		{"missing test", junitCase("t1", "UC-001.1", ""), "UC-001.2 is Planned (no passing or failing test found)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newActions(Deps{RepoPath: criteriaRepo(t, c.cases)})
			out := a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1, UC-001.2"))
			assertCriteriaOutcome(t, out, c.wantErr)
		})
	}
}

func TestCheckStoryCriteria_WipTagIsInProgress(t *testing.T) {
	wip := `<testcase name="t1" classname="c"><properties><property name="tag" value="UC-001.1"/><property name="tag" value="wip"/></properties></testcase>`
	a := newActions(Deps{RepoPath: criteriaRepo(t, wip+junitCase("t2", "UC-001.2", failedBody))})
	// In progress, but its only test passes: no failing test (optivem/gh-optivem#286).
	assertCriteriaOutcome(t, a.checkStoryCriteriaNotPassing(criteriaCtx("acceptance", "UC-001.1, UC-001.2")), "UC-001.1 has no failing test")
	assertCriteriaOutcome(t, a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1")), "UC-001.1 is In progress")
	wipFailing := `<testcase name="t1" classname="c"><properties><property name="tag" value="UC-001.1"/><property name="tag" value="wip"/></properties>` + failedBody + `</testcase>`
	a = newActions(Deps{RepoPath: criteriaRepo(t, wipFailing+junitCase("t2", "UC-001.2", failedBody))})
	assertCriteriaOutcome(t, a.checkStoryCriteriaNotPassing(criteriaCtx("acceptance", "UC-001.1, UC-001.2")), "")
}

// Each new criterion must fail because the behaviour is missing
// (optivem/gh-optivem#286).
func TestCheckStoryCriteriaNotPassing_RightRed(t *testing.T) {
	assertion := `<failure type="org.opentest4j.AssertionFailedError" message="expected: &lt;3&gt; but was: &lt;0&gt;"/>`
	cases := []struct {
		name    string
		t2      string // body of UC-001.2's test
		wantErr string
	}{
		{"assertion failure is a right red", assertion, ""},
		{"404 is a right red", `<failure message="expected status 200 but was 404 Not Found"/>`, ""},
		{"unknown UI element is a right red", `<failure message="TimeoutError: locator.click: Timeout 5000ms exceeded. waiting for getByTestId('export')"/>`, ""},
		{"java driver stub", `<error type="java.lang.UnsupportedOperationException" message="TODO: System Driver"/>`, "UC-001.2 fails for the wrong reason in t2: a stub was reached (the test side is unfinished) (TODO: System Driver)"},
		{"typescript DSL stub", `<failure message="Error: TODO: DSL">at ShopDsl.viewProductList</failure>`, "UC-001.2 fails for the wrong reason in t2: a stub was reached"},
		{"dotnet not implemented", `<failure message="System.NotImplementedException : The method or operation is not implemented."/>`, "a not-implemented exception was thrown"},
		{"java compile error", `<error type="java.lang.Error" message="Unresolved compilation problem: the method x() is undefined"/>`, "the test code does not compile or link"},
		{"typescript crash", `<failure message="TypeError: Cannot read properties of undefined (reading 'id')"/>`, "the test code crashed (TypeError)"},
		{"dotnet crash", `<failure message="System.NullReferenceException : Object reference not set"/>`, "the test code crashed (NullReferenceException)"},
		{"empty failure detail", `<failure/>`, "UC-001.2 fails for the wrong reason in t2: the failure report has no detail"},
		{"system down (browser network error)", `<failure message="page.goto: net::ERR_CONNECTION_REFUSED at http://localhost:3000/"/>`, "system under test unreachable"},
		{"500 response", `<failure message="expected status 200 but was 500 Internal Server Error"/>`, "the system answered with a server error (5xx)"},
		{"assertion mentioning not implemented is a right red", `<failure type="java.lang.AssertionError" message="expected the export to be offered, but the page says: not implemented yet"/>`, ""},
		{"browser crash", `<failure message="TargetClosedError: Target page, context or browser has been closed"/>`, "browser could not launch"},
		{"wrong red on one channel taints the criterion", assertion + `</testcase>` + `<testcase name="t2 [Channel: UI]" classname="c"><properties><property name="tag" value="UC-001.2"/></properties><failure message="java.lang.NullPointerException"/>`, "UC-001.2 fails for the wrong reason in t2 [Channel: UI]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newActions(Deps{RepoPath: criteriaRepo(t, junitCase("t1", "UC-001.1", assertion)+junitCase("t2", "UC-001.2", c.t2))})
			out := a.checkStoryCriteriaNotPassing(criteriaCtx("acceptance", "UC-001.1, UC-001.2"))
			assertCriteriaOutcome(t, out, c.wantErr)
			if c.wantErr != "" && strings.Contains(out.Err.Error(), "UC-001.1") {
				t.Errorf("the right red UC-001.1 must not be named: %v", out.Err)
			}
		})
	}
}

// A criterion with no failing test fails, together with a state mismatch on
// another criterion, in one message.
func TestCheckStoryCriteriaNotPassing_NoFailingTest(t *testing.T) {
	stub := `<error type="java.lang.UnsupportedOperationException" message="TODO: System Driver"/>`
	a := newActions(Deps{RepoPath: criteriaRepo(t, junitCase("t1", "UC-001.1", stub))})
	out := a.checkStoryCriteriaNotPassing(criteriaCtx("acceptance", "UC-001.1, UC-001.2"))
	assertCriteriaOutcome(t, out, "UC-001.2 is Planned (no passing or failing test found)")
	assertCriteriaOutcome(t, out, "UC-001.1 fails for the wrong reason in t1")
}

func TestClassifyRightRed(t *testing.T) {
	for detail, wantOK := range map[string]bool{
		"java.lang.AssertionError\nexpected [true] but was [false]": true,
		"Xunit.Sdk.EqualException: Assert.Equal() Failure":          true,
		"Error: expect(received).toBe(expected)":                    true,
		"Response status 404 Not Found":                             true,
		"org.apache.commons.lang3.NotImplementedException":          false,
		"":    false,
		"   ": false,
		"expected feature to be enabled, but it is not implemented in the response":   true,
		"page.goto: net::ERR_CONNECTION_REFUSED at http://localhost:3000":             false,
		"expected status 200 but was 500":                                             false,
		"Response status code does not indicate success: 500 (Internal Server Error)": false,
		"HTTP 503":                                             false,
		"503 Service Unavailable":                              false,
		"expected 404 but was 502":                             false,
		"expected 500 items but found 3":                       true,
		"java.net.UnknownHostException: shop":                  false,
		"read ECONNRESET":                                      false,
		"java.lang.NoSuchMethodError: Driver.export()":         false,
		"error CS0117: 'Driver' does not contain a definition": false,
		"error TS2339: Property 'export' does not exist":       false,
		"ReferenceError: driver is not defined":                false,
		"java.lang.ClassCastException":                         false,
		"System.InvalidCastException":                          false,
		"java.net.ConnectException: Connection refused":        false,
	} {
		if ok, reason := classifyRightRed(detail); ok != wantOK {
			t.Errorf("classifyRightRed(%q) = %v (%s), want %v", detail, ok, reason, wantOK)
		}
	}
}

func TestCheckStoryCriteria_NoOps(t *testing.T) {
	// Results that would fail both expectations, so only a no-op passes.
	a := newActions(Deps{RepoPath: criteriaRepo(t, junitCase("t1", "UC-001.1", failedBody))})
	for name, ctx := range map[string]*statemachine.Context{
		"contract suite":    criteriaCtx("contract-stub", "UC-001.1"),
		"channel partition": criteriaCtx("acceptance-ui", "UC-001.1"),
		"no suite":          criteriaCtx("", "UC-001.1"),
		"empty criteria":    criteriaCtx("acceptance", ""),
		"blank criteria":    criteriaCtx("acceptance", " , "),
		"absent criteria key": func() *statemachine.Context {
			c := statemachine.NewContext()
			c.Params["suite"] = "acceptance"
			return c
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			assertCriteriaOutcome(t, a.checkStoryCriteriaVerified(ctx), "")
			assertCriteriaOutcome(t, a.checkStoryCriteriaNotPassing(ctx), "")
		})
	}
	// A no-op needs no spec: section at all.
	bare := newActions(Deps{RepoPath: t.TempDir()})
	assertCriteriaOutcome(t, bare.checkStoryCriteriaVerified(criteriaCtx("acceptance", "")), "")
}

func TestCheckStoryCriteria_UnconfiguredSkipsWithNotice(t *testing.T) {
	for name, setup := range map[string]func(root string){
		"no spec: section": func(string) {},
		"no results": func(root string) {
			appendSpecSection(t, root, "threshold: 50")
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := mergeRepo(t, mergeTestUseCase)
			setup(root)
			var buf bytes.Buffer
			a := newActions(Deps{RepoPath: root, Out: outlog.Default(&buf)})
			assertCriteriaOutcome(t, a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1")), "")
			if !strings.Contains(buf.String(), "skipped") || !strings.Contains(buf.String(), "not configured") {
				t.Errorf("want a skip notice, got %q", buf.String())
			}
		})
	}
}

func TestCheckStoryCriteria_RealFailuresAreErrors(t *testing.T) {
	root := mergeRepo(t, mergeTestUseCase)
	appendSpecSection(t, root, "exclude: [unterminated")
	a := newActions(Deps{RepoPath: root})
	if out := a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1")); out.Err == nil {
		t.Error("a malformed spec: section must error")
	}
	root = mergeRepo(t, mergeTestUseCase)
	writeCriteriaProjectConfig(t, root)
	appendSpecSection(t, root, "threshold: 100")
	a = newActions(Deps{RepoPath: root})
	assertCriteriaOutcome(t, a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1")), "no JUnit XML files matched")
}

func TestCheckStoryCriteriaVerifiedAll_IgnoresSuiteParam(t *testing.T) {
	a := newActions(Deps{RepoPath: criteriaRepo(t, junitCase("t1", "UC-001.1", "")+junitCase("t2", "UC-001.2", failedBody))})
	// No suite param at all (change-system-behavior): still checked.
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyMergedCriteria, "UC-001.1, UC-001.2")
	assertCriteriaOutcome(t, a.checkStoryCriteriaVerifiedAll(ctx), "UC-001.2 is Failing")
	ctx.Set(CtxKeyMergedCriteria, "UC-001.1")
	assertCriteriaOutcome(t, a.checkStoryCriteriaVerifiedAll(ctx), "")
	// Empty merged-criteria stays a no-op.
	assertCriteriaOutcome(t, a.checkStoryCriteriaVerifiedAll(statemachine.NewContext()), "")
}

func assertCriteriaOutcome(t *testing.T, out statemachine.Outcome, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if out.Err != nil {
			t.Fatalf("want pass, got %v", out.Err)
		}
		return
	}
	if out.Err == nil || !strings.Contains(out.Err.Error(), wantErr) {
		t.Fatalf("want error containing %q, got %v", wantErr, out.Err)
	}
}

func TestSpecResults_FromTheRunsConfig(t *testing.T) {
	root := t.TempDir() // no gh-optivem.yaml at the root
	pc := &projectconfig.Config{}
	pc.SystemTest.Lang = "typescript"
	pc.SystemTest.Path = "results"
	a := actions{deps: Deps{Config: pc}}
	got, err := a.specResults(root)
	if err != nil || len(got) != 1 || got[0] != "results/junit-results/*.xml" {
		t.Fatalf("specResults = %v, %v; want the run's config's results glob", got, err)
	}
}

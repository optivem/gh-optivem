package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

const useCaseWithESCC = `---
id: UC-002
title: Place Order
---

# Place Order

## Narrative

A customer places an order.

## Business Rules

- The total includes tax.

## Acceptance Criteria

- UC-002.1: An order is placed.

## External System Contract Criteria

External System: ERP
  Shared (stub + real):
    Given products Apple (1.00)
    Then ERP has products Apple (1.00)
`

const useCaseWithoutESCC = `---
id: UC-001
title: Browse Products
---

## Narrative

A customer browses products.

- UC-001.1: The products are listed.
`

// useCaseRepo is a git repo holding two use cases.
func useCaseRepo(t *testing.T) string {
	t.Helper()
	root := gitRepo(t, map[string]string{
		"docs/use-cases/UC-001-browse-products.md": useCaseWithoutESCC,
		"docs/use-cases/UC-002-place-order.md":     useCaseWithESCC,
	})
	addOrigin(t, root)
	return root
}

// addOrigin gives the repo a bare origin with its branch.
func addOrigin(t *testing.T, root string) (base string) {
	t.Helper()
	base = strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"))
	origin := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, root, "init", "--bare", "-q", origin)
	runGit(t, root, "remote", "add", "origin", origin)
	runGit(t, root, "push", "-q", "origin", base)
	runGit(t, root, "remote", "set-head", "origin", base)
	return base
}

// loopConfig is characterizeConfig with the driver port layers the
// port-changed derivation reads.
func loopConfig() *projectconfig.Config {
	cfg := characterizeConfig()
	cfg.SystemTest.Paths["system-driver-port"] = "system-test/driver/port/system"
	cfg.SystemTest.Paths["external-system-driver-port"] = "system-test/driver/port/external"
	return cfg
}

func loopActions(root string) actions {
	return newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}})
}

// layerCtx is a use case call scope whose system-test start commit is the
// repo's current HEAD (record-start-commits' value).
func layerCtx(t *testing.T, root, useCases, layer string) *statemachine.Context {
	t.Helper()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeySystemTestStartCommit, strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD")))
	ctx.Params["use-cases"] = useCases
	ctx.Params["layer-process"] = layer
	return ctx
}

// stamp makes id the current use case and stamps its State
// (restamp-current-use-case).
func stamp(a actions, ctx *statemachine.Context, id string) statemachine.Outcome {
	ctx.Set(CtxKeyUseCaseID, id)
	return a.restampUseCase(ctx)
}

// taggedJavaTest is an acceptance test class with one test per name, each
// tagged with its criterion id.
func taggedJavaTest(class string, tests map[string]string) string {
	var b strings.Builder
	b.WriteString("class " + class + " {\n")
	for name, tag := range tests {
		b.WriteString("    @Test\n    @Tag(\"" + tag + "\")\n    void " + name + "() {\n        scenario\n                .when().placeOrder()\n                .then().shouldSucceed();\n    }\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func TestStampUseCase_StampsESCC(t *testing.T) {
	root := useCaseRepo(t)
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-002,UC-001", "characterize-adapter-layer")

	if out := stamp(a, ctx, "UC-002"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if ctx.Get("ticket-has-escc") != true {
		t.Fatalf("ticket-has-escc = %v, want true", ctx.Get("ticket-has-escc"))
	}
	if systems, _ := ctx.Get("escc-systems").([]string); len(systems) != 1 || systems[0] != "ERP" {
		t.Errorf("escc-systems = %v, want [ERP]", ctx.Get("escc-systems"))
	}
	if body := ctx.GetString("external-system-contract-criteria"); body == "" || body[:len("External System: ERP")] != "External System: ERP" {
		t.Errorf("external-system-contract-criteria = %q", body)
	}

	if out := stamp(a, ctx, "UC-001"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if ctx.Get("ticket-has-escc") != false || ctx.GetString("external-system-contract-criteria") != "" || ctx.Get("escc-systems") != nil && len(ctx.Get("escc-systems").([]string)) != 0 {
		t.Fatalf("UC-001 has no ESCC; stale keys: has=%v systems=%v", ctx.Get("ticket-has-escc"), ctx.Get("escc-systems"))
	}
}

func TestStampUseCase_UnknownUseCaseHasNoESCC(t *testing.T) {
	root := useCaseRepo(t)
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-009", "write-use-case-criteria")
	if out := stamp(a, ctx, "UC-009"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if ctx.GetString(CtxKeyUseCaseID) != "UC-009" || ctx.Get("ticket-has-escc") != false {
		t.Fatalf("id=%q has-escc=%v", ctx.GetString(CtxKeyUseCaseID), ctx.Get("ticket-has-escc"))
	}
}

func TestRestampUseCase_PicksUpLateCriteria(t *testing.T) {
	root := useCaseRepo(t)
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-001,UC-002", "characterize-dsl-layer")
	if out := stamp(a, ctx, "UC-001"); out.Err != nil || ctx.Get("ticket-has-escc") != false {
		t.Fatalf("err=%v has-escc=%v", out.Err, ctx.Get("ticket-has-escc"))
	}
	p := filepath.Join(root, "docs", "use-cases", "UC-001-browse-products.md")
	escc := "\n## External System Contract Criteria\n\nExternal System: Clock\n  Shared (stub + real):\n    Given the time is 10:00\n    Then Clock returns 10:00\n"
	if err := os.WriteFile(p, []byte(useCaseWithoutESCC+escc), 0o644); err != nil {
		t.Fatal(err)
	}

	if out := a.restampUseCase(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if ctx.GetString(CtxKeyUseCaseID) != "UC-001" || ctx.Get("ticket-has-escc") != true || ctx.Get(CtxKeyUseCaseLeft) != true {
		t.Fatalf("restamp: id=%q has-escc=%v left=%v", ctx.GetString(CtxKeyUseCaseID), ctx.Get("ticket-has-escc"), ctx.Get(CtxKeyUseCaseLeft))
	}
}

func TestRestampUseCase_Errors(t *testing.T) {
	root := useCaseRepo(t)
	a := loopActions(root)
	if out := a.restampUseCase(statemachine.NewContext()); out.Err == nil {
		t.Error("restamp without a current use case must error")
	}
	if out := stamp(a, statemachine.NewContext(), "UC-001"); out.Err == nil || !strings.Contains(out.Err.Error(), CtxKeySystemTestStartCommit) {
		t.Errorf("restamp without a system-test start commit must error, got %v", out.Err)
	}
	if out := stamp(newActions(Deps{RepoPath: root, Stdout: &bytes.Buffer{}}), layerCtx(t, root, "", ""), "UC-001"); out.Err == nil {
		t.Error("restamp without a config must error")
	}
}

// Gap 1: in the bulk layers each use case gets its own test-names and
// port-changed flags, derived from its tagged tests and its layer commits
// (directory-keyed, since the start commit), never the previous use case's.
func TestStampUseCase_RederivesTestsAndPortChanges(t *testing.T) {
	root := useCaseRepo(t)
	// Before the start commit: an earlier run's UC-002 DSL-port change, which
	// must not count.
	writeRepoFile(t, root, "system-test/dsl/port/Old.java", "interface Old {}\n")
	commitAll(t, root, "#1 old - ACCEPTANCE TESTS (UC-002)")
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-001,UC-002", "characterize-dsl-layer")

	writeRepoFile(t, root, "system-test/at/BrowseTest.java", taggedJavaTest("BrowseTest", map[string]string{"shouldListProducts": "UC-001.1"}))
	writeRepoFile(t, root, "system-test/dsl/port/BrowseDsl.java", "interface BrowseDsl {}\n")
	commitAll(t, root, "#1 t - ACCEPTANCE TESTS (UC-001)")
	writeRepoFile(t, root, "system-test/at/OrderTest.java", taggedJavaTest("OrderTest", map[string]string{"shouldPlaceOrder": "UC-002.1"}))
	commitAll(t, root, "#1 t - ACCEPTANCE TESTS (UC-002)")
	writeRepoFile(t, root, "system-test/dsl/core/BrowseImpl.java", "class BrowseImpl {}\n")
	commitAll(t, root, "#1 t - DSL (UC-001)")
	writeRepoFile(t, root, "system-test/driver/port/system/dto/OrderRequest.java", "record OrderRequest() {}\n")
	writeRepoFile(t, root, "system-test/driver/port/external/erp/ErpDriver.java", "interface ErpDriver {}\n")
	commitAll(t, root, "#1 t - DSL (UC-002)")

	if out := stamp(a, ctx, "UC-001"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if names, _ := ctx.Get("test-names").([]string); len(names) != 1 || names[0] != "shouldListProducts" {
		t.Errorf("UC-001 test-names = %v", ctx.Get("test-names"))
	}
	if ctx.Get("dsl-port-changed") != true || ctx.Get("system-driver-port-changed") != false || ctx.Get("external-driver-port-changed") != false {
		t.Errorf("UC-001 flags dsl=%v sys=%v ext=%v, want true/false/false", ctx.Get("dsl-port-changed"), ctx.Get("system-driver-port-changed"), ctx.Get("external-driver-port-changed"))
	}
	if _, ok := ctx.State["external-driver-port-changed-paths"]; ok {
		t.Errorf("UC-001 has no external port change; paths = %q", ctx.GetString("external-driver-port-changed-paths"))
	}

	if out := stamp(a, ctx, "UC-002"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if names, _ := ctx.Get("test-names").([]string); len(names) != 1 || names[0] != "shouldPlaceOrder" {
		t.Errorf("UC-002 test-names = %v", ctx.Get("test-names"))
	}
	// A DTO-only system driver port change counts (directory-keyed).
	if ctx.Get("dsl-port-changed") != false || ctx.Get("system-driver-port-changed") != true || ctx.Get("external-driver-port-changed") != true {
		t.Errorf("UC-002 flags dsl=%v sys=%v ext=%v, want false/true/true", ctx.Get("dsl-port-changed"), ctx.Get("system-driver-port-changed"), ctx.Get("external-driver-port-changed"))
	}
	if got := ctx.GetString("external-driver-port-changed-paths"); got != "system-test/driver/port/external/erp/ErpDriver.java" {
		t.Errorf("UC-002 external-driver-port-changed-paths = %q", got)
	}
}

// The external layer's own commit carries the contract test writer's DSL port
// changes: they count for dsl-port-changed together with (not instead of) the
// acceptance test layer's.
func TestStampUseCase_DslPortChangesMergeExternalAndAcceptanceCommits(t *testing.T) {
	root := useCaseRepo(t)
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-001", "characterize-dsl-layer")

	writeRepoFile(t, root, "system-test/dsl/port/ErpDsl.java", "interface ErpDsl {}\n")
	commitAll(t, root, "#1 t - EXTERNAL SYSTEMS (UC-001)")
	// The acceptance test commit changes no DSL port file: a second source
	// label must not overwrite the first one's files.
	writeRepoFile(t, root, "system-test/at/BrowseTest.java", taggedJavaTest("BrowseTest", map[string]string{"shouldListProducts": "UC-001.1"}))
	commitAll(t, root, "#1 t - ACCEPTANCE TESTS (UC-001)")

	if out := stamp(a, ctx, "UC-001"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if ctx.Get("dsl-port-changed") != true {
		t.Fatalf("dsl-port-changed = %v, want true (from the EXTERNAL SYSTEMS commit)", ctx.Get("dsl-port-changed"))
	}
}

// Before a use case's acceptance test layer it has no tagged tests and no
// port change: test-names is unset (an empty list would run the whole suite)
// and the flags are false, whatever the previous use case left.
func TestStampUseCase_FirstPassClearsPreviousUseCase(t *testing.T) {
	root := useCaseRepo(t)
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-001", "characterize-at-layer")
	ctx.Set("test-names", []string{"previousTest"})
	ctx.Set("dsl-port-changed", true)
	ctx.Set("system-driver-port-changed", true)
	ctx.Set("external-driver-port-changed-paths", "system-test/driver/port/external/clock/Clock.java")
	if out := stamp(a, ctx, "UC-001"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if _, ok := ctx.State["test-names"]; ok {
		t.Errorf("test-names = %v, want unset", ctx.Get("test-names"))
	}
	if _, ok := ctx.State["external-driver-port-changed-paths"]; ok {
		t.Error("external-driver-port-changed-paths must be unset")
	}
	if ctx.Get("dsl-port-changed") != false || ctx.Get("system-driver-port-changed") != false {
		t.Errorf("flags dsl=%v sys=%v, want false", ctx.Get("dsl-port-changed"), ctx.Get("system-driver-port-changed"))
	}
}

// A tagged test file the grammar rejects is an error for its use case, never
// a silently missing test; a rejected test in an unrelated file is ignored.
func TestStampUseCase_UnparsableTaggedTestIsError(t *testing.T) {
	root := useCaseRepo(t)
	broken := "class Broken {\n    @Test\n    @Tag(\"UC-001.1\")\n    void broken() {\n        scenario.when(.then();\n    }\n}\n"
	writeRepoFile(t, root, "system-test/at/Unrelated.java", strings.ReplaceAll(broken, "UC-001.1", "UC-009.1"))
	a := loopActions(root)
	if out := stamp(a, layerCtx(t, root, "", ""), "UC-001"); out.Err != nil {
		t.Fatalf("an unrelated unparsable test must not fail UC-001: %v", out.Err)
	}
	writeRepoFile(t, root, "system-test/at/Broken.java", broken)
	if out := stamp(a, layerCtx(t, root, "", ""), "UC-001"); out.Err == nil {
		t.Fatal("an unparsable test tagged with UC-001 must fail")
	}
}

// Gap 2: the acceptance test layer gets the use case's criteria as
// acceptance-criteria and a traceability line per criterion.
func TestStampUseCase_StampsCriteria(t *testing.T) {
	root := useCaseRepo(t)
	flat := "---\nid: UC-003\ntitle: Cancel Order\n---\n\n# UC-003 Cancel Order\n\n## Business rules\n- BR-1. Only open orders.\n\n## Acceptance criteria\n\n```gherkin\nFeature: Cancel Order\n\n  @UC-003.1 @narrative-1\n  Scenario: Cancel an open order\n    When the order is cancelled\n    Then it is cancelled\n```\n\n## External System Contract Criteria\nExternal System: ERP\n  Shared (stub + real):\n    Given an order\n    Then ERP has the order\n"
	writeRepoFile(t, root, "docs/use-cases/UC-003-cancel-order.md", flat)
	a := loopActions(root)
	ctx := layerCtx(t, root, "UC-003,UC-002,UC-009", "characterize-at-layer")

	if out := stamp(a, ctx, "UC-003"); out.Err != nil {
		t.Fatal(out.Err)
	}
	ac := ctx.GetString("acceptance-criteria")
	if !strings.HasPrefix(ac, "```gherkin") || !strings.Contains(ac, "Scenario: Cancel an open order") || strings.Contains(ac, "BR-1") || strings.Contains(ac, "External System") {
		t.Errorf("flat layout acceptance-criteria = %q", ac)
	}
	if got := ctx.GetString(CtxKeyScenarioCriteria); got != "Cancel an open order => UC-003.1" {
		t.Errorf("scenario-criteria = %q", got)
	}

	if out := stamp(a, ctx, "UC-002"); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString("acceptance-criteria"); got != "- UC-002.1: An order is placed." {
		t.Errorf("UC-002 acceptance-criteria = %q", got)
	}
	if got := ctx.GetString(CtxKeyScenarioCriteria); got != "An order is placed. => UC-002.1" {
		t.Errorf("UC-002 scenario-criteria = %q", got)
	}

	// No file: both keys unset, not the previous use case's.
	if out := stamp(a, ctx, "UC-009"); out.Err != nil {
		t.Fatal(out.Err)
	}
	for _, k := range []string{"acceptance-criteria", CtxKeyScenarioCriteria} {
		if _, ok := ctx.State[k]; ok {
			t.Errorf("%s = %q, want unset", k, ctx.GetString(k))
		}
	}
}

// A narrative as `gh optivem use-case` writes it has its criteria at the steps
// they belong to: the writer gets the whole narrative, without front matter and
// ESCC. Once the criteria are deleted there is nothing to write tests from.
func TestStampUseCaseCriteria_CriteriaAtTheSteps(t *testing.T) {
	ctx := statemachine.NewContext()
	head := "---\nid: UC-004\ntitle: Pay\n---\n\n# UC-004 Pay\n\n## Main scenario\n1. The customer pays.\n\n"
	escc := "## External System Contract Criteria\nExternal System: Bank\n"
	stampUseCaseCriteria(ctx, "UC-004-pay.md", head+"- UC-004.1: The order is paid.\n\n"+escc)
	if got, want := ctx.GetString("acceptance-criteria"), "# UC-004 Pay\n\n## Main scenario\n1. The customer pays.\n\n- UC-004.1: The order is paid."; got != want {
		t.Errorf("acceptance-criteria = %q, want %q", got, want)
	}
	if got := ctx.GetString(CtxKeyScenarioCriteria); got != "The order is paid. => UC-004.1" {
		t.Errorf("scenario-criteria = %q", got)
	}
	stampUseCaseCriteria(ctx, "UC-004-pay.md", head+escc)
	if _, ok := ctx.State["acceptance-criteria"]; ok {
		t.Errorf("acceptance-criteria = %q without a criterion, want unset", ctx.GetString("acceptance-criteria"))
	}
}

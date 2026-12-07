package actions

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// criteriaRepo builds a repo with the two-criterion use case, a spec.yaml and a
// JUnit file with the given <testcase> elements.
func criteriaRepo(t *testing.T, cases string) string {
	t.Helper()
	root := mergeRepo(t, mergeTestUseCase)
	if err := os.WriteFile(filepath.Join(root, "spec.yaml"), []byte("results:\n  - results/*.xml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "results")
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
	assertCriteriaOutcome(t, a.checkStoryCriteriaNotPassing(criteriaCtx("acceptance", "UC-001.1, UC-001.2")), "")
	assertCriteriaOutcome(t, a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1")), "UC-001.1 is In progress")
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
	// A no-op needs no spec.yaml at all.
	bare := newActions(Deps{RepoPath: t.TempDir()})
	assertCriteriaOutcome(t, bare.checkStoryCriteriaVerified(criteriaCtx("acceptance", "")), "")
}

func TestCheckStoryCriteria_UnconfiguredSkipsWithNotice(t *testing.T) {
	for name, setup := range map[string]func(root string){
		"no spec.yaml": func(string) {},
		"no results": func(root string) {
			if err := os.WriteFile(filepath.Join(root, "spec.yaml"), []byte("threshold: 50\n"), 0o644); err != nil {
				t.Fatal(err)
			}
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
	if err := os.WriteFile(filepath.Join(root, "spec.yaml"), []byte("results: [unterminated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newActions(Deps{RepoPath: root})
	if out := a.checkStoryCriteriaVerified(criteriaCtx("acceptance", "UC-001.1")); out.Err == nil {
		t.Error("malformed spec.yaml must error")
	}
	root = mergeRepo(t, mergeTestUseCase)
	if err := os.WriteFile(filepath.Join(root, "spec.yaml"), []byte("results:\n  - nothing/*.xml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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

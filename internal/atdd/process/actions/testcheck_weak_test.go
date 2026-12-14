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

// weakCheckRepo writes one Java acceptance test class under a relative at-test
// root and returns the actions over it.
func weakCheckRepo(t *testing.T, body string) actions {
	t.Helper()
	repo := t.TempDir()
	dir := filepath.Join(repo, "system-test", "acceptance")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "class OrderTest {\n    @Test\n    void shouldPlaceOrder() {\n" + body + "\n    }\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "OrderTest.java"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Lang = projectconfig.LangJava
	cfg.SystemTest.Paths = map[string]string{"at-test": filepath.Join("system-test", "acceptance")}
	return actions{deps: Deps{Config: cfg, RepoPath: repo, Stdout: &bytes.Buffer{}}.withDefaults()}
}

// optivem/gh-optivem#287: check-weak-assertions resolves the new tests from
// test-names and the at-test root under the repo; a strong test passes, a
// test with no assertion and a success-only test are a finding naming it.
func TestCheckWeakAssertionsAction(t *testing.T) {
	cases := []struct {
		name, body string
		weak       bool
	}{
		{"strong", `        scenario.when().placeOrder().then().order().hasTotal("100.00");`, false},
		{"no assertion", `        scenario.when().placeOrder();`, true},
		{"success only", `        scenario.when().placeOrder().then().shouldSucceed();`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := statemachine.NewContext()
			ctx.Set("test-names", "shouldPlaceOrder")
			o := weakCheckRepo(t, c.body).checkWeakAssertions(ctx)
			if !c.weak {
				if o.Err != nil {
					t.Errorf("a test asserting its outcome: %v", o.Err)
				}
				return
			}
			if o.Err != nil {
				t.Errorf("a finding: err = %v, want none (the gate routes it)", o.Err)
			}
			if got := ctx.GetString("verify_failure_output"); !strings.Contains(got, "shouldPlaceOrder") {
				t.Errorf("verify_failure_output = %q, want the test named", got)
			}
			if got := ctx.GetString("weak-assertion-tests"); got != "shouldPlaceOrder" {
				t.Errorf("weak-assertion-tests = %q", got)
			}
		})
	}
}

// Empty test-names is an error, not a silent pass.
func TestCheckWeakAssertionsAction_NoTestNames(t *testing.T) {
	o := weakCheckRepo(t, `        x();`).checkWeakAssertions(statemachine.NewContext())
	if o.Err == nil || !strings.Contains(o.Err.Error(), "test-names") {
		t.Errorf("err = %v, want a test-names error", o.Err)
	}
}

// optivem/gh-optivem#358, #369: in every flow (characterize and the story) a
// finding does not fail the step: weak-assertions-ok is false and the finding
// is the failure output (the fixer's input, the hand-off's failure); a pass
// stamps it true. An error that is not a finding still fails the step.
func TestCheckWeakAssertionsAction_Gates(t *testing.T) {
	ctx := statemachine.NewContext()
	ctx.Set("test-names", "shouldPlaceOrder")
	o := weakCheckRepo(t, `        scenario.when().placeOrder().then().shouldSucceed();`).checkWeakAssertions(ctx)
	if o.Err != nil {
		t.Fatalf("finding: err = %v, want none (the gate routes it)", o.Err)
	}
	if ok, set := ctx.Get(CtxKeyWeakAssertionsOK).(bool); !set || ok {
		t.Errorf("weak-assertions-ok = %v (set %v), want false", ok, set)
	}
	if got := ctx.GetString("verify_failure_output"); !strings.Contains(got, "shouldPlaceOrder") {
		t.Errorf("verify_failure_output = %q, want the finding", got)
	}

	ctx = statemachine.NewContext()
	ctx.Set("test-names", "shouldPlaceOrder")
	o = weakCheckRepo(t, `        scenario.when().placeOrder().then().order().hasTotal("100.00");`).checkWeakAssertions(ctx)
	if o.Err != nil {
		t.Fatalf("pass: %v", o.Err)
	}
	if ok, _ := ctx.Get(CtxKeyWeakAssertionsOK).(bool); !ok {
		t.Errorf("weak-assertions-ok = false after a pass, want true")
	}

	ctx = statemachine.NewContext()
	if o := weakCheckRepo(t, `        x();`).checkWeakAssertions(ctx); o.Err == nil {
		t.Errorf("no test-names: want an error, not a finding")
	}
}

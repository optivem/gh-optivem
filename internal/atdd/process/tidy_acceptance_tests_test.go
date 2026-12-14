package process_test

// The `tidy-acceptance-tests` opt-in (optivem/gh-optivem#345): a
// task/test-refactor ticket with that label lets its refactor-tests run change
// the acceptance tests and the DSL interface, on refactor/<issue>-tests,
// ending with a reviewed PR labelled `tests`. The refactor menu never carries
// the opt-in.

import (
	"slices"
	"strings"
	"testing"
)

var atRename = map[string]string{"system-test/at/OrderTest.java": "class OrderTest { void renamed() {} }\n"}

func tidyScenario(t *testing.T, params map[string]string, optedIn bool) codeReviewScenario {
	return codeReviewScenario{
		process:     "refactor-test-structure",
		repoPath:    behaviourRepo(t),
		agentWrites: atRename,
		params:      params,
		state:       map[string]any{"tidy-acceptance-tests": optedIn, "ticket-id": "12", "issue-title": "Tidy order tests"},
	}
}

// TestTidyAcceptanceTests_OptedInRunChangesThemThroughReviewedPR: with the
// opt-in, the tidy-tests task (wider scope) runs on refactor/12-tests, the
// acceptance test change is allowed, and the run ends with the tests PR.
func TestTidyAcceptanceTests_OptedInRunChangesThemThroughReviewedPR(t *testing.T) {
	run := runCodeReview(t, tidyScenario(t, map[string]string{"tidy-opt-in": "true"}, true))
	if run.err != nil {
		t.Fatalf("RunProcess: %v", run.err)
	}
	if !slices.Equal(run.agentTasks, []string{"tidy-tests"}) {
		t.Errorf("agent tasks = %q, want one tidy-tests dispatch", run.agentTasks)
	}
	// No `tests` label: the PR side labels are gone (optivem/gh-optivem#397).
	want := []string{"start-review-branch refactor/12-tests ", "open-review-pr refactor/12-tests "}
	if !slices.Equal(run.prSteps, want) {
		t.Errorf("PR steps = %q, want %q", run.prSteps, want)
	}
}

// TestTidyAcceptanceTests_WithoutOptInRefused: the label alone (the refactor
// menu: no tidy-opt-in from its call site) or the call site alone (no label)
// keeps the locked path: refactor-tests, no PR, and the change halts the run.
func TestTidyAcceptanceTests_WithoutOptInRefused(t *testing.T) {
	cases := []struct {
		name    string
		params  map[string]string
		optedIn bool
	}{
		{"labelled ticket via the refactor menu", nil, true},
		{"implement-ticket without the label", map[string]string{"tidy-opt-in": "true"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run := runCodeReview(t, tidyScenario(t, c.params, c.optedIn))
			if run.err == nil || !strings.Contains(run.err.Error(), "BEHAVIOUR_CHANGED_HALT") {
				t.Fatalf("err = %v, want BEHAVIOUR_CHANGED_HALT", run.err)
			}
			if !slices.Equal(run.agentTasks, []string{"refactor-tests"}) {
				t.Errorf("agent tasks = %q, want one refactor-tests dispatch", run.agentTasks)
			}
			if len(run.prSteps) != 0 {
				t.Errorf("PR steps = %q, want none", run.prSteps)
			}
		})
	}
}

// TestTidyAcceptanceTests_OnlyImplementTicketHonoursTheLabel: of every call
// site of refactor-test-structure, only implement-ticket's binds tidy-opt-in;
// the refactor menu's (ad hoc, and inside change-system-behavior) never do.
func TestTidyAcceptanceTests_OnlyImplementTicketHonoursTheLabel(t *testing.T) {
	eng := loadSnapshot(t)
	var honouring []string
	for name, proc := range eng.Processes {
		for id, node := range proc.Nodes {
			if node.Raw.Process != "refactor-test-structure" {
				continue
			}
			if v, ok := node.Raw.Params["tidy-opt-in"]; ok {
				honouring = append(honouring, name+"."+id+"="+v)
			}
		}
	}
	if want := []string{"implement-ticket.REFACTOR_TEST_STRUCTURE=true"}; !slices.Equal(honouring, want) {
		t.Errorf("call sites binding tidy-opt-in = %q, want %q", honouring, want)
	}
	_, write, ok := eng.Scope("tidy-tests")
	if !ok {
		t.Fatal("tidy-tests declares no scope")
	}
	for _, k := range []string{"at-test", "dsl-port"} {
		if !slices.Contains(write, k) {
			t.Errorf("tidy-tests write: %v lacks %s", write, k)
		}
	}
}

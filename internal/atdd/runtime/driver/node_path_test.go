package driver

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// TestWrapNodePaths_StepCarriesPathAndStart asserts a step recorded inside a
// sub-flow carries the node stack it ran under (outer sub-flow first, its own
// node last) and its start instant, and that both survive the steps.jsonl
// round trip the run view reads.
func TestWrapNodePaths_StepCarriesPathAndStart(t *testing.T) {
	orig := nowFn
	defer func() { nowFn = orig }()
	base := time.Date(2026, 12, 21, 14, 30, 0, 0, time.UTC)
	calls := 0
	nowFn = func() time.Time { calls++; return base.Add(time.Duration(calls-1) * 10 * time.Second) }

	repo := t.TempDir()
	rs := &runState{started: base, repoPath: repo, runTimestamp: "20261221-143000"}
	eng := &statemachine.Engine{Processes: map[string]*statemachine.Process{
		"compile-tests": {ID: "compile-tests", Nodes: map[string]statemachine.Node{
			"EXECUTE_COMMAND": {ID: "EXECUTE_COMMAND", Kind: statemachine.ServiceTask,
				Raw: statemachine.RawNode{ID: "EXECUTE_COMMAND", Action: "run-command"},
				Fn:  func(*statemachine.Context) statemachine.Outcome { return statemachine.Outcome{} }},
		}},
	}}
	inner := eng.Processes["compile-tests"]
	eng.Processes["main"] = &statemachine.Process{ID: "main", Nodes: map[string]statemachine.Node{
		"COMPILE": {ID: "COMPILE", Kind: statemachine.SubFlow, Fn: func(ctx *statemachine.Context) statemachine.Outcome {
			return inner.Nodes["EXECUTE_COMMAND"].Fn(ctx)
		}},
	}}
	wrapStepRecorders(eng, rs, nil)
	wrapNodePaths(eng, rs)

	ctx := &statemachine.Context{Params: map[string]string{"command": "gh optivem system-test compile", "task-name": "compile-tests"}, State: map[string]any{}}
	eng.Processes["main"].Nodes["COMPILE"].Fn(ctx)

	steps := rs.snapshotSteps()
	if len(steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(steps))
	}
	wantPath := []string{"main/COMPILE", "compile-tests/EXECUTE_COMMAND"}
	if !reflect.DeepEqual(steps[0].path, wantPath) {
		t.Errorf("path: got %v want %v", steps[0].path, wantPath)
	}
	if got := rs.nodePathSnapshot(); got != nil {
		t.Errorf("node stack not popped after the walk: %v", got)
	}
	wantStart := steps[0].startedAt
	if wantStart.IsZero() || !wantStart.Add(steps[0].elapsed).Equal(base.Add(20*time.Second)) {
		t.Errorf("startedAt %v + elapsed %v should end at the record instant", wantStart, steps[0].elapsed)
	}

	loaded, err := LoadRunSteps(filepath.Join(repo, ".gh-optivem", "runs", "20261221-143000"))
	if err != nil {
		t.Fatalf("LoadRunSteps: %v", err)
	}
	if len(loaded) != 1 || !reflect.DeepEqual(loaded[0].Path, wantPath) || !loaded[0].StartedAt.Equal(wantStart) || loaded[0].Kind != "command" {
		t.Errorf("round trip: got %+v", loaded)
	}
}

// TestLoadRunDispatches_StartedAt asserts a dispatch row's start instant and
// usage reach the run view, and that a missing sidecar is no error.
func TestLoadRunDispatches_StartedAt(t *testing.T) {
	dir := t.TempDir()
	if got, err := LoadRunDispatches(dir); err != nil || got != nil {
		t.Fatalf("missing sidecar: got %v, %v; want nil, nil", got, err)
	}
	if got, err := LoadRunSteps(dir); err != nil || got != nil {
		t.Fatalf("missing steps sidecar: got %v, %v; want nil, nil", got, err)
	}
	start := time.Date(2026, 12, 21, 14, 32, 0, 0, time.UTC)
	rec := dispatchRecord{agent: "code-writer", model: "opus", effort: "high", elapsed: time.Minute, startedAt: start, attemptNumber: 2, attemptMax: 2, ticketID: "31"}
	if err := appendSummaryLine(filepath.Join(dir, "summary.jsonl"), rec); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := LoadRunDispatches(dir)
	if err != nil || len(got) != 1 {
		t.Fatalf("LoadRunDispatches: %v, %v", got, err)
	}
	d := got[0]
	if !d.StartedAt.Equal(start) || d.Agent != "code-writer" || d.AttemptNumber != 2 || d.Ticket != "31" || d.HasUsage {
		t.Errorf("dispatch: got %+v", d)
	}
	if _, err := os.Stat(filepath.Join(dir, "summary.jsonl")); err != nil {
		t.Fatal(err)
	}
}

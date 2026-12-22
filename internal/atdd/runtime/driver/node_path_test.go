package driver

import (
	"encoding/json"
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
	wrapNodePaths(eng, rs, nil)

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

// readMarker reads the run's current.json; ok is false when it is absent.
func readMarker(t *testing.T, path string) (currentMarker, bool) {
	t.Helper()
	data, err := readMarkerFile(path, markerReadWait)
	if os.IsNotExist(err) {
		return currentMarker{}, false
	}
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var m currentMarker
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode marker %s: %v", data, err)
	}
	return m, true
}

// TestWrapNodePaths_WritesStepStartMarker asserts the step-start marker
// (optivem/gh-optivem#511) names the exact node stack on node entry, goes
// back to the parent's frame when the inner node exits, and is removed once
// no node runs.
func TestWrapNodePaths_WritesStepStartMarker(t *testing.T) {
	orig := markerNow
	defer func() { markerNow = orig }()
	base := time.Date(2026, 12, 21, 14, 30, 0, 0, time.UTC)
	calls := 0
	// Each node entry reads the clock twice: its start, then updated_at.
	markerNow = func() time.Time {
		calls++
		return base.Add(time.Duration(calls-1) * time.Second)
	}
	origBeat := markerHeartbeat
	defer func() { markerHeartbeat = origBeat }()
	markerHeartbeat = time.Hour // no heartbeat inside this test

	repo := t.TempDir()
	rs := &runState{repoPath: repo, runTimestamp: "20261221-143000"}
	marker := filepath.Join(repo, ".gh-optivem", "runs", "20261221-143000", CurrentMarkerFile)
	var inInner, afterInner currentMarker
	var innerOK, afterOK bool
	eng := &statemachine.Engine{Processes: map[string]*statemachine.Process{
		"write-code": {ID: "write-code", Nodes: map[string]statemachine.Node{
			"RUN_AGENT": {ID: "RUN_AGENT", Fn: func(*statemachine.Context) statemachine.Outcome {
				inInner, innerOK = readMarker(t, marker)
				return statemachine.Outcome{}
			}},
		}},
	}}
	inner := eng.Processes["write-code"]
	eng.Processes["main"] = &statemachine.Process{ID: "main", Nodes: map[string]statemachine.Node{
		"WRITE": {ID: "WRITE", Fn: func(ctx *statemachine.Context) statemachine.Outcome {
			out := inner.Nodes["RUN_AGENT"].Fn(ctx)
			afterInner, afterOK = readMarker(t, marker)
			return out
		}},
	}}
	wrapNodePaths(eng, rs, nil)
	eng.Processes["main"].Nodes["WRITE"].Fn(&statemachine.Context{State: map[string]any{}})

	if !innerOK || !reflect.DeepEqual(inInner.Path, []string{"main/WRITE", "write-code/RUN_AGENT"}) {
		t.Fatalf("marker inside the inner node: got %+v (present %v)", inInner, innerOK)
	}
	if got := parseStartedAt(inInner.StartedAt); !got.Equal(base.Add(2 * time.Second)) {
		t.Errorf("inner started_at: got %v want %v", got, base.Add(2*time.Second))
	}
	if !afterOK || !reflect.DeepEqual(afterInner.Path, []string{"main/WRITE"}) {
		t.Fatalf("marker after the inner node: got %+v (present %v)", afterInner, afterOK)
	}
	if got := parseStartedAt(afterInner.StartedAt); !got.Equal(base) {
		t.Errorf("outer started_at: got %v want %v", got, base)
	}
	if _, ok := readMarker(t, marker); ok {
		t.Errorf("marker still present after the walk")
	}
}

// TestWrapNodePaths_MarkerHeartbeat asserts a long node with no other write
// keeps refreshing the marker's updated_at, so the run view does not call
// the run stopped.
func TestWrapNodePaths_MarkerHeartbeat(t *testing.T) {
	origBeat := markerHeartbeat
	defer func() { markerHeartbeat = origBeat }()
	markerHeartbeat = 5 * time.Millisecond

	repo := t.TempDir()
	rs := &runState{repoPath: repo, runTimestamp: "20261221-143000"}
	marker := filepath.Join(repo, ".gh-optivem", "runs", "20261221-143000", CurrentMarkerFile)
	var m currentMarker
	eng := &statemachine.Engine{Processes: map[string]*statemachine.Process{
		"main": {ID: "main", Nodes: map[string]statemachine.Node{
			"LONG": {ID: "LONG", Fn: func(*statemachine.Context) statemachine.Outcome {
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
					if got, ok := readMarker(t, marker); ok && got.UpdatedAt != got.StartedAt {
						m = got
						break
					}
				}
				return statemachine.Outcome{}
			}},
		}},
	}}
	wrapNodePaths(eng, rs, nil)
	eng.Processes["main"].Nodes["LONG"].Fn(&statemachine.Context{State: map[string]any{}})

	if m.UpdatedAt == "" || !parseStartedAt(m.UpdatedAt).After(parseStartedAt(m.StartedAt)) {
		t.Errorf("heartbeat did not refresh updated_at: %+v", m)
	}
	if _, ok := readMarker(t, marker); ok {
		t.Errorf("marker still present after the walk")
	}
}

package driver

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

type fakeTeardown struct{ calls []string }

func (f *fakeTeardown) SaveLogs(dir string) error {
	f.calls = append(f.calls, "logs:"+filepath.Base(dir))
	return nil
}

func (f *fakeTeardown) Stop() error {
	f.calls = append(f.calls, "stop")
	return nil
}

func steps(names ...string) *runState {
	rs := &runState{}
	for _, n := range names {
		rs.steps = append(rs.steps, stepRecord{name: n, workflowStep: n})
	}
	return rs
}

// optivem/gh-optivem#359: every early end of a characterize call stops the
// system it started; an error or a halt saves its container logs first; a
// normal finish (the walk's own stop) is not stopped again.
func TestTearDownEarlyEnd(t *testing.T) {
	started := []string{"start-system", "run-tests"}
	for _, tc := range []struct {
		name  string
		entry string
		steps []string
		err   error
		want  string
	}{
		{"review wait", CharacterizeProcessName, started, &statemachine.WaitingForReviewError{Unit: "u", PR: "https://github.com/o/r/pull/7"}, "stop"},
		{"hand-to-human", CharacterizeProcessName, started, &statemachine.HandedToHumanError{Ticket: "5", Gate: "Check new tests assert an outcome (the fixer's retry)"}, "stop"},
		{"approval checkpoint", CharacterizeProcessName, started, fmt.Errorf("wrapped: %w", ErrPendingHuman), "stop"},
		{"error", CharacterizeProcessName, started, errors.New("check-tests-live: run X: no verdict"), "logs:system-logs,stop"},
		{"hard halt", CharacterizeProcessName, started, errors.New(`process "verify-system-unchanged" halted at SYSTEM_CHANGED_HALT`), "logs:system-logs,stop"},
		{"normal finish", CharacterizeProcessName, append(append([]string{}, started...), "stop-system"), nil, ""},
		{"error after the stop", CharacterizeProcessName, append(append([]string{}, started...), "stop-system"), errors.New("late"), ""},
		{"never started", CharacterizeProcessName, []string{"run-tests"}, errors.New("record-start-commits: no branch"), ""},
		{"not characterize", "implement-ticket", started, errors.New("x"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			td := &fakeTeardown{}
			var out, stderr bytes.Buffer
			tearDownEarlyEnd(tc.entry, steps(tc.steps...), tc.err, td, t.TempDir(), &out, &stderr)
			if got := strings.Join(td.calls, ","); got != tc.want {
				t.Errorf("teardown = %q, want %q", got, tc.want)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q", stderr.String())
			}
		})
	}
}

// A failed log save warns and still stops the system.
func TestTearDownEarlyEnd_LogFailureStillStops(t *testing.T) {
	td := &failingLogs{}
	var out, stderr bytes.Buffer
	tearDownEarlyEnd(CharacterizeProcessName, steps("start-system"), errors.New("boom"), td, t.TempDir(), &out, &stderr)
	if !td.stopped {
		t.Error("the system was not stopped after the log save failed")
	}
	if !strings.Contains(stderr.String(), "container logs") {
		t.Errorf("stderr = %q, want the log save warning", stderr.String())
	}
}

type failingLogs struct{ stopped bool }

func (f *failingLogs) SaveLogs(string) error { return errors.New("daemon down") }
func (f *failingLogs) Stop() error           { f.stopped = true; return nil }

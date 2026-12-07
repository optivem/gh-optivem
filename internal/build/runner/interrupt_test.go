package runner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestInterruptForwardsSignalToChild: an interrupt reaches the running child,
// which ends, and runShell returns (instead of the CLI exiting under it).
func TestInterruptForwardsSignalToChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	t.Cleanup(resetInterrupt)
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- runShell("sleep 30", t.TempDir(), nil) }()
	time.Sleep(200 * time.Millisecond)
	Interrupt(syscall.SIGTERM)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("an interrupted child must report an error")
		}
		if time.Since(start) > 10*time.Second {
			t.Fatal("child was not stopped by the interrupt")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("child still running after the interrupt")
	}
	if Interrupted() != syscall.SIGTERM {
		t.Fatalf("Interrupted() = %v", Interrupted())
	}
}

// TestRunTestsStopsAfterInterruptAndStillPrintsSummary: an interrupt during a
// suite stops that suite's child, no further suite starts, and the run's
// defers still happen: the summary prints and a filtered run's earlier
// results are restored.
func TestRunTestsStopsAfterInterruptAndStillPrintsSummary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	t.Cleanup(resetInterrupt)
	dir := t.TempDir()
	result := filepath.Join(dir, "result.xml")
	if err := os.WriteFile(result, []byte(`<testsuite><testcase classname="C" name="kept"/></testsuite>`), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := &TestsConfig{Suites: []Suite{
		{ID: "a", Name: "suite-a", Command: `sh -c "rm result.xml; touch started; exec sleep 30"`, Path: "."},
		{ID: "b", Name: "suite-b", Command: "go mod init never", Path: "."},
	}}
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
				Interrupt(syscall.SIGINT)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var err error
	out := captureStdout(t, func() {
		err = RunTests(nil, tests, dir, dir, TestOptions{
			Sample:      true,
			ResultFiles: func() ([]string, error) { return []string{result}, nil },
		})
	})
	if err == nil {
		t.Fatal("an interrupted run must fail")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
		t.Fatal("a suite started after the interrupt")
	}
	if !strings.Contains(out, "Suite Results:") || !strings.Contains(out, "suite-a") || strings.Contains(out, "suite-b ") {
		t.Fatalf("summary must list only suite-a:\n%s", out)
	}
	if _, statErr := os.Stat(result); statErr != nil {
		t.Fatal("the filtered run's result merge must still restore earlier results")
	}
}

// After Interrupt the interrupt context stays cancelled (it stops runner
// loops); cleanup commands that pass their own context still run.
func TestCleanupCommandRunsAfterInterruptWithOwnContext(t *testing.T) {
	ResetInterrupt()
	defer ResetInterrupt()
	Interrupt(syscall.SIGTERM)
	name, args := "sh", []string{"-c", "exit 0"}
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/c", "exit 0"}
	}
	if err := newChildCmd(context.Background(), name, args...).Run(); err != nil {
		t.Fatalf("cleanup command with its own context should run after an interrupt: %v", err)
	}
	if err := newChildCmd(nil, name, args...).Run(); err == nil {
		t.Fatal("a nil ctx binds to the cancelled interrupt context and should not run")
	}
}

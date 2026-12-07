package main

import (
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/build/stacklock"
)

func stubStackLock(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	origDir, origNames := stackLockDir, stackProjectNames
	t.Cleanup(func() { stackLockDir, stackProjectNames = origDir, origNames })
	stackLockDir = func() (string, error) { return dir, nil }
	stackProjectNames = func(*runner.SystemConfig, string) []string { return []string{"shop-real", "shop-stub"} }
	return dir
}

// TestLockStack_SecondCallerRefused: a held stack refuses a second locker,
// naming the holder; after release (or the exit hooks) it is free again.
func TestLockStack_SecondCallerRefused(t *testing.T) {
	dir := stubStackLock(t)
	sys := &runner.SystemConfig{}
	release, err := lockStack(sys, ".", false)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := stacklock.Read(dir, "shop-real")
	if !ok || h.Pid != os.Getpid() || !strings.HasPrefix(h.Command, "gh optivem") {
		t.Fatalf("lock content %+v", h)
	}
	// Our own pid is alive, so a second acquire (as another command) is refused.
	_, err = stacklock.Acquire(dir, []string{"shop-real"}, stacklock.Holder{Pid: os.Getpid() + 1, Command: "x"}, stacklock.Options{})
	if err == nil || !strings.Contains(err.Error(), "stack shop-real is in use by pid") {
		t.Fatalf("want held error, got %v", err)
	}
	runExitHooks()
	for _, key := range []string{"shop-real", "shop-stub"} {
		if _, err := os.Stat(stacklock.Path(dir, key)); !os.IsNotExist(err) {
			t.Fatalf("exit hooks must release %s", key)
		}
	}
	release() // idempotent
}

func TestLockingCommandsHaveWaitFlagAndHelp(t *testing.T) {
	for _, c := range []struct {
		name string
		long string
		flag bool
	}{
		{"test", newTestAggregateCmd().Long, newTestAggregateCmd().Flags().Lookup("wait") != nil},
		{"system-test run", newTestRunCmd().Long, newTestRunCmd().Flags().Lookup("wait") != nil},
		{"system start", newSystemStartCmd().Long, newSystemStartCmd().Flags().Lookup("wait") != nil},
		{"system stop", newSystemStopCmd().Long, newSystemStopCmd().Flags().Lookup("wait") != nil},
		{"system clean", newSystemCleanCmd().Long, newSystemCleanCmd().Flags().Lookup("wait") != nil},
	} {
		if !c.flag {
			t.Errorf("%s: missing --wait", c.name)
		}
		if !strings.Contains(c.long, "--wait") || !strings.Contains(c.long, "lock") {
			t.Errorf("%s: --help must describe the stack lock", c.name)
		}
	}
}

// TestHandleSignal_FirstForwardsSecondExits: the first signal does not exit
// (the lock is released only after the children ended, on the normal return
// path); a second one exits at once.
func TestHandleSignal_FirstForwardsSecondExits(t *testing.T) {
	t.Cleanup(runner.ResetInterrupt)
	var out strings.Builder
	if handleSignal(syscall.SIGTERM, &out) {
		t.Fatal("first signal must not exit")
	}
	if runner.Interrupted() != syscall.SIGTERM || !strings.Contains(out.String(), "lock is released when they have ended") {
		t.Fatalf("first signal must interrupt the runner: %v %q", runner.Interrupted(), out.String())
	}
	if exitCodeFor() != 143 {
		t.Fatalf("exit code after SIGTERM = %d, want 143", exitCodeFor())
	}
	if !handleSignal(syscall.SIGINT, &out) {
		t.Fatal("second signal must exit")
	}
}

func TestInterruptExitCode(t *testing.T) {
	if got := interruptExitCode(syscall.SIGINT); got != 130 {
		t.Errorf("SIGINT: %d", got)
	}
	if got := interruptExitCode(syscall.SIGTERM); got != 143 {
		t.Errorf("SIGTERM: %d", got)
	}
	if got := exitCodeFor(); got != 1 {
		t.Errorf("no interrupt: %d", got)
	}
}

// TestSetupLockDirIsInStateDir: the CLI keeps setup locks in the user state
// dir, not in the tests working tree.
func TestSetupLockDirIsInStateDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", os.Getenv("XDG_STATE_HOME"))
	if runner.SetupLockDir == nil {
		t.Fatal("SetupLockDir must be wired")
	}
	dir, err := runner.SetupLockDir()
	if err != nil || !strings.HasPrefix(dir, os.Getenv("XDG_STATE_HOME")) || !strings.HasSuffix(dir, "setup") {
		t.Fatalf("got %q, %v", dir, err)
	}
}

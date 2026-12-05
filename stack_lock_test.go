package main

import (
	"os"
	"strings"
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

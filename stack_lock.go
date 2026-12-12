package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/build/stacklock"
	"github.com/optivem/gh-optivem/internal/userstate"
)

// stackLockDir is where the per-stack locks live: beside the user-level
// gh-optivem state, keyed by compose project name, so every checkout that
// drives the same compose project shares one lock. A var so tests can point
// it at a temp dir.
var stackLockDir = func() (string, error) {
	dir, err := userstate.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "stacks"), nil
}

// The setup lock (runner.RunSetup) lives beside the stack locks, under setup/.
func init() {
	// The generated per-checkout compose files (runner.ApplyCheckout) live
	// beside the stack locks, under stacks/<project>/.
	runner.CheckoutStackDir = func() (string, error) { return stackLockDir() }
	runner.SetupLockDir = func() (string, error) {
		dir, err := userstate.Dir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "setup"), nil
	}
}

// stackProjectNames returns the compose project name of every system in sys.
var stackProjectNames = func(sys *runner.SystemConfig, cwd string) []string {
	var names []string
	for _, s := range sys.Systems {
		names = append(names, runner.ComposeProjectName(s, cwd))
	}
	return names
}

var (
	exitHooksMu sync.Mutex
	exitHooks   []func()
	signalOnce  sync.Once
)

// onExit registers fn to run before exitOnError exits, and installs the
// SIGINT / SIGTERM handler (see handleSignal).
func onExit(fn func()) {
	exitHooksMu.Lock()
	exitHooks = append(exitHooks, fn)
	exitHooksMu.Unlock()
	signalOnce.Do(func() {
		ch := make(chan os.Signal, 2)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		go func() {
			for sig := range ch {
				if handleSignal(sig, os.Stderr) {
					os.Exit(interruptExitCode(sig))
				}
			}
		}()
	})
}

// handleSignal handles SIGINT / SIGTERM while a command holds the stack lock.
// The first signal does not exit: it is forwarded to the running child
// processes (runner.Interrupt) and the command stops starting new work, so
// it returns through its normal path (summaries, result merge) and releases
// the lock only after the children ended. A second signal reports true: exit
// now, leaving the lock to the stale-lock reclaim.
func handleSignal(sig os.Signal, out io.Writer) (exitNow bool) {
	if runner.Interrupted() != nil {
		return true
	}
	fmt.Fprintf(out, "\nInterrupted (%v): stopping child processes; the stack lock is released when they have ended. Send the signal again to exit now.\n", sig)
	runner.Interrupt(sig)
	return false
}

// interruptExitCode is the conventional exit status for a signal: 128 + its
// number (130 for SIGINT, 143 for SIGTERM).
func interruptExitCode(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 1
}

// exitCodeFor is the exit status of a failing command: the interrupt's when it
// was interrupted, else 1.
func exitCodeFor() int {
	if sig := runner.Interrupted(); sig != nil {
		return interruptExitCode(sig)
	}
	return 1
}

// runExitHooks runs (once) every hook registered with onExit.
func runExitHooks() {
	exitHooksMu.Lock()
	hooks := exitHooks
	exitHooks = nil
	exitHooksMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

// lockStack takes the per-stack lock of every compose project in sys for this
// command and returns its release. A held lock fails the command naming the
// holder, unless wait queues behind it; a stale lock is replaced with a
// notice. The lock is also released when the command exits through
// exitOnError or is interrupted. When the state dir cannot be located the
// command runs unlocked with a warning.
func lockStack(sys *runner.SystemConfig, systemCwd string, wait bool) (func(), error) {
	dir, err := stackLockDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: stack lock disabled: %v\n", err)
		return func() { /* nothing was locked, so nothing to release */ }, nil
	}
	command := strings.TrimSpace("gh optivem " + strings.Join(os.Args[1:], " "))
	release, err := stacklock.AcquireForCommand(dir, stackProjectNames(sys, systemCwd), command, wait)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	rel := func() {
		once.Do(release)
		// An interrupted command that still got here normally exits with the
		// signal's status once its lock is released.
		if sig := runner.Interrupted(); sig != nil {
			os.Exit(interruptExitCode(sig))
		}
	}
	onExit(rel)
	return rel, nil
}

// stackLockHelp is the --help paragraph shared by the locking commands.
const stackLockHelp = `One command at a time per stack: system-test run and system start / stop /
clean, and the bare "gh optivem test", take a lock per compose project (in the user-level gh-optivem state
dir, shared by every checkout of the same stack) holding the pid, start time
and command (released after the child processes ended, also on Ctrl+C,
which exits 130; SIGTERM exits 143). A second call while it is held fails
naming the holder; --wait
queues behind it instead (first come, first served). A lock whose process is
gone is replaced with a one-line notice.`

// waitFlagUsage is the --wait help text shared by the locking commands.
const waitFlagUsage = "If another gh optivem command holds this stack's lock, wait for it (first come, first served) instead of failing"

package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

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

// onExit registers fn to run before exitOnError exits and on Ctrl+C / SIGTERM.
func onExit(fn func()) {
	exitHooksMu.Lock()
	exitHooks = append(exitHooks, fn)
	exitHooksMu.Unlock()
	signalOnce.Do(func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-ch
			runExitHooks()
			os.Exit(130)
		}()
	})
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
		return func() {}, nil
	}
	cwd, _ := os.Getwd()
	self := stacklock.Holder{
		Pid:     os.Getpid(),
		Started: time.Now(),
		Command: strings.TrimSpace("gh optivem " + strings.Join(os.Args[1:], " ")),
		Cwd:     cwd,
	}
	release, err := stacklock.Acquire(dir, stackProjectNames(sys, systemCwd), self, stacklock.Options{Wait: wait})
	if err != nil {
		return nil, err
	}
	var once sync.Once
	rel := func() { once.Do(release) }
	onExit(rel)
	return rel, nil
}

// stackLockHelp is the --help paragraph shared by the locking commands.
const stackLockHelp = `One command at a time per stack: system-test run and system start / stop /
clean take a lock per compose project (in the user-level gh-optivem state
dir, shared by every checkout of the same stack) holding the pid, start time
and command. A second call while it is held fails naming the holder; --wait
queues behind it instead (first come, first served). A lock whose process is
gone is replaced with a one-line notice.`

// waitFlagUsage is the --wait help text shared by the locking commands.
const waitFlagUsage = "If another gh optivem command holds this stack's lock, wait for it (first come, first served) instead of failing"

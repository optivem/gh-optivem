package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/build/stacklock"
)

// The owner record answers "which checkout started this stack?". It lives in
// the same stacks dir as the lock, keyed by compose project
// (<project>.owner.json), is written by `system start` (and the bare `test`) once the start succeeded, and cleared by
// `system stop` / `system clean`. "Same owner" means the same checkout root
// (the directory of gh-optivem.yaml) and the same systems config path. A
// `system start` from another owner is refused unless --take-over; a record
// whose project has no running containers is reclaimed silently;
// `system-test run` only warns about a different owner.

// stackProjectRunning reports whether a compose project has running
// containers. A var so tests need no docker daemon.
var stackProjectRunning = runner.ProjectRunning

// currentStackOwner builds this command's owner identity from the project
// config location and the resolved systems config path.
func currentStackOwner(systemsPath string) (stacklock.Owner, error) {
	_, cfgPath, err := loadProjectConfigForRunner()
	if err != nil {
		return stacklock.Owner{}, err
	}
	sys, err := filepath.Abs(systemsPath)
	if err != nil {
		return stacklock.Owner{}, fmt.Errorf("resolve absolute path for %s: %w", systemsPath, err)
	}
	return stacklock.Owner{CheckoutRoot: filepath.Dir(cfgPath), SystemsPath: sys, Started: time.Now()}, nil
}

// stackOwnerError is returned when another owner's stack is still running.
type stackOwnerError struct {
	Project string
	Owner   stacklock.Owner
}

func (e *stackOwnerError) Error() string {
	return fmt.Sprintf("stack %s is owned by %s and is still running; run `gh optivem system stop` there, or pass --take-over to start it from here", e.Project, e.Owner.Describe())
}

// checkStackOwner refuses, writing nothing, when a project is owned by someone
// else whose containers are running, unless takeOver. A record whose project
// has no running containers is reclaimed silently. With takeOver a corrupt
// record is replaced too (it is reported, not an error).
func checkStackOwner(dir string, projects []string, me stacklock.Owner, takeOver bool, systemCwd string, out io.Writer) error {
	for _, p := range projects {
		rec, ok, err := stacklock.ReadOwner(dir, p)
		if err != nil {
			if takeOver {
				fmt.Fprintf(out, "Taking over stack %s: %v\n", p, err)
				continue
			}
			return fmt.Errorf("%w; pass --take-over to replace it", err)
		}
		if !ok || rec.Same(me) {
			continue
		}
		if takeOver {
			fmt.Fprintf(out, "Taking over stack %s from %s.\n", p, rec.Describe())
			continue
		}
		running, err := stackProjectRunning(p, systemCwd)
		if err != nil {
			return fmt.Errorf("stack %s has an owner record (%s) and its state cannot be checked: %w", p, rec.Describe(), err)
		}
		if running {
			return &stackOwnerError{Project: p, Owner: rec}
		}
	}
	return nil
}

// recordStackOwner records me as the owner of every project. Call it only
// after the stack started.
func recordStackOwner(dir string, projects []string, me stacklock.Owner) error {
	for _, p := range projects {
		if err := stacklock.WriteOwner(dir, p, me); err != nil {
			return err
		}
	}
	return nil
}

// claimStackOwner is checkStackOwner followed by recordStackOwner.
func claimStackOwner(dir string, projects []string, me stacklock.Owner, takeOver bool, systemCwd string, out io.Writer) error {
	if err := checkStackOwner(dir, projects, me, takeOver, systemCwd, out); err != nil {
		return err
	}
	return recordStackOwner(dir, projects, me)
}

// warnStackOwner prints a warning for every project owned by a different
// owner (for `system-test run`, which never refuses).
func warnStackOwner(dir string, projects []string, me stacklock.Owner, out io.Writer) {
	for _, p := range projects {
		rec, ok, err := stacklock.ReadOwner(dir, p)
		if err != nil {
			fmt.Fprintf(out, "warning: %v\n", err)
			continue
		}
		if ok && !rec.Same(me) {
			fmt.Fprintf(out, "warning: stack %s was started by %s, not this checkout; the tests run against that stack.\n", p, rec.Describe())
		}
	}
}

// clearStackOwner removes the owner record of every project (after stop/clean).
func clearStackOwner(dir string, projects []string) error {
	for _, p := range projects {
		if err := stacklock.RemoveOwner(dir, p); err != nil {
			return err
		}
	}
	return nil
}

// ownerHooks bundles the dir + projects the system commands need.
func stackOwnerDir(sys *runner.SystemConfig, systemCwd string) (string, []string, error) {
	dir, err := stackLockDir()
	if err != nil {
		return "", nil, fmt.Errorf("locate stack state dir: %w", err)
	}
	return dir, stackProjectNames(sys, systemCwd), nil
}

// startOwner / stopOwner / warnOwner are the command-level wrappers.
func startOwner(sys *runner.SystemConfig, resolved string, takeOver bool) error {
	// Check only; the record is written by recordOwner once the start succeeded.
	dir, projects, err := stackOwnerDir(sys, cwdForPath(resolved))
	if err != nil {
		return err
	}
	me, err := currentStackOwner(resolved)
	if err != nil {
		return err
	}
	return checkStackOwner(dir, projects, me, takeOver, cwdForPath(resolved), os.Stderr)
}

// checkStopOwner refuses `system stop` / `system clean` from a different owner
// whose stack is still running, unless takeOver (same rules as the start check;
// the error says to pass --take-over to stop it from here).
func checkStopOwner(sys *runner.SystemConfig, resolved string, takeOver bool) error {
	dir, projects, err := stackOwnerDir(sys, cwdForPath(resolved))
	if err != nil {
		return err
	}
	me, err := currentStackOwner(resolved)
	if err != nil {
		return err
	}
	if err := checkStackOwner(dir, projects, me, takeOver, cwdForPath(resolved), os.Stderr); err != nil {
		var oe *stackOwnerError
		if errors.As(err, &oe) {
			return fmt.Errorf("stack %s is owned by %s and is still running; pass --take-over to stop it from here", oe.Project, oe.Owner.Describe())
		}
		return err
	}
	return nil
}

// recordOwner records this checkout as the owner after a successful start.
func recordOwner(sys *runner.SystemConfig, resolved string) error {
	dir, projects, err := stackOwnerDir(sys, cwdForPath(resolved))
	if err != nil {
		return err
	}
	me, err := currentStackOwner(resolved)
	if err != nil {
		return err
	}
	return recordStackOwner(dir, projects, me)
}

func stopOwner(sys *runner.SystemConfig, resolved string) error {
	dir, projects, err := stackOwnerDir(sys, cwdForPath(resolved))
	if err != nil {
		return err
	}
	return clearStackOwner(dir, projects)
}

func warnOwner(sys *runner.SystemConfig, resolved string) {
	dir, projects, err := stackOwnerDir(sys, cwdForPath(resolved))
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: stack owner check skipped: %v\n", err)
		return
	}
	me, err := currentStackOwner(resolved)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: stack owner check skipped: %v\n", err)
		return
	}
	warnStackOwner(dir, projects, me, os.Stderr)
}

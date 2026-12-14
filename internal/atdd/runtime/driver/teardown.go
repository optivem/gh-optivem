package driver

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// Always teardown (optivem/gh-optivem#359): a characterize call starts its
// system once (START_SYSTEM) and stops it once at its normal end
// (STOP_SYSTEM). Every other end of the call (an open PR's review wait, a
// hand-off to a person, an approval checkpoint, an error or a halt) returns
// from the walk before STOP_SYSTEM, so the driver stops the system there. On
// an error or a halt it first saves the system's container logs next to the
// run's other logs (<run dir>/system-logs), so the end can still be
// diagnosed. A call whose walk stopped the system (the normal finish) is left
// alone: the system is stopped exactly once.

// systemLogsDir is the run dir's folder for the saved container logs.
const systemLogsDir = "system-logs"

// systemTeardown saves the system's logs and stops it.
type systemTeardown interface {
	SaveLogs(dir string) error
	Stop() error
}

// newSystemTeardownFn builds the real teardown; a test replaces it.
var newSystemTeardownFn = func(cfg *projectconfig.Config, repoPath string, out io.Writer) systemTeardown {
	return realTeardown{cfg: cfg, repoPath: repoPath, out: out}
}

// earlyEndTeardown is what the end of the call must do with the system:
// stop it when this call started it and did not stop it, and save its logs
// first when the call ended on an error or a halt.
func earlyEndTeardown(entry string, steps []stepRecord, runErr error) (saveLogs, stop bool) {
	if entry != CharacterizeProcessName {
		return false, false
	}
	started := -1
	for i, s := range steps {
		switch s.workflowStep {
		case "start-system":
			if started < 0 {
				started = i
			}
		case "stop-system":
			if started >= 0 {
				return false, false
			}
		}
	}
	if started < 0 {
		return false, false
	}
	return runErr != nil && !isYield(runErr), true
}

// isYield reports whether err is a clean early end of the call (waiting for a
// review, handed to a person, waiting at an approval checkpoint), not an
// error or a halt.
func isYield(err error) bool {
	var waiting *statemachine.WaitingForReviewError
	var handed *statemachine.HandedToHumanError
	return errors.As(err, &waiting) || errors.As(err, &handed) || errors.Is(err, ErrPendingHuman)
}

// tearDownEarlyEnd runs earlyEndTeardown's verdict. Best-effort: a failed
// log save or stop warns and never changes the call's outcome.
func tearDownEarlyEnd(entry string, rs *runState, runErr error, td systemTeardown, runDir string, out, stderr io.Writer) {
	saveLogs, stop := earlyEndTeardown(entry, rs.snapshotSteps(), runErr)
	if !stop {
		return
	}
	if saveLogs {
		dir := filepath.Join(runDir, systemLogsDir)
		if err := td.SaveLogs(dir); err != nil {
			fmt.Fprintf(stderr, "driver: warning: save the system's container logs: %v\n", err)
		} else {
			fmt.Fprintf(out, "The call ended early; the system's container logs are in %s.\n", dir)
		}
	}
	fmt.Fprintln(out, "The call ended before its system stop; stopping the system it started.")
	if err := td.Stop(); err != nil {
		fmt.Fprintf(stderr, "driver: warning: stop the system: %v\n", err)
	}
}

// realTeardown saves the logs through the runner and stops the system with
// the same command as the flow's stop-system.
type realTeardown struct {
	cfg      *projectconfig.Config
	repoPath string
	out      io.Writer
}

func (r realTeardown) SaveLogs(dir string) error {
	if r.cfg == nil || r.cfg.System.Config == "" {
		return fmt.Errorf("no system.config in the project config")
	}
	path := r.cfg.System.Config
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.repoPath, path)
	}
	sys, err := runner.LoadSystem(path)
	if err != nil {
		return err
	}
	cwd := filepath.Dir(path)
	if err := runner.ApplyCheckout(sys, cwd); err != nil {
		return err
	}
	return runner.SaveLogs(sys, cwd, dir)
}

func (r realTeardown) Stop() error {
	cmd := exec.Command("gh", "optivem", "system", "stop")
	cmd.Dir = r.repoPath
	cmd.Stdout = r.out
	cmd.Stderr = r.out
	return cmd.Run()
}

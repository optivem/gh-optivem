package main

import (
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// reclaimEnv is what `system stop` needs to free the WSL VM's memory. A struct
// of plain fields so tests inject the OS and the command runner and never run
// `wsl --shutdown` for real.
type reclaimEnv struct {
	goos string
	// run executes a command and returns its stdout.
	run func(name string, args ...string) (string, error)
	out io.Writer
}

func newReclaimEnv(out io.Writer) reclaimEnv {
	return reclaimEnv{goos: runtime.GOOS, run: runCommandOutput, out: out}
}

func runCommandOutput(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return string(out), err
}

const reclaimMemoryFlag = "--reclaim-memory"

// reclaimMemory runs after the stack is down. With the flag it shuts the WSL VM
// down (Windows only, and only when no other container runs); without it, on
// Windows, it prints a one-line hint with the VM's current memory.
func reclaimMemory(env reclaimEnv, enabled bool) error {
	if !enabled {
		if env.goos == "windows" {
			fmt.Fprintln(env.out, vmMemoryHint(env))
		}
		return nil
	}
	if env.goos != "windows" {
		fmt.Fprintf(env.out, "Note: %s only applies on Windows (WSL VM); nothing to do on %s.\n", reclaimMemoryFlag, env.goos)
		return nil
	}
	ids, err := env.run("docker", "ps", "-q")
	if err != nil {
		return fmt.Errorf("%s: cannot check for other running containers (docker ps -q), WSL not shut down: %w", reclaimMemoryFlag, err)
	}
	if n := len(strings.Fields(ids)); n > 0 {
		fmt.Fprintf(env.out, "Not shutting down WSL: %d other container(s) are still running and would be stopped.\n", n)
		return nil
	}
	if _, err := env.run("wsl", "--shutdown"); err != nil {
		return fmt.Errorf("%s: wsl --shutdown failed: %w", reclaimMemoryFlag, err)
	}
	fmt.Fprintln(env.out, "WSL shut down to free the VM's memory; Docker restarts on demand.")
	return nil
}

// vmMemoryHint is the one-line hint printed on Windows without the flag. The
// VM's memory is the working set of the vmmem process; when it cannot be read
// the hint omits the figure.
func vmMemoryHint(env reclaimEnv) string {
	const script = "(Get-Process vmmem* -ErrorAction SilentlyContinue | Measure-Object WorkingSet64 -Sum).Sum"
	mem := ""
	if out, err := env.run("powershell", "-NoProfile", "-Command", script); err == nil {
		if b, perr := strconv.ParseInt(strings.TrimSpace(out), 10, 64); perr == nil && b > 0 {
			mem = fmt.Sprintf(" (the WSL VM holds %.1f GB)", float64(b)/(1<<30))
		}
	}
	return fmt.Sprintf("Hint: Docker's memory stays in the WSL VM after stop%s; pass %s to free it (runs wsl --shutdown when no other containers run).", mem, reclaimMemoryFlag)
}

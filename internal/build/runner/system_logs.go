package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SaveLogs writes each system's container logs (`docker compose logs`, with
// timestamps) to dir, one <label>.log per system, so a run that ended on an
// error can still be diagnosed after its system is stopped
// (optivem/gh-optivem#359). Every system is tried; the first failure is
// returned.
func SaveLogs(sys *SystemConfig, cwd, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	var firstErr error
	for _, s := range sys.Systems {
		out, err := composeLogs(cwd, s.ComposeFile)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, logFileName(s.Label)), out, 0o644)
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("save the logs of %s: %w", s.Label, err)
		}
	}
	return firstErr
}

// composeLogs is the `docker compose logs` call SaveLogs makes; a test
// replaces it.
var composeLogs = func(cwd, composeFile string) ([]byte, error) {
	cmd := newChildCmd(nil, "docker", "compose", "-f", composeFile, "logs", "--no-color", "--timestamps")
	cmd.Dir = cwd
	return cmd.CombinedOutput()
}

// logFileName is a system label as a file name.
func logFileName(label string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, strings.TrimSpace(label))
	if name == "" {
		name = "system"
	}
	return name + ".log"
}

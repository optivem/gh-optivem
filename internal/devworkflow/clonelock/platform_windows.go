//go:build windows

package clonelock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/optivem/gh-optivem/internal/build/stacklock"
)

const markerPrefix = "go."

var markerSeq atomic.Int64

// announce writes this process's marker file, before the pid file exists, and
// returns the blank pid file content the scripts read as an unknown holder.
func announce(dir string) (content, marker string, err error) {
	marker = filepath.Join(dir, fmt.Sprintf("%s%d.%d", markerPrefix, os.Getpid(), markerSeq.Add(1)))
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		return "", "", err
	}
	return "\n", marker, nil
}

// markersGone reports whether every marker belongs to a dead process. No
// marker at all means the holder is unknown (a script between creating and
// writing the pid file, or a holder just releasing it).
func markersGone(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var dead []string
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), markerPrefix)
		if !ok {
			continue
		}
		pidText, _, _ := strings.Cut(rest, ".")
		pid, err := strconv.Atoi(pidText)
		if err != nil {
			continue
		}
		if stacklock.ProcessAlive(pid) {
			return false
		}
		dead = append(dead, filepath.Join(dir, e.Name()))
	}
	for _, m := range dead {
		os.Remove(m)
	}
	return len(dead) > 0
}

// scriptPidGone asks Git Bash, whose process ids the scripts write. Without an
// answer the holder counts as alive.
func scriptPidGone(pid int) bool {
	bash := gitBash()
	if bash == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-c",
		fmt.Sprintf("if kill -0 %d 2>/dev/null; then echo alive; else echo gone; fi", pid)).Output()
	return err == nil && strings.TrimSpace(string(out)) == "gone"
}

// gitBash finds the bash of the Git installation on PATH, never WSL's.
func gitBash() string {
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return ""
	}
	for dir := filepath.Clean(strings.TrimSpace(string(out))); ; dir = filepath.Dir(dir) {
		p := filepath.Join(dir, "usr", "bin", "bash.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}

func transient(err error) bool { return errors.Is(err, fs.ErrPermission) }

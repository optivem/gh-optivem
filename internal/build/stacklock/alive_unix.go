//go:build !windows

package stacklock

import (
	"errors"
	"os"
	"syscall"
)

// processAlive reports whether pid is a running process (signal 0 probe; EPERM
// means it exists under another user).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

//go:build !windows

package stacklock

import (
	"errors"
	"os"
	"syscall"
)

// processAlive reports whether pid is a running process (signal 0 probe; EPERM
// means it exists under another user).
//
// The holder's recorded start time is not compared with the process's start
// time: Holder.Started is when the lock was taken, not when the process
// started, and reading a process start time portably is not cheap; a reused
// pid therefore reads as alive (the safe side: the lock is kept, not stolen).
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

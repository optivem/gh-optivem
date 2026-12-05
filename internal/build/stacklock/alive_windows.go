//go:build windows

package stacklock

import (
	"errors"

	"golang.org/x/sys/windows"
)

// processAlive reports whether pid is a running process (exit code still
// STILL_ACTIVE). ACCESS_DENIED means the process exists but belongs to
// another user or session, so it counts as alive.
//
// The holder's recorded start time is not compared with the process's
// creation time: Holder.Started is when the lock was taken, not when the
// process started, so a cheap exact comparison is not available; a reused pid
// therefore reads as alive (the safe side: the lock is kept, not stolen).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return true // the process exists; its exit code is just not readable
	}
	const stillActive = 259
	return code == stillActive
}

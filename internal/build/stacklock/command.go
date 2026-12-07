package stacklock

import (
	"os"
	"time"
)

// AcquireForCommand takes the locks of keys for the current process, recording
// its pid, start time, working directory and command line. It is the shared
// entry used by the CLI commands and the scaffold verify step so both lock the
// same stacks the same way. wait queues behind a holder instead of failing.
func AcquireForCommand(dir string, keys []string, command string, wait bool) (func(), error) {
	cwd, _ := os.Getwd()
	self := Holder{Pid: os.Getpid(), Started: time.Now(), Command: command, Cwd: cwd}
	return Acquire(dir, keys, self, Options{Wait: wait})
}

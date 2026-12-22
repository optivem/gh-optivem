//go:build !windows

package clonelock

import (
	"os"
	"strconv"

	"github.com/optivem/gh-optivem/internal/build/stacklock"
)

// announce returns the pid file's content: this process, as the scripts write
// theirs. No marker file is needed.
func announce(string) (content, marker string, err error) {
	return strconv.Itoa(os.Getpid()) + "\n", "", nil
}

// markersGone: a blank pid file is a script between creating and writing it.
func markersGone(string) bool { return false }

func scriptPidGone(pid int) bool { return !stacklock.ProcessAlive(pid) }

func transient(error) bool { return false }

// Package stacklock serialises the commands that drive one local docker stack
// (`system-test run`, `system start` / `stop` / `clean`). Several sessions or
// agents on one machine share a docker host; two of them driving the same
// stack at once corrupt each other's state and give false failures.
//
// A lock is a small JSON file per stack, keyed by the compose project name, so
// every checkout that drives the same compose project shares one lock. It
// records the holder's pid, start time and command. A second caller either
// fails naming the holder or, with Wait, queues behind it (first come, first
// served). A lock whose pid is no longer alive is stale and is replaced with a
// one-line notice.
package stacklock

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The filesystem calls a test stands in for, to put another process's step at
// a known point.
var (
	mkdirAll   = os.MkdirAll
	openFile   = os.OpenFile
	removeFile = os.Remove
)

// busyWait bounds how long a filesystem call is repeated while another
// process is in its way, which lasts as long as one read of a small file.
const (
	busyWait = 2 * time.Second
	busyStep = 5 * time.Millisecond
)

// fileBusy reports an error that clears once another process is done with the
// file. Windows refuses to remove a file that is open (sharing violation) and
// to create one whose removal is still in progress (access denied); elsewhere
// neither happens and an error is final.
func fileBusy(err error) bool {
	const sharingViolation = syscall.Errno(32)
	return runtime.GOOS == "windows" && (errors.Is(err, fs.ErrPermission) || errors.Is(err, sharingViolation))
}

// retry repeats op while it fails with an error again accepts, for at most
// busyWait, and returns its last error.
func retry(again func(error) bool, op func() error) error {
	end := time.Now().Add(busyWait)
	for {
		err := op()
		if err == nil || !again(err) || time.Now().After(end) {
			return err
		}
		time.Sleep(busyStep)
	}
}

// remove removes path, waiting out readers; a path already gone is no error.
func remove(path string) error {
	err := retry(fileBusy, func() error { return removeFile(path) })
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Holder is the content of a lock (and of a queue ticket).
type Holder struct {
	Pid     int       `json:"pid"`
	Started time.Time `json:"started"`
	Command string    `json:"command"`
	Cwd     string    `json:"cwd,omitempty"`
}

func (h Holder) describe() string {
	return fmt.Sprintf("pid %d (%s) since %s", h.Pid, h.Command, h.Started.Local().Format("2006-01-02 15:04:05"))
}

// Options tunes Acquire.
type Options struct {
	// Wait queues behind the current holder instead of failing.
	Wait bool
	// Timeout, with Wait, bounds the wait; zero waits indefinitely.
	Timeout time.Duration
	// Poll is the wait-queue polling interval (zero: 500ms).
	Poll time.Duration
	// Out receives the stale-lock and waiting notices (nil: os.Stderr).
	Out io.Writer
	// Alive reports whether a pid is still running (nil: the OS check).
	Alive func(pid int) bool
}

// HeldError is returned when a stack is locked by a live process.
type HeldError struct {
	Stack  string
	Path   string
	Holder Holder
}

func (e *HeldError) Error() string {
	return fmt.Sprintf("stack %s is in use by %s (lock %s); wait for it to finish, or pass --wait to queue behind it", e.Stack, e.Holder.describe(), e.Path)
}

var unsafeKey = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// Path returns the lock file path for a stack key under dir.
func Path(dir, key string) string {
	return filepath.Join(dir, unsafeKey.ReplaceAllString(key, "_")+".lock")
}

// Acquire takes the lock of every key (sorted, de-duplicated, so callers
// locking overlapping sets cannot deadlock) for self and returns a release
// func that removes them. On failure no lock is left held.
func Acquire(dir string, keys []string, self Holder, opts Options) (func(), error) {
	if opts.Out == nil {
		opts.Out = os.Stderr
	}
	if opts.Alive == nil {
		opts.Alive = ProcessAlive
	}
	if opts.Poll <= 0 {
		opts.Poll = 500 * time.Millisecond
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create lock dir %s: %w", dir, err)
	}
	uniq := map[string]bool{}
	var sorted []string
	for _, k := range keys {
		if k != "" && !uniq[k] {
			uniq[k] = true
			sorted = append(sorted, k)
		}
	}
	sort.Strings(sorted)
	var held []string
	release := func() {
		for _, p := range held {
			if err := removeIfOwned(p, self.Pid); err != nil {
				fmt.Fprintf(opts.Out, "ERROR: could not release lock %s: %v; it is taken over once pid %d exits, or remove it by hand when no command is using the stack.\n", p, err, self.Pid)
			}
		}
	}
	for _, key := range sorted {
		p, err := acquireOne(dir, key, self, opts)
		if err != nil {
			release()
			return nil, err
		}
		held = append(held, p)
	}
	return release, nil
}

func acquireOne(dir, key string, self Holder, opts Options) (string, error) {
	path := Path(dir, key)
	if !opts.Wait {
		return acquireNoWait(dir, key, path, self, opts)
	}
	return acquireQueued(key, path, self, opts)
}

// acquireNoWait takes the lock or fails at once with the holder's name.
func acquireNoWait(dir, key, path string, self Holder, opts Options) (string, error) {
	for attempt := 0; attempt < 50; attempt++ {
		ok, err := tryCreate(path, self)
		if err != nil || ok {
			return path, err
		}
		holder, raw, live := readHolder(path, opts)
		if !live {
			if !reclaimStale(path, key, raw, holder, opts.Out) {
				time.Sleep(20 * time.Millisecond) // another caller is reclaiming
			}
			continue
		}
		return "", &HeldError{Stack: key, Path: path, Holder: holder}
	}
	// Reached when every attempt lost to a reclaim guard (a reclaimer is
	// at work, or crashed and its guard is not yet old enough to ignore).
	// Say so, and name the lock's holder when it can still be read, rather
	// than a bare "could not take lock".
	msg := fmt.Sprintf("could not take lock %s: another caller is reclaiming it (guard %s; a guard left by a crashed process is ignored after %s); retry shortly, or pass --wait", path, path+".reclaim", reclaimGuardStale)
	if h, ok := Read(dir, key); ok {
		msg += fmt.Sprintf(" (recorded holder: %s)", h.describe())
	}
	return "", errors.New(msg)
}

// acquireQueued waits its turn in the lock's queue (oldest ticket first) and
// takes the lock, until opts.Timeout when set.
func acquireQueued(key, path string, self Holder, opts Options) (string, error) {
	queue := path + ".queue"
	ticket := filepath.Join(queue, fmt.Sprintf("%020d-%d", time.Now().UnixNano(), self.Pid))
	if err := joinQueue(queue, ticket, self); err != nil {
		return "", err
	}
	defer func() {
		// A ticket left behind blocks every later waiter while this pid lives.
		if err := remove(ticket); err != nil {
			fmt.Fprintf(opts.Out, "ERROR: could not leave the lock queue: %v; remove %s by hand.\n", err, ticket)
		}
		_ = os.Remove(queue) // only succeeds once no other waiter is queued
	}()
	announced := false
	var deadline time.Time
	if opts.Timeout > 0 {
		deadline = time.Now().Add(opts.Timeout)
	}
	for {
		// Judged before the attempt: a timeout is only reported by an attempt
		// made after the deadline, so a lock freed meanwhile is taken instead.
		expired := !deadline.IsZero() && time.Now().After(deadline)
		var holder Holder
		queued := false // behind earlier waiters, with no live holder to name
		if firstInQueue(queue, filepath.Base(ticket), opts) {
			attempt, err := queuedAttempt(key, path, self, opts)
			if err != nil {
				return "", err
			}
			if attempt.done {
				return path, nil
			}
			if attempt.freed {
				continue
			}
			holder = attempt.holder
		} else {
			h, _, live := readHolder(path, opts)
			holder, queued = h, !live
		}
		if expired {
			return "", timeoutError(key, path, holder, queued, opts.Timeout)
		}
		if !announced {
			if queued {
				fmt.Fprintf(opts.Out, "Waiting for stack %s: queued behind earlier waiters\n", key)
			} else {
				fmt.Fprintf(opts.Out, "Waiting for stack %s: in use by %s\n", key, holder.describe())
			}
			announced = true
		}
		time.Sleep(opts.Poll)
	}
}

// timeoutError names the holder that outlasted the timeout; queued means there
// is none: the waiter is still behind earlier ones.
func timeoutError(key, path string, holder Holder, queued bool, timeout time.Duration) error {
	if queued {
		return fmt.Errorf("timed out after %s waiting for %s: still queued behind earlier waiters (lock %s)", timeout, key, path)
	}
	return fmt.Errorf("timed out after %s waiting for %s: %w", timeout, key, &HeldError{Stack: key, Path: path, Holder: holder})
}

// attemptResult is the outcome of one queuedAttempt.
type attemptResult struct {
	done   bool   // the lock is ours
	freed  bool   // the lock was just removed or is gone: try again at once
	holder Holder // otherwise, who was found holding it
}

// joinQueue writes the ticket into the queue folder. A waiter that leaves at
// the same moment removes the folder it found empty, so it is then made again.
func joinQueue(queue, ticket string, self Holder) error {
	leaving := func(err error) bool { return errors.Is(err, os.ErrNotExist) || fileBusy(err) }
	return retry(leaving, func() error {
		if err := mkdirAll(queue, 0o755); err != nil {
			return fmt.Errorf("create lock queue %s: %w", queue, err)
		}
		return writeJSON(ticket, self)
	})
}

// queuedAttempt is one turn of the waiter at the head of the queue: it takes
// the lock, reclaims a stale one, or reports who holds it.
func queuedAttempt(key, path string, self Holder, opts Options) (attemptResult, error) {
	ok, err := tryCreate(path, self)
	if err != nil || ok {
		return attemptResult{done: ok}, err
	}
	holder, raw, live := readHolder(path, opts)
	if !live {
		if reclaimStale(path, key, raw, holder, opts.Out) {
			return attemptResult{freed: true}, nil
		}
		// Released since tryCreate, or removed by another reclaimer. Otherwise
		// it sits behind a reclaim guard: the caller sleeps, so a crashed
		// reclaimer's guard (ignored only after reclaimGuardStale) is not a
		// busy spin.
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return attemptResult{freed: true}, nil
		}
	}
	return attemptResult{holder: holder}, nil
}

// firstInQueue reports whether ticket is the oldest live ticket in queue,
// removing tickets whose pid is no longer alive.
func firstInQueue(queue, ticket string, opts Options) bool {
	entries, err := os.ReadDir(queue)
	if err != nil {
		return true
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, n := range names {
		if n == ticket {
			return true
		}
		pid := 0
		if i := strings.LastIndexByte(n, '-'); i >= 0 {
			pid, _ = strconv.Atoi(n[i+1:])
		}
		if !opts.Alive(pid) {
			_ = os.Remove(filepath.Join(queue, n))
			continue
		}
		return false
	}
	return true
}

// tryCreate atomically creates the lock file holding self; ok is false when
// it already exists.
func tryCreate(path string, self Holder) (bool, error) {
	var f *os.File
	err := retry(fileBusy, func() (err error) {
		f, err = openFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		return err
	})
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("create lock %s: %w", path, err)
	}
	data, _ := json.MarshalIndent(self, "", "  ")
	_, werr := f.Write(append(data, '\n'))
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(path)
		return false, fmt.Errorf("write lock %s: %w", path, errors.Join(werr, cerr))
	}
	return true, nil
}

// unreadableGrace is how long an unreadable lock file (e.g. caught between
// create and write) is treated as held before it counts as stale.
const unreadableGrace = 30 * time.Second

// readHolder reads the lock's holder, its raw content (what a stale
// reclaim must still find before it removes the file) and whether it is live.
func readHolder(path string, opts Options) (Holder, []byte, bool) {
	var h Holder
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &h)
	}
	if err != nil || h.Pid <= 0 {
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) < unreadableGrace {
			return Holder{Command: "unknown (lock file being written)", Started: info.ModTime()}, data, true
		}
		return h, data, false
	}
	return h, data, opts.Alive(h.Pid)
}

// reclaimGuardStale is the age after which a reclaim guard left by a crashed
// process is ignored (a reclaim takes milliseconds).
const reclaimGuardStale = 10 * time.Second

// reclaimStale removes a lock judged stale, but only while it still holds the
// content that was judged (judged). Two callers can read the same dead holder;
// the first removes it and takes the lock, and the second must not remove that
// new, live lock. Removal therefore happens under an exclusive reclaim guard
// (<lock>.reclaim, created with O_EXCL) after re-reading the lock. Reports
// whether it removed the lock; a caller that lost the race simply retries.
func reclaimStale(path, key string, judged []byte, h Holder, out io.Writer) bool {
	guard := path + ".reclaim"
	g, err := os.OpenFile(guard, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if info, statErr := os.Stat(guard); statErr == nil && time.Since(info.ModTime()) > reclaimGuardStale {
			_ = os.Remove(guard)
		}
		return false
	}
	token := []byte(fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano()))
	_, _ = g.Write(token)
	_ = g.Close()
	// Remove the guard only while it is still ours: a reclaimer that stalled
	// past reclaimGuardStale may have had its guard removed and replaced by a
	// second reclaimer's, which this one must not delete.
	defer removeGuardIfOwned(guard, token)
	current, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(current, judged) {
		return false
	}
	// A stall after the reads above (e.g. laptop suspend) can still outlive
	// the guard; check that it is still ours before removing. A stall between
	// this check and the Remove below is a residual window that is accepted:
	// closing it needs an OS-level lock or rename-based removal, and the
	// window is a few instructions wide, not the 10s guard lifetime.
	if !guardOwned(guard, token) {
		return false
	}
	if err := os.Remove(path); err != nil {
		return false
	}
	if h.Pid > 0 {
		fmt.Fprintf(out, "Removed stale lock for stack %s: %s is no longer running.\n", key, h.describe())
	} else {
		fmt.Fprintf(out, "Removed unreadable stale lock for stack %s (%s).\n", key, path)
	}
	return true
}

func guardOwned(guard string, token []byte) bool {
	data, err := os.ReadFile(guard)
	return err == nil && bytes.Equal(data, token)
}

func removeGuardIfOwned(guard string, token []byte) {
	if guardOwned(guard, token) {
		_ = os.Remove(guard)
	}
}

// removeIfOwned removes the lock only while it still names pid, so a release
// never deletes a lock another process took over after a stale reclaim.
func removeIfOwned(path string, pid int) error {
	var data []byte
	err := retry(fileBusy, func() (err error) {
		data, err = os.ReadFile(path)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var h Holder
	if json.Unmarshal(data, &h) != nil || h.Pid != pid {
		return nil
	}
	return remove(path)
}

func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// Read returns the current holder of a stack's lock, if any.
func Read(dir, key string) (Holder, bool) {
	var h Holder
	data, err := os.ReadFile(Path(dir, key))
	if err != nil || json.Unmarshal(data, &h) != nil {
		return Holder{}, false
	}
	return h, true
}

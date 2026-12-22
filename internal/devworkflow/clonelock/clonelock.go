// Package clonelock is the per-clone lock taken around commit, pull and push,
// shared with the optivem plugin's commit.sh and sync.sh. The lock is the file
// optivem.lock/pid in the clone's common git dir, created exclusively. A lock
// whose process is gone, or still held after the stale time of waiting, is
// taken over.
//
// The scripts judge the holder with `kill -0 <content of the file>`. On Windows
// that is a Git Bash process id, not a Windows one: `kill -0` would call a live
// Windows process dead and take its lock. There this package leaves the file
// blank, which the scripts read as "holder unknown, wait", and records its own
// process in a file go.<pid>.<nonce> beside it (see platform_windows.go).
package clonelock

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	lockDirName      = "optivem.lock"
	ownerFile        = "optivem-owner"
	defaultStaleSecs = 120
	pollInterval     = 200 * time.Millisecond
)

// Lock is a held clone lock.
type Lock struct {
	dir    string
	info   os.FileInfo // the pid file as created, to recognise it on release
	marker string      // this holder's go.<pid>.<nonce> file, "" when unused
}

// CommonDir returns the absolute common git dir of repo.
func CommonDir(repo string) (string, error) {
	out, err := exec.Command("git", "-C", repo, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("find the git dir of %s: %w", repo, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Acquire takes repo's clone lock, waiting for a live holder. Notes (the
// clone's owner, a takeover) go to notes.
func Acquire(repo string, notes io.Writer) (*Lock, error) {
	gitDir, err := CommonDir(repo)
	if err != nil {
		return nil, err
	}
	if n := OwnerNote(gitDir, os.Getenv("OPTIVEM_OWNER"), time.Now()); n != "" {
		fmt.Fprintln(notes, n)
	}
	dir := filepath.Join(gitDir, lockDirName)
	pidPath := filepath.Join(dir, "pid")
	start, stale := time.Now(), staleAfter()
	for {
		l, err := tryAcquire(dir)
		if err != nil {
			return nil, err
		}
		if l != nil {
			return l, nil
		}
		before, statErr := os.Stat(pidPath)
		if statErr != nil {
			if time.Since(start) >= stale+time.Minute {
				return nil, fmt.Errorf("cannot create the clone lock %s: %w", pidPath, statErr)
			}
			time.Sleep(10 * time.Millisecond) // just released
			continue
		}
		if holderGone(dir, pidPath) || time.Since(start) >= stale {
			// Take over only the file that was judged: another waiter may have
			// replaced it meanwhile.
			if now, err := os.Stat(pidPath); err == nil && os.SameFile(before, now) {
				fmt.Fprintf(notes, "optivem: taking over the stale lock %s\n", dir)
				removeLockFile(pidPath)
			}
			continue
		}
		time.Sleep(pollInterval)
	}
}

// tryAcquire makes one attempt; (nil, nil) means someone else holds the lock.
func tryAcquire(dir string) (*Lock, error) {
	pidPath := filepath.Join(dir, "pid")
	if _, err := os.Stat(pidPath); err == nil {
		return nil, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create the clone lock %s: %w", dir, err)
	}
	content, marker, err := announce(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // a releasing holder removed the directory
	}
	if err != nil {
		return nil, fmt.Errorf("write the clone lock in %s: %w", dir, err)
	}
	f, err := os.OpenFile(pidPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		removeMarker(marker)
		// A file being deleted on Windows reads as access denied for a moment.
		if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) || transient(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("create the clone lock %s: %w", pidPath, err)
	}
	_, werr := f.WriteString(content)
	info, serr := f.Stat()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		os.Remove(pidPath)
		removeMarker(marker)
		return nil, fmt.Errorf("write the clone lock %s: %w", pidPath, err)
	}
	return &Lock{dir: dir, info: info, marker: marker}, nil
}

// Release frees the lock. A lock another process took over meanwhile is left.
func (l *Lock) Release() {
	if l == nil || l.info == nil {
		return
	}
	pidPath := filepath.Join(l.dir, "pid")
	if now, err := os.Stat(pidPath); err == nil && os.SameFile(l.info, now) {
		removeLockFile(pidPath)
	}
	// The marker goes after the pid file, so a held lock always has one.
	removeMarker(l.marker)
	os.Remove(l.dir) // only when empty
	l.info = nil
}

// removeLockFile frees the pid file, renaming it first so the name is free at
// once even while another process still has it open.
func removeLockFile(pidPath string) {
	aside := fmt.Sprintf("%s.stale.%d.%d", pidPath, os.Getpid(), time.Now().UnixNano())
	for range 50 {
		err := os.Rename(pidPath, aside)
		if err == nil {
			os.Remove(aside)
			return
		}
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func removeMarker(path string) {
	if path != "" {
		os.Remove(path)
	}
}

// holderGone reports whether the holder is known to be gone. When it cannot be
// told, the answer is false: the caller waits for the stale time.
func holderGone(dir, pidPath string) bool {
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return false
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return markersGone(dir)
	}
	pid, err := strconv.Atoi(text)
	if err != nil || pid <= 0 {
		return false
	}
	return scriptPidGone(pid)
}

// staleAfter is OPTIVEM_LOCK_STALE seconds, default 120.
func staleAfter() time.Duration {
	if n, err := strconv.Atoi(os.Getenv("OPTIVEM_LOCK_STALE")); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	return defaultStaleSecs * time.Second
}

// OwnerNote is the line shown when another run owns the clone (the file
// optivem-owner in gitDir: line 1 who, line 2 the epoch it was set), or "".
// It never blocks anything.
func OwnerNote(gitDir, self string, now time.Time) string {
	data, err := os.ReadFile(filepath.Join(gitDir, ownerFile))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	who := strings.TrimSpace(lines[0])
	if who == "" || who == self {
		return ""
	}
	age := ""
	if len(lines) > 1 {
		if since, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64); err == nil {
			age = fmt.Sprintf(" (%d min ago)", (now.Unix()-since)/60)
		}
	}
	return fmt.Sprintf("optivem: this clone is owned by %s%s: unless that is your run, commit only your own files or wait for it, or work elsewhere", who, age)
}

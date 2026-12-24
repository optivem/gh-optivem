package stacklock

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func holder(pid int, cmd string) Holder {
	return Holder{Pid: pid, Started: time.Date(2026, 12, 5, 10, 0, 0, 0, time.Local), Command: cmd}
}

// alive treats the given pids as running.
func alive(pids ...int) func(int) bool {
	set := map[int]bool{}
	for _, p := range pids {
		set[p] = true
	}
	return func(pid int) bool { return set[pid] }
}

func writeLock(t *testing.T, dir, key string, h Holder) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(h)
	if err := os.WriteFile(Path(dir, key), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireWritesHolderAndReleaseRemoves(t *testing.T) {
	dir := t.TempDir()
	me := holder(100, "gh optivem system-test run")
	release, err := Acquire(dir, []string{"shop"}, me, Options{Alive: alive(100)})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := Read(dir, "shop")
	if !ok || got.Pid != 100 || got.Command != me.Command || !got.Started.Equal(me.Started) {
		t.Fatalf("lock content %+v", got)
	}
	release()
	if _, err := os.Stat(Path(dir, "shop")); !os.IsNotExist(err) {
		t.Fatal("release must remove the lock")
	}
}

// TestSecondCallerFailsNamingHolder: a second invocation while the lock is
// held fails, naming the holder's pid, command and start time.
func TestSecondCallerFailsNamingHolder(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "gh optivem system-test run --suite smoke"))
	_, err := Acquire(dir, []string{"shop"}, holder(200, "gh optivem system clean"), Options{Alive: alive(100, 200)})
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("want *HeldError, got %v", err)
	}
	for _, want := range []string{"stack shop is in use by pid 100", "gh optivem system-test run --suite smoke", "since 2026-12-05 10:00:00", "--wait"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
	if got, _ := Read(dir, "shop"); got.Pid != 100 {
		t.Fatal("a refused caller must not touch the holder's lock")
	}
}

// TestStaleLockReplacedWithNotice: a lock whose pid is gone is replaced, with
// a one-line notice.
func TestStaleLockReplacedWithNotice(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "gh optivem system start"))
	var out bytes.Buffer
	release, err := Acquire(dir, []string{"shop"}, holder(200, "gh optivem system stop"), Options{Alive: alive(200), Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got, _ := Read(dir, "shop"); got.Pid != 200 {
		t.Fatalf("lock now held by %d, want 200", got.Pid)
	}
	notice := out.String()
	if strings.Count(notice, "\n") != 1 || !strings.Contains(notice, "Removed stale lock for stack shop: pid 100 (gh optivem system start)") {
		t.Fatalf("notice = %q", notice)
	}
}

// TestMultiKeyAllOrNothing: when one of several stacks is held, none stays
// locked by the refused caller.
func TestMultiKeyAllOrNothing(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop-stub", holder(100, "x"))
	_, err := Acquire(dir, []string{"shop-real", "shop-stub"}, holder(200, "y"), Options{Alive: alive(100, 200)})
	if err == nil {
		t.Fatal("want held error")
	}
	if _, err := os.Stat(Path(dir, "shop-real")); !os.IsNotExist(err) {
		t.Fatal("shop-real must be released after the refusal")
	}
}

func TestReleaseKeepsLockTakenOverByAnother(t *testing.T) {
	dir := t.TempDir()
	release, err := Acquire(dir, []string{"shop"}, holder(100, "x"), Options{Alive: alive(100)})
	if err != nil {
		t.Fatal(err)
	}
	writeLock(t, dir, "shop", holder(300, "other"))
	release()
	if got, _ := Read(dir, "shop"); got.Pid != 300 {
		t.Fatal("release must not remove a lock another process now holds")
	}
}

// TestWaitQueuesBehindHolderFIFO: with Wait, callers queue behind the holder
// and get the lock in arrival order once it is released.
func TestWaitQueuesBehindHolderFIFO(t *testing.T) {
	dir := t.TempDir()
	isAlive := alive(100, 201, 202)
	first, err := Acquire(dir, []string{"shop"}, holder(100, "holder"), Options{Alive: isAlive})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var order []int
	var out bytes.Buffer
	var outMu sync.Mutex
	done := make(chan struct{}, 2)
	waiter := func(pid int) {
		var buf bytes.Buffer
		rel, err := Acquire(dir, []string{"shop"}, holder(pid, "waiter"), Options{Wait: true, Poll: 5 * time.Millisecond, Alive: isAlive, Out: &buf})
		if err != nil {
			t.Error(err)
			done <- struct{}{}
			return
		}
		mu.Lock()
		order = append(order, pid)
		mu.Unlock()
		outMu.Lock()
		out.Write(buf.Bytes())
		outMu.Unlock()
		time.Sleep(20 * time.Millisecond)
		rel()
		done <- struct{}{}
	}
	go waiter(201)
	// Let 201 queue first.
	for i := 0; i < 200; i++ {
		entries, _ := os.ReadDir(Path(dir, "shop") + ".queue")
		if len(entries) == 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	go waiter(202)
	time.Sleep(30 * time.Millisecond)
	if got, _ := Read(dir, "shop"); got.Pid != 100 {
		t.Fatalf("a waiter took a held lock: %+v", got)
	}
	first()
	<-done
	<-done
	if len(order) != 2 || order[0] != 201 || order[1] != 202 {
		t.Fatalf("order = %v, want [201 202]", order)
	}
	if !strings.Contains(out.String(), "Waiting for stack shop") {
		t.Fatalf("want a waiting notice, got %q", out.String())
	}
}

func TestProcessAliveSelf(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("own pid must be alive")
	}
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Fatal("non-positive pids are never alive")
	}
}

func TestWaitTimeoutFailsNamingHolder(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "setup", holder(100, "gh optivem system-test setup"))
	_, err := Acquire(dir, []string{"setup"}, holder(200, "y"), Options{Wait: true, Timeout: 20 * time.Millisecond, Poll: 5 * time.Millisecond, Alive: alive(100, 200), Out: &bytes.Buffer{}})
	var held *HeldError
	if !errors.As(err, &held) || !strings.Contains(err.Error(), "timed out after 20ms") || held.Holder.Pid != 100 {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(Path(dir, "setup") + ".queue"); !os.IsNotExist(err) {
		t.Fatal("the empty queue dir must be removed")
	}
}

// TestStaleReclaimRaceKeepsWinnersLock simulates the interleaving: A and B both
// read the same dead holder; A reclaims it and takes the lock; B's reclaim,
// based on the old content, must not remove A's live lock.
func TestStaleReclaimRaceKeepsWinnersLock(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "dead"))
	path := Path(dir, "shop")
	opts := Options{Alive: alive(200, 300)}
	hA, rawA, liveA := readHolder(path, opts)
	hB, rawB, liveB := readHolder(path, opts)
	if liveA || liveB {
		t.Fatal("pid 100 is dead")
	}
	var out bytes.Buffer
	if !reclaimStale(path, "shop", rawA, hA, &out) {
		t.Fatal("A must reclaim the stale lock")
	}
	if ok, err := tryCreate(path, holder(200, "A")); !ok || err != nil {
		t.Fatalf("A must take the lock: %v %v", ok, err)
	}
	if reclaimStale(path, "shop", rawB, hB, &out) {
		t.Fatal("B must not remove A's live lock")
	}
	if got, _ := Read(dir, "shop"); got.Pid != 200 {
		t.Fatalf("lock held by %d, want A (200)", got.Pid)
	}
	// B's full acquire now reports A as the holder.
	if _, err := Acquire(dir, []string{"shop"}, holder(300, "B"), opts); err == nil || !strings.Contains(err.Error(), "pid 200") {
		t.Fatalf("want B refused naming A, got %v", err)
	}
	if strings.Count(out.String(), "Removed stale lock") != 1 {
		t.Fatalf("exactly one reclaim notice, got %q", out.String())
	}
}

// TestReclaimWaitsForGuard: while another caller holds the reclaim guard, a
// reclaim does nothing.
func TestReclaimWaitsForGuard(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "dead"))
	path := Path(dir, "shop")
	if err := os.WriteFile(path+".reclaim", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h, raw, _ := readHolder(path, Options{Alive: alive()})
	if reclaimStale(path, "shop", raw, h, &bytes.Buffer{}) {
		t.Fatal("reclaim must not proceed while the guard is held")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("lock must still exist")
	}
}

// A reclaimer that stalled past the guard lifetime lost its guard to a second
// reclaimer; it must neither delete the lock nor the second reclaimer's guard.
func TestStalledReclaimerKeepsOtherGuardAndLock(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "dead"))
	path := Path(dir, "shop")
	h, raw, _ := readHolder(path, Options{Alive: alive()})
	guard := path + ".reclaim"
	// Simulate the stall: after this reclaimer created its guard, another
	// reclaimer replaced it. reclaimStale cannot be paused mid-way, so check
	// the ownership primitives it relies on.
	if err := os.WriteFile(guard, []byte("other-reclaimer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if guardOwned(guard, []byte("mine")) {
		t.Fatal("guard of another reclaimer must not read as ours")
	}
	removeGuardIfOwned(guard, []byte("mine"))
	if _, err := os.Stat(guard); err != nil {
		t.Fatal("another reclaimer's guard must survive")
	}
	if reclaimStale(path, "shop", raw, h, &bytes.Buffer{}) {
		t.Fatal("reclaim must not proceed behind another reclaimer's guard")
	}
	// Our own guard is removed after a successful reclaim.
	_ = os.Remove(guard)
	if !reclaimStale(path, "shop", raw, h, &bytes.Buffer{}) {
		t.Fatal("reclaim should succeed without a guard")
	}
	if _, err := os.Stat(guard); err == nil {
		t.Fatal("own guard must be removed")
	}
}

// Without --wait, a caller behind a fresh guard gets a message naming the
// reclaim and the recorded holder, not a bare "could not take lock".
func TestNoWaitBehindFreshGuardNamesHolder(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "dead-run"))
	path := Path(dir, "shop")
	if err := os.WriteFile(path+".reclaim", []byte("crashed"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Acquire(dir, []string{"shop"}, holder(200, "me"), Options{Alive: alive(), Out: &bytes.Buffer{}})
	if err == nil {
		t.Fatal("expected an error behind a fresh guard")
	}
	for _, want := range []string{"reclaiming", "dead-run", ".reclaim"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}

// With --wait, a failed reclaim behind a guard must sleep between attempts
// rather than spin.
func TestWaitBehindGuardDoesNotSpin(t *testing.T) {
	dir := t.TempDir()
	writeLock(t, dir, "shop", holder(100, "dead"))
	path := Path(dir, "shop")
	if err := os.WriteFile(path+".reclaim", []byte("crashed"), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := Acquire(dir, []string{"shop"}, holder(200, "me"), Options{
		Wait: true, Timeout: 300 * time.Millisecond, Poll: 100 * time.Millisecond,
		Alive: alive(), Out: &bytes.Buffer{},
	})
	if err == nil {
		t.Fatal("expected timeout behind a fresh guard")
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatalf("returned after %s, before the timeout", time.Since(start))
	}
}

// slowWriter runs then on every notice and only returns after it, so a test
// can put the notice's side effect and a passed deadline at a known point.
type slowWriter struct{ then func() }

func (w slowWriter) Write(p []byte) (int, error) {
	w.then()
	return len(p), nil
}

// TestWaitTakesLockFreedPastDeadline: a waiter whose deadline passes while the
// lock is being freed takes the lock instead of reporting a timeout.
func TestWaitTakesLockFreedPastDeadline(t *testing.T) {
	const timeout = 20 * time.Millisecond
	outlast := func() { time.Sleep(5 * timeout) }
	for _, c := range []struct {
		name string
		pid  int
		opts func(path string) Options
	}{
		// Removing a stale lock uses up the timeout.
		{"stale lock reclaimed", 999, func(string) Options {
			return Options{Alive: alive(200), Out: slowWriter{outlast}}
		}},
		// The holder releases while the waiter is between two attempts.
		{"released between attempts", 100, func(path string) Options {
			return Options{Alive: alive(100, 200), Out: slowWriter{func() {
				_ = os.Remove(path)
				outlast()
			}}}
		}},
		// The lock goes away between finding it taken and reading its holder.
		{"released while read", 100, func(path string) Options {
			return Options{Out: &bytes.Buffer{}, Alive: func(pid int) bool {
				if pid != 100 {
					return true
				}
				_ = os.Remove(path)
				outlast()
				return false
			}}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeLock(t, dir, "setup", holder(c.pid, "gh optivem system-test setup"))
			opts := c.opts(Path(dir, "setup"))
			opts.Wait, opts.Timeout, opts.Poll = true, timeout, time.Millisecond
			release, err := Acquire(dir, []string{"setup"}, holder(200, "y"), opts)
			if err != nil {
				t.Fatalf("the lock is free, got %v", err)
			}
			release()
		})
	}
}

// A waiter behind an earlier one that times out with no lock held must say it
// is queued, not name a holder that does not exist.
func TestWaitTimeoutBehindEarlierWaiterNamesNoHolder(t *testing.T) {
	dir := t.TempDir()
	queue := Path(dir, "setup") + ".queue"
	if err := os.MkdirAll(queue, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queue+"/00000000000000000001-100", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Acquire(dir, []string{"setup"}, holder(200, "y"), Options{Wait: true, Timeout: 20 * time.Millisecond, Poll: 5 * time.Millisecond, Alive: alive(100, 200), Out: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "still queued behind earlier waiters") || strings.Contains(err.Error(), "pid 0") {
		t.Fatalf("got %v", err)
	}
}

// Windows refuses to remove a file another process has open, and waiters read
// the lock while its holder releases it (optivem/gh-optivem#604).
func TestReleaseWhileTheLockIsBeingReadRemovesIt(t *testing.T) {
	dir := t.TempDir()
	release, err := Acquire(dir, []string{"shop"}, holder(100, "x"), Options{Alive: alive(100)})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(Path(dir, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		time.Sleep(100 * time.Millisecond)
		_ = f.Close()
	}()
	release()
	<-closed
	if _, err := os.Stat(Path(dir, "shop")); !os.IsNotExist(err) {
		t.Fatal("release must remove a lock that was only being read")
	}
}

// A release that cannot remove its lock says so.
func TestReleaseThatCannotRemoveSaysSo(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	release, err := Acquire(dir, []string{"shop"}, holder(100, "x"), Options{Alive: alive(100), Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	orig := removeFile
	t.Cleanup(func() { removeFile = orig })
	removeFile = func(string) error { return errors.New("disk on fire") }
	release()
	for _, want := range []string{"shop.lock", "disk on fire", "by hand"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("notice %q should mention %q", out.String(), want)
		}
	}
}

// The last waiter to leave removes the queue folder; one that joins at that
// moment must put it back rather than fail.
func TestWaiterJoiningSurvivesTheQueueBeingRemoved(t *testing.T) {
	dir := t.TempDir()
	orig := mkdirAll
	t.Cleanup(func() { mkdirAll = orig })
	left := false
	mkdirAll = func(path string, perm os.FileMode) error {
		err := orig(path, perm)
		if err == nil && !left && strings.HasSuffix(path, ".queue") {
			left = true
			err = os.Remove(path)
		}
		return err
	}
	release, err := Acquire(dir, []string{"shop"}, holder(200, "y"), Options{Wait: true, Alive: alive(200), Out: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	release()
}

// Windows denies creating a file whose removal is still in progress.
func TestWaiterSurvivesALockStillBeingRemoved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a removed file is gone at once elsewhere; access denied is final there")
	}
	dir := t.TempDir()
	orig := openFile
	t.Cleanup(func() { openFile = orig })
	denied := 0
	openFile = func(path string, flag int, perm os.FileMode) (*os.File, error) {
		if strings.HasSuffix(path, ".lock") && denied < 3 {
			denied++
			return nil, &os.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
		}
		return orig(path, flag, perm)
	}
	release, err := Acquire(dir, []string{"shop"}, holder(200, "y"), Options{Wait: true, Alive: alive(200), Out: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	release()
}

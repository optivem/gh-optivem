package clonelock

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return dir
}

func plantPid(t *testing.T, repo, content string) string {
	t.Helper()
	dir := filepath.Join(repo, ".git", lockDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAcquire_OneHolderAtATimeAndLeavesNothing(t *testing.T) {
	repo := newRepo(t)
	var inside, overlaps atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			l, err := Acquire(repo, io.Discard)
			if err != nil {
				t.Error(err)
				return
			}
			if inside.Add(1) > 1 {
				overlaps.Add(1)
			}
			time.Sleep(30 * time.Millisecond)
			inside.Add(-1)
			l.Release()
		})
	}
	wg.Wait()
	if overlaps.Load() != 0 {
		t.Errorf("%d overlapping holders", overlaps.Load())
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", lockDirName)); !os.IsNotExist(err) {
		t.Errorf("the lock directory must be gone, got %v", err)
	}
}

func TestAcquire_TakesOverDeadHolder(t *testing.T) {
	repo := newRepo(t)
	plantPid(t, repo, "99999999\n")
	var notes strings.Builder
	start := time.Now()
	l, err := Acquire(repo, &notes)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	if time.Since(start) > 60*time.Second || !strings.Contains(notes.String(), "stale lock") {
		t.Errorf("want a prompt takeover with a note, got %q after %s", notes.String(), time.Since(start))
	}
}

func TestAcquire_UnknownHolderTakenOverAfterStaleTime(t *testing.T) {
	repo := newRepo(t)
	t.Setenv("OPTIVEM_LOCK_STALE", "1")
	plantPid(t, repo, "")
	start := time.Now()
	old, err := Acquire(repo, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second {
		t.Error("an unknown holder must be waited for")
	}
	// Taken over from a live holder: its late release leaves the new lock alone.
	l, err := Acquire(repo, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	old.Release()
	if _, err := os.Stat(filepath.Join(repo, ".git", lockDirName, "pid")); err != nil {
		t.Errorf("a late release removed the new holder's lock: %v", err)
	}
	l.Release()
}

func TestOwnerNote(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(10_000, 0)
	if n := OwnerNote(dir, "", now); n != "" {
		t.Errorf("no marker: got %q", n)
	}
	if err := os.WriteFile(filepath.Join(dir, ownerFile), []byte("run a/b#1\r\n9400\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := OwnerNote(dir, "", now); !strings.Contains(n, "owned by run a/b#1 (10 min ago)") {
		t.Errorf("got %q", n)
	}
	if n := OwnerNote(dir, "run a/b#1", now); n != "" {
		t.Errorf("the owner itself gets no note, got %q", n)
	}
}

// lockScript is the scripts' lock protocol: noclobber create, `kill -0` on the
// holder, takeover of a dead one.
const lockScript = `
lock_dir="$1/optivem.lock"
until mkdir -p "$lock_dir" 2>/dev/null && (set -C; echo "$$" >"$lock_dir/pid") 2>/dev/null; do
  pid="$(cat "$lock_dir/pid" 2>/dev/null)" || pid=""
  if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then echo stolen; exit 1; fi
  sleep 0.1
done
echo locked
read -r _
rm -f "$lock_dir/pid"; rmdir "$lock_dir" 2>/dev/null
exit 0`

func bashPath(t *testing.T) string {
	t.Helper()
	p := testBash()
	if p == "" {
		t.Skip("no bash")
	}
	return p
}

func startScript(t *testing.T, repo string) (cmd *exec.Cmd, stdin io.WriteCloser, lines chan string) {
	t.Helper()
	cmd = exec.Command(bashPath(t), "-c", lockScript, "lock", filepath.ToSlash(filepath.Join(repo, ".git")))
	stdin, _ = cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines = make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := stdout.Read(buf)
		lines <- strings.TrimSpace(string(buf[:n]))
	}()
	return cmd, stdin, lines
}

func TestScriptWaitsForThisLock(t *testing.T) {
	repo := newRepo(t)
	l, err := Acquire(repo, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cmd, stdin, lines := startScript(t, repo)
	select {
	case got := <-lines:
		t.Fatalf("the script must wait for a live holder, got %q", got)
	case <-time.After(2 * time.Second):
	}
	l.Release()
	if got := <-lines; got != "locked" {
		t.Errorf("after the release: got %q", got)
	}
	stdin.Close()
	_ = cmd.Wait()
}

func TestThisLockWaitsForScript(t *testing.T) {
	repo := newRepo(t)
	cmd, stdin, lines := startScript(t, repo)
	if got := <-lines; got != "locked" {
		t.Fatalf("script: %q", got)
	}
	got := make(chan *Lock, 1)
	go func() {
		l, err := Acquire(repo, io.Discard)
		if err != nil {
			t.Error(err)
		}
		got <- l
	}()
	select {
	case <-got:
		t.Fatal("took the lock of a live script")
	case <-time.After(2 * time.Second):
	}
	stdin.Close()
	_ = cmd.Wait()
	(<-got).Release()
}

// Another waiter replaces the judged stale lock just before the takeover. That
// new lock must stay, for a stale time of its own.
func TestAcquire_TakesOverOnlyTheJudgedLock(t *testing.T) {
	repo := newRepo(t)
	t.Setenv("OPTIVEM_LOCK_STALE", "1")
	pidPath := filepath.Join(plantPid(t, repo, ""), "pid")
	var replaced time.Time
	afterJudge = func() {
		if !replaced.IsZero() {
			return
		}
		if err := os.Remove(pidPath); err != nil {
			t.Error(err)
		}
		plantPid(t, repo, "")
		replaced = time.Now()
	}
	defer func() { afterJudge = nil }()
	var notes strings.Builder
	l, err := Acquire(repo, &notes)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	if held := time.Since(replaced); held < time.Second {
		t.Errorf("the new holder's lock was taken after %s", held)
	}
	if n := strings.Count(notes.String(), "taking over"); n != 1 {
		t.Errorf("%d takeovers, want 1:\n%s", n, notes.String())
	}
}

func TestTakeOver_LeavesAReplacedLock(t *testing.T) {
	pidPath := filepath.Join(plantPid(t, newRepo(t), "1\n"), "pid")
	judged, _, err := readLock(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh := pidPath + ".new"
	if err := os.WriteFile(fresh, []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same time as the judged file: only the file identity tells them apart.
	if err := os.Chtimes(fresh, judged.ModTime(), judged.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(fresh, pidPath); err != nil {
		t.Fatal(err)
	}
	if takeOver(pidPath, judged) {
		t.Error("took over a lock that was not judged")
	}
	if data, err := os.ReadFile(pidPath); err != nil || string(data) != "2\n" {
		t.Errorf("the new lock is gone: %q, %v", data, err)
	}
	if now, _, err := readLock(pidPath); err != nil || !takeOver(pidPath, now) {
		t.Errorf("the judged lock must be taken over (%v)", err)
	}
}

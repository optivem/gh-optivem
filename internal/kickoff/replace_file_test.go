package kickoff

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// The review page reads the files while kickoff saves them.
func TestReplaceFile_WaitsForAReader(t *testing.T) {
	path := heldFile(t, 200*time.Millisecond)
	if err := replaceFile(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
		t.Errorf("content = %q (%v), want new", got, err)
	}
}

func TestReplaceFile_FailsWhenTheReaderStays(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to replace an open file")
	}
	wait := replaceWait
	replaceWait = 100 * time.Millisecond
	t.Cleanup(func() { replaceWait = wait })
	path := heldFile(t, 0)
	if err := replaceFile(path, []byte("new")); err == nil {
		t.Error("no error, although the file is still open")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Errorf("content = %q (%v), want old", got, err)
	}
	if left, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".*-*")); err != nil || len(left) > 0 {
		t.Errorf("left behind: %v (%v)", left, err)
	}
}

// heldFile is a file with the content "old" that is open for reading for the
// given time, or until the test ends when that is 0.
func heldFile(t *testing.T, held time.Duration) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.md")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if held > 0 {
		closed := make(chan struct{})
		go func() { defer close(closed); time.Sleep(held); reader.Close() }()
		t.Cleanup(func() { <-closed })
	} else {
		t.Cleanup(func() { reader.Close() })
	}
	return path
}

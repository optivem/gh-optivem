package driver

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// lockMarker writes a marker in a new run directory and opens it with no
// sharing, as a process replacing it does.
func lockMarker(t *testing.T) (runDir string, unlock func()) {
	t.Helper()
	runDir = t.TempDir()
	path := filepath.Join(runDir, CurrentMarkerFile)
	if err := os.WriteFile(path, []byte(`{"path":["main/LONG"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return runDir, func() { _ = syscall.CloseHandle(h) }
}

// TestLoadRunCurrent_RetriesASharingViolation: the run view reads the marker
// while the driver replaces it (optivem/gh-optivem#568).
func TestLoadRunCurrent_RetriesASharingViolation(t *testing.T) {
	dir, unlock := lockMarker(t)
	unlocked := make(chan struct{})
	time.AfterFunc(100*time.Millisecond, func() { unlock(); close(unlocked) })
	defer func() { <-unlocked }()
	cur, err := LoadRunCurrent(dir)
	if err != nil || cur == nil || len(cur.Path) != 1 {
		t.Fatalf("LoadRunCurrent = %+v, %v; want the marker once it is free", cur, err)
	}
}

// A file that stays in use is an error once the wait is over, never a hang or
// an absent marker.
func TestReadMarkerFile_StillInUse(t *testing.T) {
	dir, unlock := lockMarker(t)
	defer unlock()
	if _, err := readMarkerFile(filepath.Join(dir, CurrentMarkerFile), 20*time.Millisecond); !isSharingViolation(err) {
		t.Fatalf("err = %v, want the sharing violation", err)
	}
}

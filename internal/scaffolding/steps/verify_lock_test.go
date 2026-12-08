package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/build/stacklock"
	"github.com/optivem/gh-optivem/internal/config"
)

// TestVerifyStackLock: the verify lifecycle holds the per-stack lock, so a
// second caller on the same compose project is refused while it runs, and the
// stack is free again after release.
func TestVerifyStackLock(t *testing.T) {
	lockDir := t.TempDir()
	origDir := verifyStackLockDir
	verifyStackLockDir = func() (string, error) { return lockDir, nil }
	t.Cleanup(func() { verifyStackLockDir = origDir; releaseVerifyStackLock() })
	t.Setenv("COMPOSE_PROJECT_NAME", "verifylocktest")

	repo := t.TempDir()
	docker := filepath.Join(repo, dockerDir_name)
	if err := os.MkdirAll(docker, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := "systems:\n  - label: real\n    composeFile: docker-compose.yml\n    containerName: web\n    components: []\n"
	if err := os.WriteFile(filepath.Join(docker, "systems.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{RepoDir: repo}

	if err := ensureVerifyStackLock(cfg); err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if h, ok := stacklock.Read(lockDir, "verifylocktest"); !ok || h.Pid != os.Getpid() {
		t.Fatalf("lock not recorded for this process: %+v %v", h, ok)
	}
	// Another live command on the same stack is refused, naming the holder.
	_, err := stacklock.Acquire(lockDir, []string{"verifylocktest"}, stacklock.Holder{Pid: os.Getpid() + 1, Command: "other"}, stacklock.Options{})
	if err == nil || !strings.Contains(err.Error(), "in use by pid") {
		t.Fatalf("second caller must be refused while verify holds the lock, got %v", err)
	}
	// Idempotent within one run.
	if err := ensureVerifyStackLock(cfg); err != nil {
		t.Fatal(err)
	}
	releaseVerifyStackLock()
	if _, ok := stacklock.Read(lockDir, "verifylocktest"); ok {
		t.Fatal("lock must be free after release")
	}
}

// TestVerifyStackLockWaitsAndReleasesOnFailure: a second verify waits for a
// held lock instead of failing, and the exported release (deferred by runInit
// and registered as an exit hook) frees the lock after a failing verify.
func TestVerifyStackLockWaitsAndReleasesOnFailure(t *testing.T) {
	lockDir := t.TempDir()
	origDir := verifyStackLockDir
	verifyStackLockDir = func() (string, error) { return lockDir, nil }
	t.Cleanup(func() { verifyStackLockDir = origDir; releaseVerifyStackLock() })
	t.Setenv("COMPOSE_PROJECT_NAME", "verifylockfail")

	repo := t.TempDir()
	docker := filepath.Join(repo, dockerDir_name)
	if err := os.MkdirAll(docker, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := "systems:\n  - label: real\n    composeFile: docker-compose.yml\n    containerName: web\n    components: []\n"
	if err := os.WriteFile(filepath.Join(docker, "systems.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{RepoDir: repo}

	// A failing verify step (log.Fatalf panics) after taking the lock.
	func() {
		defer func() { _ = recover() }()
		defer ReleaseVerifyStackLock()
		if err := ensureVerifyStackLock(cfg); err != nil {
			t.Fatal(err)
		}
		panic("verify step failed")
	}()
	if _, ok := stacklock.Read(lockDir, "verifylockfail"); ok {
		t.Fatal("lock must be released after a failing verify")
	}

	// Wait behaviour: a live holder that releases shortly lets verify proceed.
	rel, err := stacklock.AcquireForCommand(lockDir, []string{"verifylockfail"}, "other", false)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(300 * time.Millisecond); rel() }()
	if err := ensureVerifyStackLock(cfg); err != nil {
		t.Fatalf("verify must wait for a held lock, got %v", err)
	}
	releaseVerifyStackLock()
}

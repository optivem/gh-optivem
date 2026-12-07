package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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

package workspace

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLocate_WalkUpFindsFile(t *testing.T) {
	root, wsPath := setupWorkspace(t)
	got, err := locateFile("", "", filepath.Join(root, "repoA"))
	if err != nil {
		t.Fatalf("locateFile: %v", err)
	}
	if !pathsEqual(got, wsPath) {
		t.Errorf("got %s, want %s", got, wsPath)
	}
}

func TestLocate_EnvVarWins(t *testing.T) {
	root, wsPath := setupWorkspace(t)
	other := t.TempDir()
	got, err := locateFile(FlagAll, root, other)
	if err != nil {
		t.Fatalf("locateFile: %v", err)
	}
	if !pathsEqual(got, wsPath) {
		t.Errorf("got %s, want %s", got, wsPath)
	}
}

func TestLocate_FlagDirBeatsEnv(t *testing.T) {
	root, wsPath := setupWorkspace(t)
	got, err := locateFile(root, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("locateFile: %v", err)
	}
	if !pathsEqual(got, wsPath) {
		t.Errorf("got %s, want %s", got, wsPath)
	}
}

func TestLocate_MultipleFilesIsError(t *testing.T) {
	root, _ := setupWorkspace(t)
	writeWorkspace(t, root, "second.code-workspace", workspaceJSON("repoA"))
	_, err := locateFile("", "", filepath.Join(root, "repoA"))
	if err == nil || !strings.Contains(err.Error(), "multiple *.code-workspace files") {
		t.Fatalf("want multiple-files error, got %v", err)
	}
}

func TestLocate_NoneFoundIsError(t *testing.T) {
	_, err := locateFile("", "", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "no *.code-workspace file found") {
		t.Fatalf("want not-found error, got %v", err)
	}
}

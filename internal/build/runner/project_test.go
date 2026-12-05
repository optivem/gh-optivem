package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestComposeProjectName(t *testing.T) {
	orig := composeConfigJSON
	t.Cleanup(func() { composeConfigJSON = orig })
	composeConfigJSON = func(string, string) ([]byte, error) { return []byte(`{"name":"shop-agent-a"}`), nil }
	if got := ComposeProjectName(SystemEntry{ComposeFile: "c.yml"}, "."); got != "shop-agent-a" {
		t.Fatalf("from docker: %q", got)
	}

	composeConfigJSON = func(string, string) ([]byte, error) { return nil, errors.New("no docker") }
	t.Setenv("COMPOSE_PROJECT_NAME", "")
	dir := filepath.Join(t.TempDir(), "My Shop.System")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ComposeProjectName(SystemEntry{ComposeFile: "c.yml"}, dir); got != "myshopsystem" {
		t.Fatalf("dir fallback: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.yml"), []byte("name: Shop-Stub\nservices: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ComposeProjectName(SystemEntry{ComposeFile: "c.yml"}, dir); got != "shop-stub" {
		t.Fatalf("name: fallback: %q", got)
	}
	t.Setenv("COMPOSE_PROJECT_NAME", "FromEnv")
	if got := ComposeProjectName(SystemEntry{ComposeFile: "c.yml"}, dir); got != "fromenv" {
		t.Fatalf("env fallback: %q", got)
	}
}

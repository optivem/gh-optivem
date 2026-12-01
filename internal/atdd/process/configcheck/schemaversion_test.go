package configcheck

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// minimalBody is the smallest config projectconfig.Validate accepts.
const minimalBody = "project:\n  provider: github\n  url: https://github.com/orgs/acme/projects/1\n"

func writeConfig(t *testing.T, body string) (dir, path string) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, projectconfig.Path)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return dir, path
}

func versioned(v int) string {
	return fmt.Sprintf("schema-version: %d\n", v) + minimalBody
}

// TestLoadFromPath_AcceptsCurrentSchemaVersion pins the happy path for both
// ATDD load-wrappers.
func TestLoadFromPath_AcceptsCurrentSchemaVersion(t *testing.T) {
	t.Parallel()
	dir, path := writeConfig(t, versioned(projectconfig.CurrentSchemaVersion))
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatalf("LoadFromPath: %v", err)
	}
	if cfg.SchemaVersion != projectconfig.CurrentSchemaVersion {
		t.Errorf("SchemaVersion: got %d, want %d", cfg.SchemaVersion, projectconfig.CurrentSchemaVersion)
	}
	if _, err := Load(dir); err != nil {
		t.Fatalf("Load: %v", err)
	}
}

// TestLoadFromPath_RejectsOutdatedSchemaVersion pins that a missing (v0) or
// older schema-version is refused by both ATDD load-wrappers, with an error
// naming the file and the fix (`gh optivem config migrate`).
func TestLoadFromPath_RejectsOutdatedSchemaVersion(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"missing": minimalBody,
		"older":   versioned(projectconfig.CurrentSchemaVersion - 1),
	}
	for name, body := range cases {
		dir, path := writeConfig(t, body)
		for loader, load := range map[string]func() (*projectconfig.Config, error){
			"LoadFromPath": func() (*projectconfig.Config, error) { return LoadFromPath(path) },
			"Load":         func() (*projectconfig.Config, error) { return Load(dir) },
		} {
			_, err := load()
			if err == nil {
				t.Fatalf("%s/%s: expected an error for an outdated schema-version, got nil", name, loader)
			}
			msg := err.Error()
			for _, want := range []string{"gh optivem config migrate", path, fmt.Sprint(projectconfig.CurrentSchemaVersion)} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s/%s: error should contain %q, got: %v", name, loader, want, err)
				}
			}
		}
	}
}

// TestLoadFromPath_RejectsNewerSchemaVersion pins that a file written by a
// newer gh-optivem is refused with an upgrade hint, not migrate.
func TestLoadFromPath_RejectsNewerSchemaVersion(t *testing.T) {
	t.Parallel()
	_, path := writeConfig(t, versioned(projectconfig.CurrentSchemaVersion+1))
	_, err := LoadFromPath(path)
	if err == nil {
		t.Fatal("expected an error for a newer schema-version, got nil")
	}
	if !strings.Contains(err.Error(), "upgrade gh-optivem") {
		t.Errorf("error should tell the operator to upgrade gh-optivem, got: %v", err)
	}
	if strings.Contains(err.Error(), "config migrate") {
		t.Errorf("a newer version is not fixed by migrate, got: %v", err)
	}
}

// TestLoadFromPathAnySchemaVersion_AcceptsOutdatedSchemaVersion pins that the
// non-ATDD loader stays lenient, so build and scaffolding keep working on an
// unversioned file.
func TestLoadFromPathAnySchemaVersion_AcceptsOutdatedSchemaVersion(t *testing.T) {
	t.Parallel()
	_, path := writeConfig(t, minimalBody)
	cfg, err := LoadFromPathAnySchemaVersion(path)
	if err != nil {
		t.Fatalf("LoadFromPathAnySchemaVersion: %v", err)
	}
	if cfg.SchemaVersion != 0 {
		t.Errorf("SchemaVersion: got %d, want 0 for an unversioned file", cfg.SchemaVersion)
	}
}

// TestLoad_MissingFileStaysNil pins that a missing gh-optivem.yaml is still
// (nil, nil) for Load: there is no file whose version could be outdated.
func TestLoad_MissingFileStaysNil(t *testing.T) {
	t.Parallel()
	cfg, err := Load(t.TempDir())
	if err != nil || cfg != nil {
		t.Fatalf("Load on a missing file: want (nil, nil), got (%v, %v)", cfg, err)
	}
}

// TestLoadFromPath_RejectsNegativeSchemaVersion pins that a garbage value is
// rejected at parse time rather than coerced to 0.
func TestLoadFromPath_RejectsNegativeSchemaVersion(t *testing.T) {
	t.Parallel()
	_, path := writeConfig(t, versioned(-1))
	if _, err := LoadFromPathAnySchemaVersion(path); err == nil || !strings.Contains(err.Error(), "schema-version") {
		t.Fatalf("expected a schema-version error for -1, got: %v", err)
	}
}

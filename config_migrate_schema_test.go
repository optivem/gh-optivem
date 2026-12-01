package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestRunConfigMigrate_StampsSchemaVersionFirst pins the v0→v1 upgrade: an
// unversioned file gains schema-version as its first key (below the file's
// header comment, which stays on top), the ATDD loader then accepts it, and a
// second run is a byte-identical no-op.
func TestRunConfigMigrate_StampsSchemaVersionFirst(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := "# header comment\nproject:\n  provider: github\n  url: https://github.com/orgs/acme/projects/1\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := configcheck.LoadFromPath(path); err == nil {
		t.Fatal("precondition: the ATDD loader should refuse the unversioned file")
	}

	changed, err := runConfigMigrate(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !changed {
		t.Fatal("migrate: want changed=true on an unversioned file")
	}
	got, _ := os.ReadFile(path)
	want := fmt.Sprintf("# header comment\nschema-version: %d\n", projectconfig.CurrentSchemaVersion)
	if !strings.HasPrefix(string(got), want) {
		t.Fatalf("schema-version should be the first key, below the header comment; got:\n%s", got)
	}
	cfg, err := configcheck.LoadFromPath(path)
	if err != nil {
		t.Fatalf("ATDD loader should accept the migrated file, got: %v", err)
	}
	if cfg.SchemaVersion != projectconfig.CurrentSchemaVersion {
		t.Errorf("SchemaVersion: got %d, want %d", cfg.SchemaVersion, projectconfig.CurrentSchemaVersion)
	}

	changed, err = runConfigMigrate(path)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if changed {
		t.Error("second migrate: want changed=false on a current file")
	}
	again, _ := os.ReadFile(path)
	if string(again) != string(got) {
		t.Errorf("file mutated by a no-op migrate;\nbefore:\n%s\nafter:\n%s", got, again)
	}
}

// TestRunConfigMigrate_CurrentVersionIsNoOp pins that a file already at the
// current version is not touched, even when a v0→v1 back-fill (kind:) would
// otherwise apply: the version, not the field set, decides.
func TestRunConfigMigrate_CurrentVersionIsNoOp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := fmt.Sprintf("schema-version: %d\nproject:\n  provider: github\n", projectconfig.CurrentSchemaVersion)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	changed, err := runConfigMigrate(path)
	if err != nil || changed {
		t.Fatalf("migrate: want (false, nil), got (%v, %v)", changed, err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != body {
		t.Errorf("file mutated by a no-op migrate:\n%s", got)
	}
}

// TestRunConfigMigrate_RejectsNewerSchemaVersion pins that a file written for
// a newer gh-optivem is refused (upgrade the binary) and left untouched.
func TestRunConfigMigrate_RejectsNewerSchemaVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := fmt.Sprintf("schema-version: %d\nproject:\n  provider: github\n", projectconfig.CurrentSchemaVersion+1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	changed, err := runConfigMigrate(path)
	if err == nil {
		t.Fatal("migrate: expected an error for a newer schema-version")
	}
	if changed {
		t.Error("migrate: want changed=false on error")
	}
	if !strings.Contains(err.Error(), "upgrade gh-optivem") {
		t.Errorf("error should tell the operator to upgrade gh-optivem, got: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != body {
		t.Errorf("file mutated despite the error:\n%s", got)
	}
}

// TestRunConfigMigrate_RejectsGarbageSchemaVersion pins that a value that is
// not a non-negative integer is an error naming it, never coerced to 0.
func TestRunConfigMigrate_RejectsGarbageSchemaVersion(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"abc", "-1", "\"1\"", "1.5", "[1]"} {
		dir := t.TempDir()
		path := filepath.Join(dir, projectconfig.Path)
		body := "schema-version: " + v + "\nproject:\n  provider: github\n"
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("seed: %v", err)
		}
		if _, err := runConfigMigrate(path); err == nil || !strings.Contains(err.Error(), "schema-version") {
			t.Errorf("schema-version %s: expected a schema-version error, got: %v", v, err)
		}
	}
}

// TestConfigMigrationSteps_CoverEveryVersion pins that one step is registered
// per version below CurrentSchemaVersion, in order — bumping the version
// without adding its migrate step fails here.
func TestConfigMigrationSteps_CoverEveryVersion(t *testing.T) {
	t.Parallel()
	if len(configMigrationSteps) != projectconfig.CurrentSchemaVersion {
		t.Fatalf("got %d migration steps, want %d (one per version below CurrentSchemaVersion)", len(configMigrationSteps), projectconfig.CurrentSchemaVersion)
	}
	for i, step := range configMigrationSteps {
		if step.from != i {
			t.Errorf("step %d: from=%d, want %d", i, step.from, i)
		}
	}
}

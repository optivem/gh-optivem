package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSpecTestFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateDir_MergesPerLanguageFilesIntoOne(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "specDir: docs/use-cases\nresults: \"**/*.xml\"\n")
	writeSpecTestFile(t, dir, "spec-java.yaml", "specDir: docs/use-cases\nresults: \"system-test/java/build/test-results/**/*.xml\"\nexclude:\n  - \"**/legacy/**\"\nthreshold: 80\n")
	writeSpecTestFile(t, dir, "spec-typescript.yaml", "results: \"system-test/typescript/junit-results/*.xml\"\nexclude: [\"**/legacy/**\", \"**/smoke/**\"]\nthreshold: 90\n")

	res, err := MigrateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Wrote || len(res.Removed) != 2 {
		t.Fatalf("result = %+v", res)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "spec-*.yaml")); len(m) != 0 {
		t.Errorf("per-language files left: %v", m)
	}
	cfg, err := LoadConfig(filepath.Join(dir, "spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SpecDir != "docs/use-cases" || cfg.ThresholdValue() != 90 || strings.Join(cfg.Exclude, ",") != "**/legacy/**,**/smoke/**" {
		t.Errorf("merged = %+v", cfg)
	}

	again, err := MigrateDir(dir)
	if err != nil || again.Wrote || len(again.Removed) != 0 {
		t.Errorf("second run must change nothing: %+v, %v", again, err)
	}
}

func TestMigrateDir_SpecYamlKeysWin(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "specDir: specs\nthreshold: 70\n")
	writeSpecTestFile(t, dir, "spec-dotnet.yaml", "specDir: other\nthreshold: 95\n")
	if _, err := MigrateDir(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(filepath.Join(dir, "spec.yaml"))
	if err != nil || cfg.SpecDir != "specs" || cfg.ThresholdValue() != 70 {
		t.Errorf("got %+v, %v", cfg, err)
	}
}

func TestMigrateDir_NoPerLanguageFilesKeepsCommentsDropsResults(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "# the gate\nspecDir: specs\nresults:\n  - a/*.xml\nthreshold: 90\n")
	res, err := MigrateDir(dir)
	if err != nil || !res.Wrote {
		t.Fatalf("%+v, %v", res, err)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "spec.yaml"))
	if string(body) != "# the gate\nspecDir: specs\nthreshold: 90\n" {
		t.Errorf("spec.yaml = %q", body)
	}
}

func TestMigrateDir_ConflictingSpecDirChangesNothing(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec-java.yaml", "specDir: a\n")
	writeSpecTestFile(t, dir, "spec-dotnet.yaml", "specDir: b\n")
	if _, err := MigrateDir(dir); err == nil || !strings.Contains(err.Error(), "specDir") {
		t.Fatalf("want a specDir conflict error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "spec.yaml")); !os.IsNotExist(err) {
		t.Error("spec.yaml written despite the conflict")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "spec-*.yaml")); len(m) != 2 {
		t.Errorf("per-language files removed despite the conflict: %v", m)
	}
}

func TestMigrateDir_NothingToDo(t *testing.T) {
	res, err := MigrateDir(t.TempDir())
	if err != nil || res.Wrote || len(res.Removed) != 0 {
		t.Errorf("%+v, %v", res, err)
	}
}

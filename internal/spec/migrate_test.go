package spec

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/fileset"
)

func writeSpecTestFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readSpecTestFile(t *testing.T, dir, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestMigrateDir_MergesPerLanguageFilesIntoEveryConfig(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "specDir: docs/use-cases\nresults: \"**/*.xml\"\n")
	writeSpecTestFile(t, dir, "spec-java.yaml", "specDir: docs/use-cases\nresults: \"system-test/java/build/test-results/**/*.xml\"\nexclude:\n  - \"**/legacy/**\"\nthreshold: 80\n")
	writeSpecTestFile(t, dir, "spec-typescript.yaml", "results: \"system-test/typescript/junit-results/*.xml\"\nexclude: [\"**/legacy/**\", \"**/smoke/**\"]\nthreshold: 90\n")
	writeSpecTestFile(t, dir, "gh-optivem-monolith-java.yaml", "# java\nsystem-test:\n  lang: java\n")
	writeSpecTestFile(t, dir, "gh-optivem-monolith-typescript.yaml", "system-test:\n  lang: typescript")

	res, err := MigrateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 2 || len(res.Removed) != 3 {
		t.Fatalf("result = %+v", res)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "spec*.yaml")); len(m) != 0 {
		t.Errorf("spec files left: %v", m)
	}
	for _, name := range []string{"gh-optivem-monolith-java.yaml", "gh-optivem-monolith-typescript.yaml"} {
		cfg, err := LoadConfig(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.Configured || cfg.SpecDir != "docs/use-cases" || cfg.ThresholdValue() != 90 || strings.Join(cfg.Exclude, ",") != "**/legacy/**,**/smoke/**" {
			t.Errorf("%s: merged = %+v", name, cfg)
		}
	}
	if body := readSpecTestFile(t, dir, "gh-optivem-monolith-java.yaml"); !strings.HasPrefix(body, "# java\nsystem-test:\n  lang: java\nspec:\n") {
		t.Errorf("the config's own text must be kept, got %q", body)
	}

	again, err := MigrateDir(dir)
	if err != nil || len(again.Updated) != 0 || len(again.Removed) != 0 {
		t.Errorf("second run must change nothing: %+v, %v", again, err)
	}
}

func TestMigrateDir_SpecYamlKeysWin(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "specDir: specs\nthreshold: 70\n")
	writeSpecTestFile(t, dir, "spec-dotnet.yaml", "specDir: other\nthreshold: 95\n")
	writeSpecTestFile(t, dir, "gh-optivem.yaml", "system-test:\n  lang: dotnet\n")
	if _, err := MigrateDir(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(filepath.Join(dir, "gh-optivem.yaml"))
	if err != nil || cfg.SpecDir != "specs" || cfg.ThresholdValue() != 70 {
		t.Errorf("got %+v, %v", cfg, err)
	}
}

func TestMigrateDir_NoPerLanguageFilesKeepsCommentsDropsResults(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "# the gate\nspecDir: specs\nresults:\n  - a/*.xml\nthreshold: 90\n")
	writeSpecTestFile(t, dir, "gh-optivem.yaml", "# config\nsystem-test:\n  lang: java # the stack\n")
	res, err := MigrateDir(dir)
	if err != nil || len(res.Updated) != 1 || len(res.Removed) != 1 {
		t.Fatalf("%+v, %v", res, err)
	}
	want := "# config\nsystem-test:\n  lang: java # the stack\nspec:\n  # the gate\n  specDir: specs\n  threshold: 90\n"
	if body := readSpecTestFile(t, dir, "gh-optivem.yaml"); body != want {
		t.Errorf("gh-optivem.yaml = %q, want %q", body, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "spec.yaml")); !os.IsNotExist(err) {
		t.Error("spec.yaml not deleted")
	}
}

func TestMigrateDir_ConflictingSpecDirChangesNothing(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec-java.yaml", "specDir: a\n")
	writeSpecTestFile(t, dir, "spec-dotnet.yaml", "specDir: b\n")
	writeSpecTestFile(t, dir, "gh-optivem.yaml", "system-test:\n  lang: java\n")
	if _, err := MigrateDir(dir); err == nil || !strings.Contains(err.Error(), "specDir") {
		t.Fatalf("want a specDir conflict error, got %v", err)
	}
	if body := readSpecTestFile(t, dir, "gh-optivem.yaml"); strings.Contains(body, "spec:") {
		t.Error("gh-optivem.yaml written despite the conflict")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "spec-*.yaml")); len(m) != 2 {
		t.Errorf("per-language files removed despite the conflict: %v", m)
	}
}

func TestMigrateDir_ExistingSpecSectionChangesNothing(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "threshold: 90\n")
	writeSpecTestFile(t, dir, "gh-optivem-a.yaml", "system-test:\n  lang: java\n")
	writeSpecTestFile(t, dir, "gh-optivem-b.yaml", "spec:\n  threshold: 80\n")
	if _, err := MigrateDir(dir); err == nil || !strings.Contains(err.Error(), "gh-optivem-b.yaml") {
		t.Fatalf("want an error naming the config, got %v", err)
	}
	if body := readSpecTestFile(t, dir, "gh-optivem-a.yaml"); strings.Contains(body, "spec:") {
		t.Error("gh-optivem-a.yaml written despite the error")
	}
	if _, err := os.Stat(filepath.Join(dir, "spec.yaml")); err != nil {
		t.Errorf("spec.yaml deleted despite the error: %v", err)
	}
}

func TestMigrateDir_NoConfigChangesNothing(t *testing.T) {
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "threshold: 90\n")
	if _, err := MigrateDir(dir); err == nil || !strings.Contains(err.Error(), "gh-optivem") {
		t.Fatalf("want a no-config error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "spec.yaml")); err != nil {
		t.Errorf("spec.yaml deleted despite the error: %v", err)
	}
}

func TestMigrateDir_NothingToDo(t *testing.T) {
	res, err := MigrateDir(t.TempDir())
	if err != nil || len(res.Updated) != 0 || len(res.Removed) != 0 {
		t.Errorf("%+v, %v", res, err)
	}
}

func TestMigrateDir_LeavesTheKickoffProgressFileAlone(t *testing.T) {
	const progress = "approvals:\n  prototype:\n    by: x\n"
	dir := t.TempDir()
	writeSpecTestFile(t, dir, "spec.yaml", "threshold: 80\n")
	writeSpecTestFile(t, dir, "gh-optivem-progress.yaml", progress)

	if _, err := MigrateDir(dir); err == nil || !strings.Contains(err.Error(), "no gh-optivem") {
		t.Errorf("only the progress file: err = %v, want the no config error", err)
	}
	if got := readSpecTestFile(t, dir, "gh-optivem-progress.yaml"); got != progress {
		t.Errorf("progress file changed:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "spec.yaml")); err != nil {
		t.Fatalf("spec.yaml was removed though no config took its settings: %v", err)
	}

	writeSpecTestFile(t, dir, "gh-optivem.yaml", "system-test:\n  lang: java\n")
	res, err := MigrateDir(dir)
	if err != nil || len(res.Updated) != 1 || filepath.Base(res.Updated[0]) != "gh-optivem.yaml" {
		t.Errorf("next to a config: result = %+v, %v; want only gh-optivem.yaml updated", res, err)
	}
	if got := readSpecTestFile(t, dir, "gh-optivem-progress.yaml"); got != progress {
		t.Errorf("progress file changed:\n%s", got)
	}
}

func TestMigrateDir_FailedWriteChangesNothing(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"spec.yaml":         "threshold: 80\n",
		"spec-java.yaml":    "threshold: 70\n",
		"gh-optivem-a.yaml": "system-test:\n  lang: java\n",
		"gh-optivem-b.yaml": "system-test:\n  lang: dotnet\n",
	}
	for name, body := range files {
		writeSpecTestFile(t, dir, name, body)
	}
	t.Cleanup(func() { fileset.Rename = os.Rename })
	written := 0
	fileset.Rename = func(from, to string) error {
		if filepath.Base(to) == "gh-optivem-b.yaml" {
			return errors.New("locked")
		}
		written++
		return os.Rename(from, to)
	}
	res, err := MigrateDir(dir)
	if err == nil || !strings.Contains(err.Error(), "gh-optivem-b.yaml") {
		t.Fatalf("err = %v, want it to name gh-optivem-b.yaml", err)
	}
	if len(res.Updated) != 0 || len(res.Removed) != 0 {
		t.Errorf("result = %+v, want nothing changed", res)
	}
	for name, body := range files {
		if got := readSpecTestFile(t, dir, name); got != body {
			t.Errorf("%s changed:\n%s", name, got)
		}
	}
	if written != 1 {
		t.Fatalf("%d configs were written before the failure, want 1, or the restore is not exercised", written)
	}
	fileset.Rename = os.Rename
	if res, err := MigrateDir(dir); err != nil || len(res.Updated) != 2 || len(res.Removed) != 2 {
		t.Errorf("second run: result = %+v, %v", res, err)
	}
}

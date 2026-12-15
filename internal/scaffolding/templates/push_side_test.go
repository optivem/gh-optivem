package templates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The scaffolded push side workflow (optivem/gh-optivem#292, #397) is valid
// YAML, runs on pushes to the default branch with the full history, and reads
// its paths through `gh optivem push check-side` (from gh-optivem.yaml)
// instead of hard-coding them.
func TestWritePushSideWorkflow(t *testing.T) {
	dir := t.TempDir()
	if err := WritePushSideWorkflow(dir); err != nil {
		t.Fatalf("WritePushSideWorkflow: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", PushSideWorkflowFile))
	if err != nil {
		t.Fatal(err)
	}
	var wf map[string]any
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("workflow is not valid YAML: %v", err)
	}
	body := string(data)
	for _, want := range []string{"push:", "github.event.repository.default_branch", "!github.event.deleted", "fetch-depth: 0",
		"gh optivem push check-side --before \"$BEFORE_SHA\" --after \"$AFTER_SHA\"", "${{ github.event.before }}", "${{ github.event.after }}"} {
		if !strings.Contains(body, want) {
			t.Errorf("workflow lacks %q", want)
		}
	}
	for _, gone := range []string{"pull_request", "labeled", "pr check-side"} {
		if strings.Contains(body, gone) {
			t.Errorf("workflow still has the PR trigger %q", gone)
		}
	}
	for _, hardCoded := range []string{"system-test/", "acceptance/", "src/", "branches:"} {
		if strings.Contains(body, hardCoded) {
			t.Errorf("workflow hard-codes %q; paths come from gh-optivem.yaml and trunk from the repo's default branch", hardCoded)
		}
	}
}

// A repo scaffolded before optivem/gh-optivem#397 moves from pr-side.yml to
// push-side.yml (optivem/gh-optivem#402); run again, nothing changes; an
// already migrated repo is left alone; a locally edited push-side.yml is never
// overwritten.
func TestMigratePushSideWorkflow(t *testing.T) {
	wf := func(dir string) string { return filepath.Join(dir, ".github", "workflows") }
	writeOld := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.MkdirAll(wf(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wf(dir), LegacyPRSideWorkflowFile), []byte("run: gh optivem pr check-side\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	t.Run("old file", func(t *testing.T) {
		dir := t.TempDir()
		writeOld(t, dir)
		if has, err := HasLegacyPRSideWorkflow(dir); err != nil || !has {
			t.Fatalf("HasLegacyPRSideWorkflow = %v, %v; want true", has, err)
		}
		res, err := MigratePushSideWorkflow(dir)
		if err != nil || !res.Wrote || !res.Removed {
			t.Fatalf("migrate = %+v, %v; want wrote and removed", res, err)
		}
		if exists(filepath.Join(wf(dir), LegacyPRSideWorkflowFile)) || !exists(filepath.Join(wf(dir), PushSideWorkflowFile)) {
			t.Error("want pr-side.yml gone and push-side.yml written")
		}
		res, err = MigratePushSideWorkflow(dir)
		if err != nil || res.Wrote || res.Removed {
			t.Errorf("second run = %+v, %v; want nothing changed", res, err)
		}
	})

	t.Run("already migrated", func(t *testing.T) {
		dir := t.TempDir()
		if err := WritePushSideWorkflow(dir); err != nil {
			t.Fatal(err)
		}
		// A CRLF checkout of the template is the template, not an edit.
		p := filepath.Join(wf(dir), PushSideWorkflowFile)
		data, _ := os.ReadFile(p)
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(data), "\n", "\r\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		writeOld(t, dir)
		res, err := MigratePushSideWorkflow(dir)
		if err != nil || res.Wrote || !res.Removed {
			t.Fatalf("migrate with the template in place = %+v, %v; want only pr-side.yml removed", res, err)
		}
		if has, err := HasLegacyPRSideWorkflow(dir); err != nil || has {
			t.Errorf("HasLegacyPRSideWorkflow after = %v, %v", has, err)
		}
		res, err = MigratePushSideWorkflow(dir)
		if err != nil || res.Wrote || res.Removed {
			t.Errorf("migrated repo = %+v, %v; want nothing changed", res, err)
		}
	})

	t.Run("edited push-side.yml", func(t *testing.T) {
		dir := t.TempDir()
		writeOld(t, dir)
		p := filepath.Join(wf(dir), PushSideWorkflowFile)
		if err := os.WriteFile(p, []byte("# mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := MigratePushSideWorkflow(dir)
		if err == nil || !strings.Contains(err.Error(), "edited locally") {
			t.Fatalf("err = %v, want edited locally", err)
		}
		if got, _ := os.ReadFile(p); string(got) != "# mine\n" || !exists(filepath.Join(wf(dir), LegacyPRSideWorkflowFile)) {
			t.Error("nothing may change when push-side.yml is edited")
		}
		// Once pr-side.yml is gone, the edited file is the repo's own: migrated.
		if err := os.Remove(filepath.Join(wf(dir), LegacyPRSideWorkflowFile)); err != nil {
			t.Fatal(err)
		}
		if res, err := MigratePushSideWorkflow(dir); err != nil || res.Wrote || res.Removed {
			t.Errorf("edited file, no pr-side.yml = %+v, %v; want nothing changed", res, err)
		}
	})
}

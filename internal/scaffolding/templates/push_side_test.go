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

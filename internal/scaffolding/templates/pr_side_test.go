package templates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The scaffolded PR side workflow (optivem/gh-optivem#292) is valid YAML,
// runs on labelled PRs, and reads its paths through `gh optivem pr
// check-side` (from gh-optivem.yaml) instead of hard-coding them.
func TestWritePRSideWorkflow(t *testing.T) {
	dir := t.TempDir()
	if err := WritePRSideWorkflow(dir); err != nil {
		t.Fatalf("WritePRSideWorkflow: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", PRSideWorkflowFile))
	if err != nil {
		t.Fatal(err)
	}
	var wf map[string]any
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("workflow is not valid YAML: %v", err)
	}
	body := string(data)
	// shell: bash runs with -eo pipefail; the diff goes to a file first so a
	// failed diff fails the step instead of feeding an empty list, and
	// --no-renames checks both paths of a move.
	for _, want := range []string{"pull_request:", "labeled", "gh optivem pr check-side --label", "shell: bash", "git diff --no-renames --name-only", "> \"$RUNNER_TEMP/changed-files.txt\"", "< \"$RUNNER_TEMP/changed-files.txt\""} {
		if !strings.Contains(body, want) {
			t.Errorf("workflow lacks %q", want)
		}
	}
	if strings.Contains(body, "| gh optivem") {
		t.Error("the diff must not be piped into the check: a failed diff would read as an empty, green list")
	}
	for _, hardCoded := range []string{"system-test/", "acceptance/", "pending-tests.txt", "src/"} {
		if strings.Contains(body, hardCoded) {
			t.Errorf("workflow hard-codes the path %q; paths come from gh-optivem.yaml", hardCoded)
		}
	}
}

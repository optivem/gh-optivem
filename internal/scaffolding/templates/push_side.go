package templates

import (
	_ "embed"
	"os"
	"path/filepath"
)

// PushSideWorkflowFile is the workflow `gh optivem init` writes into every
// scaffolded repo (optivem/gh-optivem#292, #397): on each push to trunk it
// fails a story's test-side push that changes files outside the test side
// (use cases aside), and its code-side push that changes a test-side file
// other than by deleting its story's disable annotation lines. It hard-codes
// no path: `gh optivem push check-side` reads them from the repo's
// gh-optivem.yaml.
const PushSideWorkflowFile = "push-side.yml"

//go:embed push-side.yml
var pushSideWorkflow []byte

// WritePushSideWorkflow writes the push side workflow into repoDir's
// .github/workflows, creating the folder when missing.
func WritePushSideWorkflow(repoDir string) error {
	dir := workflowDir(repoDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, PushSideWorkflowFile), pushSideWorkflow, 0o644)
}

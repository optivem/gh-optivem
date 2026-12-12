package templates

import (
	_ "embed"
	"os"
	"path/filepath"
)

// PRSideWorkflowFile is the workflow `gh optivem init` writes into every
// scaffolded repo (optivem/gh-optivem#292): it fails a PR labelled `tests`
// that changes files outside the test side, and a PR labelled `code` that
// changes test-side files other than the pending list. It hard-codes no
// path: `gh optivem pr check-side` reads them from the repo's gh-optivem.yaml.
const PRSideWorkflowFile = "pr-side.yml"

//go:embed pr-side.yml
var prSideWorkflow []byte

// WritePRSideWorkflow writes the PR side workflow into repoDir's
// .github/workflows, creating the folder when missing.
func WritePRSideWorkflow(repoDir string) error {
	dir := workflowDir(repoDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, PRSideWorkflowFile), prSideWorkflow, 0o644)
}

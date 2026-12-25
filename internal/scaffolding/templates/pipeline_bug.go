package templates

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
)

// PipelineBugWorkflowFile is the workflow `gh optivem init` writes into every
// scaffolded repo that has a pipeline (optivem/gh-optivem#619): a red pipeline
// files a P0 Bug.
const PipelineBugWorkflowFile = "pipeline-bug.yml"

//go:embed pipeline-bug.yml
var pipelineBugWorkflow []byte

// pipelineBugWatch is the watch list of the embedded workflow, replaced by the
// repo's own.
var pipelineBugWatch = []byte(`workflows: ["CI"]`)

// WritePipelineBugWorkflow writes the pipeline-bug workflow into repoDir,
// watching the pipeline workflows that are there, and returns their names. A
// repo with no pipeline gets no file.
func WritePipelineBugWorkflow(repoDir string) ([]string, error) {
	names, err := pipelines.ToWatch(repoDir)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	// A JSON list is a YAML list, with every name quoted.
	list, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	if bytes.Count(pipelineBugWorkflow, pipelineBugWatch) != 1 {
		return nil, fmt.Errorf("the bundled %s has no watch list %s", PipelineBugWorkflowFile, pipelineBugWatch)
	}
	body := bytes.Replace(pipelineBugWorkflow, pipelineBugWatch, append([]byte("workflows: "), list...), 1)
	return names, os.WriteFile(filepath.Join(workflowDir(repoDir), PipelineBugWorkflowFile), body, 0o644)
}

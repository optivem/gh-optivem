package steps

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
)

// PipelineBugWorkflowPath is where a scaffolded repo has the workflow.
const PipelineBugWorkflowPath = ".github/workflows/" + templates.PipelineBugWorkflowFile

// WritePipelineBugWorkflow gives every scaffolded repo that has a pipeline the
// workflow that files a Bug when that pipeline is red. It runs once the repo's
// workflows have their final names.
func WritePipelineBugWorkflow(cfg *config.Config) {
	log.Info("Writing the pipeline-bug workflow...")
	for _, t := range repoTargets(cfg) {
		names, err := templates.WritePipelineBugWorkflow(t.Dir)
		if err != nil {
			log.Fatalf("Cannot write %s of %s: %v", PipelineBugWorkflowPath, t.FullRepo, err)
		}
		if len(names) == 0 {
			log.Infof("  %s has no pipeline, so no %s", t.FullRepo, templates.PipelineBugWorkflowFile)
			continue
		}
		log.Successf("  %s watches %s", t.FullRepo, strings.Join(names, ", "))
	}
}

// PipelineBugRepos lists the scaffolded repos whose clone has the workflow, for
// the summary.
func PipelineBugRepos(cfg *config.Config) []string {
	var repos []string
	for _, t := range repoTargets(cfg) {
		if t.Dir == "" {
			continue
		}
		_, err := os.Stat(filepath.Join(t.Dir, filepath.FromSlash(PipelineBugWorkflowPath)))
		if err == nil {
			repos = append(repos, t.FullRepo)
		} else if !errors.Is(err, fs.ErrNotExist) {
			log.Warnf("Cannot tell whether %s has %s: %v", t.FullRepo, PipelineBugWorkflowPath, err)
		}
	}
	return repos
}

package steps

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
)

func writeWorkflows(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	EnsureWorkflowDir(dir)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, ".github", "workflows", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	jobs     = "jobs:\n  j:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo\n"
	commitWf = "name: commit-stage\non: push\n" + jobs
	reusable = "name: _deploy\non:\n  workflow_call:\n" + jobs
)

func TestWritePipelineBugWorkflow_SingleRepo(t *testing.T) {
	cfg := &config.Config{FullRepo: "acme/shop", RepoDir: t.TempDir(), RepoStrategy: "monorepo", Arch: "monolith"}
	writeWorkflows(t, cfg.RepoDir, map[string]string{"commit-stage.yml": commitWf, "_deploy.yml": reusable, "qa-stage.yml": "name: \"QA: stage\"\non: workflow_dispatch\n" + jobs})
	WritePipelineBugWorkflow(cfg)
	// A second run must not watch the workflow it wrote.
	WritePipelineBugWorkflow(cfg)

	data, err := os.ReadFile(filepath.Join(cfg.RepoDir, filepath.FromSlash(PipelineBugWorkflowPath)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`workflows: ["commit-stage","QA: stage"]`, "optivem/actions/file-pipeline-bug@v1", "labels: P0"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("workflow lacks %q:\n%s", want, data)
		}
	}
	if state, unwatched := pipelines.Watched(cfg.RepoDir); state != pipelines.WatchOK || len(unwatched) > 0 {
		t.Errorf("watch check: %s, unwatched %v", state, unwatched)
	}
	if got := PipelineBugRepos(cfg); !slices.Equal(got, []string{"acme/shop"}) {
		t.Errorf("repos = %v", got)
	}

	actionlint, err := exec.LookPath("actionlint")
	if err != nil {
		t.Log("actionlint not on PATH; the generated workflow is not linted here")
		return
	}
	if err := os.Mkdir(filepath.Join(cfg.RepoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(actionlint, "-no-color")
	cmd.Dir = cfg.RepoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("actionlint: %v\n%s", err, out)
	}
}

// Each repo watches its own pipelines; one without a pipeline gets no file.
func TestWritePipelineBugWorkflow_SeveralRepos(t *testing.T) {
	cfg := &config.Config{
		FullRepo: "acme/shop", RepoDir: t.TempDir(), RepoStrategy: "multirepo", Arch: "multitier",
		FrontendFullRepo: "acme/shop-frontend", FrontendRepoDir: t.TempDir(),
		BackendFullRepo: "acme/shop-backend", BackendRepoDir: t.TempDir(),
	}
	writeWorkflows(t, cfg.RepoDir, map[string]string{"qa-stage.yml": "name: qa-stage\non: workflow_dispatch\n" + jobs})
	writeWorkflows(t, cfg.BackendRepoDir, map[string]string{"commit-stage.yml": commitWf})
	writeWorkflows(t, cfg.FrontendRepoDir, map[string]string{"_deploy.yml": reusable})
	WritePipelineBugWorkflow(cfg)

	for dir, want := range map[string]string{cfg.RepoDir: `workflows: ["qa-stage"]`, cfg.BackendRepoDir: `workflows: ["commit-stage"]`} {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(PipelineBugWorkflowPath)))
		if err != nil || !strings.Contains(string(data), want) {
			t.Errorf("want %s, got %v:\n%s", want, err, data)
		}
	}
	if got := PipelineBugRepos(cfg); !slices.Equal(got, []string{"acme/shop", "acme/shop-backend"}) {
		t.Errorf("repos = %v", got)
	}
}

func TestSeedLabels_PipelineBugLabelsInEveryRepo(t *testing.T) {
	calls := stubWrites(t, nil)
	cfg := &config.Config{FullRepo: "acme/shop", RepoStrategy: "multirepo", Arch: "monolith", SystemFullRepo: "acme/shop-system"}
	SeedLabels(cfg, shell.NewGitHub(cfg.FullRepo))
	all := strings.Join(*calls, "\n")
	for _, want := range []string{"create P0 --repo acme/shop ", "create flaky --repo acme/shop ", "create P0 --repo acme/shop-system ",
		"create flaky --repo acme/shop-system ", "create subtype:system-interface-redesign --repo acme/shop "} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "subtype:system-interface-redesign --repo acme/shop-system") {
		t.Error("subtype labels belong to the main repo only")
	}
}

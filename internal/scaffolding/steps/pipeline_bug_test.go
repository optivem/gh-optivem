package steps

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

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

// stubOwnerType answers the lookup of the kind of account that owns the repos.
func stubOwnerType(t *testing.T, out string, err error) *[]string {
	t.Helper()
	var calls []string
	t.Cleanup(shell.SetRunCaptureFnForTest(func(cmd, _ string) (string, error) {
		calls = append(calls, cmd)
		return out, err
	}))
	return &calls
}

func TestWritePipelineBugWorkflow_SingleRepo(t *testing.T) {
	stubOwnerType(t, "Organization\n", nil)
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
	calls := stubOwnerType(t, "Organization\n", nil)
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
	if want := []string{"gh api users/acme --jq .type"}; !slices.Equal(*calls, want) {
		t.Errorf("calls = %q, want one: %q", *calls, want)
	}
}

// Only an organization's repos have native issue types; setting one elsewhere
// fails the job (optivem/gh-optivem#684).
func TestWritePipelineBugWorkflow_IssueTypePerKindOfOwner(t *testing.T) {
	for kind, want := range map[string]string{"Organization": "Bug", "User": ""} {
		t.Run(kind, func(t *testing.T) {
			stubOwnerType(t, kind+"\n", nil)
			cfg := &config.Config{FullRepo: "acme/shop", RepoDir: t.TempDir(), RepoStrategy: "monorepo", Arch: "monolith"}
			writeWorkflows(t, cfg.RepoDir, map[string]string{"commit-stage.yml": commitWf})
			WritePipelineBugWorkflow(cfg)
			got, ok := pipelineBugInputs(t, cfg.RepoDir)["issue-type"]
			if !ok || got != want {
				t.Errorf("issue-type = %q (set: %t), want %q", got, ok, want)
			}
		})
	}
}

func TestWritePipelineBugWorkflow_UnreadableOwnerStops(t *testing.T) {
	for _, c := range []struct {
		name, out string
		err       error
	}{
		{"call fails", "", errors.New("gh: Forbidden (HTTP 403)")},
		{"no kind", "\n", nil},
		{"unknown kind", "Bot\n", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubOwnerType(t, c.out, c.err)
			cfg := &config.Config{FullRepo: "acme/shop", RepoDir: t.TempDir(), RepoStrategy: "monorepo", Arch: "monolith"}
			writeWorkflows(t, cfg.RepoDir, map[string]string{"commit-stage.yml": commitWf})
			msg := fatal(t, func() { WritePipelineBugWorkflow(cfg) })
			if !strings.Contains(msg, "acme is an organization or a personal account") || !strings.Contains(msg, "gh api users/acme") {
				t.Errorf("message = %q", msg)
			}
			if c.err != nil && !strings.Contains(msg, "HTTP 403") {
				t.Errorf("message lacks the cause: %q", msg)
			}
			if _, err := os.Stat(filepath.Join(cfg.RepoDir, filepath.FromSlash(PipelineBugWorkflowPath))); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("workflow written anyway: %v", err)
			}
		})
	}
}

// pipelineBugInputs reads what the workflow in repoDir passes to the action.
func pipelineBugInputs(t *testing.T, repoDir string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(PipelineBugWorkflowPath)))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string
				With map[string]string
			}
		}
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	for _, s := range wf.Jobs["file"].Steps {
		if strings.HasPrefix(s.Uses, "optivem/actions/file-pipeline-bug@") {
			return s.With
		}
	}
	t.Fatalf("no file-pipeline-bug step in:\n%s", data)
	return nil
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

// The action reports only the default branch unless it gets the branch or tag
// of the run, which the scope step has let through (optivem/gh-optivem#685).
func TestPipelineBugWorkflow_ReportsAPushedTag(t *testing.T) {
	stubOwnerType(t, "Organization\n", nil)
	cfg := &config.Config{FullRepo: "acme/shop", RepoDir: t.TempDir(), RepoStrategy: "monorepo", Arch: "monolith"}
	writeWorkflows(t, cfg.RepoDir, map[string]string{"commit-stage.yml": commitWf})
	WritePipelineBugWorkflow(cfg)
	for name, dir := range map[string]string{"scaffolded": cfg.RepoDir, "this repo's own": filepath.Join("..", "..", "..")} {
		if got, want := pipelineBugInputs(t, dir)["branches"], "${{ github.event.workflow_run.head_branch }}"; got != want {
			t.Errorf("%s: branches = %q, want %q", name, got, want)
		}
	}
}

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestCloudCmd_Subcommands(t *testing.T) {
	cmd := newCloudCmd()
	if sub, _, err := cmd.Find([]string{"settings"}); err != nil || sub.Name() != "settings" || sub.Flags().Lookup("env") == nil {
		t.Errorf("cloud settings not registered with --env: %v", err)
	}
	for _, name := range []string{"setup", "teardown", "domains", "view-all", "teardown-all"} {
		sub, _, err := cmd.Find([]string{name})
		if err != nil || sub.Name() != name {
			t.Errorf("cloud %s not registered: %v", name, err)
			continue
		}
		if !sub.DisableFlagParsing {
			t.Errorf("cloud %s parses flags; script args such as --yes must reach the script", name)
		}
	}
	root := newRootCmd()
	if c, _, err := root.Find([]string{"cloud", "setup"}); err != nil || c.Name() != "setup" {
		t.Errorf("root does not route cloud setup: %v", err)
	}
}

func TestCloudFlavorOf(t *testing.T) {
	multi := &projectconfig.Config{System: projectconfig.System{Architecture: "multitier", Lang: "java",
		Backend: projectconfig.TierSpec{Lang: "dotnet"}}}
	if arch, lang := cloudFlavorOf(multi); arch != "multitier" || lang != "dotnet" {
		t.Errorf("multitier: %s %s", arch, lang)
	}
	mono := &projectconfig.Config{System: projectconfig.System{Architecture: "monolith", Lang: "typescript"}}
	if arch, lang := cloudFlavorOf(mono); arch != "monolith" || lang != "typescript" {
		t.Errorf("monolith: %s %s", arch, lang)
	}
}

func TestCloudRepoFlavor_NoConfig(t *testing.T) {
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	t.Setenv(projectconfig.EnvVar, "")

	t.Run("explicit and missing", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "gh-optivem.yaml")
		for name, set := range map[string]func(){
			"flag": func() { projectConfigPath = missing },
			"env":  func() { projectConfigPath = ""; t.Setenv(projectconfig.EnvVar, missing) },
		} {
			set()
			if _, _, err := cloudRepoFlavor(t.TempDir()); err == nil || !strings.Contains(err.Error(), missing) {
				t.Errorf("%s: want an error naming %s, got %v", name, missing, err)
			}
		}
	})

	t.Run("not explicit and missing", func(t *testing.T) {
		projectConfigPath = ""
		arch, lang, err := cloudRepoFlavor(t.TempDir())
		if err != nil || arch != "" || lang != "" {
			t.Errorf("want no flavor and no error, got %q %q %v", arch, lang, err)
		}
	})

	t.Run("unreadable", func(t *testing.T) {
		// A directory where the file should be cannot be read.
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, projectconfig.Path), 0o755); err != nil {
			t.Fatal(err)
		}
		projectConfigPath = ""
		if _, _, err := cloudRepoFlavor(dir); err == nil || !strings.Contains(err.Error(), projectconfig.Path) {
			t.Errorf("want an error naming the path, got %v", err)
		}
		// A path the file system rejects fails the check itself.
		projectConfigPath = "gh-optivem\x00.yaml"
		if _, _, err := cloudRepoFlavor(dir); err == nil {
			t.Error("a path that cannot be checked is an error")
		}
	})

	t.Run("broken", func(t *testing.T) {
		broken := filepath.Join(t.TempDir(), "gh-optivem.yaml")
		if err := os.WriteFile(broken, []byte("system: [\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		projectConfigPath = broken
		if _, _, err := cloudRepoFlavor(t.TempDir()); err == nil {
			t.Error("broken config: want an error, never a silent run without rewrites")
		}
	})
}

func TestCloudExitCode(t *testing.T) {
	if got := cloudExitCode(nil); got != 0 {
		t.Errorf("nil: %d", got)
	}
	if got := cloudExitCode(errors.New("boom")); got != 1 {
		t.Errorf("start failure: %d", got)
	}
}

func TestRunCloudSettings_WritesStepOutputs(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	repo := t.TempDir()
	ghOut := filepath.Join(t.TempDir(), "github_output")
	if err := os.WriteFile(ghOut, []byte("earlier=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runCloudSettings("qa", repo, &out, ghOut); err != nil {
		t.Fatalf("settings: %v", err)
	}
	if !strings.Contains(out.String(), "memory=1Gi\n") || !strings.Contains(out.String(), "database-provider=neon\n") {
		t.Errorf("printed settings lack the defaults:\n%s", out.String())
	}
	data, err := os.ReadFile(ghOut)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "earlier=1\n"+out.String() {
		t.Errorf("GITHUB_OUTPUT: want the earlier line plus the printed settings, got:\n%s", data)
	}
}

// cloudFixture is a workspace of made-up repos (greeter and shop with a
// cloud.yaml, notes without) and a fake setup script printing where it runs.
func cloudFixture(t *testing.T) (root string, bundle fstest.MapFS) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	t.Setenv(projectconfig.EnvVar, "")

	root = t.TempDir()
	for _, repo := range []string{"greeter", "shop", "notes"} {
		if err := os.MkdirAll(filepath.Join(root, repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if repo == "notes" {
			continue
		}
		if err := os.WriteFile(filepath.Join(root, repo, "cloud.yaml"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := `{"folders":[{"path":"greeter"},{"path":"shop"},{"path":"notes"}]}`
	if err := os.WriteFile(filepath.Join(root, "made-up.code-workspace"), []byte(ws), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(workspace.EnvVar, root)
	script := "echo \"ran in $(basename \"$PWD\") on $(basename \"$CLOUD_REPO_ROOT\") args: $*\"\n"
	return root, fstest.MapFS{"setup-gcp.sh": {Data: []byte(script)}, "view-everything.sh": {Data: []byte(script)}}
}

func TestRunCloudScript_SelectedSystem(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "greeter"))

	run := func(args []string, input string, terminal bool) (string, error) {
		var out strings.Builder
		err := runCloudScript("setup", args, cloudRun{bundle: bundle, interactive: terminal,
			stdin: strings.NewReader(input), stdout: &out, stderr: &out})
		return out.String(), err
	}

	out, err := run(nil, "2\n", true)
	if err != nil || !strings.Contains(out, "System: shop (") || !strings.Contains(out, "ran in shop on shop args: \n") {
		t.Errorf("selection: %v\n%s", err, out)
	}
	if strings.Contains(out, "notes") {
		t.Errorf("a repo without cloud.yaml is offered:\n%s", out)
	}
	out, err = run([]string{"--system", "shop", "--yes"}, "", false)
	if err != nil || !strings.Contains(out, "ran in shop on shop args: --yes\n") {
		t.Errorf("flag: %v\n%s", err, out)
	}
	for name, c := range map[string]struct {
		args     []string
		input    string
		terminal bool
		want     string
	}{
		"empty answer":                {input: "\n", terminal: true, want: "no system selected"},
		"unknown system":              {args: []string{"--system", "notes"}, want: "unknown system"},
		"no terminal":                 {input: "1\n", want: "--system"},
		"--yes does not skip the ask": {args: []string{"--yes"}, want: "--system"},
	} {
		out, err := run(c.args, c.input, c.terminal)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(out, "ran in") {
			t.Errorf("%s: want an error with %q and no run, got %v\n%s", name, c.want, err, out)
		}
	}
}

func TestRunCloudScript_AccountWideAsksNothing(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "notes"))
	var out strings.Builder
	err := runCloudScript("view-all", nil, cloudRun{bundle: bundle, stdin: strings.NewReader(""), stdout: &out, stderr: &out})
	if err != nil || !strings.HasPrefix(out.String(), "ran in notes") {
		t.Errorf("view-all: %v\n%s", err, out.String())
	}
}

func TestCloudSystems_NoWorkspace(t *testing.T) {
	t.Setenv(workspace.EnvVar, "")
	repo := filepath.Join(t.TempDir(), "greeter")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	systems, err := cloudSystems()
	if err != nil || len(systems) != 1 || systems[0].Name != "greeter" {
		t.Errorf("want only the current repo, got %v %v", systems, err)
	}
}

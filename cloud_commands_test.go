package main

import (
	"errors"
	"io"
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
			if _, _, err := cloudRepoFlavor(t.TempDir(), false); err == nil || !strings.Contains(err.Error(), missing) {
				t.Errorf("%s: want an error naming %s, got %v", name, missing, err)
			}
		}
	})

	t.Run("not explicit and missing", func(t *testing.T) {
		projectConfigPath = ""
		arch, lang, err := cloudRepoFlavor(t.TempDir(), false)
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
		if _, _, err := cloudRepoFlavor(dir, false); err == nil || !strings.Contains(err.Error(), projectconfig.Path) {
			t.Errorf("want an error naming the path, got %v", err)
		}
		// A path the file system rejects fails the check itself.
		projectConfigPath = "gh-optivem\x00.yaml"
		if _, _, err := cloudRepoFlavor(dir, false); err == nil {
			t.Error("a path that cannot be checked is an error")
		}
	})

	t.Run("broken", func(t *testing.T) {
		broken := filepath.Join(t.TempDir(), "gh-optivem.yaml")
		if err := os.WriteFile(broken, []byte("system: [\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		projectConfigPath = broken
		if _, _, err := cloudRepoFlavor(t.TempDir(), false); err == nil {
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

// The variables the tests clear and set, listed apart from the code under test.
var (
	retargetingVars = []string{"GH_REPO", "REPO", "PROJECT_ID", "MAIN_PROJECT_ID", "SYSTEM", "SYSTEM_NAME", "REGION", "CLOUD_SETTINGS_FILE"}
	gitVars         = []string{"GIT_DIR", "GIT_WORK_TREE"}
)

// systemScripts are the bundled scripts of the commands that work on one system.
var systemScripts = map[string]string{"setup": "setup-gcp.sh", "teardown": "teardown-gcp.sh", "domains": "setup-custom-domains.sh"}

// cloudFixture is a workspace of made-up repos (greeter and shop with a
// cloud.yaml, notes without) and fake scripts printing where they run.
func cloudFixture(t *testing.T) (root string, bundle fstest.MapFS) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	t.Setenv(projectconfig.EnvVar, "")
	for _, name := range append(retargetingVars, gitVars...) {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}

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
	script := "echo \"ran in $(basename \"$PWD\") on $(basename \"$CLOUD_REPO_ROOT\") args: $*\"\n" +
		"echo \"git: ${GIT_DIR-unset} ${GIT_WORK_TREE-unset}\"\n"
	bundle = fstest.MapFS{"view-everything.sh": {Data: []byte(script)}}
	for _, name := range systemScripts {
		bundle[name] = &fstest.MapFile{Data: []byte(script)}
	}
	return root, bundle
}

// runFake runs one cloud command on the fixture's fake scripts.
func runFake(command string, bundle fstest.MapFS, args []string, input string, terminal bool) (string, error) {
	var out strings.Builder
	err := runCloudScript(command, args, cloudRun{bundle: bundle, interactive: terminal,
		stdin: strings.NewReader(input), stdout: &out, stderr: &out})
	return out.String(), err
}

func TestRunCloudScript_SelectedSystem(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "greeter"))

	for command := range systemScripts {
		out, err := runFake(command, bundle, nil, "2\n", true)
		if err != nil || !strings.Contains(out, "System: shop (") || !strings.Contains(out, "ran in shop on shop args: \n") {
			t.Errorf("%s selection: %v\n%s", command, err, out)
		}
		if strings.Contains(out, "notes") {
			t.Errorf("%s: a repo without cloud.yaml is offered:\n%s", command, out)
		}
		out, err = runFake(command, bundle, []string{"--system", "shop", "--yes"}, "", false)
		if err != nil || !strings.Contains(out, "ran in shop on shop args: --yes\n") {
			t.Errorf("%s flag: %v\n%s", command, err, out)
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
			out, err := runFake(command, bundle, c.args, c.input, c.terminal)
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(out, "ran in") {
				t.Errorf("%s, %s: want an error with %q and no run, got %v\n%s", command, name, c.want, err, out)
			}
		}
	}
}

func TestRunCloudScript_EnvironmentCannotRetarget(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "greeter"))

	for command := range systemScripts {
		for _, name := range retargetingVars {
			t.Run(command+" "+name, func(t *testing.T) {
				t.Setenv(name, "greeter-value")
				out, err := runFake(command, bundle, []string{"--system", "shop"}, "", false)
				if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(out, "ran in") {
					t.Errorf("want an error naming %s and no run, got %v\n%s", name, err, out)
				}
			})
		}
		t.Run(command+" git variables", func(t *testing.T) {
			for _, name := range gitVars {
				t.Setenv(name, filepath.Join(root, "greeter", ".git"))
			}
			out, err := runFake(command, bundle, []string{"--system", "shop"}, "", false)
			if err != nil || !strings.Contains(out, "git: unset unset\n") {
				t.Errorf("want the git variables dropped, got %v\n%s", err, out)
			}
		})
	}
}

func TestRunCloudScript_ConfigOfAnotherRepo(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "greeter"))
	other := filepath.Join(root, "greeter", "gh-optivem.yaml")

	for command := range systemScripts {
		for _, config := range []string{other, filepath.Join("..", "greeter", "gh-optivem.yaml")} {
			t.Setenv(projectconfig.EnvVar, config)
			out, err := runFake(command, bundle, []string{"--system", "shop"}, "", false)
			if err == nil || !strings.Contains(err.Error(), "gh-optivem.yaml") || !strings.Contains(err.Error(), filepath.Join(root, "shop")) ||
				!strings.Contains(err.Error(), "outside") || strings.Contains(out, "ran in") {
				t.Errorf("%s, %s: want an error naming the file and the chosen repo, got %v\n%s", command, config, err, out)
			}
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
	systems, err := cloudSystems(io.Discard)
	if err != nil || len(systems) != 1 || systems[0].Name != "greeter" {
		t.Errorf("want only the current repo, got %v %v", systems, err)
	}
}

func TestRunCloudScript_SaysWhyTheCurrentRepoIsNotOffered(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "notes"))
	out, err := runFake("setup", bundle, []string{"--system", "shop"}, "", false)
	if err != nil || !strings.Contains(out, "notes (the current repo) is not offered: it has no cloud.yaml") {
		t.Errorf("want the current repo's absence explained, got %v\n%s", err, out)
	}
}

// SYSTEM_NAME looks like a way to name the system, so its refusal says where
// the name comes from.
func TestRunCloudScript_SystemNameComesFromCloudYaml(t *testing.T) {
	root, bundle := cloudFixture(t)
	t.Chdir(filepath.Join(root, "greeter"))
	t.Setenv("SYSTEM_NAME", "bookshop")

	for command := range systemScripts {
		out, err := runFake(command, bundle, []string{"--system", "shop"}, "", false)
		if err == nil || !strings.Contains(err.Error(), "SYSTEM_NAME") || !strings.Contains(err.Error(), "cloud.yaml") || strings.Contains(out, "ran in") {
			t.Errorf("%s: want an error naming SYSTEM_NAME and cloud.yaml and no run, got %v\n%s", command, err, out)
		}
	}
}

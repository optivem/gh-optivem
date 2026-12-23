// cloud_commands.go wires `gh optivem cloud setup|teardown|domains|view-all|teardown-all|settings`:
// the GCP setup and teardown of the current repo, and the cloud.yaml reader
// the pipelines use, run from the cloud setup files the binary bundles
// (internal/scaffolding/cloudsetup), so a repo carries no copy of them.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/scaffolding/cloudsetup"
)

// newCloudCmd builds the `gh optivem cloud` parent.
func newCloudCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cloud",
		Short: "Set up or tear down a system's Google Cloud (Cloud Run + Neon) environment",
		Long: `Set up or tear down the Google Cloud environment a system's cloud acceptance,
QA and production stages deploy to. Each command runs the GCP setup script
gh-optivem bundles, from a fresh temp dir, in the system's repo: the script
reads the repo's cloud.yaml and local hooks (setup-gcp.local.sh,
teardown-gcp.local.sh) through CLOUD_REPO_ROOT. Terraform state is remote, so
nothing is kept locally.

setup, teardown and domains ask which system to work on every time, with no
default: one of the workspace repos that have a cloud.yaml, or, without a
workspace, the current repo. --system <name> (the repo's folder name) answers
for scripts; without a terminal it is required, and --yes does not skip it.
view-all and teardown-all work on the whole account and ask for no system.

  setup     setup-gcp.sh: create the GCP project, Neon databases and repo variables
  teardown  teardown-gcp.sh: remove what setup created
  domains   setup-custom-domains.sh: map custom domains (multitier)
  view-all  view-everything.sh: list every GCP project and Neon project of the account (read-only)
  teardown-all  teardown-everything.sh: delete every GCP project and Neon project of the account (dry run unless --execute)
  settings  print one environment's cloud.yaml settings (for the pipelines)

Arguments after setup, teardown, domains, view-all and teardown-all go to the script unchanged (e.g. --yes, --env qa),
and the environment is passed on (SYSTEM_NAME, FLAVORS, ACC_DOMAIN, ...).
See docs/cloud-setup.md.`,
	}
	for _, name := range cloudsetup.Commands() {
		cmd.AddCommand(newCloudScriptCmd(name))
	}
	cmd.AddCommand(newCloudSettingsCmd())
	return cmd
}

// newCloudSettingsCmd builds `gh optivem cloud settings`: the repo's
// cloud.yaml read for one environment by the bundled reader setup uses, as
// name=value lines, also appended to $GITHUB_OUTPUT in a workflow step.
func newCloudSettingsCmd() *cobra.Command {
	var env, path string
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "Print one environment's cloud.yaml settings (also as GitHub step outputs)",
		Long: `Read the repo's cloud.yaml for one environment, with the same reader,
defaults and errors as gh optivem cloud setup, and print one name=value line
per setting. In a GitHub Actions step (GITHUB_OUTPUT set) the same lines are
appended to the step's outputs. Without cloud.yaml every setting is its
default. An invalid file exits non-zero with the reason.

Settings: ` + cloudSettingNames() + `.`,
		Example: "  gh optivem cloud settings --env qa\n  gh optivem cloud settings --env acceptance --path checkout",
		Args:    cobra.NoArgs,
		Run: func(c *cobra.Command, _ []string) {
			os.Exit(cloudExitCode(runCloudSettings(env, path, os.Stdout, os.Getenv("GITHUB_OUTPUT"))))
		},
	}
	cmd.Flags().StringVar(&env, "env", "", "environment whose section to read over defaults (acceptance, qa, production, ...); empty: defaults only")
	cmd.Flags().StringVar(&path, "path", ".", "repo root holding cloud.yaml")
	return cmd
}

// cloudSettingNames lists the names cloud settings prints.
func cloudSettingNames() string {
	names := make([]string, 0, len(cloudsetup.SettingKeys))
	for _, k := range cloudsetup.SettingKeys {
		names = append(names, k[0])
	}
	return strings.Join(names, ", ")
}

// runCloudSettings reads the settings of env in the repo at path and writes
// them to out, and to the file githubOutput when it is not "".
func runCloudSettings(env, path string, out io.Writer, githubOutput string) error {
	bundle, ok := cloudsetup.Bundle()
	if !ok {
		return cloudsetup.ErrNotBundled
	}
	settings, err := cloudsetup.Settings(bundle, cloudsetup.SettingsOptions{RepoDir: path, Environment: env, Stderr: os.Stderr})
	if err != nil {
		return err
	}
	var lines strings.Builder
	for _, s := range settings {
		fmt.Fprintf(&lines, "%s=%s\n", s.Key, s.Value)
	}
	if _, err := io.WriteString(out, lines.String()); err != nil {
		return err
	}
	if githubOutput == "" {
		return nil
	}
	f, err := os.OpenFile(githubOutput, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("write the step outputs to GITHUB_OUTPUT: %w", err)
	}
	if _, err := f.WriteString(lines.String()); err != nil {
		f.Close()
		return fmt.Errorf("write the step outputs to GITHUB_OUTPUT: %w", err)
	}
	return f.Close()
}

// cloudSystemCommands are the cloud commands that work on one system, chosen
// on every run. view-all and teardown-all cover the whole account.
var cloudSystemCommands = map[string]bool{"setup": true, "teardown": true, "domains": true}

// newCloudScriptCmd builds one `gh optivem cloud <name>` command. Flag
// parsing is off so every argument but --system reaches the script.
func newCloudScriptCmd(name string) *cobra.Command {
	script, _ := cloudsetup.ScriptFor(name)
	use, short := name+" [script args...]", "Run the bundled "+script+" in the current repo"
	example := fmt.Sprintf("  gh optivem cloud %s\n  gh optivem cloud %s --yes", name, name)
	if cloudSystemCommands[name] {
		use = name + " [--system <name>] [script args...]"
		short = "Run the bundled " + script + " for the system you select"
		example = fmt.Sprintf("  gh optivem cloud %s\n  gh optivem cloud %s --system shop", name, name)
		// Only the setup script takes --yes: teardown-gcp.sh rejects it.
		if name == "setup" {
			example += " --yes"
		}
	}
	cmd := &cobra.Command{
		Use:                use,
		Short:              short,
		DisableFlagParsing: true,
		Example:            example,
		Run: func(c *cobra.Command, args []string) {
			if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
				_ = c.Help()
				return
			}
			bundle, ok := cloudsetup.Bundle()
			if !ok {
				os.Exit(cloudExitCode(cloudsetup.ErrNotBundled))
			}
			fd := os.Stdin.Fd()
			os.Exit(cloudExitCode(runCloudScript(name, args, cloudRun{
				bundle:      bundle,
				interactive: isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd),
				stdin:       os.Stdin,
				stdout:      os.Stdout,
				stderr:      os.Stderr,
			})))
		},
	}
	if cloudSystemCommands[name] {
		// Listed in --help; runCloudScript reads it, as flag parsing is off.
		cmd.Flags().String(strings.TrimPrefix(cloudsetup.SystemFlag, "--"), "", "system (repo folder name) to work on, instead of being asked")
	}
	return cmd
}

// cloudRun is what one cloud script run reads and writes.
type cloudRun struct {
	bundle         fs.FS
	interactive    bool
	stdin          io.Reader
	stdout, stderr io.Writer
}

// runCloudScript runs the bundled script of name, with the rewrites the repo's
// gh-optivem.yaml calls for. setup, teardown and domains run in the repo of the
// selected system, the others in the current directory.
func runCloudScript(name string, args []string, r cloudRun) error {
	var repo string
	var env []string
	if cloudSystemCommands[name] {
		// Checked before the question: these would override its answer.
		var err error
		if env, err = cloudsetup.SystemEnv(os.Environ()); err != nil {
			return err
		}
		system, rest, err := selectCloudSystem(name, args, r)
		if err != nil {
			return err
		}
		repo, args = system.Dir, rest
		fmt.Fprintf(r.stdout, "System: %s (%s)\n", system.Name, system.Dir)
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		repo = cwd
	}
	arch, lang, err := cloudRepoFlavor(repo, cloudSystemCommands[name])
	if err != nil {
		return err
	}
	return cloudsetup.Run(r.bundle, cloudsetup.RunOptions{
		Command:  name,
		RepoDir:  repo,
		Args:     args,
		Env:      env,
		Rewrites: cloudsetup.Rewrites(arch, lang),
		Stdin:    r.stdin,
		Stdout:   r.stdout,
		Stderr:   r.stderr,
	})
}

// selectCloudSystem returns the system the command works on and the arguments
// left for the script.
func selectCloudSystem(name string, args []string, r cloudRun) (cloudsetup.System, []string, error) {
	wanted, rest, err := cloudsetup.SplitSystemFlag(args)
	if err != nil {
		return cloudsetup.System{}, nil, err
	}
	systems, err := cloudSystems(r.stdout)
	if err != nil {
		return cloudsetup.System{}, nil, err
	}
	system, err := cloudsetup.SelectSystem(cloudsetup.SelectOptions{
		Command:     name,
		Systems:     systems,
		Name:        wanted,
		Interactive: r.interactive,
		In:          r.stdin,
		Out:         r.stdout,
	})
	return system, rest, err
}

// cloudSystems returns the systems to choose from: the workspace repos that
// have a cloud.yaml, or the current repo when there is no workspace. It says on
// out when the current repo is a workspace repo left out.
func cloudSystems(out io.Writer) ([]cloudsetup.System, error) {
	scope, err := workspace.Resolve(workspace.FlagAll)
	if errors.Is(err, workspace.ErrNoWorkspaceFile) {
		scope, err = workspace.Resolve("")
		if err != nil {
			return nil, err
		}
		return []cloudsetup.System{cloudsetup.SystemOf(scope.Root)}, nil
	}
	if err != nil {
		return nil, err
	}
	systems, err := cloudsetup.SystemsWithSettings(scope.Folders)
	if err != nil {
		return nil, err
	}
	sayCurrentRepoLeftOut(out, scope.Folders, systems)
	if len(systems) == 0 {
		return nil, fmt.Errorf("no repo of %s has a cloud.yaml: add one to the system's repo (see docs/cloud-setup.md)", scope.SourceFile)
	}
	return systems, nil
}

// sayCurrentRepoLeftOut says why the current folder's repo is not offered when
// it is a workspace repo without a cloud.yaml.
func sayCurrentRepoLeftOut(out io.Writer, folders []string, offered []cloudsetup.System) {
	current, err := workspace.Resolve("")
	if err != nil {
		return // not in a git repo: there is no current repo to miss
	}
	here, err := os.Stat(current.Root)
	if err != nil {
		return
	}
	isHere := func(dir string) bool {
		info, err := os.Stat(dir)
		return err == nil && os.SameFile(here, info)
	}
	if slices.ContainsFunc(offered, func(s cloudsetup.System) bool { return isHere(s.Dir) }) || !slices.ContainsFunc(folders, isHere) {
		return
	}
	fmt.Fprintf(out, "%s (the current repo) is not offered: it has no cloud.yaml.\n", filepath.Base(current.Root))
}

// cloudRepoFlavor returns the architecture and (multitier: backend) language
// of the gh-optivem.yaml of the repo at repo, or "" when there is none (a repo
// of many configs, such as shop, runs the scripts as they are). A relative
// config the user named is read in that repo. A named config that is missing,
// and any config that does not load, is an error, never a silent run without
// rewrites. With ownRepoOnly (a run on one chosen system), a named config
// outside that repo is an error: it describes another system.
func cloudRepoFlavor(repo string, ownRepoOnly bool) (arch, lang string, err error) {
	path, explicit := projectconfig.ResolvePath(projectConfigPath)
	if !explicit {
		path = filepath.Join(repo, projectconfig.Path)
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(repo, path)
	}
	if explicit && ownRepoOnly {
		if rel, err := filepath.Rel(repo, path); err != nil || !filepath.IsLocal(rel) {
			return "", "", fmt.Errorf("the config %s (--config or $%s) is outside %s, the repo of the chosen system, so nothing was run: unset it, or name a config inside that repo", path, projectconfig.EnvVar, repo)
		}
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if !explicit && errors.Is(err, fs.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read %s: %w", path, err)
	}
	arch, lang = cloudFlavorOf(cfg)
	return arch, lang, nil
}

// cloudFlavorOf returns cfg's architecture and the language naming its
// Cloud Run services.
func cloudFlavorOf(cfg *projectconfig.Config) (arch, lang string) {
	arch = cfg.System.Architecture
	if arch == projectconfig.ArchMultitier {
		return arch, cfg.System.Backend.Lang
	}
	return arch, cfg.System.Lang
}

// cloudExitCode is the exit code for a run's error: the script's own exit
// code, else 1 (printed) for a run that could not start.
func cloudExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	fmt.Fprintln(os.Stderr, "cloud:", err)
	return 1
}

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
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/scaffolding/cloudsetup"
)

// newCloudCmd builds the `gh optivem cloud` parent.
func newCloudCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cloud",
		Short: "Set up or tear down the repo's Google Cloud (Cloud Run + Neon) environment",
		Long: `Set up or tear down the Google Cloud environment the repo's cloud acceptance,
QA and production stages deploy to. Each command runs the GCP setup script
gh-optivem bundles, from a fresh temp dir, in the current repo: the script
reads the repo's cloud.yaml and local hooks (setup-gcp.local.sh,
teardown-gcp.local.sh) through CLOUD_REPO_ROOT. Terraform state is remote, so
nothing is kept locally.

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

// newCloudScriptCmd builds one `gh optivem cloud <name>` command. Flag
// parsing is off so every argument reaches the script.
func newCloudScriptCmd(name string) *cobra.Command {
	script, _ := cloudsetup.ScriptFor(name)
	return &cobra.Command{
		Use:                name + " [script args...]",
		Short:              "Run the bundled " + script + " in the current repo",
		DisableFlagParsing: true,
		Example:            fmt.Sprintf("  gh optivem cloud %s\n  SYSTEM_NAME=bookshop gh optivem cloud %s --yes", name, name),
		Run: func(c *cobra.Command, args []string) {
			if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
				_ = c.Help()
				return
			}
			os.Exit(cloudExitCode(runCloudScript(name, args)))
		},
	}
}

// runCloudScript runs the bundled script of name in the current directory,
// with the rewrites the repo's gh-optivem.yaml calls for.
func runCloudScript(name string, args []string) error {
	bundle, ok := cloudsetup.Bundle()
	if !ok {
		return cloudsetup.ErrNotBundled
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	arch, lang, err := cloudRepoFlavor()
	if err != nil {
		return err
	}
	return cloudsetup.Run(bundle, cloudsetup.RunOptions{
		Command:  name,
		RepoDir:  cwd,
		Args:     args,
		Rewrites: cloudsetup.Rewrites(arch, lang),
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
	})
}

// cloudRepoFlavor returns the architecture and (multitier: backend) language
// of the repo's gh-optivem.yaml, or "" when there is none (a repo of many
// configs, such as shop, runs the scripts as they are). A config the user
// named that is missing, and any config that does not load, is an error,
// never a silent run without rewrites.
func cloudRepoFlavor() (arch, lang string, err error) {
	path, explicit := projectconfig.ResolvePath(projectConfigPath)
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

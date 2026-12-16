// hooks_precommit.go holds the pre-commit hook that `gh optivem hooks install
// --pre-commit` writes, and the hidden `gh optivem hooks pre-commit` command
// the hook runs. The command maps the staged paths to the projects declared in
// every gh-optivem.yaml / gh-optivem-*.yaml of the repo and runs each affected
// project's compile and lint commands (internal/hooks); a failure exits non-zero, which makes git refuse the commit.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/build/compiler"
	"github.com/optivem/gh-optivem/internal/hooks"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// preCommitMarker identifies a pre-commit hook installed by this command, so a
// re-run can overwrite it in place; any other existing hook is left alone.
const preCommitMarker = "# gh-optivem-pre-commit v1"

// preCommitHook is the script written to .git/hooks/pre-commit. git runs it
// from the top of the work tree; its exit code is the command's, so a failing
// project blocks the commit.
const preCommitHook = `#!/bin/sh
` + preCommitMarker + `
# Compiles and lints each staged project declared in the gh-optivem*.yaml configs; a failure blocks the commit.
# Installed by ` + "`gh optivem hooks install --pre-commit`" + `; re-run that command to update.

exec gh optivem hooks pre-commit
`

func newHooksPreCommitCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "pre-commit",
		Short:  "Run the pre-commit check: compile and lint the staged projects of every gh-optivem*.yaml (run by the installed hook)",
		Hidden: true,
		Args:   cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runHooksPreCommit())
		},
	}
}

func runHooksPreCommit() error {
	configs, err := preCommitConfigs(".", projectConfigPath)
	if err != nil {
		return err
	}
	var failed []string
	for _, path := range configs {
		if err := runPreCommitForConfig(path); err != nil {
			fmt.Fprintf(os.Stderr, "gh-optivem pre-commit: %s: %v\n", filepath.Base(path), err)
			failed = append(failed, filepath.Base(path))
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("pre-commit: check failed for %s; commit blocked", strings.Join(failed, ", "))
	}
	return nil
}

func runPreCommitForConfig(path string) error {
	cfg, err := configcheck.LoadFromPathAnySchemaVersion(path)
	if err != nil {
		return err
	}
	configDir := filepath.Dir(path)
	staged, err := stagedPaths(configDir)
	if err != nil {
		return err
	}
	return preCommitCheck(cfg, configDir, staged, checkProject)
}

// preCommitConfigs lists the configs the hook checks: the one named with
// --config (or $GH_OPTIVEM_CONFIG) when given, else every gh-optivem.yaml and
// gh-optivem-*.yaml in dir (the legacy variants too: they name their own
// system-test project). None is an error.
func preCommitConfigs(dir, named string) ([]string, error) {
	if named != "" {
		path, _ := projectconfig.ResolvePath(named)
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("pre-commit: no config at %s: %w", path, err)
		}
		return []string{path}, nil
	}
	var out []string
	if def := filepath.Join(dir, projectconfig.Path); fileExists(def) {
		out = append(out, def)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, allConfigsGlob))
	sort.Strings(matches)
	out = append(out, matches...)
	if len(out) == 0 {
		return nil, fmt.Errorf("pre-commit: no %s or %s in %s (run `gh optivem config init` first)", projectconfig.Path, allConfigsGlob, dir)
	}
	return out, nil
}

// stagedPaths lists the staged paths (added, changed, renamed or deleted)
// relative to dir; paths outside dir are left out. The list is read
// NUL-separated (-z) so git never quotes a path with non-ASCII or special
// characters, which would match no project and skip its compile.
func stagedPaths(dir string) ([]string, error) {
	out, err := exec.Command("git", "-C", dir, "diff", "--cached", "--name-only", "--relative", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("pre-commit: list staged files: %w", err)
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// preCommitCheck runs check (compile, then lint) for each project of cfg that owns a staged path.
// configDir is the directory holding gh-optivem.yaml; the project paths and
// the staged paths are relative to it.
func preCommitCheck(cfg *projectconfig.Config, configDir string, staged []string, check func(configDir string, p hooks.Project) error) error {
	affected := hooks.Affected(hooks.Projects(cfg), staged)
	if len(affected) == 0 {
		fmt.Fprintln(os.Stderr, "gh-optivem pre-commit: no staged project; nothing to check")
		return nil
	}
	return hooks.Run(affected, func(p hooks.Project) error {
		return check(configDir, p)
	}, os.Stderr)
}

// checkProject compiles a project, then runs its lint / format check, as the
// repos' own pre-commit scripts do. A language gh optivem has no recipe for
// (system.lang is informational) is skipped.
func checkProject(configDir string, p hooks.Project) error {
	if !compiler.HasRecipe(p.Lang) {
		fmt.Fprintf(os.Stderr, "gh-optivem pre-commit: skipping %s: no recipe for lang %q\n", p.Name, p.Lang)
		return nil
	}
	tier := projectconfig.TierSpec{Path: filepath.FromSlash(p.Path), Lang: p.Lang}
	if err := compiler.Compile(tier, configDir); err != nil {
		return err
	}
	return compiler.Lint(tier, configDir)
}

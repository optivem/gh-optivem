// hooks_precommit.go holds the pre-commit hook that `gh optivem hooks install
// --pre-commit` writes, and the hidden `gh optivem hooks pre-commit` command
// the hook runs. The command maps the staged paths to the projects declared in
// gh-optivem.yaml and runs each affected project's compile command
// (internal/hooks); a failure exits non-zero, which makes git refuse the commit.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
# Compiles each staged project declared in gh-optivem.yaml; a failure blocks the commit.
# Installed by ` + "`gh optivem hooks install --pre-commit`" + `; re-run that command to update.

exec gh optivem hooks pre-commit
`

func newHooksPreCommitCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "pre-commit",
		Short:  "Run the pre-commit check: compile the staged projects from gh-optivem.yaml (run by the installed hook)",
		Hidden: true,
		Args:   cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runHooksPreCommit())
		},
	}
}

func runHooksPreCommit() error {
	path, _ := projectconfig.ResolvePath(projectConfigPath)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("pre-commit: no %s at %s (run `gh optivem config init` first): %w", projectconfig.Path, path, err)
	}
	cfg, err := configcheck.LoadFromPathAnySchemaVersion(path)
	if err != nil {
		return err
	}
	configDir := filepath.Dir(path)
	staged, err := stagedPaths(configDir)
	if err != nil {
		return err
	}
	return preCommitCheck(cfg, configDir, staged, compileProject)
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

// preCommitCheck runs compile for each project of cfg that owns a staged path.
// configDir is the directory holding gh-optivem.yaml; the project paths and
// the staged paths are relative to it.
func preCommitCheck(cfg *projectconfig.Config, configDir string, staged []string, compile func(configDir string, p hooks.Project) error) error {
	affected := hooks.Affected(hooks.Projects(cfg), staged)
	if len(affected) == 0 {
		fmt.Fprintln(os.Stderr, "gh-optivem pre-commit: no staged project; nothing to compile")
		return nil
	}
	return hooks.Run(affected, func(p hooks.Project) error {
		return compile(configDir, p)
	}, os.Stderr)
}

// compileProject runs a project's compile command. A language gh optivem has
// no compile recipe for (system.lang is informational) is skipped.
func compileProject(configDir string, p hooks.Project) error {
	if !compiler.HasRecipe(p.Lang) {
		fmt.Fprintf(os.Stderr, "gh-optivem pre-commit: skipping %s: no compile recipe for lang %q\n", p.Name, p.Lang)
		return nil
	}
	return compiler.Compile(projectconfig.TierSpec{Path: filepath.FromSlash(p.Path), Lang: p.Lang}, configDir)
}

// hooks_commands.go wires the `gh optivem hooks` subtree. `install` drops a
// pre-push hook into the current repo that refuses non-fast-forward pushes to
// `main` (or, with --pre-commit, a pre-commit hook that compiles the staged
// projects from gh-optivem.yaml; see hooks_precommit.go). Belt-and-suspenders for the
// "never force-push main" rule (docs/tbd.md) — the in-tool guard in
// workspace_commands.go covers tool-mediated pushes; the hook covers raw
// `git push --force` invocations the tool never sees.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
)

// prePushMarker identifies a pre-push hook installed by this command, so a
// re-run can safely overwrite the file in place. Any pre-existing hook
// without this marker is left alone — the operator may be hand-managing it.
const prePushMarker = "# gh-optivem-pre-push v1"

// prePushHook is the script written to .git/hooks/pre-push. It reads each
// `<local_ref> <local_sha> <remote_ref> <remote_sha>` line from stdin (git's
// pre-push protocol) and refuses any push to refs/heads/main where the local
// sha does not have the remote sha as an ancestor — i.e. a force-push.
//
// The shebang is /bin/sh for portability (git-for-windows ships bash).
const prePushHook = `#!/bin/sh
` + prePushMarker + `
# Refuses force-push to refs/heads/main. See docs/tbd.md.
# Installed by ` + "`gh optivem hooks install`" + `; re-run that command to update.

zero=$(git hash-object --stdin </dev/null | tr '0-9a-f' '0')

while read local_ref local_sha remote_ref remote_sha; do
    case "$remote_ref" in
        refs/heads/main) ;;
        *) continue ;;
    esac

    if [ "$local_sha" = "$zero" ]; then
        echo "gh-optivem pre-push: refusing to delete refs/heads/main." >&2
        exit 1
    fi

    if [ "$remote_sha" = "$zero" ]; then
        # First push of main — no prior history to rewrite.
        continue
    fi

    if ! git merge-base --is-ancestor "$remote_sha" "$local_sha"; then
        echo "gh-optivem pre-push: refusing non-fast-forward push to refs/heads/main." >&2
        echo "Force-pushing main is forbidden. See docs/tbd.md." >&2
        exit 1
    fi
done

exit 0
`

func newHooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hooks",
		Short: "Install git hooks: no force-push to main (pre-push), compile and lint the staged projects (pre-commit)",
	}
	cmd.AddCommand(newHooksInstallCmd())
	cmd.AddCommand(newHooksPreCommitCmd())
	return cmd
}

func newHooksInstallCmd() *cobra.Command {
	var preCommit bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install a git hook: pre-push (default) or pre-commit (--pre-commit)",
		Long: `Installs a git hook in the current repo.

Default: ` + "`.git/hooks/pre-push`" + `. The hook refuses any push to refs/heads/main
that would rewrite history (force-push or force-with-lease). Defense-in-depth
for the "never force-push main" rule in docs/tbd.md.

--pre-commit: ` + "`.git/hooks/pre-commit`" + `. The hook runs ` + "`gh optivem hooks pre-commit`" + `,
which maps the staged paths to the projects declared in every
gh-optivem.yaml and gh-optivem-*.yaml of the repo (system, backend,
frontend, backend services, system-test, component; no gh-optivem.yaml is
needed) and runs each affected project's compile and lint / format check
(checkstyle, the npm lint script, dotnet format). A failing project blocks
the commit.

Idempotent: re-runs replace a previously installed hook. A pre-existing
hook without this command's marker is left in place and the install fails.`,
		Example: `  gh optivem hooks install               # pre-push hook
  gh optivem hooks install --pre-commit  # pre-commit hook over every gh-optivem*.yaml`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if preCommit {
				exitOnError(runHooksInstallPreCommit())
				return
			}
			exitOnError(runHooksInstall())
		},
	}
	cmd.Flags().BoolVar(&preCommit, "pre-commit", false, "Install the pre-commit hook that compiles and lints the staged projects of every gh-optivem*.yaml")
	return cmd
}

func runHooksInstall() error {
	target, err := installHook("pre-push", prePushMarker, prePushHook)
	if err != nil {
		return err
	}
	fmt.Printf("Installed pre-push hook at %s\n", target)
	fmt.Println("Refuses non-fast-forward pushes to refs/heads/main.")
	return nil
}

func runHooksInstallPreCommit() error {
	target, err := installHook("pre-commit", preCommitMarker, preCommitHook)
	if err != nil {
		return err
	}
	fmt.Printf("Installed pre-commit hook at %s\n", target)
	fmt.Println("Compiles each staged project from gh-optivem.yaml; a failure blocks the commit.")
	return nil
}

// installHook writes body to <hooks dir>/<name>, replacing a hook that carries
// marker and refusing any other existing hook. Returns the written path.
func installHook(name, marker, body string) (string, error) {
	hooksDir, err := gitHooksDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return "", fmt.Errorf("create hooks dir %s: %w", hooksDir, err)
	}

	target := filepath.Join(hooksDir, name)
	if existing, err := os.ReadFile(target); err == nil {
		if !strings.Contains(string(existing), marker) {
			return "", fmt.Errorf("refusing to overwrite existing %s hook at %s.\n       Inspect it and remove it manually if you want gh-optivem to manage this hook.", name, target)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", target, err)
	}

	if err := os.WriteFile(target, []byte(body), 0o700); err != nil {
		return "", fmt.Errorf("write %s: %w", target, err)
	}
	// Belt for non-Windows platforms where WriteFile's perm bits may be masked.
	if runtime.GOOS != "windows" {
		if err := os.Chmod(target, 0o700); err != nil {
			return "", fmt.Errorf("chmod %s: %w", target, err)
		}
	}
	return target, nil
}

// gitHooksDir resolves the absolute path to the current repo's hooks dir via
// `git rev-parse --git-path hooks`. Honours worktrees and the GIT_DIR env
// variable so it works in non-standard repo layouts.
func gitHooksDir() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--git-path", "hooks").Output()
	if err != nil {
		return "", fmt.Errorf("not inside a git repository (git rev-parse failed): %w", err)
	}
	rel := strings.TrimSpace(string(out))
	if rel == "" {
		return "", fmt.Errorf("git rev-parse --git-path hooks returned empty path")
	}
	if filepath.IsAbs(rel) {
		return rel, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(cwd, rel), nil
}

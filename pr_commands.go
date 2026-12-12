// pr_commands.go wires the `gh optivem pr <verb>` subtree. The pr noun
// wraps `gh pr` with TBD-discipline defaults: squash- or rebase-merges only,
// never a merge commit on main. See plans/20260514-2043-tbd-discipline-in-
// workspace-tool.md (Layer 3, item 10) and docs/tbd.md for the linear-trunk
// invariant this enforces.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/spf13/cobra"
)

// prMergeOptions captures the per-invocation flags for `pr merge`. Mirrors
// the upstream `gh pr merge` flag names so muscle memory transfers.
type prMergeOptions struct {
	Squash       bool
	Rebase       bool
	Auto         bool
	DeleteBranch bool
}

// newPrCmd builds the `gh optivem pr` parent. The parent has no Run, so
// invoking it without a subcommand prints help.
func newPrCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pr",
		Short: "TBD-safe wrappers over `gh pr`",
	}
	cmd.AddCommand(newPrMergeCmd())
	cmd.AddCommand(newPrCheckSideCmd())
	return cmd
}

func newPrMergeCmd() *cobra.Command {
	opts := prMergeOptions{}
	cmd := &cobra.Command{
		Use:   "merge [<pr-number>]",
		Short: "Squash- or rebase-merge a PR via `gh pr merge`; never a merge commit",
		Long:  `Wrapper over gh pr merge. Defaults to --squash; --rebase opt-in. The --merge mode is intentionally not exposed because merge commits on main break docs/tbd.md's linear-trunk invariant. Pass any other gh pr merge flags directly to the underlying CLI.`,
		Example: `  gh optivem pr merge
  gh optivem pr merge 123 --rebase
  gh optivem pr merge --squash --delete-branch
  gh optivem pr merge --auto --squash`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runPrMerge(opts, args))
		},
	}
	cmd.Flags().BoolVar(&opts.Squash, "squash", false, "Squash-merge (default when neither --squash nor --rebase is set)")
	cmd.Flags().BoolVar(&opts.Rebase, "rebase", false, "Rebase-merge")
	cmd.Flags().BoolVar(&opts.Auto, "auto", false, "Enable auto-merge once required checks pass (gh pr merge --auto)")
	cmd.Flags().BoolVar(&opts.DeleteBranch, "delete-branch", false, "Delete the branch after merging (gh pr merge --delete-branch)")
	return cmd
}

// buildPrMergeArgs converts prMergeOptions plus any positional PR number into
// the argv slice passed to `gh`. Pure function — no exec, no stdout — so
// pr_commands_test.go can assert on the produced slice without invoking the
// real `gh` CLI. Defaults --squash when neither merge-mode flag is set, and
// rejects --squash + --rebase together (no implicit precedence).
func buildPrMergeArgs(opts prMergeOptions, args []string) ([]string, error) {
	if opts.Squash && opts.Rebase {
		return nil, errors.New("--squash and --rebase are mutually exclusive; pick one")
	}
	if !opts.Squash && !opts.Rebase {
		opts.Squash = true
	}

	ghArgs := []string{"pr", "merge"}
	if opts.Squash {
		ghArgs = append(ghArgs, "--squash")
	}
	if opts.Rebase {
		ghArgs = append(ghArgs, "--rebase")
	}
	if opts.Auto {
		ghArgs = append(ghArgs, "--auto")
	}
	if opts.DeleteBranch {
		ghArgs = append(ghArgs, "--delete-branch")
	}
	ghArgs = append(ghArgs, args...)
	return ghArgs, nil
}

// runPrMerge shells out to `gh pr merge` with the discipline-enforced argv
// from buildPrMergeArgs. stdout/stderr stream through to the operator so gh's
// own prompts, errors, and progress are visible. Auth and repo-state checks
// are left to gh itself.
func runPrMerge(opts prMergeOptions, args []string) error {
	ghArgs, err := buildPrMergeArgs(opts, args)
	if err != nil {
		return err
	}
	cmd := exec.Command("gh", ghArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

// newPrCheckSideCmd builds `gh optivem pr check-side` (optivem/gh-optivem#292),
// the CI check the scaffolded pr-side workflow runs on every PR: a PR
// labelled `tests` changes only the test side, a PR labelled `code` changes
// no test-side file except system-test/pending-tests.txt. The test-side paths
// come from the repo's gh-optivem.yaml; the changed files are read from stdin,
// one per line (e.g. `git diff --name-only base...head`).
func newPrCheckSideCmd() *cobra.Command {
	var label, dir string
	cmd := &cobra.Command{
		Use:     "check-side",
		Short:   "Fail when a `tests` PR changes system files or a `code` PR changes test files",
		Long:    `Reads the PR's changed files from stdin, one per line, and the test-side paths from gh-optivem.yaml (system-test.path, system-test.paths:, the external systems' stub and simulator folders). A PR labelled tests may change only the test side and the use cases folder; a PR labelled code may change no test-side file except system-test/pending-tests.txt. Any other label passes unchecked.`,
		Example: `  git diff --name-only origin/main...HEAD | gh optivem pr check-side --label tests`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runPrCheckSide(os.Stdin, os.Stdout, dir, label))
		},
	}
	cmd.Flags().StringVar(&label, "label", "", "The PR's side label: tests or code (any other value is not checked)")
	cmd.Flags().StringVar(&dir, "dir", ".", "The repo folder holding gh-optivem.yaml")
	return cmd
}

// runPrCheckSide checks the changed files read from in against the side
// label, printing the verdict to out; a violation is an error naming every
// offending file.
func runPrCheckSide(in io.Reader, out io.Writer, dir, label string) error {
	if label != atdd.PRSideTests && label != atdd.PRSideCode {
		fmt.Fprintf(out, "PR side check: label %q is neither %s nor %s; nothing to check.\n", label, atdd.PRSideTests, atdd.PRSideCode)
		return nil
	}
	cfg, err := projectconfig.Load(dir)
	if err != nil {
		return fmt.Errorf("pr check-side: %w", err)
	}
	if cfg == nil {
		return fmt.Errorf("pr check-side: no %s in %s", projectconfig.Path, dir)
	}
	var changed []string
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		if f := strings.TrimSpace(sc.Text()); f != "" {
			changed = append(changed, f)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("pr check-side: read changed files: %w", err)
	}
	bad, err := atdd.PRSideViolations(cfg, label, changed)
	if err != nil {
		return fmt.Errorf("pr check-side: %w", err)
	}
	if len(bad) > 0 {
		rule := "a tests PR changes only the test side (" + strings.Join(atdd.TestSidePaths(cfg), ", ") + ") and the use cases"
		if label == atdd.PRSideCode {
			rule = "a code PR changes no test-side file (" + strings.Join(atdd.TestSidePaths(cfg), ", ") + ") except " + atdd.PendingTestsFile
		}
		return fmt.Errorf("pr check-side: %s; this PR changes:\n  %s", rule, strings.Join(bad, "\n  "))
	}
	fmt.Fprintf(out, "PR side check: the %s PR's %d changed file(s) stay on its side.\n", label, len(changed))
	return nil
}

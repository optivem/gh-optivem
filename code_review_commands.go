// code_review_commands.go wires `gh optivem code-review check`: the
// non-blocking code review after the fact (optivem/gh-optivem#396). The logic
// lives in internal/devworkflow/codereview; this file resolves the current
// repo, the thresholds from gh-optivem.yaml and the production git, GitHub and
// claude sides.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/devworkflow/codereview"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func newCodeReviewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "code-review",
		Short: "Non-blocking code review after the fact: one review ticket per batch of changes",
	}
	cmd.AddCommand(newCodeReviewCheckCmd())
	return cmd
}

func newCodeReviewCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Open a review ticket with an AI first pass when enough changed since the last-code-review tag",
		Long: `Open one code review ticket when enough has changed since the last review.

Nothing waits for the review: the code is already merged. The check reads the
last-code-review tag (on the origin remote) and counts, since the tagged
commit: the stories Done (closed issues of type Story with status Done, closed
since the commit's date), the changed lines (added plus deleted, git diff
--numstat) and the days. When any count reaches its threshold, or there is no
tag yet, and no review ticket is open, it runs the AI first pass (the
code-reviewer agent, headless claude, read-only) and opens one issue labelled
code-review naming the commit range and head, with the first pass: a
test-gaming check (tests weakened or deleted, assertions removed, tests still
disabled, test-only branches in production code, hard-coded expected values)
and the review findings. The person handles the ticket; findings become
refactor or bug tickets.

When the latest review ticket is closed, the next check moves the tag to the
head it recorded and pushes it. While a review ticket is open, the check does
nothing.

Thresholds come from gh-optivem.yaml (any one reached is enough):

  code-review:
    stories: 5   # stories Done (default 5)
    lines: 500   # changed lines (default 500)
    days: 14     # days since the tagged commit (default 14)

A failed git or GitHub read, or a failed AI first pass, fails the command; it
never counts as zero and never files a ticket without its first pass. A CI
checkout needs the history back to the tag (fetch-depth: 0).`,
		Example: `  gh optivem code-review check`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			exitOnError(runCodeReviewCheck(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	}
}

func runCodeReviewCheck(ctx context.Context, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := gitOutput("", gitSubRevParse, "--show-toplevel")
	if err != nil {
		return fmt.Errorf("code-review check: not in a git repo: %w", err)
	}
	cfg, err := projectconfig.Load(root)
	if err != nil {
		return fmt.Errorf("code-review check: %w", err)
	}
	repo := os.Getenv("GITHUB_REPOSITORY")
	if repo == "" {
		repo, err = execOutput(root, "gh", "repo", "view", "--json", "nameWithOwner", "-q", ".nameWithOwner")
		if err != nil {
			return fmt.Errorf("code-review check: resolve the current repo: %w", err)
		}
	}
	checker := codereview.Checker{
		Git:     codereview.ExecGit{Dir: root},
		Tracker: codereview.GitHub{Gh: ghtracker.DefaultRunner(), Repo: repo},
		Reviewer: codereview.ClaudeReviewer{
			Claude: clauderun.NewClaudeRunner(),
			Dir:    root,
			Stdout: errOut,
			Stderr: errOut,
		},
		Thresholds: codeReviewThresholds(cfg),
		Now:        time.Now,
		Out:        out,
	}
	_, err = checker.Check(ctx)
	return err
}

// codeReviewThresholds reads the code-review: block of gh-optivem.yaml; no
// file or no block means the defaults.
func codeReviewThresholds(cfg *projectconfig.Config) codereview.Thresholds {
	var cr projectconfig.CodeReview
	if cfg != nil {
		cr = cfg.CodeReview
	}
	return codereview.Thresholds{Stories: cr.StoriesOrDefault(), Lines: cr.LinesOrDefault(), Days: cr.DaysOrDefault()}
}

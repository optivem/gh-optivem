// tickets_commands.go wires `gh optivem tickets acceptance start|pass|fail`:
// the acceptance pipeline moves the tickets referenced by the run's commits
// through GitHub's native issue statuses (optivem/gh-optivem#194, #274). The logic
// lives in internal/devworkflow/ticketstatus; this file resolves the current
// repo, the commit range and the run URL, then applies the action per ticket.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// acceptanceOptions are the per-invocation inputs of `tickets acceptance`.
type acceptanceOptions struct {
	Action   string // start | pass | fail
	RunURL   string
	Since    string
	Workflow string
}

// acceptanceDeps are the environment lookups, injected so tests need no git
// or network.
type acceptanceDeps struct {
	gh   ghtracker.GhRunner
	repo string // owner/repo of the current repo
	// commitMessages returns the messages of the commits in <since>..HEAD, or
	// of HEAD alone when since is empty.
	commitMessages func(since string) ([]string, error)
	// previousRunSHA returns the head SHA of the workflow's last successful
	// run, or "" when there is none.
	previousRunSHA func(workflow, branch string) (string, error)
	// branch is the current branch (the previous-run lookup is scoped to it).
	branch string
	// commitExists reports whether the commit is in the local clone;
	// shallow reports whether the clone is shallow.
	commitExists func(sha string) bool
	shallow      func() (bool, error)
	out          io.Writer
}

func newTicketsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tickets",
		Short: "Move tickets through the native issue statuses during acceptance",
	}
	cmd.AddCommand(newTicketsAcceptanceCmd())
	return cmd
}

func newTicketsAcceptanceCmd() *cobra.Command {
	opts := &acceptanceOptions{}
	cmd := &cobra.Command{
		Use:   "acceptance <start|pass|fail>",
		Short: "Move the tickets of the run's commits to In Acceptance, Done or back to Ready",
		Long: `Move the tickets referenced by the acceptance run's commits.

Ticket refs (owner/repo#N; a bare #N means the current repo) are read from the
commit messages in --since..HEAD. Without --since the range starts at the head
of the previous successful run of --workflow (default $GITHUB_WORKFLOW); with
no such run, or no workflow known, only HEAD is read.

  start  set open tickets to In Acceptance; a closed ticket is skipped
  pass   set them to Done, comment "Acceptance passed: <run-url>" and close
         the open ones
  fail   reopen the closed ones, set them to Ready and comment
         "Acceptance failed: <run-url>", so they go back into the queue

The status is one of the tracker's statuses, set with its GitHub mapping: the
native issue status plus one status: label (In Acceptance is In progress plus
status:in-acceptance, Ready is Todo plus status:ready, Done is Done with no
label); no settings are read.

A ref whose issue does not exist (e.g. a stray #123456 in a commit message) is
reported as a warning and skipped. Auth failures, 5xx and any other unexpected
answer fail the run. --run-url defaults to the GitHub Actions run URL from the
environment.`,
		Example: `  gh optivem tickets acceptance start
  gh optivem tickets acceptance pass --run-url https://github.com/o/r/actions/runs/123 --since abc1234
  gh optivem tickets acceptance fail --run-url https://github.com/o/r/actions/runs/123`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			opts.Action = args[0]
			exitOnError(runTicketsAcceptance(cmd.Context(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.RunURL, "run-url", "", "URL of the acceptance run, named in the comment (default: from the GitHub Actions environment; required for pass and fail)")
	cmd.Flags().StringVar(&opts.Since, "since", "", "Read commit messages in <sha>..HEAD (default: since the previous successful run of --workflow, else HEAD only)")
	cmd.Flags().StringVar(&opts.Workflow, "workflow", "", "Workflow whose previous successful run bounds the range (default $GITHUB_WORKFLOW)")
	return cmd
}

func runTicketsAcceptance(ctx context.Context, opts *acceptanceOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := gitOutput("", gitSubRevParse, "--show-toplevel")
	if err != nil {
		return fmt.Errorf("tickets acceptance: not in a git repo: %w", err)
	}
	repo := os.Getenv("GITHUB_REPOSITORY")
	if repo == "" {
		out, err := execOutput(root, "gh", "repo", "view", "--json", "nameWithOwner", "-q", ".nameWithOwner")
		if err != nil {
			return fmt.Errorf("tickets acceptance: resolve the current repo: %w", err)
		}
		repo = out
	}
	gh := ghtracker.DefaultRunner()
	deps := &acceptanceDeps{
		gh:   gh,
		repo: repo,
		out:  os.Stdout,
		commitMessages: func(since string) ([]string, error) {
			args := []string{"log", "--format=%B%x00"}
			if since == "" {
				args = append(args, "-1")
			} else {
				args = append(args, since+"..HEAD")
			}
			out, err := gitOutput(root, args...)
			if err != nil {
				return nil, fmt.Errorf("read commit messages (a CI checkout needs enough history, e.g. fetch-depth: 0): %w", err)
			}
			return strings.Split(out, "\x00"), nil
		},
		previousRunSHA: func(workflow, branch string) (string, error) {
			out, err := execOutput(root, "gh", "run", "list", "-R", repo, "--workflow", workflow,
				"--branch", branch, "--status", "success", "--limit", "1", "--json", "headSha,headBranch")
			if err != nil {
				return "", fmt.Errorf("find the previous successful run of %q: %w", workflow, err)
			}
			return pickPreviousSHA([]byte(out), branch)
		},
		commitExists: func(sha string) bool {
			_, err := gitOutput(root, "cat-file", "-e", sha+"^{commit}")
			return err == nil
		},
		shallow: func() (bool, error) {
			out, err := gitOutput(root, gitSubRevParse, "--is-shallow-repository")
			return out == "true", err
		},
	}
	// On pull_request events GITHUB_REF_NAME is "<N>/merge"; the PR's source branch is GITHUB_HEAD_REF.
	deps.branch = os.Getenv("GITHUB_HEAD_REF")
	if deps.branch == "" {
		deps.branch = os.Getenv("GITHUB_REF_NAME")
	}
	if deps.branch == "" {
		deps.branch, err = gitOutput(root, gitSubRevParse, "--abbrev-ref", "HEAD")
		if err != nil {
			return fmt.Errorf("tickets acceptance: resolve the current branch: %w", err)
		}
	}
	o := *opts
	if o.RunURL == "" && os.Getenv("GITHUB_RUN_ID") != "" && os.Getenv("GITHUB_SERVER_URL") != "" {
		o.RunURL = os.Getenv("GITHUB_SERVER_URL") + "/" + repo + "/actions/runs/" + os.Getenv("GITHUB_RUN_ID")
	}
	if o.Workflow == "" {
		o.Workflow = defaultWorkflow(os.Getenv("GITHUB_WORKFLOW_REF"), os.Getenv("GITHUB_WORKFLOW"))
	}
	return acceptanceRun(ctx, deps, o)
}

// defaultWorkflow prefers the workflow file named by $GITHUB_WORKFLOW_REF
// ("owner/repo/.github/workflows/x.yml@refs/heads/main" -> "x.yml"), which is
// unambiguous, over the display name.
func defaultWorkflow(workflowRef, name string) string {
	if i := strings.Index(workflowRef, "@"); i > 0 {
		if p := workflowRef[:i]; strings.Contains(p, ".github/workflows/") {
			return p[strings.LastIndex(p, "/")+1:]
		}
	}
	return name
}

// pickPreviousSHA returns the head SHA of the newest run on the branch from
// `gh run list --json headSha,headBranch` output (newest first), or "".
func pickPreviousSHA(data []byte, branch string) (string, error) {
	var runs []struct {
		HeadSha    string `json:"headSha"`
		HeadBranch string `json:"headBranch"`
	}
	if err := json.Unmarshal(data, &runs); err != nil {
		return "", fmt.Errorf("parse run list: %w", err)
	}
	for _, r := range runs {
		if r.HeadBranch == branch {
			return r.HeadSha, nil
		}
	}
	return "", nil
}

func gitOutput(dir string, args ...string) (string, error) {
	return execOutput(dir, "git", args...)
}

func execOutput(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", err
	}
	// Commit messages are NUL-separated: keep the output verbatim except for
	// the trailing newline.
	return strings.TrimRight(string(out), "\r\n"), nil
}

// acceptanceRun is the testable core of `tickets acceptance`.
func acceptanceRun(ctx context.Context, d *acceptanceDeps, opts acceptanceOptions) error {
	if opts.Action != "start" && opts.Action != "pass" && opts.Action != "fail" {
		return fmt.Errorf("tickets acceptance: action must be start, pass or fail, got %q", opts.Action)
	}
	if opts.Action != "start" && opts.RunURL == "" {
		return fmt.Errorf("tickets acceptance %s: --run-url is required (not in a GitHub Actions run?)", opts.Action)
	}
	since, err := acceptanceSince(d, opts)
	if err != nil {
		return err
	}
	messages, err := d.commitMessages(since)
	if err != nil {
		return err
	}
	refs, err := ticketstatus.ParseRefs(messages, d.repo)
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		fmt.Fprintln(d.out, "No ticket refs in the commit messages: nothing to do.")
		return nil
	}
	for _, ref := range refs {
		if err := applyAcceptanceRef(ctx, d, ref, opts); err != nil {
			return err
		}
	}
	return nil
}

// applyAcceptanceRef applies the acceptance action to one ref. A ref that does
// not exist in this repo is skipped with a warning; in another repo it fails
// the run, since the token may just not see it.
func applyAcceptanceRef(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, opts acceptanceOptions) error {
	err := applyAcceptance(ctx, d, ref, opts)
	if !errors.Is(err, ticketstatus.ErrIssueNotFound) {
		return err
	}
	if !strings.EqualFold(ref.Owner+"/"+ref.Repo, d.repo) {
		return fmt.Errorf("tickets acceptance: %s not found: GitHub answers 404 for a private repo the token cannot see, so this fails the run; give the token access to %s/%s (repo scope, or issues:write)", ref, ref.Owner, ref.Repo)
	}
	fmt.Fprintf(d.out, "warning: %s does not exist, skipped\n", ref)
	return nil
}

// acceptanceSince returns the commit to read messages from: --since, else the
// commit of the previous successful run of the workflow on this branch. Empty
// means read HEAD only.
func acceptanceSince(d *acceptanceDeps, opts acceptanceOptions) (string, error) {
	if opts.Since != "" {
		return opts.Since, nil
	}
	if opts.Workflow == "" {
		fmt.Fprintln(d.out, "No --since and no workflow known: reading HEAD only.")
		return "", nil
	}
	if d.branch == "" || d.branch == "HEAD" {
		return "", errors.New("tickets acceptance: no current branch (detached HEAD): pass --since")
	}
	since, err := d.previousRunSHA(opts.Workflow, d.branch)
	if err != nil {
		return "", err
	}
	if since == "" {
		fmt.Fprintf(d.out, "No previous successful run of %q: reading HEAD only.\n", opts.Workflow)
		return "", nil
	}
	if !d.commitExists(since) {
		return "", fmt.Errorf("tickets acceptance: the previous run's commit %s is not in this clone (%s), or pass --since", since, missingHistoryHint(d))
	}
	return since, nil
}

// missingHistoryHint says how to fetch the history a missing commit needs.
func missingHistoryHint(d *acceptanceDeps) string {
	sh, err := d.shallow()
	if err != nil {
		return fmt.Sprintf("fetch the missing history (could not tell whether the checkout is shallow: %v)", err)
	}
	if sh {
		return "the checkout is shallow: use fetch-depth: 0"
	}
	return "fetch the missing history"
}

func applyAcceptance(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, opts acceptanceOptions) error {
	iss, err := ticketstatus.GetIssue(ctx, d.gh, ref)
	if err != nil {
		return err
	}
	if iss.PullRequest {
		fmt.Fprintf(d.out, "warning: %s is a pull request, not an issue, skipped\n", ref)
		return nil
	}
	var status string
	switch opts.Action {
	case "start":
		if iss.Closed {
			fmt.Fprintf(d.out, "%s is closed, skipped\n", ref)
			return nil
		}
		status = ticketstatus.StatusInAcceptance
		if err := ticketstatus.SetStatus(ctx, d.gh, ref, status); err != nil {
			return err
		}
	case "pass":
		status = ticketstatus.StatusDone
		if err := ticketstatus.SetStatus(ctx, d.gh, ref, status); err != nil {
			return err
		}
		if err := ticketstatus.Comment(ctx, d.gh, ref, "Acceptance passed: "+opts.RunURL); err != nil {
			return err
		}
		if !iss.Closed {
			if err := ticketstatus.Close(ctx, d.gh, ref); err != nil {
				return err
			}
		}
	case "fail":
		if iss.Closed {
			if err := ticketstatus.Reopen(ctx, d.gh, ref); err != nil {
				return err
			}
		}
		status = ticketstatus.StatusReady
		if err := ticketstatus.SetStatus(ctx, d.gh, ref, status); err != nil {
			return err
		}
		if err := ticketstatus.Comment(ctx, d.gh, ref, "Acceptance failed: "+opts.RunURL); err != nil {
			return err
		}
	}
	fmt.Fprintf(d.out, "%s -> %s\n", ref, status)
	return nil
}

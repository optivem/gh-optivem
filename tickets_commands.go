// tickets_commands.go wires `gh optivem tickets acceptance start|pass|fail`:
// the acceptance pipeline moves the tickets referenced by the run's commits
// through the tracker statuses (optivem/gh-optivem#194, #274). Stories move in
// batches (optivem/gh-optivem#394): Development Done -> In Acceptance -> Done,
// and a failed run sends back only the tickets whose recorded tests failed
// (optivem/gh-optivem#535).
// The logic lives in internal/devworkflow/ticketstatus; this file resolves the
// current repo, the commit range and the run URL, then applies the action.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// acceptanceOptions are the per-invocation inputs of `tickets acceptance`.
type acceptanceOptions struct {
	Action   string // start | pass | fail
	RunURL   string
	Since    string
	Workflow string
	Results  string // fail: the directory of the run's JUnit XML reports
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
		Short: "List tickets and move them through the native issue statuses",
	}
	cmd.AddCommand(newTicketsAcceptanceCmd(), newTicketsListCmd(), newTicketsStatusCmd(), newTicketsMoveCmd(), newTicketsEpicsCmd(),
		newTicketsLinkCmd(), newTicketsUnlinkCmd(), newTicketsLinksCmd())
	return cmd
}

func newTicketsAcceptanceCmd() *cobra.Command {
	opts := &acceptanceOptions{}
	cmd := &cobra.Command{
		Use:   "acceptance <start|pass|fail>",
		Short: "Move the run's tickets to In Acceptance, Done or back after a failed run",
		Long: `Move the tickets of the acceptance run: the ones referenced by its commits,
plus every open story of the current repo still In Acceptance (a story is Done
only when a whole run passes, so it stays in the range of the next run).

Ticket refs (owner/repo#N; a bare #N means the current repo) are read from the
commit messages in --since..HEAD. Without --since the range starts at the head
of the previous successful run of --workflow (default $GITHUB_WORKFLOW); with
no such run, or no workflow known, only HEAD is read.

A story (a ticket with a status: label):

  start  Development Done -> In Acceptance; a story in any other status is
         skipped
  pass   In Acceptance -> Done, comment "Acceptance passed: <run-url>", close
  fail   read the JUnit XML reports under --results; a story one of whose
         recorded tests (its "Story tests" comment) failed goes back to Code
         In Progress with a comment naming the tests and the run, and gets
         the human label when it is sent back a second time; every other
         story stays In Acceptance.

A ticket with no story status: start sets an open one to In Acceptance (a
closed one is skipped), pass sets it to Done, comments and closes it. fail
reopens it, sets it to Ready and comments "Acceptance failed" only when one of
its own recorded tests (its "Story tests" comment) failed; a ticket whose
tests passed, that has none, or that an earlier successful run verified is left
alone, with a line saying why.

A failing test that no ticket in the run owns is a regression: one Bug
"Regression: <tests>" (labels regression and P0, status Ready) is filed. It
names each test with the story that recorded it, and every user story that
entered the run, read from the stories' status, never from commits. It is
filed before any ticket moves; when the stories can't be read, the command
stops with an error naming the run and files nothing.

A testcase matches a recorded test name when the name equals it, or equals it
once its parameters ("(...)", "[n]"), its class prefix ("Ns.Class.") or its
Playwright describe prefix ("Describe › ") are dropped.

The status is one of the tracker's statuses, set with its GitHub mapping: the
native issue status plus one status: label; no settings are read.

fail with no --results, results that cannot be read, or reports with no
failing test stops with an error naming the directory, before any ticket
moves.

A ref whose issue does not exist (e.g. a stray #123456 in a commit message) is
reported as a warning and skipped. Auth failures, 5xx and any other unexpected
answer fail the run. --run-url defaults to the GitHub Actions run URL from the
environment.`,
		Example: `  gh optivem tickets acceptance start
  gh optivem tickets acceptance pass --run-url https://github.com/o/r/actions/runs/123 --since abc1234
  gh optivem tickets acceptance fail --run-url https://github.com/o/r/actions/runs/123 --results test-results`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			opts.Action = args[0]
			exitOnError(runTicketsAcceptance(cmd.Context(), opts))
		},
	}
	cmd.Flags().StringVar(&opts.RunURL, "run-url", "", "URL of the acceptance run, named in the comment (default: from the GitHub Actions environment; required for pass and fail)")
	cmd.Flags().StringVar(&opts.Since, "since", "", "Read commit messages in <sha>..HEAD (default: since the previous successful run of --workflow, else HEAD only)")
	cmd.Flags().StringVar(&opts.Workflow, "workflow", "", "Workflow whose previous successful run bounds the range (default $GITHUB_WORKFLOW)")
	cmd.Flags().StringVar(&opts.Results, "results", "", "fail: directory of the run's JUnit XML reports, read recursively (required for fail)")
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
	var failed []ticketstatus.FailedTest
	if opts.Action == "fail" {
		var err error
		if failed, err = readFailedTests(d, opts.Results); err != nil {
			return err
		}
	}
	since, err := acceptanceSince(d, opts)
	if err != nil {
		return storiesReadError(opts, err)
	}
	messages, err := d.commitMessages(since)
	if err != nil {
		return storiesReadError(opts, err)
	}
	refs, err := ticketstatus.ParseRefs(messages, d.repo)
	if err != nil {
		return storiesReadError(opts, err)
	}
	refs, err = withOpenInAcceptance(ctx, d, refs)
	if err != nil {
		return storiesReadError(opts, err)
	}
	if len(refs) == 0 && opts.Action != "fail" {
		fmt.Fprintln(d.out, "No ticket refs in the commit messages and no story In Acceptance: nothing to do.")
		return nil
	}
	var stories []acceptanceStory
	for _, ref := range refs {
		if err := applyAcceptanceRef(ctx, d, ref, opts, &stories); err != nil {
			return storiesReadError(opts, err)
		}
	}
	if opts.Action == "fail" {
		return failStories(ctx, d, opts, failed, stories)
	}
	return nil
}

// storiesReadError names the run whose stories fail could not read: it then
// files no regression Bug, never one with an empty or partial list
// (optivem/gh-optivem#559). start and pass keep the error as it is.
func storiesReadError(opts acceptanceOptions, err error) error {
	if opts.Action != "fail" {
		return err
	}
	return fmt.Errorf("tickets acceptance fail: can't read the stories of the run %s, so nothing was filed or moved: %w", opts.RunURL, err)
}

// readFailedTests reads the failing tests of a failed run from its JUnit
// reports. No directory, unreadable reports, or no failing test in them is an
// error naming the directory: a failed run is never blamed on a guess.
func readFailedTests(d *acceptanceDeps, dir string) ([]ticketstatus.FailedTest, error) {
	if dir == "" {
		return nil, errors.New("tickets acceptance fail: --results is required: the directory of the run's JUnit XML reports, to tell whose test failed")
	}
	res, err := ticketstatus.ReadJUnitResults(dir)
	if err != nil {
		return nil, fmt.Errorf("tickets acceptance fail: %w", err)
	}
	for _, f := range res.Skipped {
		fmt.Fprintf(d.out, "%s is not a JUnit report, skipped\n", f)
	}
	if len(res.Failed) == 0 {
		return nil, fmt.Errorf("tickets acceptance fail: the JUnit reports in %s (%d reports, %d tests) have no failing test, so it cannot tell whose test failed; point --results at the failed run's reports", dir, res.Reports, res.Tests)
	}
	return res.Failed, nil
}

// withOpenInAcceptance adds the current repo's open stories In Acceptance to
// refs: a story is Done only when a whole run passes, so one left In
// Acceptance by a failed run is in the next run's range even when its commits
// are older than --since. A failed listing fails the run.
func withOpenInAcceptance(ctx context.Context, d *acceptanceDeps, refs []ticketstatus.Ref) ([]ticketstatus.Ref, error) {
	open, err := ticketstatus.ListOpenInStatus(ctx, d.gh, d.repo, ticketstatus.StatusInAcceptance)
	if err != nil {
		return nil, fmt.Errorf("tickets acceptance: %w", err)
	}
	seen := map[ticketstatus.Ref]bool{}
	for _, r := range refs {
		seen[r] = true
	}
	for _, r := range open {
		if !seen[r] {
			seen[r] = true
			refs = append(refs, r)
			fmt.Fprintf(d.out, "%s is still In Acceptance from an earlier run: in this run's range\n", r)
		}
	}
	return refs, nil
}

// acceptanceStory is a ticket a failed run judges: a story, or a plain ticket
// (no story status).
type acceptanceStory struct {
	ref    ticketstatus.Ref
	closed bool
	plain  bool
	// status is the story's status; fail also collects the stories not In
	// Acceptance, so a re-run of the same run recognises the ones it already
	// sent back (optivem/gh-optivem#400).
	status string
}

// applyAcceptanceRef applies the acceptance action to one ref. A ref that does
// not exist in this repo is skipped with a warning; in another repo it fails
// the run, since the token may just not see it.
func applyAcceptanceRef(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, opts acceptanceOptions, stories *[]acceptanceStory) error {
	err := applyAcceptance(ctx, d, ref, opts, stories)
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

func applyAcceptance(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, opts acceptanceOptions, stories *[]acceptanceStory) error {
	iss, err := ticketstatus.GetIssue(ctx, d.gh, ref)
	if err != nil {
		return err
	}
	if iss.PullRequest {
		fmt.Fprintf(d.out, "warning: %s is a pull request, not an issue, skipped\n", ref)
		return nil
	}
	story, err := ticketstatus.StoryStatus(iss.Labels)
	if err != nil {
		return fmt.Errorf("tickets acceptance: %s: %w", ref, err)
	}
	if story == "" {
		if opts.Action == "fail" {
			*stories = append(*stories, acceptanceStory{ref: ref, closed: iss.Closed, plain: true})
			return nil
		}
		return applyPlainTicket(ctx, d, ref, iss, opts)
	}
	return applyStory(ctx, d, ref, iss, story, opts, stories)
}

// applyStory moves a story by its status: start takes Development Done,
// pass and fail take In Acceptance; a story in any other status (e.g. its
// tests' commit in the range while they are in review) is skipped. fail only
// collects the stories: failStories judges them.
func applyStory(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, iss ticketstatus.Issue, story string, opts acceptanceOptions, stories *[]acceptanceStory) error {
	want := ticketstatus.StatusInAcceptance
	if opts.Action == "start" {
		want = ticketstatus.StatusDevelopmentDone
		if story == ticketstatus.StatusInAcceptance {
			fmt.Fprintf(d.out, "%s is already In Acceptance\n", ref)
			return nil
		}
	}
	if story != want && opts.Action == "fail" {
		*stories = append(*stories, acceptanceStory{ref: ref, closed: iss.Closed, status: story})
		return nil
	}
	if story != want {
		fmt.Fprintf(d.out, "%s is %s, not %s: skipped\n", ref, story, want)
		return nil
	}
	switch opts.Action {
	case "start":
		if iss.Closed {
			fmt.Fprintf(d.out, "%s is closed, skipped\n", ref)
			return nil
		}
		if err := ticketstatus.SetStatus(ctx, d.gh, ref, ticketstatus.StatusInAcceptance); err != nil {
			return err
		}
		fmt.Fprintf(d.out, "%s -> %s\n", ref, ticketstatus.StatusInAcceptance)
	case "pass":
		if err := passTicket(ctx, d, ref, iss, opts); err != nil {
			return err
		}
		fmt.Fprintf(d.out, "%s -> %s\n", ref, ticketstatus.StatusDone)
	case "fail":
		*stories = append(*stories, acceptanceStory{ref: ref, closed: iss.Closed, status: story})
	}
	return nil
}

// passTicket sets the ticket to Done, comments the run and closes it.
func passTicket(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, iss ticketstatus.Issue, opts acceptanceOptions) error {
	if err := ticketstatus.SetStatus(ctx, d.gh, ref, ticketstatus.StatusDone); err != nil {
		return err
	}
	// A closed ticket, or one that already carries a pass verdict, gets no
	// second comment (optivem/gh-optivem#377).
	if !iss.Closed {
		comments, err := ticketstatus.Comments(ctx, d.gh, ref)
		if err != nil {
			return err
		}
		if _, last := ticketstatus.AcceptanceVerdicts(comments); last != ticketstatus.AcceptancePassedPrefix {
			if err := ticketstatus.Comment(ctx, d.gh, ref, ticketstatus.AcceptancePassedPrefix+": "+opts.RunURL); err != nil {
				return err
			}
		}
	}
	if !iss.Closed {
		if err := ticketstatus.Close(ctx, d.gh, ref); err != nil {
			return err
		}
		closeVersion(ctx, d, ref)
	}
	return nil
}

// closeVersion closes the epic of the use case version that the story just
// closed was the last open one of. The story stays closed when that fails, and
// the next run of kickoff or use-case tries it again, so it is a warning.
func closeVersion(ctx context.Context, d *acceptanceDeps, story ticketstatus.Ref) {
	epic, err := ticketstatus.CloseVersionOf(ctx, d.gh, story)
	switch {
	case err != nil:
		fmt.Fprintf(d.out, "warning: %s is closed, but the epic of its use case version could not be checked or closed: %v; the next `gh optivem kickoff` or `gh optivem use-case` tries it again\n", story, err)
	case epic != "":
		fmt.Fprintf(d.out, "%s closed: every story of this use case version is done\n", epic)
	}
}

// applyPlainTicket handles start and pass for a ticket with no story status;
// failStories judges it when the run failed.
func applyPlainTicket(ctx context.Context, d *acceptanceDeps, ref ticketstatus.Ref, iss ticketstatus.Issue, opts acceptanceOptions) error {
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
		if err := passTicket(ctx, d, ref, iss, opts); err != nil {
			return err
		}
	}
	fmt.Fprintf(d.out, "%s -> %s\n", ref, status)
	return nil
}

// failStories judges the tickets of a failed run: each failing test is matched
// against every ticket's recorded tests (its Story tests comment, on class and
// name: ticketstatus.MatchRecorded). A story In Acceptance with a failing test
// goes back to Code In Progress, the others stay In Acceptance. A plain ticket
// with a failing test goes back to Ready, the others are left alone
// (optivem/gh-optivem#535). Failing tests no ticket owns file one regression
// Bug. Every comment is read before any ticket moves, and the Bug is filed
// first: a run that stops in between leaves every story In Acceptance, so its
// re-run still names them all (optivem/gh-optivem#559).
//
// A re-run of the same workflow run (same run URL) changes nothing twice
// (optivem/gh-optivem#400): a story whose comments already record this run's
// failure keeps its failing tests (so they file no regression) but is not
// moved or commented again, and a regression Bug already open for this run is
// not filed again. A story not In Acceptance with no such comment is skipped
// as before.
func failStories(ctx context.Context, d *acceptanceDeps, opts acceptanceOptions, failed []ticketstatus.FailedTest, stories []acceptanceStory) error {
	type judged struct {
		acceptanceStory
		sendBacks int  // earlier failed runs (distinct "Acceptance failed" run URLs)
		recorded  bool // this run's failure is already on the ticket
		hasTests  bool // it has a Story tests comment
		tests     []string
	}
	var all []*judged
	for _, s := range stories {
		comments, err := ticketstatus.Comments(ctx, d.gh, s.ref)
		if err != nil {
			return storiesReadError(opts, err)
		}
		recorded := ticketstatus.AcceptanceFailedFor(comments, opts.RunURL)
		if s.plain {
			// Its tests passing before and failing now is a regression.
			if passed, _ := ticketstatus.AcceptanceVerdicts(comments); passed {
				fmt.Fprintf(d.out, "%s was verified by an earlier successful run: not reopened\n", s.ref)
				continue
			}
		} else if s.status != ticketstatus.StatusInAcceptance && !recorded {
			fmt.Fprintf(d.out, "%s is %s, not %s: skipped\n", s.ref, s.status, ticketstatus.StatusInAcceptance)
			continue
		}
		names, ok := ticketstatus.RecordedTests(comments)
		if !ok && !s.plain {
			fmt.Fprintf(d.out, "warning: %s has no Story tests comment, so no failing test can be its own\n", s.ref)
		}
		j := &judged{acceptanceStory: s, sendBacks: ticketstatus.CountAcceptanceFailed(comments), recorded: recorded, hasTests: ok}
		mine := map[string]bool{}
		for _, n := range names {
			matched, err := ticketstatus.MatchRecorded(failed, n)
			if err != nil {
				return fmt.Errorf("%s: %w", s.ref, err)
			}
			for _, f := range matched {
				mine[f.String()] = true
			}
		}
		for _, f := range failed {
			if mine[f.String()] && !slices.Contains(j.tests, f.String()) {
				j.tests = append(j.tests, f.String())
			}
		}
		all = append(all, j)
	}
	var unmatched []ticketstatus.FailedTest
	for _, f := range failed {
		mine := false
		for _, j := range all {
			if slices.Contains(j.tests, f.String()) {
				mine = true
				break
			}
		}
		if !mine {
			unmatched = append(unmatched, f)
		}
	}
	if len(unmatched) > 0 {
		// Every story In Acceptance, or already sent back by this run.
		var entered []ticketstatus.Ref
		for _, j := range all {
			if !j.plain {
				entered = append(entered, j.ref)
			}
		}
		if err := fileRegression(ctx, d, opts, unmatched, entered); err != nil {
			return err
		}
	}
	for _, j := range all {
		if j.recorded {
			fmt.Fprintf(d.out, "%s already records this run's failure (%s): nothing more to do\n", j.ref, opts.RunURL)
			continue
		}
		if len(j.tests) == 0 {
			switch {
			case !j.plain:
				fmt.Fprintf(d.out, "%s stays In Acceptance: none of its tests failed\n", j.ref)
			case j.hasTests:
				fmt.Fprintf(d.out, "%s left alone: none of its tests failed\n", j.ref)
			default:
				fmt.Fprintf(d.out, "%s left alone: it has no recorded acceptance tests (no Story tests comment)\n", j.ref)
			}
			continue
		}
		send := sendBack
		if j.plain {
			send = reopenPlain
		}
		if err := send(ctx, d, opts, j.ref, j.closed, j.tests, j.sendBacks+1); err != nil {
			return err
		}
	}
	return nil
}

// reopenPlain sends a plain ticket whose tests failed back to Ready, reopened,
// with a comment naming them and the run.
func reopenPlain(ctx context.Context, d *acceptanceDeps, opts acceptanceOptions, ref ticketstatus.Ref, closed bool, tests []string, _ int) error {
	if closed {
		if err := ticketstatus.Reopen(ctx, d.gh, ref); err != nil {
			return err
		}
	}
	if err := ticketstatus.SetStatus(ctx, d.gh, ref, ticketstatus.StatusReady); err != nil {
		return err
	}
	body := fmt.Sprintf("%s: %s\n\nThis ticket's acceptance tests failed:\n\n- `%s`\n", ticketstatus.AcceptanceFailedPrefix, opts.RunURL, strings.Join(tests, "`\n- `"))
	if err := ticketstatus.Comment(ctx, d.gh, ref, body); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "%s -> %s (failed: %s)\n", ref, ticketstatus.StatusReady, strings.Join(tests, ", "))
	return nil
}

// sendBack moves a story whose tests failed back to Code In Progress with a
// comment naming them and the run; the second send-back adds the human label.
func sendBack(ctx context.Context, d *acceptanceDeps, opts acceptanceOptions, ref ticketstatus.Ref, closed bool, tests []string, count int) error {
	if closed {
		if err := ticketstatus.Reopen(ctx, d.gh, ref); err != nil {
			return err
		}
	}
	if err := ticketstatus.SetStatus(ctx, d.gh, ref, ticketstatus.StatusCodeInProgress); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n\nThis story's acceptance tests failed:\n\n", ticketstatus.AcceptanceFailedPrefix, opts.RunURL)
	for _, t := range tests {
		fmt.Fprintf(&b, "- `%s`\n", t)
	}
	fmt.Fprintf(&b, "\nBack to %s (send-back %d).\n", ticketstatus.StatusCodeInProgress, count)
	if err := ticketstatus.Comment(ctx, d.gh, ref, b.String()); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "%s -> %s (failed: %s)\n", ref, ticketstatus.StatusCodeInProgress, strings.Join(tests, ", "))
	if count < 2 {
		return nil
	}
	repo := ref.Owner + "/" + ref.Repo
	if err := ticketstatus.EnsureLabel(ctx, d.gh, repo, humanLabel, "d93f0b", "A person must act"); err != nil {
		return err
	}
	if err := ticketstatus.AddLabel(ctx, d.gh, ref, humanLabel); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "%s sent back %d times: labelled %s\n", ref, count, humanLabel)
	return nil
}

const (
	humanLabel      = "human"
	regressionLabel = tracker.RegressionLabel
	p0Label         = "P0"
)

// fileRegression files one Bug for the failing tests no ticket in the run
// owns. It names each test's own story and the stories that entered the run,
// one of which broke it (optivem/gh-optivem#559).
// A regression Bug already open for this run (a re-run of the same workflow
// run, optivem/gh-optivem#400) is not filed again.
func fileRegression(ctx context.Context, d *acceptanceDeps, opts acceptanceOptions, tests []ticketstatus.FailedTest, entered []ticketstatus.Ref) error {
	if ref, found, err := ticketstatus.OpenRegressionForRun(ctx, d.gh, d.repo, opts.RunURL); err != nil {
		return err
	} else if found {
		fmt.Fprintf(d.out, "%s is already filed for this run (%s): no second regression bug\n", ref, opts.RunURL)
		return nil
	}
	recorded, err := ticketstatus.AllRecordedTests(ctx, d.gh, d.repo)
	if err != nil {
		return storiesReadError(opts, err)
	}
	if err := ticketstatus.EnsureLabel(ctx, d.gh, d.repo, regressionLabel, "b60205", "A test that passed before fails"); err != nil {
		return err
	}
	if err := ticketstatus.EnsureLabel(ctx, d.gh, d.repo, p0Label, "b60205", "Priority 0: fix first"); err != nil {
		return err
	}
	names := make([]string, len(tests))
	for i, t := range tests {
		names[i] = t.String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s failed on tests no ticket in it owns:\n\n", ticketstatus.RegressionRunPrefix, opts.RunURL)
	for i, t := range tests {
		fmt.Fprintf(&b, "- `%s`: %s\n", names[i], testOwners(t, recorded, d.repo))
	}
	b.WriteString("\nEach test is followed by the user story its criterion belongs to. A change in this run broke behaviour that worked before.\n\n")
	b.WriteString(enteredStories(entered))
	ref, err := ticketstatus.CreateIssue(ctx, d.gh, d.repo, ticketstatus.NewIssue{
		Title:  regressionTitle(names),
		Body:   b.String(),
		Type:   "Bug",
		Labels: []string{regressionLabel, p0Label},
	})
	if err != nil {
		return err
	}
	if err := ticketstatus.SetStatus(ctx, d.gh, ref, ticketstatus.StatusReady); err != nil {
		return err
	}
	fmt.Fprintf(d.out, "%s filed: regression in %s -> %s\n", ref, strings.Join(names, ", "), ticketstatus.StatusReady)
	return nil
}

// testOwners names the tickets whose Story tests comment records the failing
// test, or says that none does. One that records only the test's name counts
// only when none records its class too, and is marked as such.
func testOwners(test ticketstatus.FailedTest, recorded []ticketstatus.TicketTests, repo string) string {
	var certain, byName []string
	for _, r := range recorded {
		switch matches, qualified := r.Records(test); {
		case qualified:
			certain = append(certain, r.Ref.String())
		case matches:
			byName = append(byName, r.Ref.String())
		}
	}
	switch {
	case len(certain) > 0:
		return strings.Join(certain, ", ")
	case len(byName) > 0:
		return strings.Join(byName, ", ") + " (matched on the test's name only: its list records no class)"
	}
	return "no Story tests list in " + repo + " names it"
}

// enteredStories lists the stories that entered the run, by ticket number.
func enteredStories(refs []ticketstatus.Ref) string {
	if len(refs) == 0 {
		return "No user story entered this run.\n"
	}
	refs = slices.Clone(refs)
	slices.SortFunc(refs, func(a, b ticketstatus.Ref) int {
		return cmp.Or(cmp.Compare(a.Owner+"/"+a.Repo, b.Owner+"/"+b.Repo), cmp.Compare(a.Number, b.Number))
	})
	var b strings.Builder
	b.WriteString("User stories that entered this run, one of which may be the cause:\n\n")
	for _, r := range refs {
		fmt.Fprintf(&b, "- %s\n", r)
	}
	return b.String()
}

// regressionTitle is "Regression: <tests>", the first three named and the
// rest counted, within GitHub's 256-character title limit.
func regressionTitle(names []string) string {
	shown := names
	if len(shown) > 3 {
		shown = shown[:3]
	}
	t := "Regression: " + strings.Join(shown, ", ")
	if n := len(names) - len(shown); n > 0 {
		t += fmt.Sprintf(" and %d more", n)
	}
	if r := []rune(t); len(r) > 250 {
		t = string(r[:249]) + "…"
	}
	return t
}

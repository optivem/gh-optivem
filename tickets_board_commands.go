// tickets_board_commands.go wires `gh optivem tickets list|status|move|epics`
// (optivem/gh-optivem#546): reading and moving tickets by hand, on GitHub's
// native issue status, over REST. The logic lives in
// internal/devworkflow/ticketstatus.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// ticketsCli is what the hand-use tickets commands need, injected so tests
// need no git or network.
type ticketsCli struct {
	gh ghtracker.GhRunner
	// currentRepo returns owner/name of the current repository.
	currentRepo func() (string, error)
	out, errOut io.Writer
}

func defaultTicketsCli() *ticketsCli {
	return &ticketsCli{gh: ghtracker.DefaultRunner(), currentRepo: originRepo, out: os.Stdout, errOut: os.Stderr}
}

// originRepo resolves the current repository without GraphQL: the
// GITHUB_REPOSITORY of a workflow, else the origin remote.
func originRepo() (string, error) {
	if repo := os.Getenv("GITHUB_REPOSITORY"); repo != "" {
		return repo, nil
	}
	if repo := gitOriginRepo("."); repo != "" {
		return repo, nil
	}
	return "", errors.New("could not resolve the current GitHub repo from the origin remote: pass --repo owner/repo, or write the issue as owner/repo#N")
}

// repo is --repo, else the current repository.
func (c *ticketsCli) repo(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	return c.currentRepo()
}

// ref reads an issue argument; a bare number needs a repository.
func (c *ticketsCli) ref(arg, repoFlag string) (ticketstatus.Ref, error) {
	repo, repoErr := c.repo(repoFlag)
	ref, err := ticketstatus.ParseIssueRef(arg, repo)
	if err != nil && repoErr != nil {
		return ref, fmt.Errorf("%w (%v)", err, repoErr)
	}
	return ref, err
}

func (c *ticketsCli) printJSONLines(n int, row func(int) any) error {
	enc := json.NewEncoder(c.out)
	enc.SetEscapeHTML(false)
	for i := range n {
		if err := enc.Encode(row(i)); err != nil {
			return err
		}
	}
	return nil
}

func (c *ticketsCli) list(ctx context.Context, repoFlag, status string, ignore []string, asJSON bool) error {
	repo, err := c.repo(repoFlag)
	if err != nil {
		return err
	}
	rows, err := ticketstatus.List(ctx, c.gh, repo, status, ignore, func(w string) { fmt.Fprintln(c.errOut, w) })
	if err != nil {
		return err
	}
	if asJSON {
		return c.printJSONLines(len(rows), func(i int) any { return rows[i] })
	}
	for _, r := range rows {
		fmt.Fprintf(c.out, "%s #%d %s\n", r.Ref, r.Number, r.Title)
	}
	return nil
}

func (c *ticketsCli) status(ctx context.Context, repoFlag, issue string) error {
	ref, err := c.ref(issue, repoFlag)
	if err != nil {
		return err
	}
	iss, err := ticketstatus.GetIssue(ctx, c.gh, ref)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, iss.Status)
	return nil
}

func (c *ticketsCli) move(ctx context.Context, repoFlag, issue, status string) error {
	native, err := ticketstatus.NativeStatus(status)
	if err != nil {
		return err
	}
	ref, err := c.ref(issue, repoFlag)
	if err != nil {
		return err
	}
	return ticketstatus.Move(ctx, c.gh, ref, native, func(line string) { fmt.Fprintln(c.out, line) })
}

func (c *ticketsCli) epics(ctx context.Context, repoFlag string, repos, ignore []string, asJSON bool) error {
	if len(repos) == 0 {
		repo, err := c.repo(repoFlag)
		if err != nil {
			return err
		}
		repos = []string{repo}
	}
	rows, err := ticketstatus.Epics(ctx, c.gh, repos, ignore)
	if err != nil {
		return err
	}
	if asJSON {
		return c.printJSONLines(len(rows), func(i int) any { return rows[i] })
	}
	for _, e := range rows {
		progress := "0 / 0, not split yet"
		if e.Ignored > 0 {
			progress = "0 / 0, every sub-issue has an ignored label"
		}
		if e.Total > 0 {
			progress = fmt.Sprintf("%d / %d done | %d ready | %d in progress | %d blocked", e.Closed, e.Total, e.Ready, e.InProgress, e.Blocked)
		}
		if e.InFlight {
			progress += " | in flight"
		}
		fmt.Fprintf(c.out, "%s %s %s | %s\n", e.Ref, e.Priority, e.Title, progress)
	}
	return nil
}

func addRepoFlag(cmd *cobra.Command, repo *string) {
	cmd.Flags().StringVarP(repo, "repo", "R", "", "Repository (owner/repo) instead of the current one")
}

// addIgnoreLabelFlag adds --ignore-label. Each value is one whole label name,
// never a comma-separated list: a label name may hold a comma.
func addIgnoreLabelFlag(cmd *cobra.Command, labels *[]string) {
	cmd.Flags().StringArrayVar(labels, "ignore-label", nil, "Leave out issues with this label, in any case; repeatable, one label each")
}

func newTicketsListCmd() *cobra.Command {
	var repo string
	var ignore []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list <status|intake>",
		Short: "List the open tickets in a status",
		Long: `List the open issues in a status, never pull requests or run tickets, one line
each: <owner/repo#N> #N <title>.

<status> is backlog, ready (= Todo), inProgress, inReview or done, or a native
status name in any case. intake is Backlog plus the issues with no status yet:
what triage may add to the queue.

The order is the priority label (P0 first; none counts as P2), then oldest. The
places that epics' sub-issues take in that order go to the in-flight epic's
sub-issues first: the first open epic issue with a sub-issue In progress or In
review. A sub-issue labelled pending-verification only waits for its reporter
and does not count. If the sub-issues cannot be read, a warning says so and the
plain order is kept.

--ignore-label leaves out the issues with that label before the in-flight epic
is picked: an epic with it is no epic here, and a sub-issue with it (and what is
below it) does not make its epic in flight.

--json prints one JSON object per line with number, title, priority, labels,
assignees, created_at, updated_at, ref, status, workable, open_sub_issues,
parent, epic, in_flight, order, not_before, author_association and outside.
workable: unassigned, not labelled deferred, human, stuck, run, epic,
pending-verification or decision, opened by the repo's own people, and (except for intake) with no open
sub-issue.`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(defaultTicketsCli().list(cmd.Context(), repo, args[0], ignore, asJSON))
		},
	}
	addRepoFlag(cmd, &repo)
	addIgnoreLabelFlag(cmd, &ignore)
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print one JSON object per ticket (JSON Lines)")
	return cmd
}

func newTicketsStatusCmd() *cobra.Command {
	var repo string
	cmd := &cobra.Command{
		Use:   "status <issue>",
		Short: "Print a ticket's native status",
		Long: `Print the issue's native status name, or an empty line when it has none.
<issue> is owner/repo#N, #N, N or an issue URL.`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(defaultTicketsCli().status(cmd.Context(), repo, args[0]))
		},
	}
	addRepoFlag(cmd, &repo)
	return cmd
}

func newTicketsMoveCmd() *cobra.Command {
	var repo string
	cmd := &cobra.Command{
		Use:   "move <issue> <status>",
		Short: "Set a ticket's native status",
		Long: `Set the issue's native status: backlog, ready (= Todo), inProgress, inReview or
done, or a native status name in any case. <issue> is owner/repo#N, #N, N or an
issue URL.

A story (a ticket with a status: label) is refused and nothing changes: its
status is moved by the story flow, which keeps label and native status in step.
No status: label is ever added.

A ticket moved to In progress also moves its open parent from Backlog, Todo or
no status, and so on up the chain; a parent that is a story is left as it is.`,
		Args: cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(defaultTicketsCli().move(cmd.Context(), repo, args[0], args[1]))
		},
	}
	addRepoFlag(cmd, &repo)
	return cmd
}

func newTicketsEpicsCmd() *cobra.Command {
	var repo string
	var ignore []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "epics [<owner/repo>...]",
		Short: "List the open epics with their progress",
		Long: `List the open issues labelled epic of the repositories given (default: the
current one), by priority label, then oldest, across all of them:

  <owner/repo#N> <P> <title> | <closed> / <total> done | <ready> ready | <n> in progress | <n> blocked

ready counts the open sub-issues in Todo with no open blocker, blocked the open
sub-issues with one. The in-flight epic (the first with a sub-issue In progress
or In review) ends its line with "| in flight". A sub-issue labelled
pending-verification only waits for its reporter: it is neither in progress nor
in review, and does not make its epic in flight.

--ignore-label leaves out the epics with that label, and the sub-issues with it
from every count, before the in-flight epic is picked.

--json prints one JSON object per line with ref, number, title, priority,
created_at, total, closed, ready, in_progress, in_review, blocked and
in_flight.`,
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(defaultTicketsCli().epics(cmd.Context(), repo, args, ignore, asJSON))
		},
	}
	addRepoFlag(cmd, &repo)
	addIgnoreLabelFlag(cmd, &ignore)
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print one JSON object per epic (JSON Lines)")
	return cmd
}

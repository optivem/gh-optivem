// tickets_link_commands.go wires `gh optivem tickets link|unlink|links`
// (optivem/gh-optivem#547): native blocked-by and sub-issue links. The logic
// lives in internal/devworkflow/ticketstatus.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// notAttachedExitCode is the exit code for a repository that is not attached
// to the cloud session.
const notAttachedExitCode = 5

func linkExitCode(err error) int {
	var na *ticketstatus.NotAttachedError
	if errors.As(err, &na) {
		return notAttachedExitCode
	}
	return exitCodeFor()
}

func exitOnLinkError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, errorFormat, err)
	runExitHooks()
	os.Exit(linkExitCode(err))
}

type linkFlags struct {
	repo, blockedBy, parent string
}

// setLink adds or removes the one link the flags name.
func (c *ticketsCli) setLink(ctx context.Context, f linkFlags, issue string, remove bool) error {
	if (f.blockedBy == "") == (f.parent == "") {
		return errors.New("pass exactly one of --blocked-by and --parent")
	}
	ref, err := c.ref(issue, f.repo)
	if err != nil {
		return err
	}
	set, other, relation := ticketstatus.SetBlockedBy, f.blockedBy, "blocked by"
	if f.parent != "" {
		set, other, relation = ticketstatus.SetParent, f.parent, "a sub-issue of"
	}
	otherRef, err := c.ref(other, f.repo)
	if err != nil {
		return err
	}
	changed, err := set(ctx, c.gh, ref, otherRef, remove)
	if err != nil {
		return err
	}
	switch {
	case changed && remove:
		fmt.Fprintf(c.out, "%s is no longer %s %s\n", ref, relation, otherRef)
	case changed:
		fmt.Fprintf(c.out, "%s is %s %s\n", ref, relation, otherRef)
	case remove:
		fmt.Fprintf(c.out, "%s is not %s %s: nothing to do\n", ref, relation, otherRef)
	default:
		fmt.Fprintf(c.out, "%s is already %s %s: nothing to do\n", ref, relation, otherRef)
	}
	return nil
}

func (c *ticketsCli) links(ctx context.Context, repoFlag string, issues []string, asJSON bool) error {
	var rows []ticketstatus.Links
	for _, issue := range issues {
		ref, err := c.ref(issue, repoFlag)
		if err != nil {
			return err
		}
		l, err := ticketstatus.ReadLinks(ctx, c.gh, ref)
		if err != nil {
			return err
		}
		rows = append(rows, l)
	}
	if asJSON {
		return c.printJSONLines(len(rows), func(i int) any { return rows[i] })
	}
	for _, r := range rows {
		for _, b := range r.BlockedBy {
			fmt.Fprintf(c.out, "%s blocked-by %s %s\n", r.Ref, b.Ref, b.State)
		}
		if r.Parent != nil {
			fmt.Fprintf(c.out, "%s parent %s %s\n", r.Ref, r.Parent.Ref, r.Parent.State)
		}
		for _, s := range r.SubIssues {
			fmt.Fprintf(c.out, "%s sub-issue %s %s\n", r.Ref, s.Ref, s.State)
		}
		if len(r.BlockedBy) == 0 && r.Parent == nil && len(r.SubIssues) == 0 {
			fmt.Fprintf(c.out, "%s has no links\n", r.Ref)
		}
	}
	return nil
}

const linkExitHelp = `Issues are owner/repo#N, #N, N or an issue URL. Exit code 5: a repository is not
attached to the cloud session.`

func newTicketsSetLinkCmd(use, short, long string, remove bool) *cobra.Command {
	var f linkFlags
	cmd := &cobra.Command{
		Use:   use + " <issue> (--blocked-by <issue> | --parent <issue>)",
		Short: short,
		Long:  long + "\n\n" + linkExitHelp,
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			exitOnLinkError(defaultTicketsCli().setLink(cmd.Context(), f, args[0], remove))
		},
	}
	addRepoFlag(cmd, &f.repo)
	cmd.Flags().StringVar(&f.blockedBy, "blocked-by", "", "The issue that blocks <issue>")
	cmd.Flags().StringVar(&f.parent, "parent", "", "The issue <issue> is a sub-issue of")
	cmd.MarkFlagsMutuallyExclusive("blocked-by", "parent")
	cmd.MarkFlagsOneRequired("blocked-by", "parent")
	return cmd
}

func newTicketsLinkCmd() *cobra.Command {
	return newTicketsSetLinkCmd("link", "Add a blocked-by or sub-issue link", `Mark <issue> as blocked by another issue, or make it a sub-issue of one, also
across repositories. A link that exists changes nothing. An issue that already
has another parent is refused.`, false)
}

func newTicketsUnlinkCmd() *cobra.Command {
	return newTicketsSetLinkCmd("unlink", "Remove a blocked-by or sub-issue link", `Remove a blocked-by link of <issue>, or detach it from its parent, also across
repositories. A link that does not exist changes nothing.`, true)
}

func newTicketsLinksCmd() *cobra.Command {
	var repo string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "links <issue>...",
		Short: "Print the blockers, parent and sub-issues of issues",
		Long: `Print each issue's links, one line each with the open or closed state:

  <issue> blocked-by <owner/repo#N> <state>
  <issue> parent <owner/repo#N> <state>
  <issue> sub-issue <owner/repo#N> <state>

or "<issue> has no links". --json prints one object per issue with ref,
blocked_by, parent (null when none) and sub_issues; each linked issue has ref,
state, state_reason and title.

` + linkExitHelp,
		Args: cobra.MinimumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			exitOnLinkError(defaultTicketsCli().links(cmd.Context(), repo, args, asJSON))
		},
	}
	addRepoFlag(cmd, &repo)
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print one JSON object per issue (JSON Lines)")
	return cmd
}

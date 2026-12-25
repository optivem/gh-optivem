// use_case_commands.go wires `gh optivem use-case`: after kickoff's use case
// diagram, it writes one use case and its stories, just before they are built.
package main

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

func newUseCaseCmd() *cobra.Command {
	cmd := useCaseCmd("use-case UC-NNN", "Write one use case, then its stories", `Write one use case of the approved use case diagram, just before you build it.

It runs two steps in order, and you approve each one in the terminal:

  1. narrative  writes the use case with its UC-NNN.M acceptance criteria
  2. stories    writes the stories of that use case and creates their tickets

Run it again after a stop: it continues where it stopped. Each step is also a
command of its own.`,
		`  gh optivem use-case UC-003              # both steps
  gh optivem use-case narrative UC-003    # only the use case
  gh optivem use-case stories UC-003      # only its stories`, true, true, kickoff.RunUseCase)
	cmd.AddCommand(
		useCaseCmd("narrative UC-NNN", "Write one use case and approve it", `Write one use case of the approved use case diagram, with its UC-NNN.M
acceptance criteria, and show it. Approve it, or say what to change.

The approval is recorded for this use case alone, in gh-optivem-progress.yaml,
and committed (never pushed). A use case that is there already is shown as it
is; --feedback changes it.`,
			`  gh optivem use-case narrative UC-003
  gh optivem use-case narrative UC-003 --feedback "a member can also cancel"
  gh optivem use-case narrative UC-003 --approve    # without a terminal`, true, false, kickoff.RunNarrative),
		useCaseCmd("stories UC-NNN", "Write the stories of one approved use case and create their tickets", `Write the stories of one approved use case, show them, and create their tickets
in the project's tracker once you confirm. Together they cover every criterion
of the use case that is not built yet.

It refuses a use case that is not written, not approved or changed since its
approval, and one that still has open stories. A use case approved in an
earlier kickoff needs no new approval.

On GitHub the stories are sub-issues of an epic, one for each version of the use
case: the first stories make V1, and the epic closes with its last story. New
stories go to the open version. --next-version starts the next one once the last
is closed.`,
			`  gh optivem use-case stories UC-003
  gh optivem use-case stories UC-003 --next-version    # V1 is done: start V2`, false, true, kickoff.RunUseCaseStories))
	return cmd
}

// useCaseCmd is one of the commands; approves gives it the flags of the
// narrative's approval, and creates the one of the stories' version.
func useCaseCmd(use, short, long, example string, approves, creates bool, run func(context.Context, kickoff.Options, string) error) *cobra.Command {
	f := &kickoffFlags{}
	cmd := &cobra.Command{
		Use: use, Short: short, Long: long, Example: example,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			id, err := kickoff.ParseUseCaseID(args[0])
			exitOnError(err)
			exitIfComponentKind("gh optivem use-case", "a kind: component project has no use cases of its own")
			opts, err := buildKickoffOptions(cmd, f)
			exitOnError(err)
			exitOnError(run(cmd.Context(), opts, id))
		},
	}
	if creates {
		cmd.Flags().BoolVar(&f.nextVersion, kickoff.NextVersionFlag, false, "Create the stories in the next version of the use case (V2 after V1), once the last one is closed; needs a GitHub tracker")
	}
	if approves {
		cmd.Flags().StringVar(&f.feedback, "feedback", "", "What to change in the use case, in plain language")
		cmd.Flags().BoolVar(&f.approve, "approve", false, "Approve the use case as it is now without prompting")
		cmd.Flags().BoolVar(&f.noCommit, "no-commit", false, "Record the approval without committing the approved files; commit them yourself")
		cmd.MarkFlagsMutuallyExclusive("feedback", "approve")
	}
	return cmd
}

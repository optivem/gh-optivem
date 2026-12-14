// claude_commands.go implements the deprecated `gh optivem claude` subcommands.
//
// install, configure, setup and check used to write Claude Code assets into
// ~/.claude/. The optivem Claude Code plugin does that job now, so each
// subcommand is a stub that writes nothing and prints where to go instead.
// The next release removes them.
package main

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// claudeMarketplaceAddCmd adds the claude-skills marketplace; it must run
// before claudePluginInstallCmd on a machine that does not know it yet.
const claudeMarketplaceAddCmd = "claude plugin marketplace add optivem/claude-skills"

// claudePluginInstallCmd installs the optivem Claude Code plugin.
const claudePluginInstallCmd = "claude plugin install optivem@claude-skills"

// claudeDeprecationMessage is the one message every deprecated `gh optivem
// claude` subcommand prints.
const claudeDeprecationMessage = `gh optivem claude %s is deprecated and does nothing; the next release removes it.
The optivem Claude Code plugin installs the Claude Code assets now:

  ` + claudeMarketplaceAddCmd + `
  ` + claudePluginInstallCmd + `

then run /optivem:setup in Claude Code.

If an earlier 'gh optivem claude setup' ran on this machine, remove what it added:
  - the "Bash(*)" and "PowerShell(*)" allow rules in ~/.claude/settings.json
  - the PowerShell sound hooks (Stop, Notification) in ~/.claude/settings.json
  - ~/.claude/commands/update-plan.md
`

func newClaudeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "claude",
		Short: "Deprecated: install the optivem Claude Code plugin instead",
		Long: `Deprecated. The optivem Claude Code plugin installs the Claude Code assets:

  ` + claudeMarketplaceAddCmd + `
  ` + claudePluginInstallCmd + `

then run /optivem:setup in Claude Code. The next release removes this command.`,
	}
	for _, name := range []string{"install", "configure", "setup", "check"} {
		cmd.AddCommand(newClaudeDeprecatedCmd(name))
	}
	return cmd
}

// newClaudeDeprecatedCmd returns a stub subcommand that prints the
// deprecation message and exits 0 without touching ~/.claude/.
func newClaudeDeprecatedCmd(name string) *cobra.Command {
	return &cobra.Command{
		Use:   name,
		Short: "Deprecated: does nothing; install the optivem Claude Code plugin instead",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return printClaudeDeprecation(cmd.OutOrStdout(), name)
		},
	}
}

func printClaudeDeprecation(w io.Writer, name string) error {
	_, err := fmt.Fprintf(w, claudeDeprecationMessage, name)
	return err
}

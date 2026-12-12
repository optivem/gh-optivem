// agent_hook_commands.go wires the hidden `agent-hook pretooluse` command:
// the Claude Code PreToolUse hook every agent dispatch runs with
// (optivem/gh-optivem#285). clauderun passes it per dispatch through
// `claude --settings <temp file>`, with this binary (os.Executable) as the
// hook command, so it works on Windows, macOS and Linux without bash or jq.
// It reads the hook JSON on stdin and answers per the hook contract: exit 0
// lets the tool call proceed, exit 2 blocks it with the reason on stderr.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/spf13/cobra"
)

// agentHookExit is a seam over os.Exit so tests can observe the hook's exit
// code without ending the test binary.
var agentHookExit = os.Exit

func newAgentHookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    clauderun.HookCommandName,
		Short:  "Claude Code hooks run by agent dispatches (internal)",
		Hidden: true,
		// The hook runs inside the agent's subprocess: skip the root's
		// approval resolution so no banner reaches the hook's stderr.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
	}
	cmd.AddCommand(newAgentHookPreToolUseCmd())
	return cmd
}

func newAgentHookPreToolUseCmd() *cobra.Command {
	var p clauderun.PathPolicy
	cmd := &cobra.Command{
		Use:   clauderun.HookSubcommandName,
		Short: "Refuse file tool calls outside the dispatch's paths (reads the hook JSON on stdin)",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			if code := runAgentHookPreToolUse(cmd.InOrStdin(), cmd.ErrOrStderr(), p); code != 0 {
				agentHookExit(code)
			}
		},
	}
	// Flag errors must still fail closed with exit 2, not the root's exit 1
	// (which a PreToolUse hook treats as a non-blocking error: the call
	// would proceed).
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		fmt.Fprintf(c.ErrOrStderr(), "gh-optivem path hook: bad hook flags (%v); refusing the tool call (fail closed).\n", err)
		agentHookExit(2)
		return err
	})
	f := cmd.Flags()
	f.StringVar(&p.Root, "root", "", "Absolute repository root the paths resolve from (required)")
	f.StringArrayVar(&p.Write, "write", nil, "Repo-relative path or glob the step may modify (repeatable)")
	f.BoolVar(&p.WriteAny, "write-any", false, "Allow modifying anywhere inside the repository (a dispatch with no declared scope)")
	f.StringArrayVar(&p.DenyRead, "deny-read", nil, "Repo-relative path or glob Read/Glob/Grep may not look into (repeatable)")
	f.StringArrayVar(&p.AllowRead, "allow-read", nil, "Repo-relative path or glob inside --deny-read that may still be read (repeatable)")
	f.BoolVar(&p.SurfaceNotFound, "surface-not-found", false, "The step may read the system's outside surface but none was found (refusals say to set system.surface-paths)")
	return cmd
}

// runAgentHookPreToolUse is the testable body of the hook command.
func runAgentHookPreToolUse(in io.Reader, errw io.Writer, p clauderun.PathPolicy) int {
	return clauderun.RunPreToolUseHook(in, errw, p)
}

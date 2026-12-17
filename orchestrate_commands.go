// orchestrate_commands.go wires `gh optivem orchestrate`, the autonomous
// session of the story flow (optivem/gh-optivem#456, #469). The loop and its
// per-agent settings live in internal/atdd/orchestrate; this file loads the
// config, runs the preflight, opens the tracker and prints the result.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

type orchestrateFlags struct {
	workspace  string
	maxTickets int
	retries    int
	wipLimit   int
	json       bool
}

func newOrchestrateCmd() *cobra.Command {
	f := &orchestrateFlags{}
	cmd := &cobra.Command{
		Use:   "orchestrate",
		Short: "Autonomous session: AI writes the acceptance tests and the code of the waiting stories and bugs",
		Long: `The autonomous session of the story flow. A program, not an agent, takes the
next ticket, holds it in its In Progress status, launches a fresh agent for the
step, checks the result and sets the next status. It looks the next ticket up
again each turn, until no ticket waits.

  Agent                    Takes from                    In progress                  Success                   Failure
  acceptance tests writer  Acceptance Criteria Approved  Acceptance Tests In Progress Acceptance Tests Drafted  Acceptance Tests Blocked
  code writer              Acceptance Tests Approved     Code In Progress             Development Done          Code Blocked

The acceptance tests writer may change only the test paths. Its checks: the
tests compile, fail for the right reason, check an outcome, and every criterion
the ticket names has a failing test. Then the tests are disabled with the
ticket number, committed and pushed, and their names written on the ticket.

The code writer may change only the system paths and the use cases and
business rules, with the story's tests enabled. Its checks: the story's tests
pass and the approved tests are unchanged. Then the code is committed, pushed,
and the commit stage of that commit must be green.

Only the checks declare success: the agent can only report failure. A failed
attempt gets a fix (--retries, default 1); a fix that changed nothing about the
failure stops early. Then the ticket goes to its failure status with the
failure on it, and its unfinished work is pushed to the branch blocked/<number>
(named in the comment), never to trunk.
A broken test environment stops the run and is never sent to a fixer: the
ticket goes back to its queue.

A P0 ticket is taken first; otherwise the code writer first (closest to Done),
oldest first. No ticket is claimed while the pipeline is red: a regression bug
is open, or the newest commit stage run on trunk failed. The acceptance tests
writer takes no ticket while stories.review-limit x stories.reviewers tests
wait for review (Acceptance Tests Drafted or In Review). Stories and bugs only:
tasks still run through ` + "`gh optivem implement`" + `.

The checkout must be clean: each ticket starts from it, and the session
commits and pushes to trunk.`,
		Example: `  gh optivem orchestrate
  gh optivem orchestrate --max-tickets 1
  gh optivem orchestrate --retries 2 --json`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			code, err := runOrchestrate(cmd, f)
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "gh optivem orchestrate: %v\n", err)
			}
			if code != 0 {
				os.Exit(code)
			}
		},
	}
	cmd.Flags().StringVar(&f.workspace, "workspace", "", "Workspace root containing one clone per repo (default: parent directory of CWD)")
	cmd.Flags().IntVar(&f.maxTickets, "max-tickets", 0, "End the run after working on this many tickets (0: until no ticket waits)")
	cmd.Flags().IntVar(&f.retries, "retries", orchestrate.DefaultRetries, "Fix attempts after a failed first attempt, for every agent")
	cmd.Flags().IntVar(&f.wipLimit, "wip-limit", 0, "Most tickets whose tests may wait for review before the acceptance tests writer takes another (default: stories.review-limit x stories.reviewers)")
	cmd.Flags().BoolVar(&f.json, "json", false, "Print the run's result as JSON on stdout")
	return cmd
}

func runOrchestrate(cmd *cobra.Command, f *orchestrateFlags) (int, error) {
	if f.retries < 0 || f.maxTickets < 0 || f.wipLimit < 0 {
		return 2, fmt.Errorf("--retries, --max-tickets and --wip-limit cannot be negative")
	}
	resolved, _ := projectconfig.ResolvePath(projectConfigPath)
	exportConfigForShellOuts(resolved)
	cfg, err := runImplementPreflight(resolved, f.workspace, false)
	if err != nil {
		return 1, err
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return 1, err
	}
	self, err := os.Executable()
	if err != nil {
		return 1, fmt.Errorf("locate the gh-optivem binary: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tr, err := factory.Open(ctx, cfg.Project)
	if err != nil {
		return 1, err
	}
	real := &orchestrate.Real{
		Cfg:     cfg,
		Dir:     filepath.Dir(abs),
		Tracker: tr,
		Self:    self,
		LogDir:  filepath.Join(os.TempDir(), "gh-optivem", "orchestrate", time.Now().Format("20060102-150405")),
		Out:     cmd.ErrOrStderr(),
	}
	deps, err := real.Deps()
	if err != nil {
		return 1, err
	}
	opts := orchestrateOptions(cmd, f, cfg)
	res, runErr := orchestrate.New(deps, opts).Run(ctx)
	if f.json {
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(res); err != nil {
			return 1, err
		}
	} else {
		printOrchestrateResult(cmd.OutOrStdout(), res)
	}
	if runErr != nil {
		return 1, runErr
	}
	return 0, nil
}

// orchestrateOptions are the loop's options from the flags and the config:
// --retries replaces every agent's retries only when given, the WIP limit is
// the review limit unless --wip-limit is given.
func orchestrateOptions(cmd *cobra.Command, f *orchestrateFlags, cfg *projectconfig.Config) orchestrate.Options {
	opts := orchestrate.Options{MaxTickets: f.maxTickets, WIPLimit: cfg.Stories.ReviewWaitLimit()}
	if cmd.Flags().Changed("retries") {
		r := f.retries
		opts.Retries = &r
	}
	if cmd.Flags().Changed("wip-limit") {
		opts.WIPLimit = f.wipLimit
	}
	return opts
}

func printOrchestrateResult(w io.Writer, res orchestrate.Result) {
	if len(res.Tickets) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Ticket\tAgent\tOutcome\tStatus\tAttempts\tTime\tTokens\tCost")
		for _, t := range res.Tickets {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%d\t$%.2f\n", t.Ticket, t.Agent, t.Outcome, t.To, t.Attempts,
				t.Duration.Round(time.Second), t.Usage.InputTokens+t.Usage.OutputTokens, t.Usage.CostUSD)
		}
		_ = tw.Flush()
	}
	fmt.Fprintf(w, "Stopped: %s\n", strings.TrimSpace(res.Stopped))
}

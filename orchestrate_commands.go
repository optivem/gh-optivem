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
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

type orchestrateFlags struct {
	workspace  string
	maxTickets int
	retries    int
	wipLimit   int
	parallel   int
	json       bool
	trunk      string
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

With --parallel N, up to N tickets are worked at once, each in its own
checkout (a worktree next to the main one), containers and ports; tickets on
one use case run one after the other, and one ticket's failure never stops the
others.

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
	cmd.Flags().IntVar(&f.parallel, "parallel", 1, "Most tickets worked at once, each in its own checkout, containers and ports; tickets on one use case run one after the other")
	cmd.Flags().BoolVar(&f.json, "json", false, "Print the run's result as JSON on stdout")
	cmd.Flags().StringVar(&f.trunk, "trunk", "", "Branch to work on and push to instead of origin/HEAD, e.g. a rehearsal/** branch (the checkout must be on it)")
	return cmd
}

func runOrchestrate(cmd *cobra.Command, f *orchestrateFlags) (int, error) {
	if f.retries < 0 || f.maxTickets < 0 || f.wipLimit < 0 || f.parallel < 1 {
		return 2, fmt.Errorf("--retries, --max-tickets and --wip-limit cannot be negative, and --parallel is at least 1")
	}
	if f.trunk != "" && f.parallel > 1 {
		return 2, fmt.Errorf("--trunk works with --parallel 1 only: the per-ticket checkouts start from origin/HEAD")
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
		Cfg:      cfg,
		Dir:      filepath.Dir(abs),
		Tracker:  tr,
		Self:     self,
		LogDir:   filepath.Join(os.TempDir(), "gh-optivem", "orchestrate", time.Now().Format("20060102-150405")),
		Out:      cmd.ErrOrStderr(),
		Parallel: f.parallel,
		Trunk:    f.trunk,
	}
	if err := real.CheckTrunk(ctx); err != nil {
		return 1, err
	}
	deps, err := real.Deps()
	if err != nil {
		return 1, err
	}
	if f.parallel > 1 {
		forTicket, err := orchestrateCheckouts(cfg, f.workspace, abs, real)
		if err != nil {
			return 1, err
		}
		deps.ForTicket = forTicket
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

// orchestrateCheckouts gives each ticket its own checkout, the one `gh
// optivem implement` gives a story of a batch (storyCheckouts): a worktree of
// every repo, detached at trunk, next to the main checkout. Its containers
// and ports are its own, as for any linked checkout (the port offset of
// `system start`). Every command and agent of the ticket runs there, with
// the checkout's copy of the config.
func orchestrateCheckouts(cfg *projectconfig.Config, workspace, configPath string, real *orchestrate.Real) (func(context.Context, orchestrate.Ticket) (orchestrate.TicketDeps, error), error) {
	located, err := repolocator.Resolve(cfg, workspace, "")
	if err != nil {
		return nil, err
	}
	out, err := exec.Command("git", "-C", real.Dir, "rev-parse", "--path-format=absolute", "--show-toplevel").Output()
	if err != nil {
		return nil, fmt.Errorf("--parallel needs a git checkout (one worktree per ticket): git rev-parse: %w", err)
	}
	clones := make([]string, 0, len(located.Local))
	for _, p := range located.Local {
		clones = append(clones, p)
	}
	sort.Strings(clones)
	ws := ""
	if workspace != "" {
		if ws, err = filepath.Abs(workspace); err != nil {
			return nil, err
		}
	}
	sr := &storyRunner{root: filepath.Clean(strings.TrimSpace(string(out))), clones: clones, workspace: ws, monoRepo: cfg.RepoStrategy == projectconfig.RepoStrategyMonoRepo}
	return ticketCheckouts(context.Background(), sr, storyDone(real.Tracker), configPath, real), nil
}

// ticketCheckouts first removes the checkouts of the tickets that are Done,
// as a batch run does (pruneDone), then gives each ticket its checkout:
// added from trunk, or an existing one brought up to trunk (ensureWorktrees).
func ticketCheckouts(ctx context.Context, sr *storyRunner, isDone func(context.Context, string) (bool, error), configPath string, real *orchestrate.Real) func(context.Context, orchestrate.Ticket) (orchestrate.TicketDeps, error) {
	out := real.Out
	if out == nil {
		out = io.Discard
	}
	sr.pruneDone(ctx, isDone, out)
	return func(ctx context.Context, t orchestrate.Ticket) (orchestrate.TicketDeps, error) {
		layout, err := storyCheckouts(sr.root, sr.workspace, sr.clones, t.ID, sr.monoRepo)
		if err != nil {
			return orchestrate.TicketDeps{}, err
		}
		if err := sr.ensureWorktrees(ctx, layout); err != nil {
			return orchestrate.TicketDeps{}, err
		}
		dir := filepath.Join(layout.dir, mustRel(sr.root, real.Dir))
		env := []string{"GH_OPTIVEM_CONFIG=" + childConfigPath(sr.root, configPath, layout.dir)}
		return real.In(dir, env)
	}
}

// mustRel is dir relative to root, "." when dir is not under it.
func mustRel(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "."
	}
	return rel
}

// orchestrateOptions are the loop's options from the flags and the config:
// --retries replaces every agent's retries only when given, the WIP limit is
// the review limit unless --wip-limit is given.
func orchestrateOptions(cmd *cobra.Command, f *orchestrateFlags, cfg *projectconfig.Config) orchestrate.Options {
	opts := orchestrate.Options{MaxTickets: f.maxTickets, WIPLimit: cfg.Stories.ReviewWaitLimit(), Parallel: f.parallel}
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

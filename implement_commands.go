// implement_commands.go wires the `gh optivem implement` subcommand into the
// root Cobra command. The `implement` verb walks the configured pipeline
// against a specific issue identified by --issue.
//
//	gh optivem implement --issue 42     # walk the pipeline for a specific issue
//
// The handler is deliberately thin: it translates Cobra flags into
// internal/atdd/runtime/* calls and surfaces their errors via exitOnError
// (defined in runner_helpers.go) for consistency with the rest of the
// `optivem` binary.
//
// Why "implement" as a top-level verb (not under a methodology noun): the
// pipeline orchestrated here is the stable concept; *which* methodology runs
// (ATDD today, TDD/DDD or compositions later) is configuration read from
// `gh-optivem.yaml` (process_flow:, task_prompts:, node_extras:,
// node_replacements:). Hoisting `implement` to the root keeps the muscle
// memory ("implement an issue") even when a second methodology lands.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/override"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/preflight"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
	"github.com/optivem/gh-optivem/internal/kernel/cmdctx"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// newImplementCmd implements `gh optivem implement [--issue N|URL]`. The
// driver pre-resolves the project item and walks the main process from
// START, which dispatches to the implement-ticket sub-process; the on-disk
// preflight runs before the driver starts. With no issue the run advances
// several ready stories (runImplementBatch, optivem/gh-optivem#320).
func newImplementCmd() *cobra.Command {
	var (
		issueArg             string
		targetArg            string
		channelArg           string
		autonomousDeprecated bool
		f                    driverRunFlags
	)
	cmd := &cobra.Command{
		Use:   "implement [issue]",
		Short: "Run the configured implementation pipeline on an issue",
		Long: `Run the implementation pipeline against a GitHub issue.

The pipeline is configured per-project via gh-optivem.yaml (process_flow:,
task_prompts:, node_extras:, node_replacements:). Today the bundled flow
is ATDD; future flows (TDD, DDD, or compositions) plug into the same
command.

Identify the issue with a positional argument or --issue (either a bare
number or a full issue URL); supply at most one. With no --target the
command walks the WHOLE pipeline for that issue, start to end — the
fullstack-developer default.

Several stories (no issue): the run reads the ready queue (Todo, oldest
first) and advances each story to its next PR or end state, each in its own
git worktree next to the checkout (its own branch, state, compose project
and host ports) as a headless child run. Stories that change different use
cases (the @UC-NNN tag on their scenarios) run in parallel; stories on the
same use case run one after the other. No new story starts while the
stories whose tests wait for review (Acceptance Tests Drafted or In Review),
plus the stories still running, are at or above
stories.review-limit (default 3) per stories.reviewers (default 1). One
story's failure does not stop the others; the run output says why each
story ran in parallel, waited, or did not start.

Team handoff (--target): a ticket can instead be produced in slices that
different teams own, handed off via commit. --target names a contiguous
slice of the pipeline:

  test               shared, channel-agnostic contract (acceptance tests +
                     DSL + driver ports + external system) the whole team
                     mobs. Ends RED by design. --channel is rejected.
  driver-adapter     one channel's test-side System Driver adapter.
  system             one channel's system (the first channel also builds
                     the channel-agnostic common layer).

--channel <ch> selects which channel for the two channel-split slices
(required there, rejected for test); the token is validated against the
project's channels: list. There is no resume status file — a slice reads
how far the ticket got from the committed tree, so it refuses to start
until its upstream slice is committed.

Headless result (--headless, for a caller with no human at the terminal, such
as the optivem plugin): the run ends with one JSON object on the LAST line of
stdout, and the exit code tells the outcome:

  exit 0  "result":"done"            every step passed
  exit 1  "result":"failed"          "failed_step" (when a step can be named) and
                                     "error"; also setup failures (preflight, config)
  exit 2  "result":"needs-approval"  an approval gate needs a human: "gate" (and its
                                     "question") name it; the run does not wait on
                                     stdin, and resumes from the last committed phase

The object also carries "commits" (the commits the run made, oldest first, each
{"sha","subject"}), "steps" (per agent step: input_tokens, cache_read_input_tokens,
cache_creation_input_tokens, output_tokens, cost_usd, auth) and "tokens" (their
total). With --auto, gates below the confirm floor are approved without stopping.
See docs/cli-reference.md, "Headless result".

Recovery from crashed runs: if a run is force-cancelled mid-dispatch
(Ctrl+C in the parent terminal, terminal closed, kernel kill, panic in a
child), orphan headless claude subprocesses may survive the parent's
exit. Run 'gh optivem doctor --orphans' to list them and interactively
kill them.`,
		Example: `  gh optivem --auto implement                          # several ready stories, in parallel by use case
  gh optivem implement 42                              # full pipeline (positional issue)
  gh optivem implement --issue 42                      # full pipeline (flag form)
  gh optivem implement --issue https://github.com/myorg/myrepo/issues/42
  gh optivem -c ./optivem-multitier.yaml implement 42

  # Team handoff — mob the shared contract, then each channel team owns its channel:
  gh optivem implement 42 --target test                          # whole team: shared RED contract
  gh optivem implement 42 --target driver-adapter --channel api  # API team: its driver adapter
  gh optivem implement 42 --target system --channel api          # API team: its system (channel green)
  gh optivem implement 42 --target driver-adapter --channel ui   # UI team: its driver adapter
  gh optivem implement 42 --target system --channel ui           # UI team: its system

  gh optivem implement 42 --workspace /abs/path/to/workspace
  gh optivem implement 42 --log-file run.log
  gh optivem implement 42 --verbose                    # stream full firehose to terminal
  gh optivem implement 42 --log-file run.log --log-level phase  # quiet log
  gh optivem implement 42 --show-prompt
  gh optivem implement 42 --keep-runs 0   # never prune
  gh optivem --auto implement 42 --headless   # auto-approve every tier below the confirm floor (default: human); run claude -p; ends with a JSON result on stdout`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			// `implement` walks a process flow whose outer loop IS the system
			// loop: acceptance tests drive a booted SUT. A kind: component
			// project cannot see the system, so that loop does not exist for
			// it. Refusing is honest; running a half-applicable flow is not.
			// The inner loop (unit → component → integration) is fully
			// available through the component-test verbs, and the outer loop's
			// replacement for a component team is a contract, not a system
			// test — designing that as a process flow is its own work.
			exitIfComponentKind("gh optivem implement", "it drives an ATDD process flow whose outer loop is the system loop, and a component project has no system to write acceptance tests against; its inner loop runs through `gh optivem component-test run`")
			// A headless run always ends with the JSON result, also when its
			// arguments are refused before the driver starts.
			exitArgs := func(err error) {
				if err != nil && f.headless {
					_ = driver.NewFailedReport(0, "arguments", err).Write(cmd.OutOrStdout())
				}
				exitOnError(err)
			}
			// No issue: advance several ready stories (optivem/gh-optivem#320).
			// --target scopes one ticket's slice, so it needs the ticket.
			if strings.TrimSpace(issueArg) == "" && len(args) == 0 {
				if strings.TrimSpace(targetArg) != "" || strings.TrimSpace(channelArg) != "" {
					exitArgs(errors.New("--target and --channel need an issue: provide it as a positional argument or --issue"))
				}
				exitArgs(f.validate())
				runImplementBatch(cmd, &f)
				return
			}
			issueSource, err := resolveIssueSource(issueArg, args)
			exitArgs(err)
			issue, err := parseIssueArg(issueSource)
			exitArgs(err)
			// --target enum validation lives in ParseTarget (the SSoT shared with
			// the driver); the --channel rule (required/rejected per slice,
			// membership against channels:) is enforced once in the driver's
			// resolveScopedEntry, so the flag layer stays a thin parse wrapper.
			// The one check only the flag layer can make is coherence: a
			// --channel with no --target would otherwise be silently dropped.
			target, err := driver.ParseTarget(targetArg)
			exitArgs(err)
			if target == driver.TargetUnset && strings.TrimSpace(channelArg) != "" {
				exitArgs(errors.New("--channel requires --target (channel applies to a scoped slice)"))
			}
			exitArgs(f.validate())

			// --autonomous is a deprecated alias for --auto --headless.
			// Emit one stderr warning, then turn on headless and (if not
			// already auto) replace the resolved Approval with one in
			// which Auto=true. The aliasing happens here, post-flag-parse
			// but pre-driver, so the rest of the command sees the same
			// policy it would under the new flags.
			if autonomousDeprecated {
				fmt.Fprintln(cmd.ErrOrStderr(),
					"gh optivem: --autonomous is deprecated; use --auto --headless")
				f.headless = true
				if existing := cmdctx.Approval(cmd); !existing.Auto {
					r, err := approval.Resolve(true, true, "", false, os.Getenv)
					exitArgs(err)
					cmd.SetContext(cmdctx.WithApproval(cmd.Context(), r))
				}
			}

			var resolved tracker.Issue
			runDriverCommand(cmd, &f, driver.Options{
				IssueNum:      issue,
				Target:        target,
				Channel:       strings.TrimSpace(channelArg),
				ResolvedIssue: &resolved,
			}, func(w io.Writer, cfg *projectconfig.Config) {
				printRunEndBanner(w, cfg, resolved.URL, resolved.Title)
			})
		},
	}
	cmd.Flags().StringVar(&issueArg, "issue", "", "GitHub issue number or URL (or pass it positionally)")
	cmd.Flags().StringVar(&targetArg, "target", "", "Scope the run to one pipeline slice: test | driver-adapter | system (default: walk the whole pipeline)")
	cmd.Flags().StringVar(&channelArg, "channel", "", "Channel for a channel-split --target (driver-adapter / system); validated against the project's channels:. Rejected for --target test")
	cmd.Flags().BoolVar(&autonomousDeprecated, "autonomous", false, "[Deprecated] Equivalent to --auto --headless. Will be removed in a future release.")
	f.register(cmd)
	return cmd
}

// driverRunFlags are the flags shared by the commands that walk the ATDD
// driver (`implement`, `characterize`): how agents are dispatched, where the
// workspace is, and how the run is logged and pruned.
type driverRunFlags struct {
	headless       bool
	manualAgents   bool
	logFile        string
	logLevel       string
	verbose        bool
	workspace      string
	reference      string
	keepRuns       int
	keepRunHistory int
	showPrompt     bool
}

func (f *driverRunFlags) register(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.headless, "headless", false, "Run the claude subprocess in headless `claude -p` mode (no interactive UI; structured JSON envelope captured for the exit banner)")
	cmd.Flags().BoolVar(&f.manualAgents, "manual-agents", false, "Fall back to v1 manual dispatch: pause and let the operator launch each agent in a separate window")
	cmd.Flags().StringVar(&f.workspace, "workspace", "", "Workspace root containing one clone per repo (default: parent directory of CWD). Each clone dir must be named after the repo-name component of its slug; symlink outliers into place.")
	cmd.Flags().StringVar(&f.reference, "reference", "", "Folder of a reference implementation (a checkout of optivem/shop) the agents read for patterns, read-only. Default: none")
	cmd.Flags().StringVar(&f.logFile, "log-file", "", "Mirror everything stdout/stderr emit during the run to this file (in addition to streaming live)")
	cmd.Flags().StringVar(&f.logLevel, "log-level", "detail", "Verbosity of --log-file: phase (workflow trace + prompts only) or detail (everything, default)")
	cmd.Flags().BoolVarP(&f.verbose, "verbose", "v", false, "Stream the full firehose (subprocess stdout and stderr, agent body, prompt-prep banners) to the terminal. Default: terminal shows only workflow trace lines, agent enter/exit banners, and prompts")
	cmd.Flags().IntVar(&f.keepRuns, "keep-runs", 10, "Max prompt-log run directories to keep under .gh-optivem/runs/ at startup (0 = never prune)")
	cmd.Flags().IntVar(&f.keepRunHistory, "keep-run-history", 100, "Max runs to keep in the durable run-history archive (<user-state-dir>/runs/), which mirrors summary.md, summary.jsonl, steps.jsonl and flow.txt so they survive worktree teardown (0 = disable the archive)")
	cmd.Flags().BoolVar(&f.showPrompt, "show-prompt", false, "Dump each agent's full rendered prompt to stdout before dispatch (default: summary banner only)")
}

func (f *driverRunFlags) validate() error {
	if f.headless && f.manualAgents {
		return errors.New("--headless cannot be combined with --manual-agents: manual dispatch waits for an operator on stdin, and a headless run never does")
	}
	if f.reference != "" {
		info, err := os.Stat(f.reference)
		if err != nil {
			return fmt.Errorf("--reference %s: %w", f.reference, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("--reference %s: not a directory (pass a checkout of the reference implementation, e.g. optivem/shop)", f.reference)
		}
	}
	if err := validateKeepRuns(f.keepRuns); err != nil {
		return err
	}
	return validateKeepRunHistory(f.keepRunHistory)
}

// runDriverCommand runs the on-disk preflight, fills opts with the shared
// flags and the project config, walks the driver, calls banner on success,
// and exits: a pending-human yield exits with driver.ExitCodePendingHuman, any
// other error through exitOnError.
func runDriverCommand(cmd *cobra.Command, f *driverRunFlags, opts driver.Options, banner func(io.Writer, *projectconfig.Config)) {
	resolvedConfigPath, _ := projectconfig.ResolvePath(projectConfigPath)
	exportConfigForShellOuts(resolvedConfigPath)
	// A headless run always ends with one JSON result on stdout (#181), even
	// when it fails before the driver starts walking: exitSetup reports such a
	// failure as result "failed" with the setup step named, then exits 1.
	exitSetup := func(step string, err error) {
		if err != nil && f.headless {
			_ = driver.NewFailedReport(opts.IssueNum, step, err).Write(cmd.OutOrStdout())
		}
		exitOnError(err)
	}
	cfg, err := runImplementPreflight(resolvedConfigPath, f.workspace, f.manualAgents)
	exitSetup("preflight", err)
	hooks, err := overrideHooksFromConfig(cfg)
	exitSetup("config", err)
	promptOverrides, err := taskPromptOverridesFromConfig(cfg)
	exitSetup("config", err)
	logFileLevel, err := outlog.ParseLevel(f.logLevel)
	exitSetup("config", err)
	terminalLevel := outlog.Phase
	if f.verbose {
		terminalLevel = outlog.Detail
	}
	opts.Headless = f.headless
	if f.reference != "" {
		abs, err := filepath.Abs(f.reference)
		exitSetup("config", err)
		opts.ReferenceDir = abs
	}
	opts.ManualAgents = f.manualAgents
	opts.Override = hooks
	opts.YAMLPath = cfg.ProcessFlow
	opts.TaskPromptOverrides = promptOverrides
	opts.ConfigPath = resolvedConfigPath
	opts.LogFile = f.logFile
	opts.KeepRuns = f.keepRuns
	opts.KeepRunHistory = f.keepRunHistory
	opts.ShowPrompt = f.showPrompt
	opts.Approval = cmdctx.Approval(cmd)
	opts.TerminalLevel = terminalLevel
	opts.LogFileLevel = logFileLevel
	var report driver.RunReport
	if f.headless {
		opts.Report = &report
		// A panic must not exit 2 (needs-approval) with no result.
		defer recoverHeadlessPanic(cmd.OutOrStdout(), cmd.ErrOrStderr(), opts.IssueNum, os.Exit)
	}
	runErr := driver.Run(context.Background(), opts)
	if runErr == nil && banner != nil {
		banner(cmd.ErrOrStderr(), cfg)
		printImplementSampleReminder(cmd, cfg, resolvedConfigPath)
	}
	if f.headless {
		finishHeadlessRun(cmd.OutOrStdout(), cmd.ErrOrStderr(), report, opts.IssueNum, runErr)
	}
	// Pending-human yield (plan 20260615-1845 Step 1): a category:human
	// node was reached in an unattended run (no operator TTY). This is a
	// clean pause, not a failure — exit with a distinct code so a
	// rehearsal / CI harness can tell "paused, awaiting a human" apart
	// from done (0) and crashed (1), and resume later with an operator.
	if errors.Is(runErr, driver.ErrPendingHuman) {
		fmt.Fprintln(cmd.ErrOrStderr(), runErr)
		runExitHooks()
		os.Exit(driver.ExitCodePendingHuman)
	}
	exitOnError(runErr)
}

// recoverHeadlessPanic is deferred by a headless run: a Go panic would exit 2
// (the needs-approval code) with no result, so it is turned into a failed
// result (error = the panic value) as the last stdout line and exit 1. It must
// be the deferred function itself for recover to work.
func recoverHeadlessPanic(stdout, stderr io.Writer, issue int, exit func(int)) {
	p := recover()
	if p == nil {
		return
	}
	fmt.Fprintf(stderr, "gh optivem: panic: %v\n%s", p, debug.Stack())
	// Write the failed result first: a panic in an exit hook must not lose it.
	_ = driver.NewFailedReport(issue, "", fmt.Errorf("panic: %v", p)).Write(stdout)
	defer exit(driver.ExitCodeFailed)
	runExitHooks()
}

// finishHeadlessRun prints the headless result, the last line of stdout, and
// returns. Exit codes: 0 done (the caller returns normally), driver.ExitCodePendingHuman
// for needs-approval, 1 for failed (left to the caller's exitOnError, which
// prints the error). A run the driver never reported (it failed before walking
// the flow) is reported as failed with its error.
func finishHeadlessRun(stdout, stderr io.Writer, report driver.RunReport, issue int, runErr error) {
	if report.Result == "" {
		if runErr == nil {
			report = driver.RunReport{Result: driver.ResultDone, Issue: issue}
		} else if errors.Is(runErr, driver.ErrPendingHuman) {
			report = driver.RunReport{Result: driver.ResultNeedsApproval, Issue: issue, Error: runErr.Error()}
		} else {
			report = driver.NewFailedReport(issue, "", runErr)
		}
	}
	if err := report.Write(stdout); err != nil {
		fmt.Fprintf(stderr, "gh optivem: write headless result: %v\n", err)
	}
}

// printRunEndBanner prints the post-run exit banner: a "Ticket: <url>" line
// (with the issue title appended in quotes when known) followed by the
// per-system status block emitted by runner.Status. Best-effort for the
// system block: missing system.config, an unreadable systems.yaml, or an
// empty configured path is silently skipped — failing to print URLs must
// never fail the implement command itself. The ticket line is independent
// and still prints when the system block is skipped. The banner goes to
// stderr (operator-facing UI), not stdout — matches the rest of implement's
// exit-banner content.
func printRunEndBanner(w io.Writer, cfg *projectconfig.Config, ticketURL, ticketTitle string) {
	if ticketURL != "" {
		if ticketTitle != "" {
			fmt.Fprintf(w, "\nTicket: %s %q\n", ticketURL, ticketTitle)
		} else {
			fmt.Fprintf(w, "\nTicket: %s\n", ticketURL)
		}
	}
	if cfg == nil || cfg.System.Config == "" {
		return
	}
	sys, err := loadSystemForCheckout(cfg.System.Config)
	if err != nil {
		return
	}
	fmt.Fprintln(w)
	_ = runner.Status(w, sys, runner.StatusOptions{})
}

// validateKeepRuns surfaces the documented "negative values are rejected"
// rule at flag-parse time. 0 is allowed (means "never prune").
func validateKeepRuns(n int) error {
	if n < 0 {
		return fmt.Errorf("--keep-runs must be >= 0 (got %d); use 0 to disable pruning", n)
	}
	return nil
}

// validateKeepRunHistory rejects negative --keep-run-history values at
// flag-parse time. 0 is allowed (means "disable the durable archive").
func validateKeepRunHistory(n int) error {
	if n < 0 {
		return fmt.Errorf("--keep-run-history must be >= 0 (got %d); use 0 to disable the run-history archive", n)
	}
	return nil
}

// exportConfigForShellOuts publishes the resolved gh-optivem.yaml path on
// $GH_OPTIVEM_CONFIG so every child `gh optivem ...` shell-out fired by the
// pipeline bindings picks up the same project config without needing per-call
// --config flags. An absolute path is exported so the value still resolves
// after children chdir. A startup banner echoes the active config so the
// operator can reproduce shell-outs by hand. Failures from filepath.Abs are
// non-fatal — the runner's own ./gh-optivem.yaml fallback still applies.
func exportConfigForShellOuts(resolvedConfigPath string) {
	abs, err := filepath.Abs(resolvedConfigPath)
	if err != nil {
		return
	}
	_ = os.Setenv("GH_OPTIVEM_CONFIG", abs)
	fmt.Fprintf(os.Stdout, "Using gh-optivem config: %s\n", abs)
}

// runImplementPreflight loads the consumer's gh-optivem.yaml at the resolved
// configPath (always non-empty after projectconfig.ResolvePath: flag > env >
// <cwd>/gh-optivem.yaml) and runs the on-disk preflight before any board,
// classify, or agent dispatch happens. Missing file is a hard error — the
// pipeline is config-driven and there's nothing useful to preflight without
// it. A failure prints one error block listing every missing repo or path
// and exits non-zero — see preflight.Run.
//
// manualAgents gates the claude-CLI presence check: when true (the v1
// two-window fallback) the check is skipped, so the operator can drive
// the pipeline without `claude` installed. When false, preflight.Run
// runs claude alongside its structural checks and a missing-or-broken
// CLI shows up in the same aggregated error block as any missing repos.
//
// Returns the loaded cfg so the cobra layer can read process_flow:,
// task_prompts:, node_extras:, and node_replacements: without paying for a
// second LoadFromPath. The driver still re-loads internally via
// loadDriverConfig — the double load is deliberate and a config file is
// small enough that the second read is free.
func runImplementPreflight(configPath, workspace string, manualAgents bool) (*projectconfig.Config, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("preflight: getwd: %w", err)
	}
	if err := configinit.EnsureExists(configPath); err != nil {
		return nil, err
	}
	cfg, err := configcheck.LoadFromPath(configPath)
	if err != nil {
		return nil, err
	}
	if err := requireSystemArchitecture(cfg); err != nil {
		return nil, err
	}
	opts, err := defaultPreflightOptions(cfg, workspace, cwd)
	if err != nil {
		return nil, err
	}
	if !manualAgents {
		opts.ClaudeCheck = preflight.VerifyClaude
	}
	// opts.Engine is wired by defaultPreflightOptions, so the scope and
	// suite-existence sweeps run here exactly as they do on
	// `gh optivem config preflight`.
	if err := preflight.Run(context.Background(), cfg, opts); err != nil {
		return nil, err
	}
	if !manualAgents {
		warnAPIKeyBilling(os.Stderr, os.Getenv)
	}
	return cfg, nil
}

// requireSystemArchitecture stops `implement` at the start when a system
// project has no system.architecture: the agents' scope paths resolve from it
// and the keys it unlocks (docs/repo-contract.md).
func requireSystemArchitecture(cfg *projectconfig.Config) error {
	if cfg.IsComponent() || cfg.System.Architecture != "" {
		return nil
	}
	return fmt.Errorf("preflight: missing system.architecture, add it like this: %s", architectureFix)
}

// warnAPIKeyBilling prints the ANTHROPIC_API_KEY billing warning to w when the
// key is set, so the developer learns before the first dispatch that every
// step's `claude` bills the Anthropic API rather than their subscription.
// Shared by `implement` (after preflight) and `doctor`.
func warnAPIKeyBilling(w io.Writer, getenv func(string) string) {
	if msg := preflight.APIKeyBillingWarning(getenv); msg != "" {
		fmt.Fprintf(w, "WARNING: %s\n", msg)
	}
}

// overrideHooksFromConfig builds the per-node override hooks the driver
// passes to the dispatcher, sourced from cfg.NodeExtras (inline text,
// appended at dispatch) and cfg.NodeReplacements (paths whose file body
// replaces the prompt verbatim). Returns (nil, nil) when both maps are
// empty so the driver's wrapOverride sees a no-op decorator rather than
// an empty-but-allocated struct. Node-ID validity against the resolved
// process flow is enforced by the driver at startup; this layer only
// reads the file bodies.
func overrideHooksFromConfig(cfg *projectconfig.Config) (*override.Hooks, error) {
	if cfg == nil || (len(cfg.NodeExtras) == 0 && len(cfg.NodeReplacements) == 0) {
		return nil, nil
	}
	hooks := &override.Hooks{}
	if len(cfg.NodeExtras) > 0 {
		hooks.Extra = cfg.NodeExtras
	}
	if len(cfg.NodeReplacements) > 0 {
		replace := make(map[string]string, len(cfg.NodeReplacements))
		for node, path := range cfg.NodeReplacements {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("node-replacements[%s]: read %s: %w", node, path, err)
			}
			replace[node] = string(data)
		}
		hooks.Replace = replace
	}
	return hooks, nil
}

// taskPromptOverridesFromConfig reads cfg.TaskPrompts (task-name → path)
// and returns the task-name → prompt-body map the driver passes through to
// the dispatcher. Files are read at startup so missing paths surface there,
// not deep inside a pipeline run. Task-name validity is enforced by
// projectconfig.Validate (Rule 11) — this layer only reads the files.
// Returns (nil, nil) when TaskPrompts is empty.
func taskPromptOverridesFromConfig(cfg *projectconfig.Config) (map[string]string, error) {
	if cfg == nil || len(cfg.TaskPrompts) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(cfg.TaskPrompts))
	for name, path := range cfg.TaskPrompts {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("task-prompts[%s]: read %s: %w", name, path, err)
		}
		out[name] = string(data)
	}
	return out, nil
}

// resolveIssueSource reconciles the two ways to name an issue (D-positional):
// a positional argument (args[0]) or the --issue flag. Exactly one must be
// supplied. Both set is a conflict (the operator would not know which wins);
// neither is the "no issue" error. The Args constraint (MaximumNArgs(1))
// guarantees len(args) <= 1, so a non-empty args[0] is the positional form.
func resolveIssueSource(issueFlag string, args []string) (string, error) {
	flag := strings.TrimSpace(issueFlag)
	var positional string
	if len(args) == 1 {
		positional = strings.TrimSpace(args[0])
	}
	switch {
	case flag != "" && positional != "":
		return "", errors.New("specify the issue once: as a positional argument OR --issue, not both")
	case flag != "":
		return flag, nil
	case positional != "":
		return positional, nil
	default:
		return "", errors.New("provide an issue: a positional argument or --issue (a number or issue URL)")
	}
}

// parseIssueArg accepts either a bare issue number ("42") or a GitHub issue
// URL ("https://github.com/owner/repo/issues/42") and returns the integer
// issue number. Mirrors `gh issue view`, which accepts both forms.
func parseIssueArg(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("--issue is required")
	}
	s = strings.TrimRight(s, "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimPrefix(s, "#")
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("cannot parse issue number from %q", s)
	}
	if n <= 0 {
		return 0, fmt.Errorf("--issue must be positive (got %d)", n)
	}
	return n, nil
}

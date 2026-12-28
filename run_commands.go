// run_commands.go wires the `gh optivem run` parent and its children.
// `run` is the noun group for per-pipeline-run artefacts produced under
// .gh-optivem/runs/<ts>/ — a dispatcher per-prompt log, the streamed
// claude events JSONL, the agent's declared-outputs JSONL, and the
// per-dispatch agent-summary sidecar. The first child, `summary`,
// replays any run's agent-summary table from its sidecar; `view` writes
// and opens the run's live HTML page.
//
//	gh optivem run summary           # most recent run
//	gh optivem run summary 20260528-150000   # a specific run
//	gh optivem run view              # the most recent run as a live HTML page
//
// `run` is grouped under "Other" — a diagnostic-noun verb, not a project
// op (no gh-optivem.yaml is touched) and not a cross-repo op (it reads
// only the local cwd's .gh-optivem/runs/ tree).
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/docsite"
	"github.com/optivem/gh-optivem/internal/runview"
)

// newRunCmd builds the `gh optivem run` parent. The parent has no Run,
// so invoking it without a subcommand prints help.
func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Inspect artefacts from past `gh optivem implement` runs",
	}
	cmd.AddCommand(newRunSummaryCmd(), newRunCompareModesCmd(), newRunViewCmd())
	return cmd
}

// newRunSummaryCmd replays the per-agent summary table for one
// pipeline run. No positional arg → most-recently-modified run under
// <cwd>/.gh-optivem/runs/. One positional arg → that run-timestamp
// directory (e.g. 20260528-150000).
//
// Reads from .gh-optivem/runs/<ts>/summary.jsonl, which the driver
// writes one line per dispatch as the run progresses. A binary crash
// mid-run still leaves on disk every row that completed before the
// bust — that is the use case this subcommand exists to surface.
func newRunSummaryCmd() *cobra.Command {
	var markdown bool
	cmd := &cobra.Command{
		Use:   "summary [<run-ts>]",
		Short: "Print the agent-summary table for a past `gh optivem implement` run",
		Long: `Replay the per-agent summary table from the run's on-disk sidecar.

No arg → most-recently-modified run under <cwd>/.gh-optivem/runs/.
One positional arg → that run-ts directory (e.g. 20260528-150000).

Columns: agent, model, effort, elapsed, in / out tokens, $ cost. Rows
whose dispatch ran in interactive mode (no stream-json envelope) show — for
the token + cost columns.

A step-execution table follows when steps.jsonl is present: every workflow step
that ran (agent or command), in execution order, with per-step elapsed and a
total. Runs predating the feature omit it.

--markdown prints the human run digest (summary.md) instead: the ticket
header, overall verdict, and the same tables fenced inside Markdown. It
renders inline on github.com.`,
		Example: `  gh optivem run summary
  gh optivem run summary 20260528-150000
  gh optivem run summary --markdown`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			cwd, err := os.Getwd()
			exitOnError(err)
			runDir, err := resolveRunDir(cwd, args)
			exitOnError(err)
			if markdown {
				exitOnError(printRunDigest(cmd.OutOrStdout(), runDir))
				return
			}
			exitOnError(printRunSummaryTables(cmd.OutOrStdout(), runDir))
		},
	}
	cmd.Flags().BoolVar(&markdown, "markdown", false, "Print the human run digest (summary.md) instead of the table")
	return cmd
}

// newRunCompareModesCmd implements `gh optivem run compare-modes`: it groups
// the repo's past runs by inner-loop mode and prints per-run averages (tokens
// fresh vs cached, cost, fix-loop attempts, elapsed) for the inner-loop
// experiments.
func newRunCompareModesCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "compare-modes",
		Short:   "Compare past runs by inner-loop mode (tokens, cost, fix loops, time)",
		Example: `  gh optivem run compare-modes`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			cwd, err := os.Getwd()
			exitOnError(err)
			exitOnError(driver.CompareModes(cmd.OutOrStdout(), cwd))
		},
	}
}

// openInBrowser opens a local file in the platform's browser. A variable so
// tests never launch a browser.
var openInBrowser = func(path string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	case "darwin":
		c = exec.Command("open", path)
	default:
		c = exec.Command("xdg-open", path)
	}
	if err := startOpener(c, runtime.GOOS != "windows"); err != nil {
		return fmt.Errorf("open %s in the browser: %w", path, err)
	}
	return nil
}

// openerWait is how long an opener has to fail. One that runs longer may be
// the browser itself.
const openerWait = 2 * time.Second

// startOpener starts c and, with check, reports that it failed soon after its
// start. The exit code of rundll32 says nothing about the browser, so it is
// not checked.
func startOpener(c *exec.Cmd, check bool) error {
	if err := c.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	if !check {
		return nil
	}
	select {
	case err := <-ended:
		return err
	case <-time.After(openerWait):
		return nil
	}
}

// runViewSleep waits between page rebuilds; a variable so tests skip the wait.
var runViewSleep = time.Sleep

// runViewNow is the clock the stale check reads; a variable for tests.
var runViewNow = time.Now

// newRunViewCmd implements `gh optivem run view`: it writes the run's HTML
// page (the process with the run drawn on it, totals, step timeline) to
// <run-dir>/run-view.html, opens it, and while the run goes on rebuilds it
// every --interval; the page reloads itself on the same beat.
func newRunViewCmd() *cobra.Command {
	var noOpen, once bool
	var site string
	var interval, staleAfter time.Duration
	cmd := &cobra.Command{
		Use:   "view [<run-ts>]",
		Short: "Open a live HTML page of a `gh optivem implement` run, drawn on the process",
		Long: `Write a run's HTML page and open it in the browser.

The page draws every process the run entered (process-flow.yaml) with the
nodes it reached marked done, failed or running now, the run's totals
(elapsed, API cost, tokens, dispatches) and its step and dispatch timelines.
It is written to .gh-optivem/runs/<ts>/run-view.html.

No arg → the most-recently-modified run under <cwd>/.gh-optivem/runs/.
One positional arg → that run-ts directory (e.g. 20260528-150000).

While the run goes on (no summary.md yet) the command rebuilds the page every
--interval and the page reloads itself on the same beat; it stops when the run
ends, or when the run has written nothing for --stale-after (a killed or
crashed run writes no summary.md): the page then says "no activity since
<time>: the run may have stopped" and stops reloading. Ctrl-C stops it sooner. --once writes the page one time; --no-open
skips the browser. Diagrams are drawn by Mermaid, loaded from a CDN: offline,
the page still shows the totals and the timelines.

The page lists the use cases the run touched (every UC-NNN its steps and its
agents' declared outputs carry), each linked to its page of the docs site that
'gh optivem docs build' writes to --site (default ./site, the default --out of
docs build). Each use case page of that site links back to the runs that
touched it.`,
		Example: `  gh optivem run view
  gh optivem run view 20260528-150000
  gh optivem run view --once --no-open`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			cwd, err := os.Getwd()
			exitOnError(err)
			exitOnError(runView(cmd.OutOrStdout(), cwd, args, !noOpen, once, site, interval, staleAfter))
		},
	}
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Write the page without opening the browser")
	cmd.Flags().StringVar(&site, "site", "site", "Docs site directory (gh optivem docs build --out) the use cases link to, relative to the current directory")
	cmd.Flags().BoolVar(&once, "once", false, "Write the page once instead of rebuilding it while the run goes on")
	cmd.Flags().DurationVar(&interval, "interval", 5*time.Second, "How often a running run's page is rebuilt and reloads")
	cmd.Flags().DurationVar(&staleAfter, "stale-after", 30*time.Minute, "Stop rebuilding when the run has written nothing for this long (it may have stopped)")
	return cmd
}

// runView writes the page, opens it, and rebuilds it until the run ends.
func runView(w io.Writer, cwd string, args []string, open, once bool, site string, interval, staleAfter time.Duration) error {
	if interval < time.Second {
		return fmt.Errorf("--interval %s is too short; use 1s or more", interval)
	}
	if staleAfter < interval {
		return fmt.Errorf("--stale-after %s is shorter than --interval %s; use at least the interval", staleAfter, interval)
	}
	runDir := ""
	if len(args) == 0 {
		d, err := driver.LatestRunDir(cwd)
		if err != nil {
			return err
		}
		runDir = d
	} else {
		runDir = filepath.Join(cwd, ".gh-optivem", "runs", args[0])
		if _, err := os.Stat(runDir); err != nil {
			return fmt.Errorf("no run at %s: %w", runDir, err)
		}
	}
	eng, err := process.Load()
	if err != nil {
		return fmt.Errorf("load the process definitions: %w", err)
	}
	out := filepath.Join(runDir, runview.FileName)
	siteDir := site
	if !filepath.IsAbs(siteDir) {
		siteDir = filepath.Join(cwd, siteDir)
	}
	var hrefErr error
	useCaseHref := func(id string) string {
		href, err := relativeHref(runDir, filepath.Join(siteDir, docsite.PageFile(id)))
		hrefErr = errors.Join(hrefErr, err)
		return href
	}
	write := func(quietSince time.Time) (string, error) {
		siteNote := ""
		if _, err := os.Stat(filepath.Join(siteDir, docsite.IndexPage)); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return "", fmt.Errorf("docs site: %w", err)
			}
			siteNote = fmt.Sprintf("No docs site at %s yet: build it with gh optivem docs build --out %s to open the use case links.", siteDir, site)
		}
		var buf bytes.Buffer
		if err := runview.Build(&buf, runview.Options{RunDir: runDir, Engine: eng, Refresh: interval, QuietSince: quietSince, UseCaseHref: useCaseHref, SiteNote: siteNote}); errors.Join(err, hrefErr) != nil {
			return "", errors.Join(err, hrefErr)
		}
		if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
			return "", fmt.Errorf("write %s: %w", out, err)
		}
		return runview.RunStatus(runDir)
	}
	status, err := write(time.Time{})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Run view: %s (%s)\n", out, status)
	if open {
		if err := openInBrowser(out); err != nil { // the page is there to open by hand
			fmt.Fprintf(w, "The browser did not open (%v): open %s yourself.\n", err, out)
		}
	}
	if once || status != runview.StatusRunning {
		return nil
	}
	fmt.Fprintf(w, "Rebuilding every %s while the run goes on; Ctrl-C stops.\n", interval)
	for status == runview.StatusRunning {
		runViewSleep(interval)
		// A killed or crashed run never writes summary.md: stop once it has
		// written nothing for staleAfter, and say so on the page and here.
		last, err := runview.LastActivity(runDir)
		if err != nil {
			return err
		}
		if !last.IsZero() && runViewNow().Sub(last) >= staleAfter {
			if status, err = write(last); err != nil {
				return err
			}
			if status == runview.StatusRunning {
				fmt.Fprintf(w, "No activity since %s: the run may have stopped (no summary.md). The page is final; run the command again to resume watching.\n", last.Local().Format("2006-01-02 15:04:05"))
				return nil
			}
			break
		}
		if status, err = write(time.Time{}); err != nil {
			return err
		}
	}
	// Rebuild once more: the run may have ended between the last build and
	// its status read, which would leave a page that still reloads itself.
	if status, err = write(time.Time{}); err != nil {
		return err
	}
	fmt.Fprintf(w, "The run ended (%s); the page is final.\n", status)
	return nil
}

// resolveRunDir picks the run directory a `run summary` invocation targets.
// No positional arg → the newest run with an actual sidecar: pre-feature
// runs and runs that bombed before any dispatch have no sidecar, so picking
// the strict mtime-latest would error noisily and point at the wrong run.
// One positional arg → that run-ts directory, taken as given.
func resolveRunDir(cwd string, args []string) (string, error) {
	if len(args) == 0 {
		return driver.LatestRunWithSummary(cwd)
	}
	return filepath.Join(cwd, ".gh-optivem", "runs", args[0]), nil
}

// printRunDigest prints the human run digest (summary.md). It prefers the
// emitted file over re-rendering from records so the replay is byte-identical
// with what the run wrote at exit.
func printRunDigest(w io.Writer, runDir string) error {
	digestPath := filepath.Join(runDir, "summary.md")
	if _, err := os.Stat(digestPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no run digest at %s; this run pre-dates the summary.md feature", digestPath)
		}
		return fmt.Errorf("stat %s: %w", digestPath, err)
	}
	return driver.PrintRunDigestFile(w, digestPath)
}

// printRunSummaryTables prints the per-agent summary table from
// summary.jsonl, followed by the step-execution table when steps.jsonl is
// present. That sidecar is a sibling; runs predating the feature have no
// steps.jsonl, so its absence is silent — the agent table above still
// prints.
func printRunSummaryTables(w io.Writer, runDir string) error {
	summaryPath := filepath.Join(runDir, "summary.jsonl")
	if _, err := os.Stat(summaryPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no summary sidecar at %s; this run pre-dates the summary feature or no agents dispatched", summaryPath)
		}
		return fmt.Errorf("stat %s: %w", summaryPath, err)
	}
	if err := driver.PrintSummaryFile(w, summaryPath); err != nil {
		return err
	}
	stepsPath := filepath.Join(runDir, "steps.jsonl")
	if _, err := os.Stat(stepsPath); err == nil {
		return driver.PrintStepSummaryFile(w, stepsPath)
	}
	return nil
}

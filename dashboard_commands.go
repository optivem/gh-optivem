package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata" // the dashboard.timezone setting, where the system has no zone files

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/devworkflow/dashboard"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"
)

// Exit codes of `dashboard`, beside 1 (the page could not be written).
const (
	exitBadArguments = 2
	exitReadErrors   = 3
)

// ntfyEnv names the ntfy topic URL. It is a secret, so never a flag.
const ntfyEnv = "OPTIVEM_NTFY_URL"

type dashboardOptions struct {
	Out       string
	Repos     []string
	JSON      bool
	From      string
	Previous  string
	Generated string
	Now       string
}

func newDashboardCmd() *cobra.Command {
	var opts dashboardOptions
	cmd := &cobra.Command{
		Use:   "dashboard [-o <file>] [--repo <name|path>]... [--json]",
		Short: "Write the Optivem Flow page: what needs doing across the repos",
		Long: `Write one static HTML page of what needs doing across the repos: a table of
checks (setup, watchers, red pipelines, blocked, stale, untriaged and deferred
tickets, what to refine and build) with the command that fixes each, then the
ticket counts. Current state only; it needs no Claude.

The page covers the repos of scope.json ({"repos": [<names>]} in the current
repo, else in the one clone beside it that has it), else the current repo;
--repo or --workspace choose others.

calls.log (every GitHub call) and checks.json (each check's color and status
line) are written next to the page. --json also writes the collected data to
<file>.json; --from renders the page again from such a file, with no GitHub call
and no notification.

With $OPTIVEM_NTFY_URL set (an ntfy topic URL), each check that is red now and
was not red in the previous build sends one notification. The previous states
are read from --previous, else from <dashboard.siteUrl>/checks.json.

Settings (.claude/optivem.json of the current repo, then ~/.claude/optivem.json):
dashboard.readyLow, dashboard.staleHours, dashboard.roundsDays,
dashboard.timezone, dashboard.siteUrl, runStaleHours, stuckFlagHours,
triage.staleInProgressHours, parkedLabel, homeRepo (the run tickets) and
workspaceRoot; per repo sonar.enabled and ignoreLabels.

Exit codes: 0 the page was written and every read was whole, 1 it could not be
written or the scope not resolved, 2 bad arguments, 3 it was written but some
reads or notifications failed.`,
		Example: `  gh optivem dashboard -o site/index.html
  gh optivem dashboard --repo shop --repo hub -o out/index.html --json
  gh optivem dashboard --from out/index.html.json -o out/index.html`,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.NoArgs(cmd, args); err != nil {
				return &codedError{code: exitBadArguments, err: err}
			}
			return nil
		},
		Run: func(cmd *cobra.Command, args []string) {
			exitOnError(runDashboard(opts, dashboard.GH(), os.Stdout, os.Stderr))
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &codedError{code: exitBadArguments, err: err}
	})
	f := cmd.Flags()
	f.StringVarP(&opts.Out, "output", "o", "dashboard.html", "The page to write")
	f.StringSliceVar(&opts.Repos, "repo", nil, "Cover only this repo; repeatable: a clone's path, or the name or owner/name of a clone in the workspace root (wins over --workspace)")
	f.BoolVar(&opts.JSON, "json", false, "Also write the collected data to <file>.json, the input of --from")
	f.StringVar(&opts.From, "from", "", "Render from this saved data file instead of reading GitHub; ages are counted from its time")
	f.StringVar(&opts.Previous, "previous", "", "The previous build's checks.json, a file or URL (default: <dashboard.siteUrl>/checks.json)")
	f.StringVar(&opts.Generated, "generated", "", "The built-at text on the page (default: now, in dashboard.timezone)")
	f.StringVar(&opts.Now, "now", "", "The time ages are counted from, as 2026-01-31T12:00:00Z (default: now)")
	return cmd
}

func runDashboard(opts dashboardOptions, gh dashboard.GitHub, stdout, stderr io.Writer) error {
	now := time.Now()
	if opts.Now != "" {
		t, err := time.Parse(time.RFC3339, opts.Now)
		if err != nil {
			return &codedError{code: exitBadArguments, err: fmt.Errorf("--now %q is not a time such as 2026-01-31T12:00:00Z", opts.Now)}
		}
		now = t
	}
	if opts.Out == "" {
		return &codedError{code: exitBadArguments, err: errors.New("--output names no file")}
	}
	if opts.From != "" {
		return rerenderDashboard(opts, now, stdout, stderr)
	}

	top, err := workspace.Resolve("")
	if err != nil {
		return err
	}
	settings, err := pluginsettings.Load(top.Root)
	if err != nil {
		return err
	}
	generated := opts.Generated
	if generated == "" {
		zone := settings.String("dashboard.timezone", "UTC")
		loc, err := time.LoadLocation(zone)
		if err != nil {
			return fmt.Errorf("dashboard.timezone %q is not a known time zone: use an IANA name such as Europe/Berlin or UTC", zone)
		}
		generated = time.Now().In(loc).Format("2006-01-02 15:04 MST")
	}
	scope, err := dashboardScope(opts.Repos, top.Root, settings, stderr)
	if err != nil {
		return fmt.Errorf("could not resolve the scope: %w", err)
	}

	got := dashboard.Collect(gh, scope, dashboard.Options{Settings: settings, Generated: generated, Now: now})
	saved, data, err := dashboard.ToSaved(got.Data)
	if err != nil {
		return err
	}
	page, err := dashboard.Render(saved, now, false)
	if err != nil {
		return err
	}
	// Read before checks.json is overwritten: --previous may name that file.
	topic := os.Getenv(ntfyEnv)
	var previous map[string]dashboard.Check
	var noPrevious string
	if topic != "" {
		previous, noPrevious = dashboard.Previous(previousChecks(opts, settings))
	}
	if err := dashboard.Write(opts.Out, page, got.Data.CallList, got.RateNote); err != nil {
		return fmt.Errorf("could not write %s: %w", opts.Out, err)
	}
	if opts.JSON {
		if err := os.WriteFile(opts.Out+".json", data, 0o644); err != nil {
			return fmt.Errorf("could not write the data: %w", err)
		}
	}
	unsent := 0
	if topic != "" {
		unsent = notifyRed(topic, previous, noPrevious, page.Checks, stdout, stderr)
	}
	fmt.Fprintf(stdout, "wrote %s (%d GitHub calls)\n", opts.Out, got.Data.Calls)
	return dashboardOutcome(saved, unsent, stderr)
}

// rerenderDashboard renders the page from saved data (--from).
func rerenderDashboard(opts dashboardOptions, now time.Time, stdout, stderr io.Writer) error {
	data, err := os.ReadFile(opts.From)
	if err != nil {
		return err
	}
	saved, err := dashboard.ParseSaved(data)
	if err != nil {
		return fmt.Errorf("%s is not a saved dashboard data file (--json writes one): %w", opts.From, err)
	}
	if opts.Now == "" {
		now = saved.Now(now)
	}
	page, err := dashboard.Render(saved, now, true)
	if err != nil {
		return err
	}
	if err := dashboard.Write(opts.Out, page, nil, ""); err != nil {
		return fmt.Errorf("could not write %s: %w", opts.Out, err)
	}
	if opts.JSON {
		if err := os.WriteFile(opts.Out+".json", data, 0o644); err != nil {
			return fmt.Errorf("could not write the data: %w", err)
		}
	}
	fmt.Fprintf(stdout, "wrote %s (re-rendered from %s, no GitHub call)\n", opts.Out, opts.From)
	return dashboardOutcome(saved, 0, stderr)
}

func dashboardScope(repos []string, top string, settings pluginsettings.Settings, stderr io.Writer) (dashboard.Scope, error) {
	if len(repos) > 0 {
		if workspaceFlagValue != "" {
			fmt.Fprintln(stderr, "--repo and --workspace are both given; the --repo list wins")
		}
		return dashboard.NamedScope(top, settings, repos)
	}
	if workspaceFlagValue != "" {
		ws, err := workspace.Resolve(workspaceFlagValue)
		if err != nil {
			return dashboard.Scope{}, err
		}
		return dashboard.WorkspaceScope(ws.Folders)
	}
	return dashboard.DefaultScope(filepath.Clean(top), settings)
}

func previousChecks(opts dashboardOptions, settings pluginsettings.Settings) string {
	if opts.Previous != "" {
		return opts.Previous
	}
	if site := settings.String("dashboard.siteUrl", ""); site != "" {
		return strings.TrimSuffix(site, "/") + "/checks.json"
	}
	return ""
}

// notifyRed sends one notification per check that turned red and returns how
// many could not be sent.
func notifyRed(topic string, previous map[string]dashboard.Check, noPrevious string, now map[string]dashboard.Check, stdout, stderr io.Writer) (unsent int) {
	if previous == nil {
		fmt.Fprintf(stderr, "no notification sent: %s\n", noPrevious)
		return 0
	}
	for _, name := range dashboard.TurnedRed(previous, now) {
		if err := dashboard.Notify(topic, name, now[name].Line); err != nil {
			unsent++
			fmt.Fprintf(stderr, "could not send the notification for %s: %v\n", name, err)
			continue
		}
		fmt.Fprintf(stdout, "notified: %s is red\n", name)
	}
	return unsent
}

// dashboardOutcome is the exit of a build whose page was written.
func dashboardOutcome(saved dashboard.Saved, unsent int, stderr io.Writer) error {
	bad := dashboard.ReadErrors(saved)
	for _, line := range bad {
		fmt.Fprintln(stderr, line)
	}
	var problems []string
	if len(bad) > 0 {
		problems = append(problems, fmt.Sprintf("%d read error(s), shown on the page", len(bad)))
	}
	if unsent > 0 {
		problems = append(problems, fmt.Sprintf("%d notification(s) not sent", unsent))
	}
	if len(problems) == 0 {
		return nil
	}
	return &codedError{code: exitReadErrors, err: errors.New(strings.Join(problems, "; "))}
}

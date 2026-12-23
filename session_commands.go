// session_commands.go wires `gh optivem session`, the human sessions of the
// story flow (optivem/gh-optivem#456, #470): one per role, as in the AI SDLC
// article. `session developer` is the Developer Session; the Three Amigos
// Session comes later. The loop lives in internal/atdd/humansession; this file
// loads the config, opens the tracker, finds who works the session and prints
// the result.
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
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/humansession"
	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func newSessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Human sessions: hand a person the ticket closest to Done, one interactive Claude session per ticket",
		Long: `The human sessions of the story flow, one per role. Each hands the person the
ticket closest to Done, opens one interactive Claude session per ticket with
the review skill for its status, and sets the status itself after asking for
the approval: AI never sets a status.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newSessionDeveloperCmd())
	return cmd
}

type sessionFlags struct {
	workspace  string
	maxTickets int
	as         string
	json       bool
	trunk      string
	aiReviewer bool
}

func newSessionDeveloperCmd() *cobra.Command {
	f := &sessionFlags{}
	cmd := &cobra.Command{
		Use:   "developer",
		Short: "Developer Session: the blocked code fix, the design review, the acceptance tests review and the blocked tests fix",
		Long: `The Developer Session. It hands you the ticket closest to Done, one at a time:

  Review                    Takes from                Held in                           Approved
  blocked code fix          Code Blocked              Code Fix In Progress              Development Done
  design review             Design Drafted            Design In Review                  Design Approved
  acceptance tests review   Acceptance Tests Drafted  Acceptance Tests In Review        Acceptance Tests Approved
  blocked tests fix         Acceptance Tests Blocked  Acceptance Tests Fix In Progress  Acceptance Tests Drafted

A P0 ticket first, then in that order, oldest first. A ticket your last session
left in its held status (the window closed before the approval question) is
offered to you first; there is no time-out.

For each ticket it sets the held status and opens an interactive Claude
session with the review skill (/fix-blocked-code, /review-design,
/review-acceptance-tests, /fix-blocked-acceptance-tests). The skill cannot set a status, comment on the
tracker, commit or push. When you exit Claude it asks: approve, or not
finished?

Only a story that changes a boundary has a design review: the acceptance
criteria preparer flags it and a person keeps or clears the flag. Its design
note is on the ticket (the Design Note section); in the review it is a file in
docs/adr. Before that review opens, an agent drafts the note's empty parts from
the ticket, the approved tests and the code (it only reads); you change and
approve it, AI never does. Approve checks that its boundaries, dependencies and test strategy
are filled in, then commits and pushes it as an ADR.

Approve runs the checks of the step, as the autonomous session runs them: for
the tests, they compile, fail for the right reason, check an outcome and stay
disabled with the ticket number; for the code, the story's tests pass, the
approved tests are unchanged and the commit stage of the pushed commit is
green. Then it commits and pushes any change and sets the next status. A failed
check keeps the ticket held and asks again (or reopen Claude). Not finished
returns the ticket to the queue it came from with your comment; unfinished
work goes to the branch blocked/<number>. Your answer never sends a ticket back
to an agent.

Before a ticket enters Acceptance Tests In Review, the switched-on system tests
must pass on its draft. localStackGate in .claude/optivem.json says where: run
runs them here, on the draft commit; ci (the default) waits up to 3 hours for
the acceptance stage to pass on the draft commit, or on a later trunk commit
that holds it: the workflows of the system test language when the draft changed
only the project's test folders, else every one. Red on the draft commit: the
ticket goes back to Acceptance Criteria Approved with the failing tests named,
for the acceptance tests writer. No result, or a red the draft may not have
caused (on a later commit, in tests that failed before it, on a broken
environment): the session stops with an error and the ticket stays where it is.
It never starts a workflow.

The checkout must be clean before a new ticket; the session commits and pushes
to trunk.`,
		Example: `  gh optivem session developer
  gh optivem session developer --max-tickets 1`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			code, err := runSessionDeveloper(cmd, f)
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "gh optivem session developer: %v\n", err)
			}
			if code != 0 {
				os.Exit(code)
			}
		},
	}
	cmd.Flags().StringVar(&f.workspace, "workspace", "", "Workspace root containing one clone per repo (default: parent directory of CWD)")
	cmd.Flags().IntVar(&f.maxTickets, "max-tickets", 0, "End the session after this many tickets (0: until no ticket waits or you stop)")
	cmd.Flags().StringVar(&f.as, "as", "", "Who works the session, written in each pick-up (default: your GitHub login, else your git user name)")
	cmd.Flags().BoolVar(&f.json, "json", false, "Print the session's result as JSON on stdout")
	cmd.Flags().BoolVar(&f.aiReviewer, "ai-reviewer", false, "An AI reviewer stands in for you: it runs each review skill headless and answers approve or not finished itself; every verdict is written on the ticket as the AI reviewer's")
	cmd.Flags().StringVar(&f.trunk, "trunk", "", "Branch to work on and push to instead of origin/HEAD, e.g. a rehearsal/** branch (the checkout must be on it)")
	return cmd
}

func runSessionDeveloper(cmd *cobra.Command, f *sessionFlags) (int, error) {
	if f.maxTickets < 0 {
		return 2, fmt.Errorf("--max-tickets cannot be negative")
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
	dir := filepath.Dir(abs)
	person := strings.TrimSpace(f.as)
	if person == "" {
		if person, err = sessionPerson(dir); err != nil {
			return 1, err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	tr, err := factory.Open(ctx, cfg.Project)
	if err != nil {
		return 1, err
	}
	real := &orchestrate.Real{
		Cfg:     cfg,
		Dir:     dir,
		Tracker: tr,
		Self:    self,
		LogDir:  filepath.Join(os.TempDir(), "gh-optivem", "session", time.Now().Format("20060102-150405")),
		Out:     cmd.ErrOrStderr(),
		Trunk:   f.trunk,
	}
	if err := real.CheckTrunk(ctx); err != nil {
		return 1, err
	}
	work, err := humansession.NewWork(real)
	if err != nil {
		return 1, err
	}
	work.DraftDesign = humansession.ClaudeDrafter(dir)
	if f.aiReviewer {
		person = humansession.AIReviewerPerson(person)
	}
	htr, err := humansession.NewTracker(tr, person)
	if err != nil {
		return 1, err
	}
	deps := humansession.Deps{
		Tracker:  htr,
		Work:     work,
		Launcher: &humansession.ClaudeLauncher{Dir: dir, Person: person, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr},
		Prompter: humansession.NewTerminalPrompter(os.Stdin, cmd.ErrOrStderr()),
		Person:   person,
		Out:      cmd.ErrOrStderr(),
	}
	if f.aiReviewer {
		ai := &humansession.AIReviewer{Dir: dir, Person: deps.Person, LogDir: real.LogDir, Out: cmd.ErrOrStderr()}
		deps.Launcher, deps.Prompter = ai, ai
		fmt.Fprintf(cmd.ErrOrStderr(), "--ai-reviewer: an AI reviewer stands in for you; its pick-ups and verdicts are written on the tickets as %q, and its replies are kept in %s\n", deps.Person, real.LogDir)
	}
	res, runErr := humansession.New(deps, humansession.Options{MaxTickets: f.maxTickets}).Run(ctx)
	if f.json {
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(res); err != nil {
			return 1, err
		}
	} else {
		printSessionResult(cmd.OutOrStdout(), res)
	}
	if runErr != nil {
		return 1, runErr
	}
	return 0, nil
}

// sessionPerson is who works the session: the GitHub login of gh, else the
// git user name.
func sessionPerson(dir string) (string, error) {
	if out, err := exec.Command("gh", "api", "user", "--jq", ".login").Output(); err == nil {
		if login := strings.TrimSpace(string(out)); login != "" {
			return login, nil
		}
	}
	out, err := exec.Command("git", "-C", dir, "config", "user.name").Output()
	if name := strings.TrimSpace(string(out)); err == nil && name != "" {
		return name, nil
	}
	return "", fmt.Errorf("cannot tell who works the session (no gh login, no git user.name): pass --as <name>")
}

func printSessionResult(w io.Writer, res humansession.Result) {
	if len(res.Tickets) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "Ticket\tReview\tOutcome\tStatus")
		for _, t := range res.Tickets {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", t.Ticket, t.Review, t.Outcome, t.To)
		}
		_ = tw.Flush()
	}
	fmt.Fprintf(w, "Stopped: %s\n", strings.TrimSpace(res.Stopped))
}

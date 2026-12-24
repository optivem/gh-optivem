// kickoff_commands.go wires `gh optivem kickoff`: the step after `init` that
// takes a scaffolded repo from the shop sample to the user's own product. One
// public command resumes at the next incomplete phase (description, mockup,
// use case diagram, use cases, stories); the phases are also
// reachable through the hidden `kickoff phase <name>` subcommands for tests and
// debugging.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
	"github.com/optivem/gh-optivem/internal/kernel/cmdctx"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/kickoff/ui"
)

type kickoffFlags struct {
	description     string
	descriptionFile string
	mockups         string
	mockupsAsIs     bool
	fromScratch     bool
	yes             bool
	feedback        string
	approve         bool
	noCommit        bool
	redo            string
	autopilot       bool
	status          bool
	ui              bool
}

func newKickoffCmd() *cobra.Command {
	f := &kickoffFlags{}
	cmd := &cobra.Command{
		Use:   "kickoff",
		Short: "Move a scaffolded repo from the shop sample to your own product",
		Long: `Take a freshly scaffolded repo (green on the shop sample) to your own product.

One command, run repeatedly: it reads what is already done and continues at the
next phase. Each phase ends at a checkpoint where you review and approve.

  1. description       docs/product.md: a few informal sentences about your product
  2. mockup            dynamic HTML mockups in docs/mockups/ you can try out; give feedback until you approve it
  3. use-case-diagram  <use-cases-path>/use-cases.md (default docs/use-cases): screen to use case table, use case diagram, external systems
  4. use-cases         docs/use-cases/UC-NNN-<slug>.md with UC-NNN.M acceptance criteria
  5. stories           one ticket per use case slice, ready for 'gh optivem implement'

When there are no mockups yet, kickoff asks whether you already have your own,
in a folder or a .zip file, and whether to use them as they are or to build on
them (without a terminal: --mockups and --mockups-as-is). '--redo mockup'
improves the mockups you have; '--redo mockup --from-scratch' lists them,
deletes them once you confirm, and asks the same question again.

The greeting sample stays: before the use cases are written it is renumbered
from UC-001 to UC-000 (its use case folder, the ids inside it and its test
tags), so your use cases start at UC-001. Once your first story is green,
remove it with 'gh optivem kickoff remove-sample' when you no longer need it
as a reference; --status then reminds you of the command.

Each step you approve is committed on its own: kickoff lists the files before
you answer, and never pushes. --no-commit records the approvals of that run but
leaves the commits to you. Approvals are recorded in gh-optivem-progress.yaml.
Editing approved content later marks that phase and every later one as needing re-approval.

--ui asks the same questions on a page in your browser instead of the terminal:
you see the steps, review the description, mockups, diagram and use cases there,
and approve or send feedback. The page is served only on this computer, for as
long as the command runs.

By default stories are then built one at a time with 'gh optivem implement'
(attended). --autopilot instead runs every story unattended through the ATDD
flow, stopping only on a failure.

Headless result (--autopilot, for a caller with no human at the terminal, such
as the optivem plugin): the run ends with one JSON object on the LAST line of
stdout, and the exit code tells the outcome:

  exit 0  "result":"done"            every story ran
  exit 1  "result":"failed"          "failed_step" (the story) and "error"; also
                                     setup failures (config, tracker)
  exit 2  "result":"needs-approval"  a gate needs a human: "gate" (and its
                                     "question") name it; re-run to continue

The object has the same shape as the 'gh optivem implement --headless' result;
see docs/cli-reference.md, "Headless result". Each story's own result is the
JSON line its 'implement' child printed before this final one.`,
		Example: `  gh optivem kickoff --description "An online shop for a small bookstore: customers browse books and place orders, the owner manages prices and stock."
  gh optivem kickoff --description-file idea.txt --mockups ./mockups   # from an idea transcript and your own mockups
  gh optivem kickoff                              # resume at the next phase
  gh optivem kickoff --ui                         # review and approve in the browser
  gh optivem kickoff --approve                    # approve the phase waiting at its checkpoint
  gh optivem kickoff --no-commit                  # approve without committing
  gh optivem kickoff --feedback "show the stock on the book page"
  gh optivem kickoff --redo mockup                # reopen the mockups; later approvals are dropped
  gh optivem kickoff --redo mockup --from-scratch # delete the mockups and start them again, or switch to your own
  gh optivem kickoff --autopilot                  # build all stories unattended
  gh optivem kickoff --status                     # show progress only
  gh optivem kickoff remove-sample                # remove the greeting sample once your first story is green`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem kickoff", "it replaces the shop sample of a system scaffold with the user's own product, and a kind: component project has no sample to replace")
			err := runKickoff(cmd, f)
			if f.autopilot {
				// An autopilot run is for a caller with no human at the
				// terminal: it always ends with the headless result.
				code := finishKickoffAutopilot(cmd.OutOrStdout(), cmd.ErrOrStderr(), err)
				if code == driver.ExitCodePendingHuman {
					runExitHooks()
					os.Exit(code)
				}
			}
			exitOnError(err)
		},
	}
	cmd.Flags().StringVar(&f.description, "description", "", "Product description (a few informal sentences); written to docs/product.md")
	cmd.Flags().StringVar(&f.descriptionFile, "description-file", "", "Read the product description from this file (a few sentences, or a raw idea transcript such as a voice note or meeting); written to docs/product.md")
	cmd.Flags().StringVar(&f.mockups, "mockups", "", "Folder or .zip file of your own mockups (images or HTML), copied to docs/mockups; the mockups are built on them")
	cmd.Flags().BoolVar(&f.mockupsAsIs, "mockups-as-is", false, "With --mockups: use your mockups exactly as they are, no agent changes them")
	cmd.Flags().BoolVar(&f.fromScratch, "from-scratch", false, "With --redo mockup: delete the mockups (your own included, after you confirm) and start them again")
	cmd.Flags().BoolVar(&f.yes, "yes", false, "With --from-scratch: delete the listed mockups without asking (required without a terminal)")
	cmd.Flags().StringVar(&f.feedback, "feedback", "", "Feedback for the agent of the phase waiting at its checkpoint, in plain language")
	cmd.Flags().BoolVar(&f.approve, "approve", false, "Approve the phase waiting at its checkpoint without prompting")
	cmd.Flags().BoolVar(&f.noCommit, "no-commit", false, "Record the approvals of this run without committing the approved files; commit them yourself")
	cmd.Flags().StringVar(&f.redo, "redo", "", "Reopen an approval phase (mockup, use-case-diagram, use-cases); every later approval is dropped")
	cmd.Flags().BoolVar(&f.autopilot, "autopilot", false, "After the stories exist, run every story through the ATDD flow unattended")
	cmd.Flags().BoolVar(&f.status, "status", false, "Print the progress of each phase and exit")
	cmd.Flags().BoolVar(&f.ui, "ui", false, "Review and approve each step on a local page in your browser instead of the terminal")
	for _, other := range []string{"approve", "autopilot", "status"} {
		cmd.MarkFlagsMutuallyExclusive("ui", other)
	}

	phase := &cobra.Command{
		Use:    "phase <name>",
		Short:  "Run a single kickoff phase (debugging and tests)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			ph, err := kickoff.ParsePhase(args[0])
			exitOnError(err)
			opts, err := buildKickoffOptions(cmd, f)
			exitOnError(err)
			exitOnError(kickoff.RunPhase(cmd.Context(), opts, ph))
		},
	}
	cmd.AddCommand(phase, newKickoffRemoveSampleCmd())
	return cmd
}

// newKickoffRemoveSampleCmd implements `gh optivem kickoff remove-sample`
// (optivem/gh-optivem#501): it removes the greeting sample (UC-000) once the
// student's first own story is green. Never automatic.
func newKickoffRemoveSampleCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove-sample",
		Short: "Remove the greeting sample (UC-000) once your first own story is green",
		Long: `Remove the greeting sample (UC-000): its use case folder and its rows in the
use cases README, greeter's system code for the greeting, and its tests in
every language. Run it when you no longer need the sample as a reference; it
is never run for you.

What belongs to the sample comes from greeter itself, at the ref init copied
(template-ref in gh-optivem.yaml; a project without one uses the ref this
gh-optivem pins, and says so):
its sample manifest (sample-manifest.yaml) lists the sample's whole files and
folders, mapped to the layout init produced (keyed on the sample's own name, as
the UC-000 renumbering is, so your own use cases are never touched), and every
sample-only region of a shared file is marked with optivem-sample:begin /
optivem-sample:end comment lines, which are stripped.

It refuses before at least one of your kickoff stories is green: Done on the
board (closed on GitHub). In a multirepo project it works in every sibling
clone listed under repos: in gh-optivem.yaml; a listed clone that is not there
stops it, naming the clone, and nothing is deleted anywhere.

After deleting it runs, in each repo, the commit stage (gh optivem compile)
and greps for leftover sample references (greet, UC-000; greeter's
scripts/dry-run-sample-removal.allow lists the ones that may stay). A red
commit stage or a leftover reference is reported, naming the repo and the
failing files and lines, and the command exits non-zero; nothing is rolled
back, so you fix them and commit.`,
		Example: `  gh optivem kickoff remove-sample`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem kickoff remove-sample", "a kind: component project has no greeting sample")
			exitOnError(runKickoffRemoveSample(cmd))
		},
	}
}

// printSampleReminder prints the one-line reminder of `kickoff
// remove-sample` once an own story is green and the sample is still there. It
// never deletes anything; a failed check is said on stderr, not fatal.
func printSampleReminder(cmd *cobra.Command, w io.Writer, l kickoff.Layout, pub kickoff.Publisher) {
	hint, err := kickoff.SampleReminder(cmd.Context(), l, pub)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "gh optivem: could not check whether the greeting sample can be removed: %v\n", err)
		return
	}
	if hint != "" {
		fmt.Fprintln(w, hint)
	}
}

// printImplementSampleReminder prints the remove-sample reminder at the end of
// a successful `implement` run, on stderr so a headless result stays the last
// line of stdout. A project without kickoff stories prints nothing.
func printImplementSampleReminder(cmd *cobra.Command, cfg *projectconfig.Config, cfgPath string) {
	if cfg == nil || cfgPath == "" || cfg.IsComponent() {
		return
	}
	root := filepath.Dir(cfgPath)
	layout := kickoff.Layout{Root: root, UseCases: cfg.UseCasesPath()}
	there, err := kickoff.HasGreetingSample(layout)
	if err == nil && !there {
		return
	}
	pub, err := kickoffPublisher(cfg, root)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "gh optivem: could not check whether the greeting sample can be removed: %v\n", err)
		return
	}
	printSampleReminder(cmd, cmd.ErrOrStderr(), layout, pub)
}

func runKickoffRemoveSample(cmd *cobra.Command) error {
	cfg, cfgPath, err := loadProjectConfigForRunner()
	if err != nil {
		return err
	}
	root := filepath.Dir(cfgPath)
	layout := kickoff.Layout{Root: root, UseCases: cfg.UseCasesPath()}
	pub, err := kickoffPublisher(cfg, root)
	if err != nil {
		return err
	}
	sample, err := kickoff.SampleLayoutFor(cfg, layout, func(lang string) ([]string, error) {
		m, _, err := config.LoadTemplateManifest("")
		if err != nil {
			return nil, err
		}
		return m.FrontendFrameworks(config.ArchMultitier, lang), nil
	})
	if err != nil {
		return err
	}
	clones, err := kickoff.SampleClonesFor(cfg, root)
	if err != nil {
		return err
	}
	return kickoff.RemoveSample(cmd.Context(), kickoff.RemoveSampleOptions{Layout: layout, Sample: sample, Clones: clones, TemplateRef: cfg.TemplateRef, Publisher: pub, Stdout: cmd.OutOrStdout()})
}

func runKickoff(cmd *cobra.Command, f *kickoffFlags) error {
	opts, err := buildKickoffOptions(cmd, f)
	if err != nil {
		return err
	}
	if f.redo != "" {
		ph, err := kickoff.ParseRedoPhase(f.redo)
		if err != nil {
			return err
		}
		opts.Redo = ph
	}
	if f.status {
		prog, err := kickoff.LoadProgress(opts.Layout)
		if err != nil {
			return err
		}
		st, err := kickoff.Detect(opts.Layout, prog, kickoff.Probes{})
		if err != nil {
			return err
		}
		fmt.Fprint(cmd.OutOrStdout(), st.Describe())
		printSampleReminder(cmd, cmd.OutOrStdout(), opts.Layout, opts.Publisher)
		return nil
	}
	if f.ui {
		return ui.Run(cmd.Context(), opts, openInBrowser)
	}
	return kickoff.Run(cmd.Context(), opts)
}

func buildKickoffOptions(cmd *cobra.Command, f *kickoffFlags) (kickoff.Options, error) {
	cfg, cfgPath, err := loadProjectConfigForRunner()
	if err != nil {
		return kickoff.Options{}, err
	}
	root := filepath.Dir(cfgPath)
	layout := kickoff.Layout{Root: root, UseCases: cfg.UseCasesPath()}
	if err := kickoff.MigrateLegacyDiagram(layout, cmd.OutOrStdout()); err != nil {
		return kickoff.Options{}, err
	}

	if err := kickoff.MigrateLegacyPrototype(layout, cmd.OutOrStdout()); err != nil {
		return kickoff.Options{}, err
	}

	pub, err := kickoffPublisher(cfg, root)
	if err != nil {
		return kickoff.Options{}, err
	}
	user, err := kickoffUser(root)
	if err != nil {
		return kickoff.Options{}, err
	}
	resolved := cmdctx.Approval(cmd)
	return kickoff.Options{
		Layout:      layout,
		Stdin:       os.Stdin,
		Stdout:      cmd.OutOrStdout(),
		Interactive: isatty.IsTerminal(os.Stdin.Fd()),
		Feedback:    f.feedback,
		Approve:     f.approve,
		Autopilot:   f.autopilot,
		Description: kickoff.DescriptionInput{Text: f.description, File: f.descriptionFile},
		Mockups:     f.mockups,
		MockupsAsIs: f.mockupsAsIs,
		FromScratch: f.fromScratch,
		Yes:         f.yes,
		Agents: kickoff.AgentRunner{
			Layout: layout,
			Claude: clauderun.NewClaudeRunner(),
			Stdout: cmd.OutOrStdout(),
			Stderr: cmd.ErrOrStderr(),
		},
		Publisher: pub,
		Implement: kickoff.ExecImplement(root, cmd.OutOrStdout(), cmd.ErrOrStderr()),
		Confirm: func(prompt string) (bool, error) {
			return approval.Confirm(resolved, approval.CategoryHuman, os.Stdin, cmd.OutOrStdout(), prompt)
		},
		Commits:  kickoff.GitCommitter{Root: root},
		NoCommit: f.noCommit,
		User:     user,
	}, nil
}

// kickoffPublisher picks the tracker adapter for the project. Stories are
// created in the acceptance-test repo (the repo `implement` works in).
func kickoffPublisher(cfg *projectconfig.Config, root string) (kickoff.Publisher, error) {
	switch cfg.Project.Provider {
	case projectconfig.ProviderGitHub:
		repo := cfg.SystemTest.Repo
		if repo == "" {
			repos := cfg.Repos()
			if len(repos) == 0 {
				return nil, fmt.Errorf("gh-optivem.yaml declares no repo to create stories in (system-test.repo)")
			}
			repo = repos[0]
		}
		return kickoff.GitHubPublisher{GH: kickoff.ExecGH{}, Repo: repo}, nil
	case projectconfig.ProviderMarkdown:
		board := cfg.Project.URL
		if !filepath.IsAbs(board) {
			board = filepath.Join(root, board)
		}
		return kickoff.MarkdownPublisher{BoardDir: board}, nil
	}
	return nil, fmt.Errorf("project.provider %q is not supported by kickoff (want %q or %q)", cfg.Project.Provider, projectconfig.ProviderGitHub, projectconfig.ProviderMarkdown)
}

// kickoffUser names the approver recorded in gh-optivem-progress.yaml.
func kickoffUser(root string) (string, error) {
	out, err := exec.Command("git", "-C", root, "config", "user.name").Output()
	if name := strings.TrimSpace(string(out)); err == nil && name != "" {
		return name, nil
	}
	return "", fmt.Errorf("git config user.name is not set: kickoff records who approved each phase")
}

// finishKickoffAutopilot prints the headless result, the last line of stdout,
// for a `kickoff --autopilot` run and returns the exit code of its outcome:
// 0 done, 1 failed, driver.ExitCodePendingHuman for needs-approval (a kickoff
// checkpoint, or a story whose implement child exited needs-approval). The
// caller prints the error and exits for the failed case.
func finishKickoffAutopilot(stdout, stderr io.Writer, runErr error) int {
	report := kickoffAutopilotReport(runErr)
	if err := report.Write(stdout); err != nil {
		fmt.Fprintf(stderr, "gh optivem: write headless result: %v\n", err)
	}
	return report.ExitCode()
}

// kickoffAutopilotReport maps the run's error to the shared headless result.
func kickoffAutopilotReport(runErr error) driver.RunReport {
	if runErr == nil {
		return driver.RunReport{Result: driver.ResultDone}
	}
	var na *kickoff.NeedsApprovalError
	if errors.As(runErr, &na) {
		return driver.RunReport{Result: driver.ResultNeedsApproval, Gate: na.Gate, Question: na.Question}
	}
	var ie *kickoff.ImplementError
	if errors.As(runErr, &ie) {
		if ie.ExitCode == driver.ExitCodePendingHuman {
			r := driver.RunReport{Result: driver.ResultNeedsApproval, Gate: ie.Story.ID, Error: runErr.Error()}
			var child driver.RunReport
			if json.Unmarshal([]byte(ie.Result), &child) == nil {
				if child.Gate != "" {
					r.Gate = child.Gate
				}
				r.Question = child.Question
			}
			return r
		}
		return driver.RunReport{Result: driver.ResultFailed, FailedStep: ie.Story.ID, Error: runErr.Error()}
	}
	return driver.NewFailedReport(0, "", runErr)
}

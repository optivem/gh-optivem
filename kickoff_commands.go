// kickoff_commands.go wires `gh optivem kickoff`: the step after `init` that
// takes a scaffolded repo from the shop sample to the user's own product. One
// public command resumes at the next incomplete phase (description, system context,
// prototype, use case diagram); the phases are also reachable through the hidden
// `kickoff phase <name>` subcommands for tests and debugging. It ends at the
// approved diagram, where use_case_commands.go goes on.
package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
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
	existingSystem  bool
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
	noUI            bool
	nextVersion     bool // of use-case
}

func newKickoffCmd() *cobra.Command { return newKickoffCmdWith(&kickoffFlags{}) }

func newKickoffCmdWith(f *kickoffFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "kickoff",
		Short: "Move a scaffolded repo from the shop sample to your own product",
		Long: `Take a freshly scaffolded repo (green on the shop sample) to your own product.

One command, run repeatedly: it reads what is already done and continues at the
next phase. Each phase ends at a checkpoint where you review and approve.

Kickoff first asks whether you start a new product or have an existing system,
and remembers the answer. The phases are the same for both:

  1. description       docs/product.md: the product name, what it is and what problem it solves, who uses it and what they want to achieve, and what is out of scope
  2. system-context    <use-cases-path>/system-context.md: the users of the product and the external systems it needs, and a diagram kickoff draws from the two lists
  3. use-case-diagram  <use-cases-path>/use-cases.md (default docs/use-cases): the list of use cases, drafted from the description and the system context, and a diagram of each area of the product that kickoff draws from it
  4. prototype         optional: throwaway HTML prototype of every screen in docs/prototype/ to agree on the screens, not the start of the product; try it, give feedback until you approve it

For an existing system the first drafts come from the code: the description, the
system context and the use cases here, and the narratives in 'gh optivem
use-case'. Kickoff asks you why the system exists and what is out of scope,
because the code can't tell. Use cases that are in use-cases.md already, or have a
narrative, are marked as existing. They keep their number, title, priority and
dependencies: a run that changes or drops one is refused, with its name. New ones
continue the numbering. --existing-system answers the question from the start,
and --existing-system=false says that it is a new product. Without a terminal and
without the option it is taken as a new product, or refused when there are use
cases already.

When you approved the diagram, kickoff asks whether to make a full prototype,
for example to show a client the whole product early. Without one kickoff is
complete, and it names the first use case to go on with; '--redo prototype'
adds one later. Without a terminal it asks nothing and makes none. Use
cases and stories are written one use case at a time, just before you build
them: see 'gh optivem use-case --help'.

On a terminal kickoff opens a review page in your browser: you see the steps,
review the description, system context, diagram and prototype there, and approve
or send feedback. The page is served only on this computer, for as long as the
command runs. --no-ui asks the same questions in the terminal instead. When the
page doesn't open in the browser, kickoff says why and goes on in the terminal.
Without a terminal, and with --approve, --status or --feedback, no page opens.
--ui opens it with --feedback or without a terminal too, and when no browser
opens it prints the address and waits for you to open it.

Once every step is approved, the page shows all steps to look at. It runs no
agent and changes nothing until you send a change to a step there, or choose
"Redo everything".

The description asks for each of these in its own field, or one by one in the
terminal; only what is out of scope can be left empty. The product name is
filled in with system-name from gh-optivem.yaml, and another name is saved only
in docs/product.md. --description and --description-file take one free text,
such as a transcript, and skip the questions.

When you choose a full prototype and there is none yet, kickoff asks whether you
already have mockups of your own, in a folder or a .zip file, and whether to use
them as they are or to build on them. --mockups and --mockups-as-is answer that
from the start, and choose the full prototype too.

The use case diagram and the prototype take the users and external systems from
the system context. One that is not in its lists is named and stops the approval:
add it with '--redo system-context', or have it changed. One that is listed and
not used is named too, and stops nothing. '--redo prototype'
improves the prototype you have; '--redo prototype --from-scratch' lists its files,
deletes them once you confirm, and asks about your own mockups again. Reopening
the system context or the use case diagram leaves the prototype as it is, but it
needs your approval again. Use cases you already wrote are left as they are, and
kickoff names them so you can check them.

The greeting sample stays: before your first use case is written it is
renumbered from UC-001 to UC-000 (its use case folder, the ids inside it and
its test tags), so your use cases start at UC-001. Once your first story is green,
remove it with 'gh optivem kickoff remove-sample' when you no longer need it
as a reference; --status then reminds you of the command.

Each step you approve is committed on its own: kickoff lists the files before
you answer, and never pushes. --no-commit records the approvals of that run but
leaves the commits to you. Approvals are recorded in gh-optivem-progress.yaml.
Editing approved content later marks that phase and every later one as needing re-approval.

In a project with a GitHub tracker one ticket shows the four steps and how far
each is. It is created with the first step and closed when kickoff is
complete. It only shows the progress: editing or closing it changes nothing in
kickoff, and a failed update is reported without stopping it.`,
		Example: `  gh optivem kickoff --description "An online shop for a small bookstore: customers browse books and place orders, the owner manages prices and stock."
  gh optivem kickoff --description-file idea.txt --mockups ./mockups   # from an idea transcript and your own mockups
  gh optivem kickoff --existing-system            # draft from the code of the system you have
  gh optivem kickoff                              # resume at the next phase, on the review page in the browser
  gh optivem kickoff --no-ui                      # review and approve in the terminal
  gh optivem kickoff --approve                    # approve the phase waiting at its checkpoint
  gh optivem kickoff --no-commit                  # approve without committing
  gh optivem kickoff --feedback "show the stock on the book page"
  gh optivem kickoff --redo system-context --feedback "the publisher sends the book data"   # change the users or external systems
  gh optivem kickoff --redo use-case-diagram         # reopen the diagram; the approval of the prototype is dropped
  gh optivem kickoff --redo prototype                # reopen the full prototype, or add one that was left out
  gh optivem kickoff --redo prototype --from-scratch # delete the prototype and start it again, or switch to your own
  gh optivem kickoff --status                     # show progress only
  gh optivem kickoff remove-sample                # remove the greeting sample once your first story is green`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem kickoff", "it replaces the shop sample of a system scaffold with the user's own product, and a kind: component project has no sample to replace")
			exitOnError(runKickoff(cmd, f))
		},
	}
	cmd.Flags().StringVar(&f.description, "description", "", "Product description as one free text, instead of answering the questions; written to docs/product.md")
	cmd.Flags().StringVar(&f.descriptionFile, "description-file", "", "Read the product description from this file (free text, or a raw idea transcript such as a voice note or meeting), instead of answering the questions; written to docs/product.md")
	cmd.Flags().BoolVar(&f.existingSystem, "existing-system", false, "The system exists already: draft from its code, and keep its use cases (=false: a new product); answers kickoff's first question")
	cmd.Flags().StringVar(&f.mockups, "mockups", "", "Folder or .zip file of your own mockups (images or HTML), copied to docs/prototype; the full prototype is built on them")
	cmd.Flags().BoolVar(&f.mockupsAsIs, "mockups-as-is", false, "With --mockups: use your mockups exactly as they are, no agent changes them")
	cmd.Flags().BoolVar(&f.fromScratch, "from-scratch", false, "With --redo prototype: delete the prototype (your own mockups included, after you confirm) and start it again")
	cmd.Flags().BoolVar(&f.yes, "yes", false, "With --from-scratch: delete the listed files without asking (required without a terminal)")
	cmd.Flags().StringVar(&f.feedback, "feedback", "", "Feedback for the agent of the phase waiting at its checkpoint, in plain language")
	cmd.Flags().BoolVar(&f.approve, "approve", false, "Approve the phase waiting at its checkpoint without prompting")
	cmd.Flags().BoolVar(&f.noCommit, "no-commit", false, "Record the approvals of this run without committing the approved files; commit them yourself")
	cmd.Flags().StringVar(&f.redo, "redo", "", "Reopen an approval phase (system-context, use-case-diagram, prototype); every later approval is dropped")
	cmd.Flags().BoolVar(&f.autopilot, "autopilot", false, "No longer builds anything: use 'gh optivem use-case' and 'gh optivem implement'")
	if err := cmd.Flags().MarkHidden("autopilot"); err != nil {
		panic(err) // the flag is defined on the line above
	}
	cmd.Flags().BoolVar(&f.status, "status", false, "Print the progress of each phase and exit")
	cmd.Flags().BoolVar(&f.ui, "ui", false, "Open the review page also with --feedback or without a terminal, and print its address and wait when no browser opens")
	cmd.Flags().BoolVar(&f.noUI, "no-ui", false, "Review and approve each step in the terminal instead of on the page in your browser")
	for _, other := range []string{"no-ui", "approve", "status"} {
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
		m, _, err := config.LoadTemplateManifest(cfg.TemplateRef) // empty: the binary's pin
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

// errAutopilotGone is the answer to --autopilot, which old scripts still pass.
var errAutopilotGone = errors.New("kickoff no longer builds the stories, so --autopilot does nothing: kickoff ends at the approved use case diagram. Write each use case and its stories with `gh optivem use-case UC-NNN`, then build the stories one at a time with `gh optivem implement <issue>`")

func runKickoff(cmd *cobra.Command, f *kickoffFlags) error {
	if f.autopilot {
		return errAutopilotGone
	}
	var redo kickoff.Phase
	if f.redo != "" {
		var err error
		if redo, err = kickoff.ParseRedoPhase(f.redo); err != nil {
			return err
		}
	}
	opts, err := buildKickoffOptions(cmd, f)
	if err != nil {
		return err
	}
	opts.Redo = redo
	if cmd.Flags().Changed("existing-system") {
		opts.ExistingSystem = &f.existingSystem
	}
	if f.status {
		prog, err := kickoff.LoadProgress(opts.Layout)
		if err != nil {
			return err
		}
		st, err := kickoff.Detect(opts.Layout, prog)
		if err != nil {
			return err
		}
		fmt.Fprint(cmd.OutOrStdout(), st.Describe())
		printSampleReminder(cmd, cmd.OutOrStdout(), opts.Layout, opts.Publisher)
		return nil
	}
	if !opensPage(f, opts.Interactive) {
		return kickoff.Run(cmd.Context(), opts)
	}
	err = ui.Run(cmd.Context(), opts, ui.Browser{Open: openInBrowser, Required: f.ui})
	if !errors.Is(err, ui.ErrNotOpened) {
		return err
	}
	fmt.Fprintf(opts.Stdout, "%v.\nKickoff goes on here in the terminal. To open the page yourself, stop and run `gh optivem kickoff --ui`: it prints the address and waits.\n\n", err)
	return kickoff.Run(cmd.Context(), opts)
}

// opensPage reports whether kickoff asks its questions on the review page: on
// a terminal it does, unless an option already answers or says otherwise. A
// run without a terminal has nobody to open the page for.
func opensPage(f *kickoffFlags, terminal bool) bool {
	return f.ui || terminal && !f.noUI && !f.approve && f.feedback == ""
}

// stdinIsTerminal is a variable so tests can stand in for the terminal.
var stdinIsTerminal = func() bool { return isatty.IsTerminal(os.Stdin.Fd()) }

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

	pub, err := kickoffPublisher(cfg, root)
	if err != nil {
		return kickoff.Options{}, err
	}
	user, err := kickoffUser(root)
	if err != nil {
		return kickoff.Options{}, err
	}
	code, err := systemCode(cfg, root)
	if err != nil {
		return kickoff.Options{}, err
	}
	resolved := cmdctx.Approval(cmd)
	return kickoff.Options{
		Layout:      layout,
		Stdin:       os.Stdin,
		Stdout:      cmd.OutOrStdout(),
		Interactive: stdinIsTerminal(),
		Feedback:    f.feedback,
		Approve:     f.approve,
		Description: kickoff.DescriptionInput{Text: f.description, File: f.descriptionFile},
		ProductName: cfg.SystemName,
		Code:        code,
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
		Ticket:    kickoff.NewProgressTicket(pub),
		Confirm: func(prompt string) (bool, error) {
			return approval.Confirm(resolved, approval.CategoryHuman, os.Stdin, cmd.OutOrStdout(), prompt)
		},
		Commits:  kickoff.GitCommitter{Root: root},
		NoCommit: f.noCommit,
		User:     user,

		NextVersion: f.nextVersion,
		FileURL:     func(rel string) (string, error) { return projectFileURL(root, rel) },
	}, nil
}

// systemCode is where the code of the system is on this computer. Whether it is
// there is checked when an agent needs it.
func systemCode(cfg *projectconfig.Config, root string) ([]kickoff.CodeFolder, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	var out []kickoff.CodeFolder
	for _, t := range cfg.SystemTiers() {
		clone, err := repolocator.Clone(cfg, t.Repo, root)
		if err != nil {
			return nil, fmt.Errorf("find the code of %s: %w", t.Key, err)
		}
		out = append(out, kickoff.CodeFolder{Tier: t.Key, Repo: t.Repo, Clone: clone, Path: t.Path})
	}
	return out, nil
}

// projectFileURL is the address on GitHub of a file of the project in root, on
// the default branch of root's own repo.
func projectFileURL(root, rel string) (string, error) {
	slug, err := repoSlug(root)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("git", "-C", root, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return "", fmt.Errorf("find %s in its git repo: %w", root, err)
	}
	return (&url.URL{Scheme: "https", Host: "github.com", Path: "/" + slug + "/blob/HEAD/" + strings.TrimSpace(string(out)) + rel}).String(), nil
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

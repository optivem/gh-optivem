// gh-optivem: A gh CLI extension for pipeline project management.
//
// Usage:
//
//	Monolith:
//	  gh optivem init --owner acme --system-name "Page Turner" --repo page-turner \
//	      --arch monolith --monolith-lang java
//
//	Multitier:
//	  gh optivem init --owner acme --system-name "Page Turner" --repo page-turner \
//	      --arch multitier --backend-lang java --frontend-lang typescript
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/devworkflow/workspace"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
	"github.com/optivem/gh-optivem/internal/kernel/cmdctx"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
	"github.com/optivem/gh-optivem/internal/kernel/version"
	"github.com/optivem/gh-optivem/internal/scaffolding/steps"
)

// bugReportLogMaxBytes is the inline log budget for a filed issue body.
// GitHub caps issue bodies at 65,536 chars; 50 KB leaves comfortable room
// for the metadata block plus the <details> wrapper. The whole log is
// embedded when it fits; otherwise the trailing 50 KB (trimmed to the next
// newline) is embedded with a "truncated" note.
const bugReportLogMaxBytes = 50 * 1024

const separator = "=========================================="

// projectConfigPath holds the value of the persistent root --config / -c
// flag (or empty when the user didn't pass it). Read by every subcommand
// that needs to locate gh-optivem.yaml — they pass it through
// projectconfig.ResolvePath for the flag > env > default cascade.
var projectConfigPath string

// autoFlag / confirmFlag back the root-level --auto / --confirm persistent
// flags. They feed approval.Resolve in PersistentPreRunE; the resulting
// Resolved is stashed on cmd.Context() via cmdctx.WithApproval so every
// y/n confirmation site reads the same policy snapshot regardless of
// where in the command tree it sits.
var (
	autoFlag    bool
	confirmFlag string
)

type stepDef struct {
	name      string
	phase     string
	alwaysRun bool
	// failHard short-circuits the whole pipeline on failure: subsequent steps
	// are skipped even if they are alwaysRun. Used by lint-style steps where a
	// failure means the local scaffold is broken and pushing it would just
	// publish bad output (e.g. invalid YAML in a scaffolded workflow).
	failHard bool
	fn       func()
}

func main() {
	// Handle --version before Cobra and asset-sync. One Write so a
	// downstream `| head -n 1` can't trigger SIGPIPE mid-template (Cobra's
	// text/template emits the value and the trailing newline as separate
	// syscalls; the second one races with head's exit). Also keeps
	// --version side-effect-free — no filesystem sync; its one outside
	// call is the time-limited latest-release lookup.
	for _, a := range os.Args[1:] {
		if a == "--" {
			break
		}
		if a == "--version" {
			io.WriteString(os.Stdout, version.Full()+"\n")
			// On stderr, so scripts that read the version from stdout see
			// only the two lines above.
			io.WriteString(os.Stderr, latestLine(version.Version, ghLatestRelease, releaseLookupTimeout)+"\n")
			return
		}
	}

	// Load the user-level .env before Cobra parses flags or any subcommand
	// reads os.Getenv for credentials. A real exported env var always wins
	// (LoadEnvFile only fills empty keys), so this is purely additive — it
	// lets an operator carry the credential set in one portable file with no
	// terminal restart, without changing behaviour when the vars are already
	// exported. Runs after the --version short-circuit to keep --version
	// side-effect-free. Absent file is a silent no-op; a read error (e.g.
	// permissions) is a non-fatal stderr note since log isn't initialised yet.
	if path, err := config.UserEnvFilePath(); err == nil {
		if _, err := config.LoadEnvFile(path); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not read %s: %v\n", path, err)
		}
	}

	// Show subcommands in registration order (workflow order), not alphabetical.
	// e.g. `config` lists init → validate → preflight, the sequence a user runs.
	cobra.EnableCommandSorting = false

	root := newRootCmd()
	root.SetArgs(rewriteWorkspaceArgs(os.Args[1:]))
	if err := root.Execute(); err != nil {
		// A flag or argument error on `init --json` happens before init runs;
		// still give `| jq` an error object instead of empty input.
		if initJSONRequested(os.Args[1:]) {
			_ = writeInitErrorJSON(realStdout, err.Error(), nil)
		}
		os.Exit(exitCodeOf(err))
	}
}

// newRootCmd builds the top-level `optivem` Cobra command and attaches every
// subcommand. Cobra handles --help/-h on every level, --version at the root,
// shell completion (via the auto-added `completion` subcommand), and unknown-
// subcommand suggestions. Subcommands still call os.Exit on validation
// failures, so Execute returns an error only for Cobra-level problems
// (unknown flag, malformed args).
func newRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "optivem",
		Short:   "Scaffold and operate Optivem pipeline projects",
		Version: version.Full(),
		// Subcommands print their own usage on validation errors via log.FatalExit;
		// avoid double-printing usage when Cobra returns an error.
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return resolveApprovalForCmd(cmd)
		},
	}
	cmd.SetVersionTemplate("{{.Version}}\n")
	// Pre-register --version without the -v shorthand so `init -v` keeps
	// resolving to --verbose. Cobra's InitDefaultVersionFlag detects the
	// flag is already present and skips adding its default `-v` alias.
	cmd.Flags().Bool("version", false, "Print version and exit")
	cmd.PersistentFlags().StringVarP(&projectConfigPath, "config", "c", "",
		"Path to gh-optivem.yaml (default: $GH_OPTIVEM_CONFIG or ./gh-optivem.yaml)")
	// --workspace is persistent at root because the cross-repo verbs
	// (commit / sync / actions / lint-history / stale-branches) all
	// consume it identically via workspace.Resolve. The flag is keyed off
	// the var in cross_repo_commands.go so the verbs read the same value
	// regardless of where in the command tree they were invoked from.
	cmd.PersistentFlags().StringVar(&workspaceFlagValue, "workspace", "",
		"Cross-repo verbs: operate on every repo of the workspace instead of just the current repo. Bare --workspace finds the *.code-workspace file via $"+workspace.EnvVar+" or a walk-up from CWD; --workspace <dir> names the directory holding it")
	cmd.PersistentFlags().Lookup("workspace").NoOptDefVal = workspace.FlagAll
	cmd.PersistentFlags().BoolVar(&autoFlag, "auto", false,
		"Auto-approve approvals below the --confirm threshold tier. Defaults to --confirm=human (truly autonomous). Env: "+approval.EnvAuto+".")
	cmd.PersistentFlags().StringVar(&confirmFlag, "confirm", "",
		"Threshold tier under --auto: this tier and above still prompt; lower tiers auto-yes. Valid: command, system-agent, test-agent, system-commit, test-commit, human. Default when --auto is set: human. Env: "+approval.EnvConfirm+".")

	// Help-text grouping. Without these, the new root verbs would
	// interleave alphabetically with the project verbs and the visual
	// distinction the rename creates would be lost. See plan decisions
	// log (2026-05-15) for the group choices.
	const (
		groupProjectOps   = "project"
		groupCrossRepoOps = "cross-repo"
		groupOther        = "other"
	)
	cmd.AddGroup(
		&cobra.Group{ID: groupProjectOps, Title: "Project ops (operate on the scaffolded project rooted at gh-optivem.yaml):"},
		&cobra.Group{ID: groupCrossRepoOps, Title: "Cross-repo ops (operate on the current repo; --workspace opts into every repo of the workspace):"},
		&cobra.Group{ID: groupOther, Title: "Other:"},
	)

	// withGroup attaches a GroupID to a command before AddCommand sees it.
	// Tiny helper to keep the AddCommand block readable.
	withGroup := func(c *cobra.Command, group string) *cobra.Command {
		c.GroupID = group
		return c
	}

	cmd.AddCommand(
		// Project ops — operate on the scaffolded project (one
		// gh-optivem.yaml, one repo or multitier-bundle). Nouns first
		// (system + the two `*-test` levels), then the bare for-all
		// aggregate verbs (compile / test) — see plan 20260624-1221.
		withGroup(newInitCmd(), groupProjectOps),
		withGroup(newConfigCmd(), groupProjectOps),
		withGroup(newExternalSystemCmd(), groupProjectOps),
		withGroup(newSystemCmd(), groupProjectOps),
		withGroup(newSystemTestCmd(), groupProjectOps),
		withGroup(newComponentTestCmd(), groupProjectOps),
		withGroup(newCompileCmd(), groupProjectOps),
		withGroup(newSonarCmd(), groupProjectOps),
		withGroup(newTestAggregateCmd(), groupProjectOps),
		withGroup(newDoctorCmd(), groupProjectOps),
		withGroup(newTemplateCmd(), groupProjectOps),
		withGroup(newSpecCmd(), groupProjectOps),
		withGroup(newDocsCmd(), groupProjectOps),
		withGroup(newKickoffCmd(), groupProjectOps),
		withGroup(newUseCaseCmd(), groupProjectOps),
		withGroup(newCharacterizeCmd(), groupProjectOps),
		withGroup(newMigrateCmd(), groupProjectOps),

		// Cross-repo ops — current repo by default, every workspace repo
		// with --workspace. See cross_repo_commands.go.
		withGroup(newCommitCmd(), groupCrossRepoOps),
		withGroup(newSyncCmd(), groupCrossRepoOps),
		withGroup(newActionsCmd(), groupCrossRepoOps),
		withGroup(newDashboardCmd(), groupCrossRepoOps),
		withGroup(newRateLimitCmd(), groupCrossRepoOps),
		withGroup(newTicketsCmd(), groupCrossRepoOps),
		withGroup(newCodeReviewCmd(), groupCrossRepoOps),
		withGroup(newWorkspaceCmd(), groupCrossRepoOps),
		// Hidden TBD-discipline reports — same scope cascade, but Hidden
		// at the root surface until their placement is decided. See
		// plan "Deferred follow-ups".
		withGroup(newLintHistoryCmd(), groupCrossRepoOps),
		withGroup(newStaleBranchesCmd(), groupCrossRepoOps),

		// Other — verbs that don't fit the above two buckets cleanly.
		withGroup(newImplementCmd(), groupOther),
		withGroup(newOrchestrateCmd(), groupOther),
		withGroup(newSessionCmd(), groupOther),
		withGroup(newRunCmd(), groupOther),
		withGroup(newProcessCmd(), groupOther),
		withGroup(newArchitectureCmd(), groupOther),
		withGroup(newEnvironmentCmd(), groupOther),
		withGroup(newCloudCmd(), groupOther),
		withGroup(newBranchCmd(), groupOther),
		withGroup(newPrCmd(), groupOther),
		withGroup(newPushCmd(), groupOther),
		withGroup(newHooksCmd(), groupOther),
		withGroup(newVersionCmd(), groupOther),
		withGroup(newCleanupCmd(), groupOther),
		// `output` is the machine-facing ATDD agent output channel.
		// Called by an agent from inside its dispatched subprocess; not
		// useful to operators outside that context. Kept in groupOther
		// for visibility (the `gh optivem output --help` text spells out
		// the env-var dispatch contract for anyone who finds it).
		withGroup(newOutputCmd(), groupOther),
		// Hidden PreToolUse path hook every agent dispatch runs with
		// (optivem/gh-optivem#285). See agent_hook_commands.go.
		newAgentHookCmd(),
	)
	return cmd
}

// newInitCmd builds the `init` subcommand. Project-stable values
// (owner, repo, system-name, arch, repo-strategy, langs, paths,
// project-url, license) come from gh-optivem.yaml. When the file
// is missing on a TTY, init drops into the same interactive prompt as
// `gh optivem config init` and writes the file in place. The init
// command surface itself is per-invocation flags only.
func newInitCmd() *cobra.Command {
	f := &config.RawFlags{}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Scaffold a new pipeline project",
		Long: `Scaffold a new pipeline project: create the GitHub repo(s), apply the shop
template with naming substitutions, wire up the SonarCloud project(s), and
verify the pipeline up to the requested --verify-level.

Project-stable values are read from gh-optivem.yaml. On a TTY, a missing
file drops into the same interactive prompt as ` + "`gh optivem config init`" + `
(owner/repo, system-name, arch, repo-strategy, lang, project-url) and the
file is written in place before scaffolding continues. The init command
itself only takes per-invocation flags — verify-level, workdir, etc.

The interactive prompt also asks for the branching strategy: trunk-based
(the default), scaled-trunk-based or feature-branching; --branching-strategy
sets it in scripts. It is written to .claude/optivem.json (branchingStrategy)
in every scaffolded repo, and a value already there is kept. A trunk-based
project in a public repo also gets a GitHub ruleset that refuses the creation
of every branch except the default one; a private repo gets none.

If project.url is empty, init tracks the scaffolded repository's issues
(native issue statuses) and writes its URL into gh-optivem.yaml. No GitHub
Projects board is created.

Every scaffolded repo that has a pipeline gets the workflow
.github/workflows/pipeline-bug.yml, which files a P0 Bug in that repo when one
of its pipelines fails on the default branch or on a pushed tag, and closes it
once green.

By default init fails if any target repository already exists. To adopt
existing repositories, pass --overwrite: it opts in to reusing existing
repos and remote resources (environments, labels, variables, ruleset,
SonarCloud projects), adding NEW files and replacing files that clash with
the scaffold. init then prints a preview (NEW / OVERWRITE / KEPT files and
remote create/reuse/differs) and asks for confirmation before anything is
written; the scaffold is pushed directly to the default branch, which must
be main. --yes skips the confirmation prompt only (the preview is still
printed, and --overwrite is still required). --dry-run (requires
--overwrite and that every target repo exists) prints the preview and exits
without writing anything; add --verbose for full per-file diffs. Without
--yes, a non-interactive run cannot confirm and fails.

--json prints the final summary as one JSON object on stdout (system,
repository, actions, backend_repo, frontend_repo, system_repo, errors,
duration_seconds, pipeline_bug_workflows) instead of the summary table; the banner, step output and
success message then go to stderr, so the output can be piped straight into
jq. When init stops before the summary (--dry-run, a declined preview, a fatal
error) stdout carries {"error": "..."} instead, never empty input.`,
		Example: `  gh optivem init
  gh optivem init --overwrite --dry-run
  gh optivem init --overwrite
  gh optivem init --json | jq -r .repository`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			// `init` scaffolds a whole SUT from the shop template — repos,
			// compose stack, system-test tier, pipeline workflows. That is
			// kind: system by definition, permanently; there is no component
			// shape of this verb to defer. A component config is authored by
			// `gh optivem config init --kind component` or by hand.
			armInitJSON(f)
			if err := requireSystemKind("gh optivem init", "it scaffolds a whole system under test from the template, which is a kind: system operation by definition; author a component config with `gh optivem config init --kind component` instead"); err != nil {
				_ = writeInitErrorJSON(jsonSummaryOut, err.Error(), nil)
				exitOnError(err)
			}
			runInit(cmd, f)
		},
	}
	config.BindInitFlags(cmd, f)
	return cmd
}

// loadProjectConfigForInit resolves the gh-optivem.yaml path using the
// shared flag > env > default cascade and produces a *projectconfig.Config
// for init to consume. The cascade has two halves keyed off
// projectconfig.ResolvePath's explicit return; see loadExplicitProjectConfig
// and loadDefaultProjectConfig for what each half does.
func loadProjectConfigForInit(flagPath string, f *config.RawFlags) (*projectconfig.Config, string, error) {
	if f.BranchingStrategy != "" {
		if msg := config.ValidateBranchingStrategy(f.BranchingStrategy); msg != "" {
			return nil, "", fmt.Errorf("--branching-strategy %s", msg)
		}
	}
	path, explicit := projectconfig.ResolvePath(flagPath)
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fmt.Errorf("resolve absolute path for %s: %w", path, err)
	}

	if explicit {
		return loadExplicitProjectConfig(abs, f)
	}
	return loadDefaultProjectConfig(abs, f)
}

// loadExplicitProjectConfig handles the case where the operator passed
// --config / -c, or set GH_OPTIVEM_CONFIG: write the YAML at that path if
// missing + YAML-affecting flags supplied; prompt-and-write at that path if
// missing + TTY; terse MissingFileError otherwise. The operator chose the
// on-disk location, so we always materialize there. Returns sourcePath =
// the absolute path so the project-board step can write the auto-created
// URL back into the same file.
func loadExplicitProjectConfig(abs string, f *config.RawFlags) (*projectconfig.Config, string, error) {
	if _, statErr := os.Stat(abs); errors.Is(statErr, fs.ErrNotExist) && hasYAMLAffectingFlags(f) {
		if _, err := configinit.Run(f, abs, false); err != nil {
			return nil, "", err
		}
	} else if err := configinit.EnsureExistsFor(abs, f.BranchingStrategy); err != nil {
		return nil, "", err
	}
	pc, err := configcheck.LoadFromPathAnySchemaVersion(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", projectconfig.MissingFileError(abs)
		}
		return nil, "", err
	}
	return pc, abs, nil
}

// loadDefaultProjectConfig handles the CWD/gh-optivem.yaml, no flag, no env
// var case: keep the config in memory and let steps.WriteOptivemYAML be the
// sole on-disk writer (inside the scaffold dir). Pre-existing CWD files are
// still loaded and respected — operator-authored input is never silently
// relocated. Returns sourcePath = "" for the in-memory cases so downstream
// guards on SourceConfigPath == "" short-circuit correctly.
func loadDefaultProjectConfig(abs string, f *config.RawFlags) (*projectconfig.Config, string, error) {
	if _, statErr := os.Stat(abs); statErr == nil {
		pc, err := configcheck.LoadFromPathAnySchemaVersion(abs)
		if err != nil {
			return nil, "", err
		}
		return pc, abs, nil
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return nil, "", statErr
	}
	if hasYAMLAffectingFlags(f) {
		pc, err := configinit.BuildConfig(f)
		return pc, "", err
	}
	pc, _, err := configinit.EnsureExistsOrBuild(abs, f)
	return pc, "", err
}

// resolveBranchingStrategy settles f.BranchingStrategy for init: the flag or
// the interactive answer, else the one .claude/optivem.json names next to the
// loaded gh-optivem.yaml (written there by config init), else trunk-based.
func resolveBranchingStrategy(f *config.RawFlags, sourcePath string) error {
	if f.BranchingStrategy != "" {
		return nil
	}
	if sourcePath != "" {
		declared, err := pluginsettings.DeclaredBranchingStrategy(filepath.Dir(sourcePath))
		if err != nil {
			return err
		}
		f.BranchingStrategy = declared
	}
	if f.BranchingStrategy == "" {
		f.BranchingStrategy = pluginsettings.TrunkBased
	}
	return nil
}

// hasYAMLAffectingFlags reports whether the operator supplied the minimum
// set of YAML-affecting flags `configinit.Run` needs to write a fresh
// gh-optivem.yaml. ValidateAndDeriveForYAML rejects anything less; checking
// here lets the CI path skip the interactive prompt without false-positiving
// when only a stray --license was passed.
func hasYAMLAffectingFlags(f *config.RawFlags) bool {
	return f != nil &&
		f.Owner != "" &&
		f.Repo != "" &&
		f.SystemName != "" &&
		f.Arch != "" &&
		f.RepoStrategy != ""
}

func runInit(cmd *cobra.Command, f *config.RawFlags) {
	// In JSON mode stdout carries only the summary object: everything else
	// (prompts, banner, step output, subprocess output, log lines) is routed
	// to stderr, and the summary is written to the real stdout at the end.
	armInitJSON(f)
	summaryOut := jsonSummaryOut
	pc, sourcePath, err := loadProjectConfigForInit(projectConfigPath, f)
	if err != nil {
		log.FatalExit(err.Error())
	}
	if err := resolveBranchingStrategy(f, sourcePath); err != nil {
		log.FatalExit(err.Error())
	}
	sourceProjectURLWasEmpty := pc.Project.URL == ""
	if err := config.FillRawFlagsFromYAML(f, pc); err != nil {
		log.FatalExit(err.Error())
	}
	cfg := config.ParseAndValidate(cmd, f)
	cfg.SourceConfigPath = sourcePath
	cfg.SourceProjectURLWasEmpty = sourceProjectURLWasEmpty
	if err := log.Init(cfg.Verbose, cfg.Quiet, cfg.LogFile); err != nil {
		log.FatalExit(err.Error())
	}
	defer log.Close()
	// The verify steps hold the stack lock from Start to Stop/Clean. executeSteps
	// releases it when the steps end (also after a failed step, whose Stop/Clean
	// are skipped); this defer covers a panic that escapes it. Deliberately no
	// onExit hook: that would install the shared signal handler and change
	// init's Ctrl-C behaviour.
	defer steps.ReleaseVerifyStackLock()

	// Print update notice if a newer release is available. Notify-only — the
	// user upgrades explicitly via `gh extension upgrade optivem`.
	checkForUpdate(version.Version, ghLatestRelease, releaseLookupTimeout)

	gh := shell.NewGitHub(cfg.FullRepo)
	sc := shell.NewSonarCloud(cfg.SonarToken, pc.Sonar.Organization)

	printBanner(cfg, pc)

	// failureNote is captured by the Commit-and-push closure so, if an earlier
	// step failed, the commit message can flag the push as a partial scaffold.
	var failureNote string
	allSteps := buildSteps(cfg, pc, gh, sc, &failureNote)
	errors, totalDuration := executeSteps(allSteps, &failureNote)

	printSummary(cfg, errors, totalDuration, summaryOut)

	// Keep the local scaffold dir on failure so it can be inspected.
	if errors > 0 {
		cfg.KeepLocal = true
	}
	steps.Cleanup(cfg)

	if errors > 0 {
		os.Exit(1)
	}
}

// Phase labels — printed as section headers by executeSteps when the phase changes.
const (
	phasePrepare          = "Prepare"
	phaseSetupRepo        = "Setup repository"
	phaseApplyTemplate    = "Apply template"
	phasePreview          = "Preview"
	phaseSetupRemote      = "Setup remote resources"
	phasePushScaffold     = "Push scaffold"
	phaseLintScaffold     = "Lint scaffold"
	phaseVerifyLocal      = "Verify local"
	phaseVerifyCommit     = "Verify commit stage"
	phaseVerifyAcceptance = "Verify acceptance stage"
	phaseVerifyQA         = "Verify QA stage"
	phaseVerifyProduction = "Verify production stage"
	phaseFinalize         = "Finalize"
)

func buildSteps(cfg *config.Config, pc *projectconfig.Config, gh *shell.GitHub, sc *shell.SonarCloud, failureNote *string) []stepDef {
	allSteps := []stepDef{
		// PHASE: PREPARE — pull prerequisites (shop template) needed by all later phases
		{name: "Clone greeter template", phase: phasePrepare, fn: func() { steps.CloneTemplate(cfg) }},
		{name: "Check cloud system name", phase: phasePrepare, fn: func() { steps.WarnCloudSystemName(cfg) }},

		// PHASE: SETUP REPOSITORY — remote infra for this repo
		{name: "Create repositories", phase: phaseSetupRepo, fn: func() { steps.CreateRepos(cfg, gh) }},
		{name: "Setup environments", phase: phaseSetupRepo, fn: func() { steps.SetupEnvironments(cfg, gh) }},
		{name: "Seed labels", phase: phaseSetupRepo, fn: func() { steps.SeedLabels(cfg, gh) }},
		{name: "Setup variables and secrets", phase: phaseSetupRepo, fn: func() { steps.SetupVariablesAndSecrets(cfg, gh) }},

		// PHASE: APPLY TEMPLATE — clone, templatize locally
		// (Lint and push are split into their own phases below.)
		{name: "Clone repos", phase: phaseApplyTemplate, fn: func() { steps.CloneRepos(cfg, gh) }},
		{name: "Apply template", phase: phaseApplyTemplate, fn: func() { steps.ApplyTemplate(cfg) }},
		{name: "Replace repository references", phase: phaseApplyTemplate, fn: func() { steps.ReplaceRepoReferences(cfg) }},
		{name: "Replace namespaces", phase: phaseApplyTemplate, fn: func() { steps.ReplaceNamespaces(cfg) }},
		{name: "Replace system name", phase: phaseApplyTemplate, fn: func() { steps.ReplaceSystemName(cfg) }},
		{name: "Update README", phase: phaseApplyTemplate, fn: func() { steps.UpdateReadme(cfg) }},
		{name: "Write gh-optivem.yaml", phase: phaseApplyTemplate, fn: func() { steps.WriteOptivemYAML(cfg) }},
		{name: "Write branching strategy", phase: phaseApplyTemplate, fn: func() { steps.WriteBranchingStrategy(cfg) }},
		// After the replacements: it watches the workflows by their final names.
		{name: "Write pipeline-bug workflow", phase: phaseApplyTemplate, fn: func() { steps.WritePipelineBugWorkflow(cfg) }},
		{name: "Write LICENSE", phase: phaseApplyTemplate, fn: func() { steps.WriteLicense(cfg) }},
		{name: "Create SonarCloud projects", phase: phaseApplyTemplate, fn: func() { steps.CreateSonarCloudProjects(cfg, pc, sc) }},

		// Validation is grouped into the Apply template phase but runs last —
		// i.e. after Commit and push — so broken output is already visible in
		// the remote repo for troubleshooting.
		// steps.ValidateNoLeftoverTemplateRefs is deliberately not run here: over the
		// whole repo it still flags pre-existing shop-path comments in source and test
		// READMEs, so it would fail every scaffold. TestScaffoldAgainstTemplateCheckout
		// enforces the same forbidden refs on .github/ instead.
	}

	// ATDD assets no longer install per-repo — they live in gh-optivem's
	// embedded asset tree (runtime/agents/ + runtime/shared/, fed to the
	// agent subprocess via argv). Consumer repos hold zero ATDD assets on
	// disk. The --no-atdd flag is retained for backward compatibility but
	// is now a no-op at init time.

	allSteps = append(allSteps, stepDef{
		name:     "Verify push path filters",
		phase:    phaseApplyTemplate,
		failHard: true,
		fn:       func() { steps.VerifyPushPathsFilter(cfg) },
	})

	// Drift guard on the TypeScript migrations-path rewrite: fails before push
	// if a shop move left a MIGRATIONS_DIR pointing outside the scaffolded repo.
	allSteps = append(allSteps, stepDef{
		name:     "Verify migrations paths",
		phase:    phaseApplyTemplate,
		failHard: true,
		fn:       func() { steps.VerifyMigrationsPaths(cfg) },
	})

	// Drift guard on the Keycloak realm mount rewrite + docker/keycloak copy:
	// fails before push if a compose file mounts a realm file the repo lacks.
	allSteps = append(allSteps, stepDef{
		name:     "Verify Keycloak realm mounts",
		phase:    phaseApplyTemplate,
		failHard: true,
		fn:       func() { steps.VerifyKeycloakRealmMounts(cfg) },
	})

	allSteps = append(allSteps, stepDef{
		name:      "Commit and push",
		phase:     phasePushScaffold,
		alwaysRun: true,
		fn:        func() { steps.CommitAndPush(cfg, *failureNote) },
	})

	// After the push, so the default branch exists before every other branch is
	// refused. failHard: init stops when the ruleset cannot be created.
	allSteps = append(allSteps, stepDef{
		name:     "Add trunk-only ruleset",
		phase:    phasePushScaffold,
		failHard: true,
		fn:       func() { steps.AddTrunkOnlyRuleset(cfg) },
	})

	// Lint scaffolded workflows AFTER push so a broken scaffold lands on the
	// remote where the author can inspect it — students hitting init issues need
	// the bad state visible for troubleshooting, not aborted locally. failHard
	// still skips the downstream verify phases when lint fails. Runs even at
	// --verify-level=none — output correctness is part of the scaffold, not a
	// verify-level concern.
	allSteps = append(allSteps, stepDef{
		name:     "Verify scaffolded workflows",
		phase:    phaseLintScaffold,
		failHard: true,
		fn:       func() { steps.VerifyScaffoldWorkflows(cfg) },
	})

	allSteps = append(allSteps, buildVerifySteps(cfg, pc, gh)...)

	allSteps = append(allSteps,
		stepDef{name: "Print project registration", phase: phaseFinalize, fn: func() { steps.PrintRegistration(cfg) }},
	)

	if len(cfg.PreExistingRepos) > 0 {
		allSteps = withPreview(cfg, allSteps, previewStep(cfg, pc, sc), stepDef{
			name:  "Rewrite gh-optivem.yaml",
			phase: phaseSetupRemote,
			fn:    func() { steps.WriteOptivemYAML(cfg) },
		})
	}

	return allSteps
}

// remoteWriteSteps are the steps that write to GitHub or SonarCloud before the
// scaffold is pushed. When scaffolding into existing repositories they move
// behind the Preview phase so nothing remote is written before the operator
// has seen (and confirmed) what will change.
var remoteWriteSteps = map[string]bool{
	"Setup environments":          true,
	"Seed labels":                 true,
	"Setup variables and secrets": true,
	"Create SonarCloud projects":  true,
}

// withPreview inserts preview before the Push scaffold phase and moves the
// remote-write steps behind it (as phaseSetupRemote), followed by rewrite, which
// re-renders gh-optivem.yaml in its final form. It also
// adds the step that captures each existing repository's content right after
// cloning, which is what makes the preview exact.
func withPreview(cfg *config.Config, in []stepDef, preview, rewrite stepDef) []stepDef {
	var kept, moved []stepDef
	for _, s := range in {
		if remoteWriteSteps[s.name] {
			s.phase = phaseSetupRemote
			moved = append(moved, s)
			continue
		}
		kept = append(kept, s)
		if s.name == "Clone repos" {
			kept = append(kept, stepDef{
				name:     "Capture existing repository content",
				phase:    phaseApplyTemplate,
				failHard: true,
				fn:       func() { steps.CaptureExistingBaselines(cfg) },
			})
		}
	}
	moved = append(moved, rewrite)

	out := make([]stepDef, 0, len(in)+2)
	inserted := false
	for _, s := range kept {
		if !inserted && s.phase == phasePushScaffold {
			out = append(out, preview)
			out = append(out, moved...)
			inserted = true
		}
		out = append(out, s)
	}
	if !inserted {
		out = append(out, preview)
		out = append(out, moved...)
	}
	return out
}

// previewStep builds the Preview step: it renders the changes init would make
// to the existing repositories, then either exits 0 (--dry-run), aborts
// (declined or no way to confirm), or lets the run continue. It is failHard so
// a failed preview never reaches the push.
func previewStep(cfg *config.Config, pc *projectconfig.Config, sc *shell.SonarCloud) stepDef {
	return stepDef{
		name:     "Preview changes",
		phase:    phasePreview,
		failHard: true,
		fn: func() {
			outcome, err := steps.RunPreview(cfg, pc, sc, steps.DefaultPreviewIO())
			if err != nil {
				log.Fatalf("%v", err)
			}
			switch outcome {
			case steps.PreviewDryRun:
				_ = writeInitErrorJSON(jsonSummaryOut, "dry-run: nothing was written", cfg)
				steps.Cleanup(cfg)
				log.Close()
				os.Exit(0)
			case steps.PreviewDeclined:
				steps.Cleanup(cfg)
				log.FatalExit("Declined: nothing was pushed to the existing repositories")
			}
		},
	}
}

// verifyLevelOrder maps --verify-level values to a rank. A step runs when the
// configured level's rank is >= the step's minimum rank.
var verifyLevelOrder = map[string]int{
	"none":       0,
	"local":      1,
	"commit":     2,
	"acceptance": 3,
	"qa":         4,
	"release":    5,
}

// buildVerifySteps assembles the verify pipeline in a fixed order that mirrors
// the CI pipeline stages: local compile → local tests → local sonar → commit →
// acceptance (latest + legacy in parallel) → QA (stage + signoff) → production
// (QA and production only when the repo has GCP configuration, see CloudGate)
// → bump-patch-version (called downstream of prod-stage, verified explicitly)
// → cleanup (dry-run, schedule-only workflows only fire when init runs).
// Each step is gated by --verify-level; local tests and local sonar can
// additionally be skipped with --no-local-tests / --no-local-sonar, and legacy
// is dropped everywhere unless --include-legacy is set.
func buildVerifySteps(cfg *config.Config, pc *projectconfig.Config, gh *shell.GitHub) []stepDef {
	level := verifyLevelOrder[cfg.VerifyLevel]
	if level == 0 {
		log.Infof("Skipping workflow verification (--verify-level none)")
		return nil
	}

	var s []stepDef

	// Step 1: Compile system + tests. Runs at every level above none; the
	// workflow lint runs in phaseApplyTemplate before push, not here.
	s = append(s,
		stepDef{name: "Compile system", phase: phaseVerifyLocal, fn: func() { steps.VerifyCompileSystem(cfg) }},
		stepDef{name: "Compile tests", phase: phaseVerifyLocal, fn: func() { steps.VerifyCompileTests(cfg) }},
	)

	// Step 2: Local system lifecycle — build → setup tests → start → run
	// tests (latest, then legacy) → stop → clean. Mirrors the CLI verb order
	// (gh optivem system build / test setup / system start / test run /
	// system stop / system clean) so each phase line maps to one verb.
	if !cfg.NoLocalTests {
		s = append(s, localLifecycleSteps(cfg)...)
	}

	// Step 3: Local SonarCloud scan — `gh optivem sonar`'s analysis of each
	// component against the SonarCloud project created in the apply-template
	// phase.
	if !cfg.NoLocalSonar {
		s = append(s,
			stepDef{name: "Verify local SonarCloud scan", phase: phaseVerifyLocal, fn: func() { steps.VerifyLocalSonar(cfg, pc) }},
		)
	}

	// Step 4: Commit stage CI.
	if level >= verifyLevelOrder["commit"] {
		s = append(s,
			stepDef{name: "Verify commit stage", phase: phaseVerifyCommit, fn: func() { steps.VerifyCommitStage(cfg, gh) }},
		)
	}

	// Step 5: Acceptance stage CI (latest + legacy parallel, legacy optional).
	if level >= verifyLevelOrder["acceptance"] {
		s = append(s,
			stepDef{name: "Verify acceptance stage", phase: phaseVerifyAcceptance, fn: func() { steps.VerifyAcceptanceStages(cfg, gh) }},
		)
	}

	// Steps 6-7 deploy to Google Cloud Run, so they need the GCP repo
	// variables that setup-gcp.sh sets and init does not. The gate checks the
	// repo once, when step 6 runs: without GCP configuration (the default
	// after init) both steps log that they need cloud setup and pass, so
	// verification effectively stops after the Docker acceptance gates.
	cloud := steps.NewCloudGate(gh)

	// Step 6: QA stage CI (stage + signoff).
	if level >= verifyLevelOrder["qa"] {
		s = append(s,
			stepDef{name: "Verify QA stage", phase: phaseVerifyQA, fn: func() {
				if cloud.Ready() {
					steps.VerifyQA(cfg, gh)
				}
			}},
		)
	}

	// Step 7: Production stage CI.
	if level >= verifyLevelOrder["release"] {
		s = append(s,
			stepDef{name: "Verify production stage", phase: phaseVerifyProduction, fn: func() {
				if cloud.Ready() {
					steps.VerifyProdStage(cfg, gh)
				} else {
					log.Info("Production stage skipped: needs cloud setup (see above).")
				}
			}},
		)
	}

	// Step 8: Cleanup workflow (dry-run). cleanup.yml otherwise only fires on
	// schedule, so a syntax error or stale action reference would silently slip
	// past init and surface the next night.
	if level >= verifyLevelOrder["release"] {
		s = append(s,
			stepDef{name: "Verify cleanup workflow", phase: phaseVerifyProduction, fn: func() { steps.VerifyCleanup(cfg, gh) }},
		)
	}

	return s
}

// localLifecycleSteps returns the Step 2 local system lifecycle steps of
// buildVerifySteps (build → setup tests → start → run tests latest, then
// legacy only with --include-legacy → stop → clean). The caller gates on
// --no-local-tests.
func localLifecycleSteps(cfg *config.Config) []stepDef {
	s := []stepDef{
		{name: "Build system", phase: phaseVerifyLocal, fn: func() { steps.VerifyBuildSystem(cfg) }},
		{name: "Setup tests", phase: phaseVerifyLocal, fn: func() { steps.VerifySetupTests(cfg) }},
		{name: "Start system", phase: phaseVerifyLocal, fn: func() { steps.VerifyStartSystem(cfg) }},
		{name: "Run tests (latest)", phase: phaseVerifyLocal, fn: func() { steps.VerifyRunTests(cfg, "tests.yaml") }},
	}
	if cfg.IncludeLegacy {
		s = append(s,
			stepDef{name: "Run tests (legacy)", phase: phaseVerifyLocal, fn: func() { steps.VerifyRunTests(cfg, "tests.legacy.yaml") }},
		)
	}
	return append(s,
		stepDef{name: "Stop system", phase: phaseVerifyLocal, fn: func() { steps.VerifyStopSystem(cfg) }},
		stepDef{name: "Clean system", phase: phaseVerifyLocal, fn: func() { steps.VerifyCleanSystem(cfg) }},
	)
}

func executeSteps(allSteps []stepDef, failureNote *string) (int, time.Duration) {
	errors := 0
	hardFailed := false
	totalStart := time.Now()
	totalByPhase := countStepsByPhase(allSteps)
	order := phaseOrder(allSteps)
	phaseIdx := make(map[string]int, len(order))
	for i, p := range order {
		phaseIdx[p] = i + 1
	}
	totalPhases := len(order)

	posInPhase := 0
	prevPhase := ""
	for _, s := range allSteps {
		// Skip non-alwaysRun steps once something has failed, so a broken
		// scaffold still pushes the partial output (for troubleshooting) but
		// stops running the downstream validate/verify steps. A failHard step
		// (e.g. workflow lint) escalates the skip to alwaysRun steps too — at
		// that point pushing the broken scaffold has no troubleshooting value,
		// only red runs on the new repo.
		if hardFailed {
			continue
		}
		if errors > 0 && !s.alwaysRun {
			continue
		}

		prevPhase, posInPhase = updatePhaseHeader(s, prevPhase, posInPhase, phaseIdx, totalPhases)
		posInPhase++

		if !runStep(s, posInPhase, totalByPhase[s.phase], failureNote) {
			errors++
			hardFailed = hardFailed || s.failHard
		}
	}
	// A failed step skips Stop/Clean system, which would have released the
	// verify stack lock; runInit goes on to os.Exit(1), which skips defers.
	steps.ReleaseVerifyStackLock()
	return errors, time.Since(totalStart)
}

func updatePhaseHeader(s stepDef, prevPhase string, posInPhase int, phaseIdx map[string]int, totalPhases int) (string, int) {
	if s.phase == prevPhase {
		return prevPhase, posInPhase
	}
	if s.phase != "" {
		log.PhaseHeader(phaseIdx[s.phase], totalPhases, s.phase)
	}
	return s.phase, 0
}

func countStepsByPhase(allSteps []stepDef) map[string]int {
	totals := make(map[string]int)
	for _, s := range allSteps {
		totals[s.phase]++
	}
	return totals
}

// phaseOrder returns the distinct phase labels in order of first appearance.
func phaseOrder(allSteps []stepDef) []string {
	var order []string
	seen := make(map[string]bool)
	for _, s := range allSteps {
		if s.phase == "" || seen[s.phase] {
			continue
		}
		seen[s.phase] = true
		order = append(order, s.phase)
	}
	return order
}

// runStep runs a single step, recovering from panics. Returns true on success.
// On failure it sets *failureNote (unless already set by an earlier failure) so
// the later always-run commit step can flag the push as partial.
func runStep(s stepDef, pos, total int, failureNote *string) (ok bool) {
	ok = true
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("Step failed: %s -- %v", s.name, r)
			if *failureNote == "" {
				*failureNote = fmt.Sprintf("%s step %d/%d: %s", s.phase, pos, total, s.name)
			}
			ok = false
		}
	}()
	stepStart := time.Now()
	s.fn()
	log.StepDone(pos, total, formatDuration(time.Since(stepStart)))
	return
}

// initSummary is the machine-readable summary `init --json` prints. Its JSON
// keys are a contract: change them only additively.
type initSummary struct {
	System          string `json:"system"`
	Repository      string `json:"repository"`
	Actions         string `json:"actions"`
	BackendRepo     string `json:"backend_repo"`
	FrontendRepo    string `json:"frontend_repo"`
	SystemRepo      string `json:"system_repo"`
	Errors          int    `json:"errors"`
	DurationSeconds int    `json:"duration_seconds"`
	// PipelineBugWorkflows are the URLs of the pipeline-bug workflows, one per
	// repo that has a pipeline.
	PipelineBugWorkflows []string `json:"pipeline_bug_workflows"`
}

// realStdout is the process stdout before init --json swaps os.Stdout.
var realStdout = os.Stdout

// rewriteWorkspaceArgs turns `--workspace <dir>` into `--workspace=<dir>`.
// The root --workspace flag has an optional value (NoOptDefVal), and pflag
// never lets such a flag consume the next argument, so the space form would
// otherwise read as a bare --workspace plus a stray positional. The next
// argument is taken as the directory only when it is an existing directory or
// path-shaped (a separator, no whitespace); anything else (e.g. a commit
// message) stays a positional after a bare --workspace. Arguments after `--`
// are left alone.
func rewriteWorkspaceArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(out, args[i:]...)
		}
		if a == "--workspace" && i+1 < len(args) && looksLikeWorkspaceDir(args[i+1]) {
			out = append(out, "--workspace="+args[i+1])
			i++
			continue
		}
		out = append(out, a)
	}
	return out
}

func looksLikeWorkspaceDir(v string) bool {
	if v == "" || strings.HasPrefix(v, "-") {
		return false
	}
	if info, err := os.Stat(v); err == nil && info.IsDir() {
		return true
	}
	return strings.ContainsAny(v, `/\`) && !strings.ContainsAny(v, " 	")
}

// initJSONRequested reports whether args are an `init` invocation with --json:
// the first non-flag argument is "init" (a value-taking root flag such as
// `-c path` is skipped with its value) and --json is present.
func initJSONRequested(args []string) bool {
	cmd, json := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json" || strings.HasPrefix(a, "--json="):
			json = true
		case a == "-c" || a == "--config" || a == "--workspace" || a == "--confirm":
			i++ // value follows
		case strings.HasPrefix(a, "-"):
		case cmd == "":
			cmd = a
		}
	}
	return cmd == "init" && json
}

// armInitJSON switches `init --json` into JSON mode as early as the flag is
// known (before any exit path): the real stdout is kept for the JSON object,
// everything else goes to stderr, and a fatal exit prints an error object.
// Idempotent; a no-op without --json.
func armInitJSON(f *config.RawFlags) {
	if !f.JSON || jsonSummaryOut != nil {
		return
	}
	out := os.Stdout
	jsonSummaryOut = out
	os.Stdout = os.Stderr
	color.Output = color.Error
	// The colour library decided NoColor from the real (piped) stdout at
	// start-up; the logs now go to stderr, so decide from stderr instead.
	color.NoColor = !stderrColorEnabled(os.Stderr.Fd(), os.Getenv)
	log.FatalExitHook = func(msg string) { _ = writeInitErrorJSON(out, msg, nil) }
}

// jsonSummaryOut is the real stdout while `init --json` runs (nil otherwise);
// the early exits (dry-run, preview) write their JSON object to it.
var jsonSummaryOut io.Writer

// initErrorSummary is what `init --json` prints when init stops before the
// summary (dry-run, declined preview, fatal error): an object with an error
// field, plus the system and repository when they are known.
type initErrorSummary struct {
	Error      string `json:"error"`
	System     string `json:"system,omitempty"`
	Repository string `json:"repository,omitempty"`
}

// writeInitErrorJSON writes the early-exit JSON object to w (a nil w, i.e. not
// --json mode, writes nothing). cfg may be nil when the failure came before
// the config was parsed.
func writeInitErrorJSON(w io.Writer, msg string, cfg *config.Config) error {
	if w == nil {
		return nil
	}
	s := initErrorSummary{Error: msg}
	if cfg != nil {
		s.System = cfg.SystemName
		if cfg.FullRepo != "" {
			s.Repository = githubURLPrefix + cfg.FullRepo
		}
	}
	return json.NewEncoder(w).Encode(s)
}

// stderrColorEnabled reports whether stderr should carry colour: a terminal,
// and neither NO_COLOR set nor TERM=dumb (the rules the colour library applies
// to stdout at start-up).
func stderrColorEnabled(fd uintptr, getenv func(string) string) bool {
	if getenv("NO_COLOR") != "" || getenv("TERM") == "dumb" {
		return false
	}
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// buildInitSummary collects the summary values printSummary shows. The
// per-tier repo URLs are set only for the multirepo layouts that have them.
func buildInitSummary(cfg *config.Config, errors int, totalDuration time.Duration) initSummary {
	s := initSummary{
		System:          cfg.SystemName,
		Repository:      githubURLPrefix + cfg.FullRepo,
		Actions:         githubURLPrefix + cfg.FullRepo + "/actions",
		Errors:          errors,
		DurationSeconds: int(totalDuration.Round(time.Second) / time.Second),

		PipelineBugWorkflows: []string{},
	}
	for _, repo := range steps.PipelineBugRepos(cfg) {
		s.PipelineBugWorkflows = append(s.PipelineBugWorkflows, githubURLPrefix+repo+"/blob/main/"+steps.PipelineBugWorkflowPath)
	}
	if cfg.RepoStrategy == "multirepo" {
		if cfg.Arch == "multitier" {
			s.BackendRepo = githubURLPrefix + cfg.BackendFullRepo
			s.FrontendRepo = githubURLPrefix + cfg.FrontendFullRepo
		} else {
			s.SystemRepo = githubURLPrefix + cfg.SystemFullRepo
		}
	}
	return s
}

// writeInitSummaryJSON writes s to w as one JSON object followed by a newline.
func writeInitSummaryJSON(w io.Writer, s initSummary) error {
	return json.NewEncoder(w).Encode(s)
}

// printSummary prints the end-of-run result line and summary table. With a
// non-nil jsonOut (init --json) the table is replaced by one JSON object
// written to jsonOut; the result line still goes to the (redirected) log.
func printSummary(cfg *config.Config, errors int, totalDuration time.Duration, jsonOut io.Writer) {
	fmt.Println()
	fmt.Println(separator)
	if errors > 0 {
		log.Errorf("Setup completed with %d error(s) in %s", errors, formatDuration(totalDuration))
		fileIt := false
		if cfg.BugReport {
			fileIt = confirmBugReport(cfg)
		} else {
			fileIt = offerBugReport(cfg)
		}
		if fileIt {
			createBugReport(cfg, errors)
		}
	} else {
		log.Successf("All steps passed! Completed in %s", formatDuration(totalDuration))
	}
	if jsonOut != nil {
		if err := writeInitSummaryJSON(jsonOut, buildInitSummary(cfg, errors, totalDuration)); err != nil {
			log.Errorf("Write JSON summary: %v", err)
		}
		return
	}
	fmt.Println()
	fmt.Printf("  System:     %s\n", cfg.SystemName)
	fmt.Printf("  Repository: https://github.com/%s\n", cfg.FullRepo)
	fmt.Printf("  Actions:    https://github.com/%s/actions\n", cfg.FullRepo)
	if cfg.ProjectURL != "" {
		fmt.Printf("  Project:    %s\n", cfg.ProjectURL)
	}
	fmt.Printf("  Log file:   %s\n", cfg.LogFile)
	if cfg.RepoStrategy == "multirepo" {
		if cfg.Arch == "multitier" {
			fmt.Printf("  Backend:    https://github.com/%s\n", cfg.BackendFullRepo)
			fmt.Printf("  Frontend:   https://github.com/%s\n", cfg.FrontendFullRepo)
		} else {
			fmt.Printf("  System:     https://github.com/%s\n", cfg.SystemFullRepo)
		}
	}
	if repos := steps.PipelineBugRepos(cfg); len(repos) > 0 {
		fmt.Printf("  Red pipeline: %s files a P0 Bug (%s)\n", steps.PipelineBugWorkflowPath, strings.Join(repos, ", "))
	}
	fmt.Println()
}

// resolveApprovalForCmd runs in PersistentPreRunE: build a Resolved policy
// from the --auto / --confirm flags and env vars, stash it on cmd.Context
// for every confirmation call site that reads via cmdctx.Approval, and
// publish the same policy into the configinit package-level slot (the
// configinit prompt path doesn't get a *cobra.Command and reads the
// approval back as a package global instead). Emits a one-line stderr
// banner when Auto is on so the operator can see which source the policy
// came from.
func resolveApprovalForCmd(cmd *cobra.Command) error {
	r, err := approval.Resolve(
		autoFlag,
		flagChanged(cmd, "auto"),
		confirmFlag,
		flagChanged(cmd, "confirm"),
		os.Getenv,
	)
	if err != nil {
		return err
	}
	cmd.SetContext(cmdctx.WithApproval(cmd.Context(), r))
	configinit.SetApproval(r)
	if r.Auto {
		fmt.Fprintf(cmd.ErrOrStderr(), "Auto: true (auto-source: %s, confirm-source: %s → floor=%s)\n",
			r.AutoSource, r.ConfirmSource, r.ConfirmFloorString())
	}
	return nil
}

// flagChanged reports whether the named flag was explicitly set on the
// executing command (or any ancestor's persistent flags). Returns false
// when the flag is undefined — neither Auto nor Confirm should be
// undefined, but the nil check keeps PersistentPreRunE robust against a
// caller (e.g. a future subcommand that overrides the root's flag set)
// who forgets to inherit.
func flagChanged(cmd *cobra.Command, name string) bool {
	if f := cmd.Flag(name); f != nil {
		return f.Changed
	}
	return false
}

// confirmBugReport shows what will be sent and asks the user to confirm.
// Returns true only on an explicit "y"/"yes". On a non-tty (CI, piped input)
// the opt-in flag alone is treated as consent and it returns true without
// prompting.
func confirmBugReport(cfg *config.Config) bool {
	fmt.Println()
	fmt.Println(separator)
	fmt.Println("  Bug report — review before filing")
	fmt.Println(separator)
	fmt.Println()
	fmt.Println("  On confirm, the following will be filed upstream:")
	fmt.Println()
	fmt.Printf("  - Issue created at: https://github.com/optivem/gh-optivem/issues\n")
	fmt.Printf("  - Linking to your repo: https://github.com/%s\n", cfg.FullRepo)
	fmt.Printf("  - Log file: %s\n", cfg.LogFile)
	fmt.Println()

	if cfg.AssumeYes {
		log.Infof("Proceeding without confirmation (--yes).")
		return true
	}

	if !isInteractive() {
		log.Infof("Non-interactive session detected; proceeding with --report-bug opt-in.")
		return true
	}

	// CategoryHuman by design: --auto tiers only the ATDD ladder; unattended runs are handled by --yes above.
	ok, err := approval.Confirm(cfg.Approval, approval.CategoryHuman, os.Stdin, os.Stdout, "  Proceed?")
	if err != nil {
		log.Warnf("Could not read confirmation: %v. Skipping bug report.", err)
		return false
	}
	return ok
}

// offerBugReport prompts the user (after a failure) whether they want to file
// a bug report. Used when --report-bug was NOT set explicitly — opt-out by
// default. Skipped without prompting in unattended modes (--yes or
// non-interactive stdin), so failures in CI don't pester or auto-file silently.
// Shows the same "what will be sent" details as confirmBugReport so the user
// can decide informed before answering.
func offerBugReport(cfg *config.Config) bool {
	if cfg.AssumeYes {
		return false // unattended: don't pester; user must opt in via --report-bug
	}
	if !isInteractive() {
		return false // can't prompt
	}

	fmt.Println()
	fmt.Println(separator)
	fmt.Println("  Bug report — share this failure with the maintainers?")
	fmt.Println(separator)
	fmt.Println()
	fmt.Println("  On confirm, the following will be filed upstream:")
	fmt.Println()
	fmt.Printf("  - Issue created at: https://github.com/optivem/gh-optivem/issues\n")
	fmt.Printf("  - Linking to your repo: https://github.com/%s\n", cfg.FullRepo)
	fmt.Printf("  - Log file: %s\n", cfg.LogFile)
	fmt.Println()
	// CategoryHuman by design: --auto tiers only the ATDD ladder; unattended runs are handled by --yes above.
	ok, err := approval.Confirm(cfg.Approval, approval.CategoryHuman, os.Stdin, os.Stdout, "  File a bug report?")
	if err != nil {
		log.Warnf("Could not read confirmation: %v. Skipping bug report.", err)
		return false
	}
	return ok
}

func isInteractive() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// readLogForBugReport returns the log contents to embed in a bug-report body,
// capped at bugReportLogMaxBytes so the issue body stays under GitHub's
// 65 KB limit. When the log is small enough, returns the whole thing
// (truncated=false). Otherwise returns the trailing bugReportLogMaxBytes,
// trimmed forward to the next newline so embedding never starts mid-line
// (truncated=true). Returns ("", false) when the log is unreadable or empty.
func readLogForBugReport(path string) (content string, truncated bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return "", false
	}
	if len(data) <= bugReportLogMaxBytes {
		return strings.TrimRight(string(data), "\n"), false
	}
	tail := data[len(data)-bugReportLogMaxBytes:]
	if idx := bytes.IndexByte(tail, '\n'); idx != -1 && idx < len(tail)-1 {
		tail = tail[idx+1:]
	}
	return strings.TrimRight(string(tail), "\n"), true
}

func createBugReport(cfg *config.Config, errorCount int) {
	lang := cfg.Lang
	if cfg.Arch == "multitier" {
		lang = fmt.Sprintf("backend=%s, frontend=%s", cfg.BackendLang, cfg.FrontendLang)
	}

	title := fmt.Sprintf("Scaffolding failure: %s (%s, %s)", cfg.SystemName, cfg.Arch, cfg.RepoStrategy)
	body := fmt.Sprintf(
		"Scaffolding failed with %d error(s).\n\n"+
			"- **System:** %s\n"+
			"- **Architecture:** %s\n"+
			"- **Repo strategy:** %s\n"+
			"- **Language:** %s\n"+
			"- **Test language:** %s\n"+
			"- **Repository:** https://github.com/%s\n",
		errorCount, cfg.SystemName, cfg.Arch, cfg.RepoStrategy,
		lang, cfg.TestLang, cfg.FullRepo)
	if content, truncated := readLogForBugReport(cfg.LogFile); content != "" {
		summary := fmt.Sprintf("Log (%s)", cfg.LogFile)
		if truncated {
			summary = fmt.Sprintf("Last %d KB of log — truncated; full log at %s",
				bugReportLogMaxBytes/1024, cfg.LogFile)
		}
		body += fmt.Sprintf("\n<details>\n<summary>%s</summary>\n\n```\n%s\n```\n</details>\n",
			summary, content)
	}

	bodyFile, err := os.CreateTemp("", "gh-issue-body-*.md")
	if err != nil {
		log.Infof("WARN: Failed to create temp file for bug report: %v", err)
		return
	}
	defer os.Remove(bodyFile.Name())
	if _, err := bodyFile.WriteString(body); err != nil {
		log.Warnf("Failed to write bug-report body to %s: %v — skipping issue creation.", bodyFile.Name(), err)
		return
	}
	if err := bodyFile.Close(); err != nil {
		log.Warnf("Failed to close bug-report body file %s: %v — skipping issue creation.", bodyFile.Name(), err)
		return
	}

	out, err := shell.RunWithRetry(
		fmt.Sprintf(`gh issue create --repo optivem/gh-optivem --title %q --body-file %s`, title, bodyFile.Name()),
		false, "")
	if err != nil {
		log.Infof("WARN: Failed to create bug report: %v\n%s", err, out)
	} else {
		log.Successf("Bug report created: %s", strings.TrimSpace(out))
	}
}

// releaseLookupTimeout bounds the latest-release lookup of --version and init,
// so neither hangs on a slow or absent network.
const releaseLookupTimeout = 2 * time.Second

// releaseLookup returns the tag of the latest gh-optivem release. It must give
// up when ctx is done.
type releaseLookup func(ctx context.Context) (string, error)

// ghLatestRelease reads the latest release tag through the gh CLI.
func ghLatestRelease(ctx context.Context) (string, error) {
	return commandOutput(ctx, "gh", "api", "repos/optivem/gh-optivem/releases/latest", "--jq", ".tag_name")
}

// commandOutput runs a command and returns its trimmed stdout. When ctx is done
// the process is killed; WaitDelay then stops waiting for a grandchild that
// still holds the output pipes. A failure carries the first stderr line, which
// says why (not logged in, rate limit, offline).
func commandOutput(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if reason, _, _ := strings.Cut(strings.TrimSpace(string(exitErr.Stderr)), "\n"); reason != "" {
				return "", errors.New(strings.TrimSpace(reason))
			}
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// latestRelease runs lookup under timeout. It returns a tag or an error, never
// an empty tag without one.
func latestRelease(lookup releaseLookup, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	tag, err := lookup(ctx)
	switch {
	case err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("no answer within %s", timeout)
	case err != nil:
		return "", err
	case tag == "":
		return "", errors.New("GitHub returned no release tag")
	}
	return tag, nil
}

// isDevBuild reports a development build (e.g. "dev", "dev-44d9d27",
// "dev-44d9d27-dirty"), which has no release to compare with.
func isDevBuild(installed string) bool {
	return strings.HasPrefix(installed, "dev")
}

// latestLine is the line --version adds: whether installed is the latest
// release.
func latestLine(installed string, lookup releaseLookup, timeout time.Duration) string {
	const label = "latest:    "
	if isDevBuild(installed) {
		return label + "not checked (development build)"
	}
	latest, err := latestRelease(lookup, timeout)
	switch {
	case err != nil:
		return label + "could not check (" + err.Error() + ")"
	case latest == installed:
		return label + "yes"
	}
	return label + latest + " (run: gh extension upgrade optivem)"
}

// checkForUpdate queries the latest release and, when the running binary is
// outdated, prints a notice telling the user to run `gh extension upgrade optivem`.
// A failed check is one warning; init carries on either way.
// Notify-only — never auto-upgrades; users decide when to upgrade.
func checkForUpdate(installed string, lookup releaseLookup, timeout time.Duration) {
	if isDevBuild(installed) {
		return
	}
	latest, err := latestRelease(lookup, timeout)
	if err != nil {
		log.Warnf("Could not check for a newer version: %v", err)
		return
	}
	if latest == installed {
		return
	}
	log.Warnf("Update available: %s → %s. Run `gh extension upgrade optivem` to upgrade.", installed, latest)
}

func printBanner(cfg *config.Config, pc *projectconfig.Config) {
	fmt.Println()
	fmt.Println(separator)
	fmt.Println("  Pipeline Project Setup")
	fmt.Println(separator)

	fmt.Println()
	fmt.Println("  From gh-optivem.yaml")
	fmt.Println()
	log.Infof("owner:             %s", cfg.Owner)
	log.Infof("repo:              %s", cfg.Repo)
	log.Infof("system-name:       %s", cfg.SystemName)
	log.Infof("system.architecture: %s", cfg.Arch)
	log.Infof("repo-strategy:     %s", cfg.RepoStrategy)
	log.Infof("system.lang:       %s", cfg.Lang)
	log.Infof("system.backend.lang: %s", cfg.BackendLang)
	log.Infof("system.frontend.lang: %s", cfg.FrontendLang)
	log.Infof("system-test.lang:  %s", cfg.TestLang)
	log.Infof("license:           %s", cfg.License)

	fmt.Println()
	fmt.Println("  Per-invocation flags")
	fmt.Println()
	tag := func(name string) string {
		if cfg.UserSetFlags[name] {
			return ""
		}
		return " (default)"
	}
	log.Infof("--verify-level:      %s%s", cfg.Raw.VerifyLevel, tag("verify-level"))
	log.Infof("--include-legacy:    %v%s", cfg.IncludeLegacy, tag("include-legacy"))
	log.Infof("--no-local-tests:    %v%s", cfg.NoLocalTests, tag("no-local-tests"))
	log.Infof("--no-local-sonar:    %v%s", cfg.NoLocalSonar, tag("no-local-sonar"))
	log.Infof("--template-ref:    %s%s", cfg.Raw.TemplateRef, tag("template-ref"))
	log.Infof("--keep-local:      %v%s", cfg.Raw.KeepLocal, tag("keep-local"))
	log.Infof("--report-bug:      %v%s", cfg.BugReport, tag("report-bug"))
	log.Infof("--yes:             %v%s", cfg.AssumeYes, tag("yes"))
	log.Infof("--workdir:         %s%s", cfg.Raw.WorkDir, tag("workdir"))
	log.Infof("--log-file:        %s%s", cfg.LogFile, tag("log-file"))
	log.Infof("--verbose:         %v%s", cfg.Verbose, tag("verbose"))
	log.Infof("--quiet:           %v%s", cfg.Quiet, tag("quiet"))

	fmt.Println()
	fmt.Println("  Derived values")
	fmt.Println()
	log.Infof("Full repo:       %s", cfg.FullRepo)
	if cfg.RepoStrategy == "multirepo" {
		if cfg.Arch == "monolith" {
			log.Infof("System repo:     %s", cfg.SystemFullRepo)
		} else {
			log.Infof("Backend repo:    %s", cfg.BackendFullRepo)
			log.Infof("Frontend repo:   %s", cfg.FrontendFullRepo)
		}
	}
	log.Infof("Test lang:       %s", cfg.TestLang)
	log.Infof("Verify level:    %s", cfg.VerifyLevel)
	log.Infof("Cleanup local:   %v  (--keep-local to keep)", !cfg.KeepLocal)
	log.Infof("System pascal:   %s", cfg.SysNamePascalNew)
	log.Infof("System camel:    %s", cfg.SysNameCamelNew)
	log.Infof("System kebab:    %s", cfg.SysNameKebabNew)
	log.Infof("System lower:    %s", cfg.SysNameLowerNew)
	log.Infof("Java ns:         %s", cfg.JavaNsNew)
	log.Infof(".NET ns:         %s", cfg.DotnetNsNew)
	log.Infof("TS package:      %s", cfg.TsPkgNew)
	for _, key := range collectBannerSonarKeys(pc) {
		log.Infof("Sonar key:       %s", key)
	}

	fmt.Println()
	fmt.Println("  Environment")
	fmt.Println()
	log.Infof("gh-optivem:      %s", version.Version)
	log.Infof("gh CLI:          %s", ghCLIVersion())
	log.Infof("Template ref:    %s", cfg.TemplateRef)

	fmt.Println()
	fmt.Println("  Will create")
	fmt.Println()
	log.Infof("Environments:    acceptance, qa, production")
	log.Infof("Variables:       DOCKERHUB_USERNAME")
	log.Infof("Secrets:         %s", strings.Join(willCreateSecrets(), ", "))

	fmt.Println()
	fmt.Println("  Local clones")
	fmt.Println()
	log.Infof("Workdir:         %s", cfg.WorkDir)
	log.Infof("Template:        %s", cfg.TemplatePath)
	log.Infof("Repo:            %s", cfg.RepoDir)
	if cfg.RepoStrategy == "multirepo" {
		if cfg.Arch == "multitier" {
			log.Infof("Frontend repo:   %s", cfg.FrontendRepoDir)
			log.Infof("Backend repo:    %s", cfg.BackendRepoDir)
		} else {
			log.Infof("System repo:     %s", cfg.SystemRepoDir)
		}
	}
	fmt.Println()
}

// willCreateSecrets lists the GitHub Actions secrets this scaffold will set,
// in the order SetupVariablesAndSecrets writes them.
func willCreateSecrets() []string {
	return []string{"DOCKERHUB_TOKEN", "SONAR_TOKEN", "WORKFLOW_TOKEN", "GHCR_TOKEN"}
}

// collectBannerSonarKeys returns the per-code-tier SonarCloud project keys
// in the order they appear in gh-optivem.yaml: system (monolith) or
// backend+frontend (multitier), followed by system-test. The banner prints
// each so the operator can see at a glance which SonarCloud projects the
// scaffold will create.
func collectBannerSonarKeys(pc *projectconfig.Config) []string {
	if pc == nil {
		return nil
	}
	var out []string
	if pc.System.SonarProject != "" {
		out = append(out, pc.System.SonarProject)
	}
	if pc.System.Backend.SonarProject != "" {
		out = append(out, pc.System.Backend.SonarProject)
	}
	if pc.System.Frontend.SonarProject != "" {
		out = append(out, pc.System.Frontend.SonarProject)
	}
	if pc.SystemTest.SonarProject != "" {
		out = append(out, pc.SystemTest.SonarProject)
	}
	return out
}

// ghCLIVersion returns the first line of `gh --version` (e.g. "gh version 2.50.0 ...").
// Returns "unknown" if gh is missing or the call fails — the scaffold still
// proceeds, and later steps will surface a clearer error if gh is actually
// unavailable.
func ghCLIVersion() string {
	out, err := exec.Command("gh", "--version").Output()
	if err != nil {
		return "unknown"
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSpace(line)
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	m := int(d.Minutes())
	s := int(d.Seconds()) % 60
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// githubURLPrefix is the base URL of a GitHub repository ("owner/repo" follows).
const githubURLPrefix = "https://github.com/"

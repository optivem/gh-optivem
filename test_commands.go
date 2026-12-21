// test_commands.go wires the `gh optivem system-test <verb>` subtree — the
// system-test pyramid level. The system-test noun owns the level's lifecycle
// verbs: `run` against an already-running system, `setup` for harness
// preparation, and `compile` for the system-test source build. It is the flat
// sibling of `component-test` (component_commands.go); the two parallel
// `*-test` level nouns share the same `run | setup | compile` verb set.
//
// NOTE: the bare top-level `test` is no longer this tier — it is the for-all
// aggregate verb (aggregate_commands.go) that runs every test level in pyramid
// order. The system-test level is addressed only as `gh optivem system-test`.
//
// Working-dir contract: every command runs against the user's cwd and
// reads the tests config path from gh-optivem.yaml's system-test.config:
// field (legacy `.json` files still resolve via the loader's extension
// dispatch). An alternate gh-optivem.yaml can be selected via --config /
// -c. Missing gh-optivem.yaml or empty system-test.config: are hard
// errors. Helpers live in runner_helpers.go.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/testselect"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/spec"
)

// newSystemTestCmd builds the `gh optivem system-test` parent. The parent has
// no Run, so invoking it without a subcommand prints help.
func newSystemTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "system-test",
		Short: "Operate on the system-test tier",
	}
	cmd.AddCommand(
		newTestRunCmd(),
		newTestSetupCmd(),
		newTestCompileCmd(),
	)
	return cmd
}

// newTestRunCmd implements:
//
//	gh optivem system-test run [--suite id] [--test name | --use-case UC-001] [--sample] [--list]
//
// Runs suites against an already-running system. The caller is responsible
// for the lifecycle: `gh optivem system-test setup` (once) → `gh optivem system start`
// (once) → `gh optivem system-test run ...` (one or more times). For operator and CI
// callers that lifecycle is manual; under the ATDD orchestrator the `setup`
// phase is run automatically by the `setup-tests` workflow step at the top of
// `implement-ticket`, before any path reaches the first `test run` (so deps
// are installed even on paths that never compile tests — see plan
// 20260617-1456). The verb
// health-probes every entry in systems.yaml first; if any aren't up it errors
// with "start it first with `gh optivem system start`". Mirrors mainstream
// service-lifecycle CLIs (docker compose, systemctl, kubectl) where each
// phase is a separate verb.
func newTestRunCmd() *cobra.Command {
	var (
		suites   []string
		test     []string
		useCases []string
		sample   bool
		list     bool
		probe    bool
		wait     bool
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run suites from tests.yaml against an already-running system",
		Long: `Run suites from tests.yaml against an already-running system.

A suite whose command invokes playwright needs the project-local binary
(node_modules/.bin/playwright, .cmd on Windows, in the suite dir or a parent
up to the repo root; checked after the suite's testInstallCommands) installed by
` + "`gh optivem system-test setup`" + `; when it is missing the suite fails without
running, so npx never downloads a different Playwright version.

Each suite ends with "<suite>: passed N, failed M, skipped K", read from the
report the suite wrote this run (testCountPath, else testReportPath when that
is itself XML/TRX/JSON; TRX, JUnit XML or Playwright JSON; a Playwright flaky test counts as passed and is shown as "(flaky F)").
A suite without a fresh report prints "counts unavailable (<reason>)". The
closing Suite Results table has Passed / Failed / Skipped columns and a Total
row ("Total (partial)" when some suites have no counts, "-" when none has).

What a --test token matches depends on the language:
  Java        the test method (gradle --tests '*.<test>'); Class.method also works
  .NET        a substring of the fully qualified test name (DisplayName~<test>),
              so Class.Method works; case-insensitive
  TypeScript  a Playwright --grep regular expression on the test title
"|" is alternation in every language: --test "A|B" runs A and B, and each must
execute somewhere, or the run fails with "requested test(s) never executed".
A "|" inside (), [] or {} stays part of a regex (place(Order|Cart) is one
token, matched as a regex). --suite restricts the run to the selected suites.
When the config has a system-test.suites: map, a --suite value naming one of
its entries (latest, legacy) picks that tests config instead (latest by
default): --suite legacy --suite smoke runs the smoke suite of the legacy one.

A filtered run (--test, --sample, --use-case) merges its results into the
earlier ones that spec status reads (the JUnit XML files under the results path
derived from the gh-optivem config): per test case, the newer result wins, result files the run did not
touch stay, and a file the run deleted comes back only while its test classes
still exist in the tests tree (a renamed or deleted class's file stays gone).

` + stackLockHelp,
		Example: `  gh optivem system-test run
  gh optivem system-test run --suite smoke
  gh optivem system-test run --suite acceptance-api --suite acceptance-ui
  gh optivem system-test run --suite acceptance-api,acceptance-ui
  gh optivem system-test run --suite acceptance --test shouldRejectOrderWithQuantityOf100
  gh optivem system-test run --suite smoke --test T1 --test T2
  gh optivem system-test run --suite smoke --test T1,T2
  gh optivem system-test run --suite acceptance --use-case UC-001,UC-003.2
  gh optivem system-test run --suite legacy
  gh optivem system-test run --list`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system-test run", "there is no system under test to drive")
			// A --suite value naming a system-test.suites: entry (e.g.
			// legacy) picks the tests config; the rest are suite ids in it.
			if pc, _, loadErr := loadProjectConfigForRunner(); loadErr == nil {
				picked, rest, err := pickSuiteSelector(pc.SystemTest, suites)
				exitOnError(err)
				systemTestSuite, suites = picked, rest
			}
			resolvedTests, err := resolveTestsPath()
			exitOnError(err)
			tests, err := runner.LoadTests(resolvedTests)
			exitOnError(err)
			if list {
				for _, id := range tests.SuiteIDs() {
					fmt.Fprintln(os.Stdout, id)
				}
				return
			}
			// Validate operator intent on the raw (pre-expansion) slice:
			// `--suite=acceptance --test=foo` is a single raw value and
			// therefore allowed; `--suite=acceptance-api --suite=acceptance-ui
			// --test=foo` is two raw values and rejected. Expansion happens
			// after validation so the runner only sees canonical suite ids.
			exitOnError(validateSuiteTestCombo(suites, test))
			useCaseSel, err := resolveUseCaseSelection(useCases, test, sample, cwdForPath(resolvedTests))
			exitOnError(err)
			// nil channels: the CLI loads only tests.yaml, not the project's
			// channel set, so `--suite=acceptance` uses the {api,ui} fallback
			// default. A non-{api,ui} project declares its own
			// `suiteGroups: acceptance:` in tests.yaml, which takes precedence.
			suites = testselect.ExpandSuiteGroups(suites, tests.SuiteGroups, nil)
			resolvedSystem, err := resolveSystemPath()
			exitOnError(err)
			sys, err := loadSystemForCheckout(resolvedSystem)
			exitOnError(err)
			opts := runner.TestOptions{
				Suite:       suites,
				Test:        test,
				Sample:      sample,
				UseCase:     useCaseSel,
				ResultFiles: specResultFiles(".", specProjectConfig()),
			}
			release, err := lockStack(sys, cwdForPath(resolvedSystem), wait)
			exitOnError(err)
			defer release()
			warnOwner(sys, resolvedSystem)
			if probe {
				// Membership safety net (plan 20260619-1139 Step 2): the universe of
				// acceptance suites the runner may probe to tell a benign cross-channel
				// skip (a named test registered for another channel) from a typo that
				// exists nowhere. Only the ATDD verify runs pass --membership-probe;
				// a manual --suite never runs suites outside the selection. nil
				// channels mirrors the suite expansion above — the CLI sees only
				// tests.yaml, so the project's own `suiteGroups: acceptance:` (or the
				// {api,ui} fallback) defines the set; the runner restricts it to
				// declared suites before probing.
				opts.MembershipProbeSuites = testselect.ExpandSuiteGroups([]string{"acceptance"}, tests.SuiteGroups, nil)
			}
			exitOnError(runner.RunTests(sys, tests, cwdForPath(resolvedSystem), cwdForPath(resolvedTests), opts))
		},
	}
	cmd.Flags().StringSliceVar(&suites, "suite", nil, "Run only the suite(s) with these id(s); repeatable, also accepts comma-separated values, and the group alias `acceptance` (expands to all acceptance-* suites)")
	cmd.Flags().StringSliceVar(&test, "test", nil, "Narrow execution to the given test name(s); repeatable, also accepts comma-separated values and | alternation (substituted into the suite's testFilter; Java: method, .NET: substring of the qualified name, TypeScript: --grep regex)")
	cmd.Flags().StringSliceVar(&useCases, "use-case", nil, "Narrow execution to the tests tagged with these use case(s), e.g. UC-001 or criterion UC-003.2 (reduced to its use case); repeatable, also accepts comma-separated values. Each ID must be in the project spec (the specDir of the gh-optivem config's spec: section); the filter is built per system-test.lang. Cannot be combined with --test/--sample; fails if the selection executes zero tests")
	cmd.Flags().BoolVar(&sample, "sample", false, "Use each suite's sampleTest field as the test name")
	cmd.Flags().BoolVar(&list, "list", false, "Print suite ids from tests.yaml (one per line) and exit without running")
	cmd.Flags().BoolVar(&probe, "membership-probe", false, "When a requested --test ran in none of the selected acceptance suites, run the other acceptance suites to tell a cross-channel skip from a typo (used by the ATDD verify runs)")
	_ = cmd.Flags().MarkHidden("membership-probe")
	cmd.Flags().BoolVar(&wait, "wait", false, waitFlagUsage)
	return cmd
}

// specResultFiles returns a lister for the JUnit XML result files `spec
// status` reads: the results path derived from the system-test of
// projectFile (the -c / GH_OPTIVEM_CONFIG config; "" is root's
// gh-optivem.yaml), minus its spec: section's `exclude`. It returns nil when
// the config cannot be read or no results path can be derived, so a filtered
// run has nothing to merge.
func specResultFiles(root, projectFile string) func() ([]string, error) {
	if projectFile == "" {
		projectFile = filepath.Join(root, spec.ProjectConfigFile)
	}
	cfg, err := spec.LoadConfig(projectFile)
	if err != nil {
		return nil
	}
	results, err := spec.ResultsFromProjectFile(projectFile)
	if err != nil {
		return nil
	}
	return func() ([]string, error) {
		return expandResultGlobs(root, results, cfg.Exclude)
	}
}

// newTestSetupCmd implements `gh optivem system-test setup`. Runs the
// setupCommands block from tests.yaml — the test-harness preparation step (npm
// ci, dependency restore, test-source compile, browser asset downloads, etc.).
// Split out from `system-test run` so each lifecycle phase has its own verb; CI
// workflows call it once per job, not per suite.
func newTestSetupCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Run setupCommands from tests.yaml (prepare the test harness)",
		Long: `Run setupCommands from tests.yaml (prepare the test harness).

Two setups at once in one tests directory corrupt its build output, so setup
takes a lock for that directory (in the user-level gh-optivem state dir, under
setup/, holding pid and start time): a second setup waits
for the first and fails after 15 minutes naming the holder; a lock whose
process is gone is replaced with a one-line notice.`,
		Example: `  gh optivem system-test setup
  gh optivem system-test setup --suite legacy`,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system-test setup", "there is no system-test tier to prepare")
			resolvedTests, err := resolveTestsPath()
			exitOnError(err)
			tests, err := runner.LoadTests(resolvedTests)
			exitOnError(err)
			exitOnError(runner.RunSetup(tests, cwdForPath(resolvedTests)))
		},
	}
	cmd.Flags().StringVar(&systemTestSuite, "suite", "", systemTestSuiteFlagUsage)
	return cmd
}

// newTestCompileCmd implements `gh optivem system-test compile`. Compiles only
// the system-test tier. Helpers (compileSystemTests, loadProjectConfigOrExit)
// live in compile_commands.go since they are also used by the bare `compile`
// aggregate verb.
func newTestCompileCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "compile",
		Short:   "Compile the system-test tier",
		Example: `  gh optivem system-test compile`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			exitIfComponentKind("gh optivem system-test compile", "there is no system-test tier to compile (use `gh optivem compile` to compile the component)")
			sum := newCompileSummary()
			log.PhaseHeader(1, 1, "Compile system-tests")
			err := compileSystemTests(loadProjectConfigOrExit(), sum)
			sum.Print()
			exitOnError(err)
		},
	}
}

// resolveUseCaseSelection turns the raw --use-case values into the runner's
// per-stack selection. Empty values mean the whole suite. The stack comes from
// gh-optivem.yaml's system-test.lang; the use cases are read from the spec dir
// named by the same config's spec: section (the default dir when it sets
// none), the same resolution the ATDD story merge uses. testsDir is the
// tests config's directory, scanned for Java criterion tags.
func resolveUseCaseSelection(raw, test []string, sample bool, testsDir string) (runner.UseCaseSelection, error) {
	ids, err := runner.ParseUseCaseIDs(raw)
	if err != nil || len(ids) == 0 {
		return runner.UseCaseSelection{}, err
	}
	if len(test) > 0 || sample {
		return runner.UseCaseSelection{}, fmt.Errorf("--use-case cannot be combined with --test or --sample; narrow by use case or by test name, not both")
	}
	cfg, _, err := loadProjectConfigForRunner()
	if err != nil {
		return runner.UseCaseSelection{}, err
	}
	useCases, err := loadSpecUseCases(specProjectConfig())
	if err != nil {
		return runner.UseCaseSelection{}, fmt.Errorf("--use-case needs the project spec to check the IDs: %w", err)
	}
	declared := map[string][]string{}
	for _, uc := range useCases {
		if uc.ID == "" {
			continue
		}
		criteria := []string{}
		for _, c := range uc.Criteria {
			criteria = append(criteria, c.ID)
		}
		declared[uc.ID] = criteria
	}
	return runner.ResolveUseCaseSelection(ids, cfg.SystemTest.Lang, declared, testsDir)
}

// loadSpecUseCases reads the use cases under the specDir named by the spec:
// section of the gh-optivem config configFile (the default dir when it has
// none, or the file is missing), relative to the config's directory. A
// missing spec dir is an error.
func loadSpecUseCases(configFile string) ([]spec.UseCase, error) {
	cfg, err := spec.LoadConfig(configFile)
	if errors.Is(err, fs.ErrNotExist) {
		cfg, err = spec.ParseSection(nil)
	}
	if err != nil {
		return nil, err
	}
	return spec.LoadDir(resolveUnder(filepath.Dir(configFile), cfg.SpecDir))
}

// validateSuiteTestCombo rejects --test alongside multiple --suite values:
// --test is substituted into one suite's testFilter, so applying it across
// suites is ambiguous (test names rarely exist in more than one suite).
func validateSuiteTestCombo(suites, tests []string) error {
	if len(suites) > 1 && len(tests) > 0 {
		return fmt.Errorf(
			"--test cannot be combined with multiple --suite values " +
				"(test names are substituted into one suite's testFilter); " +
				"narrow to a single --suite, or run the command once per suite")
	}
	return nil
}

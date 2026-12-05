// component_commands.go wires the `gh optivem component-test <verb>` subtree —
// the component-test pyramid level. It is a flat sibling of `gh optivem
// system-test` (test_commands.go), NOT nested under a `component` noun:
// `component-test` and `system-test` are parallel test-pyramid *levels* (like
// unit / integration / e2e), each carrying the same `run | setup | compile`
// verb set. Component-level tests are in-process, white-box, with no running
// system; system tests drive a deployed system (compose, channels, external
// stub/real) from outside. Keeping the two level namespaces flat and symmetric
// is exactly the taxonomy plan 20260624-1221 establishes.
//
// Working-dir contract: every verb runs against the user's cwd and discovers
// the components from the active gh-optivem.yaml — the single component.path
// on a kind: component project, or monolith system.path / multitier
// system.backend.path + system.frontend.path on a kind: system one, plus the
// test kit at system-test.path when it has a component-tests.yaml. Each component carries
// its own component-tests.yaml (by convention, in the component directory),
// holding its setup / compile / suite commands. An alternate gh-optivem.yaml is
// selected via --config / -c.
package main

import (
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/build/componenttest"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// newComponentTestCmd builds `gh optivem component-test`, the top-level parent
// for the component-test level's (commit-stage) lifecycle verbs: `run`,
// `setup`, and `compile`. It mirrors `system-test`'s verb set so the two
// pyramid levels read symmetrically.
func newComponentTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "component-test",
		Short: "Operate on the component-test tier (commit-stage suites from component-tests.yaml)",
	}
	cmd.AddCommand(
		newComponentTestRunCmd(),
		newComponentTestSetupCmd(),
		newComponentTestCompileCmd(),
		newComponentTestMutationCmd(),
	)
	return cmd
}

// newComponentTestRunCmd implements:
//
//	gh optivem component-test run [--suite id] [--component name] [--sample] [--test name] [--list]
//
// Bare `run` is each component's `suiteGroups.all` (every suite when the config
// declares no `all` group) × every component — the set CI gates on. The
// runner is lighter than `system-test run`: no compose, no system start/stop, no health
// probe; for each component it just resolves the requested suites and runs each
// suite's command in the component directory. `--suite` and `--component` narrow
// the run for local feedback only and never weaken the gate (CI hardcodes the
// full run). Pending suites print a notice and pass; Docker-requiring suites
// fail fast when no daemon is reachable.
func newComponentTestRunCmd() *cobra.Command {
	var (
		suites     []string
		components []string
		test       []string
		sample     bool
		list       bool
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run component suites from each component's component-tests.yaml",
		Long: `Run component suites from each component's component-tests.yaml.

With no --suite, each component runs its suiteGroups.all group when the config
declares one (suites left out of it stay opt-in via an explicit --suite), and
every declared suite when it does not. --suite all is equivalent to a bare run
for configs that declare the group.

The test kit at system-test.path is a component named system-test when it has
its own component-tests.yaml (for example for its unit or architecture tests);
without that file it is skipped.`,
		Example: `  gh optivem component-test run
  gh optivem component-test run --suite unit
  gh optivem component-test run --suite component --component backend
  gh optivem component-test run --component system-test
  gh optivem component-test run --suite unit --sample
  gh optivem component-test run --list`,
		Run: func(cmd *cobra.Command, args []string) {
			all, err := discoverComponentsOrExit()
			exitOnError(err)
			if list {
				exitOnError(componenttest.List(all, components))
				return
			}
			exitOnError(componenttest.Run(all, componenttest.Options{
				Suites:     suites,
				Components: components,
				Sample:     sample,
				Test:       test,
			}))
		},
	}
	cmd.Flags().StringSliceVar(&suites, "suite", nil, "Run only the suite(s) with these id(s); repeatable, also accepts comma-separated values and a `suiteGroups` alias (e.g. `all`)")
	cmd.Flags().StringSliceVar(&components, "component", nil, "Run only the component(s) with these name(s) (e.g. backend, frontend); repeatable, also accepts comma-separated values; omit to run every component")
	cmd.Flags().StringSliceVar(&test, "test", nil, "Narrow execution to the given test name(s); repeatable, also accepts comma-separated values (substituted into the config's testFilter; replaces any filter flag already in the suite command; fails if no testFilter is declared)")
	cmd.Flags().BoolVar(&sample, "sample", false, "Use each suite's sampleTest field as the test name (fails for a suite without one)")
	cmd.Flags().BoolVar(&list, "list", false, "Print each component's suite ids and exit without running")
	return cmd
}

// newComponentTestSetupCmd implements `gh optivem component-test setup`. Runs
// the setupCommands block of each selected component's component-tests.yaml —
// npm ci, gradle warm, dependency restore. CI calls it once per job before the
// first run, not per suite.
func newComponentTestSetupCmd() *cobra.Command {
	var components []string
	cmd := &cobra.Command{
		Use:     "setup",
		Short:   "Run setupCommands from each component's component-tests.yaml",
		Example: `  gh optivem component-test setup`,
		Run: func(cmd *cobra.Command, args []string) {
			all, err := discoverComponentsOrExit()
			exitOnError(err)
			exitOnError(componenttest.RunSetup(all, components))
		},
	}
	cmd.Flags().StringSliceVar(&components, "component", nil, "Run setup only for the component(s) with these name(s); omit for every component")
	return cmd
}

// newComponentTestCompileCmd implements `gh optivem component-test compile
// [--component name]`. Compiles only the component-test tier by running each
// selected component's compileCommands from its component-tests.yaml (the
// component/integration test source sets), so a test-compile error fails fast
// before the gating suites. Mirrors `system-test compile`; the shared helper
// compileComponentTests lives in compile_commands.go since the bare `compile`
// aggregate also walks this tier. A component with no compileCommands is skipped.
func newComponentTestCompileCmd() *cobra.Command {
	var components []string
	cmd := &cobra.Command{
		Use:     "compile",
		Short:   "Compile the component-test tier (each component's compileCommands)",
		Example: `  gh optivem component-test compile`,
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			sum := newCompileSummary()
			log.PhaseHeader(1, 1, "Compile component-tests")
			err := compileComponentTests(loadProjectConfigOrExit(), sum, components)
			sum.Print()
			exitOnError(err)
		},
	}
	cmd.Flags().StringSliceVar(&components, "component", nil, "Compile only the component(s) with these name(s); omit for every component")
	return cmd
}

// newComponentTestMutationCmd implements:
//
//	gh optivem component-test mutation --component name [--threshold n] [--all]
//
// The inner-loop mutation gate. It runs the component's `mutation` suite
// (component-tests.yaml) scoped to the production classes changed since HEAD
// (or the whole component with --all, the nightly baseline), scores the PIT
// report, prints only the surviving mutants, and fails when the score is below
// the threshold. The threshold defaults to the component's
// inner-loop.mutation-threshold in gh-optivem.yaml.
func newComponentTestMutationCmd() *cobra.Command {
	var (
		components []string
		threshold  int
		all        bool
	)
	cmd := &cobra.Command{
		Use:   "mutation",
		Short: "Run the mutation gate on the changed classes of a component",
		Long: `Run the mutation gate for a component: its component-tests.yaml 'mutation' suite,
scoped to the production classes changed since HEAD (--all mutates the whole
component, for the nightly baseline). Prints the mutation score and only the
surviving mutants, and exits non-zero when the score is below the threshold.

The threshold defaults to the component's inner-loop.mutation-threshold in
gh-optivem.yaml; with none configured the run reports only. The suite command
receives the classes to mutate in the PIT_TARGET_CLASSES environment variable.`,
		Example: `  gh optivem component-test mutation --component backend
  gh optivem component-test mutation --component backend --all`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			cfg, _, err := loadProjectConfigForRunner()
			exitOnError(err)
			if len(components) != 1 {
				exitOnError(fmt.Errorf("--component is required and takes exactly one component name (the mutation gate is per component)"))
			}
			if !cmd.Flags().Changed("threshold") {
				threshold = cfg.InnerLoopForComponent(components[0]).MutationThreshold
			}
			comps, err := discoverComponents(cfg)
			exitOnError(err)
			exitOnError(componenttest.Mutation(comps, componenttest.MutationOptions{
				Components: components,
				Threshold:  threshold,
				All:        all,
			}))
		},
	}
	cmd.Flags().StringSliceVar(&components, "component", nil, "The component to mutate (e.g. backend); required")
	cmd.Flags().IntVar(&threshold, "threshold", 0, "Minimum mutation score (0-100); defaults to the component's inner-loop.mutation-threshold")
	cmd.Flags().BoolVar(&all, "all", false, "Mutate the whole component, not just the classes changed since HEAD (nightly baseline)")
	return cmd
}

// discoverComponentsOrExit reads the active gh-optivem.yaml and returns the
// component set the runner operates over. Discovery is by convention: each
// returned component's component-tests.yaml is expected at
// <component.Path>/component-tests.yaml. Resolution mirrors the system-test
// runner — the component Path is taken verbatim from gh-optivem.yaml and
// resolved against the caller's cwd (the repo root, where gh-optivem.yaml lives).
func discoverComponentsOrExit() ([]componenttest.Component, error) {
	cfg, _, err := loadProjectConfigForRunner()
	if err != nil {
		return nil, err
	}
	return discoverComponents(cfg)
}

// discoverComponents maps a project config to its components — by kind first,
// then (for kind: system) by architecture shape:
//   - component:     the single declared component: block;
//   - multitier:     backend + frontend (each its own logical component);
//   - microservices: each backend service (by name) + the frontend;
//   - monolith:      the single `monolith` component.
//
// Logical names (the operator-chosen component.name / backend / frontend /
// <service> / monolith) are stable across languages, so `--component backend`
// reads the same on every stack. Backend services are emitted in sorted name
// order for deterministic output.
//
// Every kind then adds the test kit at system-test.path as the `system-test`
// component when it carries its own component-tests.yaml.
func discoverComponents(cfg *projectconfig.Config) ([]componenttest.Component, error) {
	return componenttest.WithSystemTest(discoverSystemComponents(cfg), cfg.SystemTest.Path, cfg.SystemTest.Lang)
}

// discoverSystemComponents returns the components declared by the component:
// or system: blocks of cfg.
func discoverSystemComponents(cfg *projectconfig.Config) []componenttest.Component {
	if cfg.IsComponent() {
		// One config, one component (a kind: component project declares
		// exactly one — Validate requires all four fields and rejects the
		// system blocks that would imply others).
		return []componenttest.Component{{
			Name: cfg.Component.Name,
			Path: cfg.Component.Path,
			Lang: cfg.Component.Lang,
		}}
	}
	sys := cfg.System
	var out []componenttest.Component
	if sys.Backend.Path != "" || sys.Frontend.Path != "" || len(sys.BackendServices) > 0 {
		if sys.Backend.Path != "" {
			out = append(out, componenttest.Component{Name: "backend", Path: sys.Backend.Path, Lang: sys.Backend.Lang})
		}
		names := make([]string, 0, len(sys.BackendServices))
		for name := range sys.BackendServices {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			ts := sys.BackendServices[name]
			out = append(out, componenttest.Component{Name: name, Path: ts.Path, Lang: ts.Lang})
		}
		if sys.Frontend.Path != "" {
			out = append(out, componenttest.Component{Name: "frontend", Path: sys.Frontend.Path, Lang: sys.Frontend.Lang})
		}
		return out
	}
	return []componenttest.Component{{Name: "monolith", Path: sys.Path, Lang: sys.Lang}}
}

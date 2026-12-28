// all_configs.go holds the --all-configs fan-out shared by `compile`, `test`,
// `config validate` and `config migrate`: a repo of many variants (one
// gh-optivem-<variant>.yaml each) runs a command over every config, prints
// one summary and exits non-zero when any config fails. Without the flag the
// commands work on one config, as before.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// allConfigsGlob names the configs --all-configs discovers, in the current
// directory.
const allConfigsGlob = projectconfig.VariantGlob

// allConfigsFlagUsage is the --all-configs help shared by the commands.
const allConfigsFlagUsage = "Run over every " + allConfigsGlob + " in the current directory: one summary, non-zero exit when any config fails"

// legacyConfigSuffix marks a legacy variant: it shares system.config and
// system.path with its non-legacy sibling and differs only in its system
// tests.
const legacyConfigSuffix = "-legacy.yaml"

// discoverAllConfigs returns the configs in dir matching allConfigsGlob,
// sorted, without the legacy variants unless includeLegacy. No config is an
// error.
func discoverAllConfigs(dir string, includeLegacy bool) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, allConfigsGlob))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range matches {
		if !includeLegacy && strings.HasSuffix(m, legacyConfigSuffix) {
			continue
		}
		out = append(out, m)
	}
	sort.Strings(out)
	if len(out) == 0 {
		abs, _ := filepath.Abs(dir)
		return nil, fmt.Errorf("--all-configs: no %s in %s", allConfigsGlob, abs)
	}
	return out, nil
}

// checkAllConfigsFlag refuses --all-configs together with one named config.
func checkAllConfigsFlag() error {
	if projectConfigPath != "" {
		return fmt.Errorf("--all-configs runs every %s; drop --config/-c", allConfigsGlob)
	}
	return nil
}

// configOutcome is one config's result in an --all-configs run.
type configOutcome struct {
	Config   string
	Err      error
	Duration time.Duration
}

// fanOutConfigs runs run for every config in order, never stopping at a
// failure, so one run reports every broken config.
func fanOutConfigs(out io.Writer, configs []string, run func(cfg string) error) []configOutcome {
	outcomes := make([]configOutcome, 0, len(configs))
	for _, cfg := range configs {
		fmt.Fprintf(out, "\n==================================================================\n  %s\n==================================================================\n", filepath.Base(cfg))
		start := time.Now()
		err := run(cfg)
		outcomes = append(outcomes, configOutcome{Config: cfg, Err: err, Duration: time.Since(start)})
	}
	return outcomes
}

// printConfigSummary prints one table of outcomes and returns an error when
// any config failed.
func printConfigSummary(out io.Writer, verb string, outcomes []configOutcome) error {
	fmt.Fprintf(out, "\n==================================================================\n  SUMMARY: %s\n==================================================================\n\n", verb)
	fmt.Fprintf(out, "%-48s %-8s %s\n", "Config", "Result", "Duration")
	var failed []string
	var total time.Duration
	for _, o := range outcomes {
		status := "PASSED"
		if o.Err != nil {
			status = "FAILED"
			failed = append(failed, filepath.Base(o.Config))
		}
		total += o.Duration
		fmt.Fprintf(out, "%-48s %-8s %s\n", filepath.Base(o.Config), status, o.Duration.Round(time.Second))
	}
	fmt.Fprintf(out, "Total duration: %s\n", total.Round(time.Second))
	for _, o := range outcomes {
		if o.Err != nil {
			fmt.Fprintf(out, "  %s: %v\n", filepath.Base(o.Config), o.Err)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s: %d of %d config(s) failed: %s", verb, len(failed), len(outcomes), strings.Join(failed, ", "))
	}
	fmt.Fprintf(out, "\nAll %d config(s) passed.\n", len(outcomes))
	return nil
}

// runSelfForConfig runs this gh-optivem binary with -c cfg and args, its
// output passed through. The commands that run one config exit the process
// on failure, so each config runs in its own process.
var runSelfForConfig = func(cfg string, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, append([]string{"-c", cfg}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// configSuiteSep joins a config and one of its non-default system-test
// suites into one --all-configs run (and its summary row).
const configSuiteSep = " --suite "

// expandConfigSuites adds one run per non-default system-test.suites: entry
// after each config, so a config naming latest and legacy runs both. A config
// that does not load runs once; its own run reports the error.
func expandConfigSuites(configs []string) []string {
	var out []string
	for _, cfg := range configs {
		out = append(out, cfg)
		pc, err := configcheck.LoadFromPathAnySchemaVersion(cfg)
		if err != nil {
			continue
		}
		for _, s := range pc.SystemTest.SuiteNames() {
			if s != projectconfig.SuiteLatest {
				out = append(out, cfg+configSuiteSep+s)
			}
		}
	}
	return out
}

// runAllConfigs fans args out over the configs in the current directory,
// each in its own gh-optivem process, and prints the summary. With
// includeLegacy every system-test suite of a config runs too.
func runAllConfigs(verb string, includeLegacy bool, args []string) error {
	if err := checkAllConfigsFlag(); err != nil {
		return err
	}
	configs, err := discoverAllConfigs(".", includeLegacy)
	if err != nil {
		return err
	}
	if includeLegacy {
		configs = expandConfigSuites(configs)
	}
	outcomes := fanOutConfigs(os.Stdout, configs, func(run string) error {
		if cfg, suite, ok := strings.Cut(run, configSuiteSep); ok {
			return runSelfForConfig(cfg, slices.Concat(args, []string{"--suite", suite}))
		}
		return runSelfForConfig(run, args)
	})
	return printConfigSummary(os.Stdout, verb, outcomes)
}

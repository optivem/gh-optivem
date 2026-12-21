// spec_commands.go wires the `gh optivem spec` command group: the
// spec-coverage gate described in docs/spec-gate/convention.md. It derives a
// lifecycle state per acceptance criterion from the use-case markdown and the
// JUnit XML test results, and gates the pipeline on the outcome.
//
// Exit codes follow the convention: 0 pass, 1 gate failed, 2 usage or
// configuration error. Every configuration, parse or I/O failure is reported
// with its true cause and exits 2; nothing is folded into a benign default.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

// specFlagUsage is the --flag usage text shared by the spec subcommands.
const specFlagUsage = "Feature flag considered on (repeatable); adds to flags: in the gh-optivem config's spec: section"

type specOptions struct {
	// Config is the gh-optivem config whose spec: section holds the
	// settings and whose system-test gives the results path: the one named
	// with -c/--config or GH_OPTIVEM_CONFIG, else ./gh-optivem.yaml.
	Config    string
	Mode      string
	Threshold float64
	JSON      bool
	HTML      string
	PRComment bool
	Flags     []string
}

func newSpecCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "spec",
		Short: "Spec-coverage gate: derive acceptance-criterion states from tests and gate on them",
		Long: `Spec-coverage gate (see docs/spec-gate/convention.md).

Use-case markdown files define acceptance criteria with stable IDs (UC-001.3).
Acceptance tests carry those IDs as tags that surface as properties in JUnit
XML. The gate reads only the markdown and the XML and derives a lifecycle
state per criterion: Planned, In progress, Verified, Failing or Waived.

Criteria are deleted from the use cases once their acceptance tests are green
(gh optivem implement does this), so the gate covers the criteria still
waiting to be built; 'spec generate' renders the built ones back from the
tagged tests.

Configuration lives in the spec: section of the gh-optivem config
(-c/--config or GH_OPTIVEM_CONFIG, default ./gh-optivem.yaml); without one
every setting is its default (specDir docs/use-cases, threshold 100).
Exit codes: 0 pass, 1 gate failed, 2 usage or configuration error.`,
		Example: `  gh optivem spec validate
  gh optivem spec check --mode lenient
  gh optivem spec check --mode strict --threshold 90 --html spec-report.html
  gh optivem spec generate --out criteria.feature`,
	}
	cmd.AddCommand(newSpecCheckCmd(), newSpecStatusCmd(), newSpecValidateCmd(), newSpecGenerateCmd())
	return cmd
}

func addSpecReportFlags(cmd *cobra.Command, opts *specOptions) {
	cmd.Flags().StringVar(&opts.Mode, "mode", spec.ModeLenient, "Gate mode: lenient (blocks on validation errors and Failing) or strict (also blocks on unverified in-scope criteria and coverage below the threshold)")
	cmd.Flags().Float64Var(&opts.Threshold, "threshold", 0, "Minimum spec coverage percent (0-100) for strict mode; overrides the spec: section (default 100)")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the JSON report (schema v1) instead of the terminal report")
	cmd.Flags().StringVar(&opts.HTML, "html", "", "Also write a self-contained HTML report to this path")
	cmd.Flags().BoolVar(&opts.PRComment, "pr-comment", false, "Print the sticky pull-request comment markdown instead of the terminal report (printed, never posted)")
	cmd.Flags().StringSliceVar(&opts.Flags, "flag", nil, specFlagUsage)
}

// specProjectConfig returns the gh-optivem config the spec commands read:
// the one named with -c/--config or GH_OPTIVEM_CONFIG, else ./gh-optivem.yaml.
func specProjectConfig() string {
	path, _ := projectconfig.ResolvePath(projectConfigPath)
	return path
}

// rejectSpecYAML refuses a retired spec.yaml (or spec-<lang>.yaml) named as
// the config: the spec settings now live in the gh-optivem config's spec:
// section, and reading spec.yaml as a gh-optivem config would silently give
// the defaults.
func rejectSpecYAML(configFile string) error {
	base := filepath.Base(configFile)
	if base == spec.ConfigFile || (strings.HasPrefix(base, "spec-") && strings.HasSuffix(base, ".yaml")) {
		return fmt.Errorf("--config %s: spec.yaml is no longer read; name the gh-optivem config (its spec: section holds the settings) and run `gh optivem migrate spec` to move spec.yaml there", configFile)
	}
	return nil
}

// runSpecCmd turns a run function's result into the process exit code:
// an error is a usage or configuration error (2), otherwise the returned code.
func runSpecCmd(fn func() (int, error)) {
	code, err := fn()
	if err != nil {
		fmt.Fprintf(os.Stderr, errorFormat, err)
		os.Exit(spec.ExitUsage)
	}
	if code != 0 {
		os.Exit(code)
	}
}

func newSpecCheckCmd() *cobra.Command {
	opts := specOptions{}
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Evaluate the spec-coverage gate and exit non-zero when it fails",
		Long: `Read the gh-optivem config's spec: section, the use-case markdown and the
JUnit XML results, derive the
state of every criterion, print the report and apply the gate for --mode.

Also appends a Markdown summary to the file named by GITHUB_STEP_SUMMARY when
that environment variable is set. With --pr-comment the sticky pull-request
comment body (marker <!-- gh-optivem-spec -->) is printed instead of the
terminal report; posting it is left to the workflow.

The settings come from the spec: section and the results path from the
system-test (lang and path) of the gh-optivem config: ./gh-optivem.yaml, or in
a repo of several configs the one named with -c <config> or GH_OPTIVEM_CONFIG,
so each config's run gates its own results.

Exit codes: 0 pass, 1 gate failed, 2 usage or configuration error.`,
		Example: `  gh optivem spec check
  gh optivem spec check -c gh-optivem-monolith-java.yaml --mode strict
  gh optivem spec check --mode strict --threshold 95
  gh optivem spec check --json > spec-report.json
  gh optivem spec check --pr-comment --html spec-report.html`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts.Config = specProjectConfig()
			runSpecCmd(func() (int, error) { return runSpecCheck(opts, cmd, cmd.OutOrStdout(), true) })
		},
	}
	addSpecReportFlags(cmd, &opts)
	return cmd
}

func newSpecStatusCmd() *cobra.Command {
	opts := specOptions{}
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show criterion states and coverage without failing on the gate verdict",
		Long: `Same report as 'check', but the exit code only reflects usage or
configuration errors (2). A failing gate verdict is shown, not enforced, so
this is safe for local use and dashboards. Like 'check', the settings and the
results path come from the gh-optivem config: -c <config> or
GH_OPTIVEM_CONFIG, else ./gh-optivem.yaml.`,
		Example: `  gh optivem spec status
  gh optivem spec status --mode strict --html spec-report.html`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts.Config = specProjectConfig()
			runSpecCmd(func() (int, error) { return runSpecCheck(opts, cmd, cmd.OutOrStdout(), false) })
		},
	}
	addSpecReportFlags(cmd, &opts)
	return cmd
}

func newSpecValidateCmd() *cobra.Command {
	opts := specOptions{}
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate the use-case markdown only (no test results needed)",
		Long: `Parse the use-case markdown in specDir (from the gh-optivem config's spec:
section) and fail on duplicate criterion IDs,
IDs whose prefix does not match the use case id, and missing or malformed
front matter. Does not read test results.

Exit codes: 0 valid, 1 validation errors, 2 usage or configuration error.`,
		Example: `  gh optivem spec validate
  gh optivem spec validate -c gh-optivem-monolith-java.yaml`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts.Config = specProjectConfig()
			runSpecCmd(func() (int, error) { return runSpecValidate(opts, cmd.OutOrStdout()) })
		},
	}
	return cmd
}

// specInputs is everything loaded from the spec: section, the markdown and the XML.
type specInputs struct {
	cfg      spec.Config
	base     string
	useCases []spec.UseCase
	tests    []spec.Test
}

func resolveUnder(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

// loadSpecInputs loads the spec: section of the gh-optivem config
// configFile, its use cases and, with needResults, the JUnit results whose
// path comes from the same config's system-test. Relative paths resolve
// against the config's directory.
func loadSpecInputs(configFile string, needResults bool) (specInputs, error) {
	if err := rejectSpecYAML(configFile); err != nil {
		return specInputs{}, err
	}
	cfg, err := spec.LoadConfig(configFile)
	if err != nil {
		return specInputs{}, err
	}
	base := filepath.Dir(configFile)
	useCases, err := spec.LoadDir(resolveUnder(base, cfg.SpecDir))
	if err != nil {
		return specInputs{}, err
	}
	in := specInputs{cfg: cfg, base: base, useCases: useCases}
	if !needResults {
		return in, nil
	}
	results, err := spec.ResultsFromProjectFile(configFile)
	if err != nil {
		return specInputs{}, err
	}
	files, err := expandResultGlobs(base, results, cfg.Exclude)
	if err != nil {
		return specInputs{}, err
	}
	if len(files) == 0 {
		return specInputs{}, fmt.Errorf("no JUnit XML files matched results %v (excluding %v) under %s; run the tests first", results, []string(cfg.Exclude), base)
	}
	in.tests, err = spec.ReadJUnitFiles(files)
	if err != nil {
		return specInputs{}, err
	}
	return in, nil
}

func (o specOptions) reportOptions(cmd *cobra.Command) spec.Options {
	ro := spec.Options{Mode: o.Mode, Flags: o.Flags, Now: time.Now()}
	if cmd != nil && cmd.Flags().Changed("threshold") {
		t := o.Threshold
		ro.Threshold = &t
	}
	return ro
}

func buildGatedReport(in specInputs, ro spec.Options) (spec.Report, error) {
	if ro.Threshold != nil && (*ro.Threshold < 0 || *ro.Threshold > 100) {
		return spec.Report{}, fmt.Errorf("--threshold %v must be between 0 and 100", *ro.Threshold)
	}
	rep := spec.BuildReport(in.useCases, in.tests, in.cfg, ro)
	if err := spec.ApplyGate(&rep); err != nil {
		return spec.Report{}, err
	}
	return rep, nil
}

func runSpecCheck(opts specOptions, cmd *cobra.Command, out io.Writer, enforce bool) (int, error) {
	if opts.JSON && opts.PRComment {
		return 0, errors.New("--json and --pr-comment are mutually exclusive")
	}
	in, err := loadSpecInputs(opts.Config, true)
	if err != nil {
		return 0, err
	}
	rep, err := buildGatedReport(in, opts.reportOptions(cmd))
	if err != nil {
		return 0, err
	}
	switch {
	case opts.JSON:
		data, err := rep.JSON()
		if err != nil {
			return 0, fmt.Errorf("render JSON report: %w", err)
		}
		fmt.Fprintln(out, string(data))
	case opts.PRComment:
		fmt.Fprintln(out, spec.RenderPRComment(rep))
	default:
		fmt.Fprint(out, spec.RenderText(rep))
	}
	if opts.HTML != "" {
		if err := os.WriteFile(opts.HTML, []byte(spec.RenderHTML(rep, time.Now())), 0o644); err != nil {
			return 0, fmt.Errorf("write HTML report %s: %w", opts.HTML, err)
		}
	}
	if err := appendStepSummary(rep); err != nil {
		return 0, err
	}
	if enforce {
		return rep.ExitCode(), nil
	}
	return 0, nil
}

// appendStepSummary appends the Markdown summary to GITHUB_STEP_SUMMARY when set.
func appendStepSummary(rep spec.Report) error {
	file := os.Getenv("GITHUB_STEP_SUMMARY")
	if file == "" {
		return nil
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open GITHUB_STEP_SUMMARY %s: %w", file, err)
	}
	if _, err := f.WriteString(spec.RenderSummaryMarkdown(rep) + "\n"); err != nil {
		f.Close()
		return fmt.Errorf("write GITHUB_STEP_SUMMARY %s: %w", file, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close GITHUB_STEP_SUMMARY %s: %w", file, err)
	}
	return nil
}

func runSpecValidate(opts specOptions, out io.Writer) (int, error) {
	in, err := loadSpecInputs(opts.Config, false)
	if err != nil {
		return 0, err
	}
	errs := spec.Validate(in.useCases)
	for _, w := range spec.Warnings(in.useCases) {
		fmt.Fprintf(out, "WARN %s\n", w)
	}
	if len(errs) == 0 {
		criteria, planned := 0, 0
		for _, uc := range in.useCases {
			if uc.Planned() {
				planned++
				continue
			}
			criteria += len(uc.Criteria)
		}
		fmt.Fprintf(out, "OK: %d use case(s) valid, %d criteria gated", len(in.useCases), criteria)
		if planned > 0 {
			fmt.Fprintf(out, " (%d planned use case(s) not gated)", planned)
		}
		fmt.Fprintln(out)
		return 0, nil
	}
	for _, e := range errs {
		fmt.Fprintf(out, "ERROR [%s] %s\n", e.Code, e.Message)
	}
	fmt.Fprintf(out, "%d validation error(s)\n", len(errs))
	return spec.ExitGateFailed, nil
}

// expandResultGlobs resolves the results globs under base; see
// spec.ExpandResultGlobs.
func expandResultGlobs(base string, patterns, excludes []string) ([]string, error) {
	return spec.ExpandResultGlobs(base, patterns, excludes)
}

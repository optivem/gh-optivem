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
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

// specFlagUsage is the --flag usage text shared by the spec subcommands.
const specFlagUsage = "Feature flag considered on (repeatable); adds to flags: in spec.yaml"

const defaultSpecConfig = "spec.yaml"

type specOptions struct {
	Config string
	// ProjectConfig is the gh-optivem config the results path comes from:
	// the one named with -c or GH_OPTIVEM_CONFIG, or "" for the
	// gh-optivem.yaml next to spec.yaml.
	ProjectConfig string
	Mode          string
	Threshold     float64
	JSON          bool
	HTML          string
	PRComment     bool
	Flags         []string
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

Configuration lives in spec.yaml (default: ./spec.yaml, override with --config).
Exit codes: 0 pass, 1 gate failed, 2 usage or configuration error.`,
		Example: `  gh optivem spec validate
  gh optivem spec check --mode lenient
  gh optivem spec check --mode strict --threshold 90 --html spec-report.html
  gh optivem spec generate --out criteria.feature`,
	}
	cmd.AddCommand(newSpecCheckCmd(), newSpecStatusCmd(), newSpecValidateCmd(), newSpecGenerateCmd())
	return cmd
}

func addSpecConfigFlag(cmd *cobra.Command, opts *specOptions) {
	cmd.Flags().StringVar(&opts.Config, "config", defaultSpecConfig, "Path to spec.yaml")
}

// specProjectConfigFlag is the hidden long name of the spec report
// commands' -c: their --config names spec.yaml, which hides the global
// -c/--config, so -c is bound to the gh-optivem config here.
const specProjectConfigFlag = "gh-optivem-config"

func addSpecReportFlags(cmd *cobra.Command, opts *specOptions) {
	addSpecConfigFlag(cmd, opts)
	cmd.Flags().StringVarP(&projectConfigPath, specProjectConfigFlag, "c", "", "Path to the gh-optivem config the results path comes from (default: $GH_OPTIVEM_CONFIG or gh-optivem.yaml next to spec.yaml)")
	_ = cmd.Flags().MarkHidden(specProjectConfigFlag)
	cmd.Flags().StringVar(&opts.Mode, "mode", spec.ModeLenient, "Gate mode: lenient (blocks on validation errors and Failing) or strict (also blocks on unverified in-scope criteria and coverage below the threshold)")
	cmd.Flags().Float64Var(&opts.Threshold, "threshold", 0, "Minimum spec coverage percent (0-100) for strict mode; overrides spec.yaml (default 100)")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the JSON report (schema v1) instead of the terminal report")
	cmd.Flags().StringVar(&opts.HTML, "html", "", "Also write a self-contained HTML report to this path")
	cmd.Flags().BoolVar(&opts.PRComment, "pr-comment", false, "Print the sticky pull-request comment markdown instead of the terminal report (printed, never posted)")
	cmd.Flags().StringSliceVar(&opts.Flags, "flag", nil, specFlagUsage)
}

// specProjectConfig returns the gh-optivem config named with -c or
// GH_OPTIVEM_CONFIG, or "" when neither is set (the gh-optivem.yaml next to
// spec.yaml is then used).
func specProjectConfig() string {
	path, explicit := projectconfig.ResolvePath(projectConfigPath)
	if !explicit {
		return ""
	}
	return path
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
		Long: `Read spec.yaml, the use-case markdown and the JUnit XML results, derive the
state of every criterion, print the report and apply the gate for --mode.

Also appends a Markdown summary to the file named by GITHUB_STEP_SUMMARY when
that environment variable is set. With --pr-comment the sticky pull-request
comment body (marker <!-- gh-optivem-spec -->) is printed instead of the
terminal report; posting it is left to the workflow.

The results path comes from the gh-optivem config's system-test (lang and
path): the gh-optivem.yaml next to spec.yaml, or in a repo of several configs
the one named with -c <config> or GH_OPTIVEM_CONFIG, so each config's run
gates its own results against the one spec.yaml. --config names spec.yaml.

Exit codes: 0 pass, 1 gate failed, 2 usage or configuration error.`,
		Example: `  gh optivem spec check
  gh optivem spec check -c gh-optivem-monolith-java.yaml --mode strict
  gh optivem spec check --mode strict --threshold 95
  gh optivem spec check --json > spec-report.json
  gh optivem spec check --pr-comment --html spec-report.html`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts.ProjectConfig = specProjectConfig()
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
this is safe for local use and dashboards. Like 'check', the results path
comes from the gh-optivem config: -c <config> or GH_OPTIVEM_CONFIG, else the
gh-optivem.yaml next to spec.yaml.`,
		Example: `  gh optivem spec status
  gh optivem spec status --mode strict --html spec-report.html`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts.ProjectConfig = specProjectConfig()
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
		Long: `Parse the use-case markdown in specDir and fail on duplicate criterion IDs,
IDs whose prefix does not match the use case id, and missing or malformed
front matter. Does not read test results.

Exit codes: 0 valid, 1 validation errors, 2 usage or configuration error.`,
		Example: `  gh optivem spec validate
  gh optivem spec validate --config path/to/spec.yaml`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			runSpecCmd(func() (int, error) { return runSpecValidate(opts, cmd.OutOrStdout()) })
		},
	}
	addSpecConfigFlag(cmd, &opts)
	return cmd
}

// specInputs is everything loaded from spec.yaml, the markdown and the XML.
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

// loadSpecInputs loads spec.yaml (configFile), its use cases and, with
// needResults, the JUnit results whose path comes from projectFile (the
// gh-optivem config named with -c / GH_OPTIVEM_CONFIG; "" is the
// gh-optivem.yaml next to spec.yaml).
func loadSpecInputs(configFile, projectFile string, needResults bool) (specInputs, error) {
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
	results, err := cfg.ResolveResultsFrom(base, projectFile, os.Stderr)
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
	in, err := loadSpecInputs(opts.Config, opts.ProjectConfig, true)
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
	in, err := loadSpecInputs(opts.Config, "", false)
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

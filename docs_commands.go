// docs_commands.go wires `gh optivem docs build`: the local HTML site of the
// use case model, each acceptance criterion linked to the acceptance tests
// that carry its ID and colored by its coverage in the latest test results
// (optivem/home#27).
package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/docsite"
	"github.com/optivem/gh-optivem/internal/runview"
	"github.com/optivem/gh-optivem/internal/spec"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

type docsBuildOptions struct {
	Config  string
	Tests   []string
	Results []string
	Out     string
	Name    string
}

func newDocsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "docs",
		Short: "Build the local HTML docs site of the use case model",
	}
	cmd.AddCommand(newDocsBuildCmd())
	return cmd
}

func newDocsBuildCmd() *cobra.Command {
	opts := docsBuildOptions{}
	cmd := &cobra.Command{
		Use:   "build",
		Short: "Write a local HTML site of the use case model, each criterion linked to its acceptance tests",
		Long: `Write a static HTML site of the use case model to --out (default ./site):
an index page with the use case diagram (use-cases.md in the use cases dir)
and the list of use cases, and one page per use case with its narrative and
its acceptance criteria. Under each criterion are the acceptance tests that
carry its ID (@UC-NNN.M), each linked to its source file and shown as the
Gherkin scenario 'spec generate' writes for it. Criteria whose text was
deleted once their tests went green are listed from the tests.

Each use case and criterion is colored by its coverage in the latest test
results (the JUnit XML 'spec check' reads): passing when every result that
carries the criterion ID passed, failing when one failed, and no test result
otherwise. A use case fails when one of its criteria fails and passes when
all of them pass. The results come from --results (repeatable globs), or by
default from the config's system-test lang and path; no matching file builds
the site with no test results, and says so on the index page.

The use cases come from the specDir of the gh-optivem config's spec: section
(-c/--config or GH_OPTIVEM_CONFIG, default ./gh-optivem.yaml). The tests are
read from --tests (repeatable), or by default from the same config's
system-test.paths.at-test; the spec: section's exclude globs apply.

All or nothing: a use case with a front matter error, a test the grammar
cannot parse, or a test tagged with a criterion of an unknown use case fails
the build, and nothing is written. Open <out>/index.html in a browser.

A build also removes from --out the use case pages an earlier build wrote for
use cases that no longer exist, and names each; other files stay.

Each use case page lists the 'gh optivem implement' runs that touched it
(read from .gh-optivem/runs/ next to the config: every run whose steps or
agents' declared outputs carry the use case ID), each linked to the run's
page that 'gh optivem run view' writes. That page links back to the use cases.

Exit codes: 0 ok, 2 usage, configuration or parse error.`,
		Example: `  gh optivem docs build
  gh optivem docs build --out build/site --name "Hotel Booking"`,
		Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			opts.Config = specProjectConfig()
			runSpecCmd(func() (int, error) { return 0, runDocsBuild(opts, cmd.OutOrStdout()) })
		},
	}
	cmd.Flags().StringSliceVar(&opts.Tests, "tests", nil, "Acceptance-test directory or file (repeatable); default: system-test.paths.at-test from the gh-optivem config")
	cmd.Flags().StringSliceVar(&opts.Results, "results", nil, "JUnit XML glob of the latest test results, relative to the config's directory (repeatable); default: derived from the config's system-test lang and path")
	cmd.Flags().StringVar(&opts.Out, "out", "site", "Directory the site is written to")
	cmd.Flags().StringVar(&opts.Name, "name", "", "Project name shown on every page; default: the name of the config's directory")
	return cmd
}

func runDocsBuild(opts docsBuildOptions, out io.Writer) error {
	if err := rejectSpecYAML(opts.Config); err != nil {
		return err
	}
	cfg, err := spec.LoadConfig(opts.Config)
	if err != nil {
		return err
	}
	base := filepath.Dir(opts.Config)
	specDir := resolveUnder(base, cfg.SpecDir)
	useCases, err := spec.LoadDir(specDir)
	if err != nil {
		return err
	}
	in := docsite.Input{Name: opts.Name}
	if in.Name == "" {
		abs, err := filepath.Abs(base)
		if err != nil {
			return fmt.Errorf("resolve %s: %w", base, err)
		}
		in.Name = filepath.Base(abs)
	}
	for _, uc := range useCases {
		data, err := os.ReadFile(filepath.Join(specDir, filepath.FromSlash(uc.File)))
		if err != nil {
			return fmt.Errorf("read use case %s: %w", uc.File, err)
		}
		in.UseCases = append(in.UseCases, docsite.UseCase{Spec: uc, Markdown: string(data)})
	}
	diagram, err := os.ReadFile(filepath.Join(specDir, spec.UseCaseDiagramFile))
	switch {
	case err == nil:
		in.Diagram = string(diagram)
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("read use case diagram: %w", err)
	}
	dirs := opts.Tests
	if len(dirs) == 0 {
		if dirs, err = configTestDirs(opts.Config); err != nil {
			return err
		}
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); err != nil {
			return fmt.Errorf("test dir: %w", err)
		}
	}
	if in.Tests, err = generate.ReadTests(dirs, cfg.Exclude); err != nil {
		return fmt.Errorf("read acceptance tests:\n%w", err)
	}
	if err := readDocsResults(&in, opts, base, cfg.Exclude); err != nil {
		return err
	}
	outAbs, err := filepath.Abs(opts.Out)
	if err != nil {
		return fmt.Errorf("resolve --out %s: %w", opts.Out, err)
	}
	var hrefErr error
	in.TestHref = func(file string) string {
		href, err := relativeHref(outAbs, file)
		hrefErr = errors.Join(hrefErr, err)
		return href
	}
	if in.Runs, err = readDocsRuns(filepath.Join(base, ".gh-optivem", "runs"), outAbs); err != nil {
		return err
	}
	pages, err := docsite.Build(in)
	if err := errors.Join(err, hrefErr); err != nil {
		return err
	}
	if err := os.MkdirAll(opts.Out, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", opts.Out, err)
	}
	names := make([]string, 0, len(pages))
	for name := range pages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(opts.Out, name), pages[name], 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	fmt.Fprintf(out, "Wrote %d page(s): %s\n", len(pages), filepath.Join(opts.Out, docsite.IndexPage))
	return removeStaleUseCasePages(opts.Out, pages, out)
}

// removeStaleUseCasePages removes from dir the use case pages an earlier build
// wrote that this one did not, and names each. Files docs build did not write
// stay.
func removeStaleUseCasePages(dir string, pages map[string][]byte, out io.Writer) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("look for removed use cases in %s: %w", dir, err)
	}
	for _, e := range entries {
		name := e.Name()
		if _, written := pages[name]; written || !e.Type().IsRegular() || !docsite.IsUseCasePageName(name) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("check whether docs build wrote %s: %w", path, err)
		}
		if !docsite.IsBuiltPage(data) {
			continue
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove the page of a removed use case: %w", err)
		}
		fmt.Fprintf(out, "Removed %s: its use case no longer exists\n", path)
	}
	return nil
}

// readDocsResults reads the latest JUnit results into in: from the --results
// globs, else from the globs the config's system-test gives. No matching file
// is a site with no test results; an unreadable or malformed file is an error.
func readDocsResults(in *docsite.Input, opts docsBuildOptions, base string, exclude []string) error {
	globs := opts.Results
	if len(globs) == 0 {
		var err error
		if globs, err = spec.ResultsFromProjectFile(opts.Config); err != nil {
			return fmt.Errorf("%w (or pass --results)", err)
		}
	}
	files, err := spec.ExpandResultGlobs(base, globs, exclude)
	if err != nil {
		return err
	}
	in.ResultsSource = strings.Join(globs, ", ")
	if len(files) == 0 {
		return nil
	}
	if in.Results, err = spec.ReadJUnitFiles(files); err != nil {
		return err
	}
	return nil
}

// readDocsRuns reads the runs under runsDir with the use cases each touched,
// each linked from the site directory to its run view page when that page
// exists. No runs directory is a site with no runs.
func readDocsRuns(runsDir, siteDir string) ([]docsite.Run, error) {
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read runs: %w", err)
	}
	var runs []docsite.Run
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(runsDir, e.Name())
		ucs, err := runview.UseCases(dir)
		if err != nil {
			return nil, err
		}
		if len(ucs) == 0 {
			continue
		}
		status, err := runview.RunStatus(dir)
		if err != nil {
			return nil, fmt.Errorf("run %s: %w", e.Name(), err)
		}
		r := docsite.Run{TS: e.Name(), Status: status, UseCases: ucs}
		page := filepath.Join(dir, runview.FileName)
		if _, err := os.Stat(page); err == nil {
			if r.Href, err = relativeHref(siteDir, page); err != nil {
				return nil, fmt.Errorf("run %s: %w", e.Name(), err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("run %s: %w", e.Name(), err)
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// absPath resolves a path for relativeHref; a test replaces it to make the
// resolving fail.
var absPath = filepath.Abs

// relativeHref is the URL, percent-encoded, from the site directory to file; a
// file on another volume gets an absolute file URL.
func relativeHref(siteDir, file string) (string, error) {
	abs, err := absPath(filepath.FromSlash(file))
	if err != nil {
		return "", fmt.Errorf("link to %s: %w", file, err)
	}
	rel, err := filepath.Rel(siteDir, abs)
	if err != nil {
		u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(abs)}
		return u.String(), nil
	}
	u := url.URL{Path: filepath.ToSlash(rel)}
	return u.String(), nil
}

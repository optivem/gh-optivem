// docs_commands.go wires `gh optivem docs build`: the local HTML site of the
// use case model, each acceptance criterion linked to the acceptance tests
// that carry its ID (optivem/home#27).
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/docsite"
	"github.com/optivem/gh-optivem/internal/spec"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

type docsBuildOptions struct {
	Config string
	Tests  []string
	Out    string
	Name   string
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

The use cases come from the specDir of the gh-optivem config's spec: section
(-c/--config or GH_OPTIVEM_CONFIG, default ./gh-optivem.yaml). The tests are
read from --tests (repeatable), or by default from the same config's
system-test.paths.at-test; the spec: section's exclude globs apply.

All or nothing: a use case with a front matter error, a test the grammar
cannot parse, or a test tagged with a criterion of an unknown use case fails
the build, and nothing is written. Open <out>/index.html in a browser.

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
	outAbs, err := filepath.Abs(opts.Out)
	if err != nil {
		return fmt.Errorf("resolve --out %s: %w", opts.Out, err)
	}
	in.TestHref = func(file string) string { return relativeHref(outAbs, file) }
	pages, err := docsite.Build(in)
	if err != nil {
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
	return nil
}

// relativeHref is the link from the site directory to file, with forward
// slashes; a file on another volume gets an absolute file URL.
func relativeHref(siteDir, file string) string {
	abs, err := filepath.Abs(filepath.FromSlash(file))
	if err != nil {
		return filepath.ToSlash(file)
	}
	rel, err := filepath.Rel(siteDir, abs)
	if err != nil {
		return "file:///" + filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

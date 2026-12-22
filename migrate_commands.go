// migrate_commands.go wires `gh optivem migrate wip-tests`: it moves a
// project off the retired GH_OPTIVEM_RUN_WIP_TESTS gate (optivem/gh-optivem#348),
// `gh optivem migrate push-side`: it swaps a scaffolded repo's old
// pr-side.yml for push-side.yml (optivem/gh-optivem#402), and `gh optivem
// migrate spec`: it moves spec.yaml (and per-language spec files) into a spec:
// section of every gh-optivem config (optivem/gh-optivem#426, #479), and `gh optivem migrate statuses`: it moves
// an existing board's tickets off the statuses the story flow renamed
// (optivem/gh-optivem#468).
// Each WIP-gated acceptance test loses its gate and is disabled with the
// language's own annotation, the story's ID as the reason
// (optivem/gh-optivem#391).
package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	trackergithub "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
	"github.com/optivem/gh-optivem/internal/spec"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

var migrateIssueRe = regexp.MustCompile(`^(?:[\w.-]+/[\w.-]+)?#\d+$`)

type migrateWipTestsOptions struct {
	Dir   string
	Tests []string
	Issue string
}

func newMigrateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Migrate a generated project to a newer convention",
	}
	cmd.AddCommand(newMigrateWipTestsCmd())
	cmd.AddCommand(newMigratePushSideCmd())
	cmd.AddCommand(newMigrateSpecCmd())
	cmd.AddCommand(newMigrateStatusesCmd())
	return cmd
}

func newMigrateStatusesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "statuses",
		Short: "Move a board's tickets off the statuses the story flow renamed",
		Long: `The story flow renamed seven ticket statuses: Ready is Acceptance Criteria
Approved, Tests In Progress is Acceptance Tests In Progress, Tests In Review is
Acceptance Tests In Review, Tests Approved is Acceptance Tests Approved, In
Acceptance is In Acceptance Stage, In Refinement is Acceptance Criteria In
Progress and Acceptance Criteria Drafted is Acceptance Criteria Prepared.
Backlog, Code In Progress, Development Done and Done keep their names.

This command moves every ticket of the project's board (project in
gh-optivem.yaml) that still stands at an old status to its new one: on GitHub
each open issue's status: label (status:ready becomes
status:acceptance-criteria-approved, with its native status), on a markdown
board each old status folder's files (ready/ into
acceptance-criteria-approved/). Each move is printed. Run it again and nothing
changes. Commit a markdown board's change.`,
		Example: `  gh optivem migrate statuses
  gh optivem migrate statuses -c gh-optivem-shop.yaml`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, _ := projectconfig.ResolvePath(projectConfigPath)
			cfg, err := projectconfig.LoadFromPath(path)
			if err != nil {
				return fmt.Errorf("migrate statuses: %w", err)
			}
			return runMigrateStatuses(cmd.Context(), cfg.Project, nil, cmd.OutOrStdout())
		},
	}
}

// runMigrateStatuses moves the tickets of project's board off the renamed
// statuses (tracker.RenamedStatuses). gh reaches GitHub (nil: the real gh CLI);
// a markdown board is migrated on disk.
func runMigrateStatuses(ctx context.Context, project projectconfig.Project, gh trackergithub.GhRunner, out io.Writer) error {
	var (
		moved int
		err   error
	)
	switch project.Provider {
	case projectconfig.ProviderGitHub:
		var tr *trackergithub.Tracker
		if tr, err = trackergithub.New(project.URL, gh); err == nil {
			moved, err = tr.MigrateStatuses(ctx, out)
		}
	case projectconfig.ProviderMarkdown:
		dir := project.URL
		if env := os.Getenv(factory.EnvBoardDir); env != "" {
			dir = env
		}
		if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
			return fmt.Errorf("migrate statuses: markdown board %q is not a directory", dir)
		}
		moved, err = markdown.MigrateStatuses(dir, out)
	default:
		_, err = factory.Open(ctx, project)
		if err == nil {
			err = fmt.Errorf("the %s tracker cannot migrate its statuses", project.Provider)
		}
	}
	if err != nil {
		return fmt.Errorf("migrate statuses: %w", err)
	}
	if moved == 0 {
		fmt.Fprintf(out, "Already migrated: no ticket stands at a renamed status (%s); nothing changed.\n", renamedStatusNames())
		return nil
	}
	fmt.Fprintf(out, "Moved %d ticket(s) to the new statuses.\n", moved)
	return nil
}

func renamedStatusNames() string {
	var names []string
	for _, r := range tracker.RenamedStatuses {
		names = append(names, r.Old)
	}
	return strings.Join(names, ", ")
}

func newMigrateSpecCmd() *cobra.Command {
	dir := "."
	cmd := &cobra.Command{
		Use:   "spec",
		Short: "Move spec.yaml into a spec: section of every gh-optivem config",
		Long: `The spec gate reads its settings from a spec: section of the gh-optivem
config; spec.yaml (and the older per-language spec-<lang>.yaml files) are no
longer read.

This command merges spec.yaml and spec-java.yaml, spec-dotnet.yaml and
spec-typescript.yaml in --dir, drops the retired results key, writes the result
as a spec: section at the end of every gh-optivem*.yaml in --dir and deletes
the spec files. A key spec.yaml sets wins; excludes, flags and waivers are
combined and the highest threshold is kept. Differing specDir or
criteriaAtGreen values, a config that already has a spec: section, or no
gh-optivem*.yaml in --dir are an error and nothing is changed. With no
per-language file, spec.yaml's text moves as is, comments included. Run it
again and nothing changes. Commit the result, and drop --config spec.yaml from
any workflow that runs 'gh optivem spec': name the gh-optivem config with -c.`,
		Example: `  gh optivem migrate spec
  gh optivem migrate spec --dir ../shop`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMigrateSpec(dir, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&dir, "dir", dir, "Repo root: holds spec.yaml and the gh-optivem configs")
	return cmd
}

func runMigrateSpec(dir string, out io.Writer) error {
	res, err := spec.MigrateDir(dir)
	if err != nil {
		return fmt.Errorf("migrate spec: %w", err)
	}
	if len(res.Updated) == 0 && len(res.Removed) == 0 {
		fmt.Fprintf(out, "Already migrated: %s has no %s or spec-<lang>.yaml; nothing changed.\n", dir, spec.ConfigFile)
		return nil
	}
	for _, f := range res.Updated {
		fmt.Fprintf(out, "Wrote the spec: section of %s.\n", f)
	}
	for _, f := range res.Removed {
		fmt.Fprintf(out, "Removed %s.\n", f)
	}
	fmt.Fprintln(out, "Commit the change.")
	return nil
}

func newMigratePushSideCmd() *cobra.Command {
	dir := "."
	cmd := &cobra.Command{
		Use:   "push-side",
		Short: "Swap the old pr-side.yml workflow for push-side.yml",
		Long: `Repos scaffolded before gh-optivem 1.8.0 carry .github/workflows/pr-side.yml,
which calls the removed 'gh optivem pr check-side', so their PR checks go red.
The scaffolder now writes .github/workflows/push-side.yml instead: on each push
to the default branch it runs 'gh optivem push check-side'.

This command writes push-side.yml (when missing) and deletes pr-side.yml in the
repo at --dir. Run it again and nothing changes. A push-side.yml that differs
from the template is a local edit and is never overwritten: while pr-side.yml
is still there that is an error and nothing is changed. Commit the result.`,
		Example: `  gh optivem migrate push-side
  gh optivem migrate push-side --dir ../shop-backend`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMigratePushSide(dir, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&dir, "dir", dir, "Repo root: holds .github/workflows")
	return cmd
}

func runMigratePushSide(dir string, out io.Writer) error {
	res, err := templates.MigratePushSideWorkflow(dir)
	if err != nil {
		return fmt.Errorf("migrate push-side: %w", err)
	}
	wf := filepath.Join(dir, ".github", "workflows")
	switch {
	case !res.Wrote && !res.Removed:
		fmt.Fprintf(out, "Already migrated: %s has no %s; nothing changed.\n", wf, templates.LegacyPRSideWorkflowFile)
		return nil
	case res.Wrote:
		fmt.Fprintf(out, "Wrote %s.\n", filepath.Join(wf, templates.PushSideWorkflowFile))
	}
	if res.Removed {
		fmt.Fprintf(out, "Removed %s.\n", filepath.Join(wf, templates.LegacyPRSideWorkflowFile))
	}
	fmt.Fprintln(out, "Commit the change to the default branch.")
	return nil
}

func newMigrateWipTestsCmd() *cobra.Command {
	opts := migrateWipTestsOptions{}
	cmd := &cobra.Command{
		Use:   "wip-tests",
		Short: "Move WIP-gated acceptance tests to the disable annotation",
		Long: `Older projects switch a test off with the GH_OPTIVEM_RUN_WIP_TESTS gate: a
Java @EnabledIfEnvironmentVariable annotation, or a C# / TypeScript skip statement
in the test body. The test runner no longer skips those tests, so they run and fail.

This command removes the gate from each such test and disables it with the
language's own annotation, whose reason is --issue and nothing else: Java
@Disabled("#123"), C# [Fact(Skip = "#123")] / [Theory(Skip = "#123")],
TypeScript test.skip(true, '#123'); as the first line of the test body.

The tests are read from --tests (repeatable), or by default from
system-test.paths.at-test in gh-optivem.yaml. Run it again and nothing changes;
a project with no WIP-gated tests is reported and left alone. All or nothing: if
a gate cannot be removed, no file is written.`,
		Example: `  gh optivem migrate wip-tests --issue '#123'
  gh optivem migrate wip-tests --issue '#123' --tests system-test/java/src/test/java`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMigrateWipTests(opts, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.Dir, "dir", ".", "Project root: holds gh-optivem.yaml")
	cmd.Flags().StringSliceVar(&opts.Tests, "tests", nil, "Acceptance-test directory or file (repeatable); default: system-test.paths.at-test from gh-optivem.yaml")
	cmd.Flags().StringVar(&opts.Issue, "issue", "", "Story the migrated tests wait for, `#N` or `owner/repo#N`: the disable reason (required)")
	_ = cmd.MarkFlagRequired("issue")
	return cmd
}

type migratedFile struct {
	path string
	mode fs.FileMode
	out  []byte
}

func runMigrateWipTests(opts migrateWipTestsOptions, out io.Writer) error {
	issue := strings.TrimSpace(opts.Issue)
	if !strings.HasPrefix(issue, "#") && !strings.Contains(issue, "#") && issue != "" {
		issue = "#" + issue
	}
	if !migrateIssueRe.MatchString(issue) {
		return fmt.Errorf("--issue %q: want `#<number>` or `<owner>/<repo>#<number>`", opts.Issue)
	}
	reason := disabledtests.Reason(issue)
	dirs := opts.Tests
	if len(dirs) == 0 {
		var err error
		if dirs, err = defaultTestDirs(opts.Dir); err != nil {
			return err
		}
	}
	var files []string
	for _, d := range dirs {
		info, err := os.Stat(d)
		if err != nil {
			return fmt.Errorf("test dir: %w", err)
		}
		if !info.IsDir() {
			files = append(files, d)
			continue
		}
		err = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() && (e.Name() == "node_modules" || e.Name() == ".git" || e.Name() == "bin" || e.Name() == "obj") {
				return filepath.SkipDir
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".java", ".cs", ".ts":
				if !e.IsDir() {
					files = append(files, p)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	slices.Sort(files)

	var changed []migratedFile
	var names []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "GH_OPTIVEM_RUN_WIP_TESTS") {
			continue
		}
		stripped, n, err := generate.StripWipGates(filepath.ToSlash(f), src)
		if err != nil {
			return fmt.Errorf("migrate wip-tests: nothing was written: %w", err)
		}
		lang, _ := disabledtests.LangOf(f)
		for _, name := range n {
			out, count, err := disabledtests.Disable(lang, f, stripped, name, reason)
			if err != nil {
				return fmt.Errorf("migrate wip-tests: nothing was written: %w", err)
			}
			if count == 0 {
				return fmt.Errorf("migrate wip-tests: nothing was written: %s: cannot find test %s to disable", f, name)
			}
			stripped = out
		}
		if len(n) == 0 {
			continue
		}
		info, err := os.Stat(f)
		if err != nil {
			return err
		}
		changed = append(changed, migratedFile{path: f, mode: info.Mode().Perm(), out: stripped})
		for _, name := range n {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(changed) == 0 {
		fmt.Fprintln(out, "No WIP-gated tests found; nothing to migrate.")
		return nil
	}

	for _, c := range changed {
		if err := os.WriteFile(c.path, c.out, c.mode); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "Removed the WIP gate from %d test(s) in %d file(s) and disabled them for %s: %s\n", len(names), len(changed), reason, strings.Join(names, ", "))
	return nil
}

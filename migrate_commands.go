// migrate_commands.go wires `gh optivem migrate wip-tests`: it moves a
// project generated before the pending list (optivem/gh-optivem#288) off the
// GH_OPTIVEM_RUN_WIP_TESTS gate. Each WIP-gated acceptance test loses its gate
// and is listed in system-test/pending-tests.txt (optivem/gh-optivem#348).
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/spec/generate"
)

var migrateIssueRe = regexp.MustCompile(`^(?:[\w.-]+/[\w.-]+)?#\d+$`)

// migrateNow is the clock a migrated entry is dated with; tests pin it.
var migrateNow = time.Now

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
	return cmd
}

func newMigrateWipTestsCmd() *cobra.Command {
	opts := migrateWipTestsOptions{}
	cmd := &cobra.Command{
		Use:   "wip-tests",
		Short: "Move WIP-gated acceptance tests to the pending list",
		Long: `Projects generated before the pending list (optivem/gh-optivem#288) switch a
test off with the GH_OPTIVEM_RUN_WIP_TESTS gate: a Java @EnabledIfEnvironmentVariable
annotation, or a C# / TypeScript skip statement in the test body. The test runner no
longer skips those tests, so they run and fail.

This command removes the gate from each such test (Java, C#, TypeScript) and
lists the test in system-test/pending-tests.txt as <test-name> <issue> <date>,
with --issue and today's date. A test already listed keeps its entry.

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
	cmd.Flags().StringVar(&opts.Dir, "dir", ".", "Project root: holds gh-optivem.yaml and system-test/pending-tests.txt")
	cmd.Flags().StringSliceVar(&opts.Tests, "tests", nil, "Acceptance-test directory or file (repeatable); default: system-test.paths.at-test from gh-optivem.yaml")
	cmd.Flags().StringVar(&opts.Issue, "issue", "", "Issue the migrated tests are listed under, `#N` or `owner/repo#N` (required)")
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

	pendingPath := filepath.Join(opts.Dir, filepath.FromSlash(runner.PendingTestsFile))
	entries, err := runner.ReadPendingTests(pendingPath)
	if err != nil {
		return err
	}
	today, _ := time.Parse("2006-01-02", migrateNow().Format("2006-01-02"))
	var added []string
	for _, n := range names {
		if slices.ContainsFunc(entries, func(e runner.PendingTest) bool { return e.Name == n }) {
			continue
		}
		entries = append(entries, runner.PendingTest{Name: n, Issue: issue, Added: today})
		added = append(added, n)
	}
	for _, c := range changed {
		if err := os.WriteFile(c.path, c.out, c.mode); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(pendingPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(pendingPath, []byte(runner.FormatPendingTests(entries)), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed the WIP gate from %d test(s) in %d file(s); listed %d in %s: %s\n", len(names), len(changed), len(added), runner.PendingTestsFile, strings.Join(added, ", "))
	return nil
}

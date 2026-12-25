// config_commands.go wires the `gh optivem config …` subcommands into the
// root Cobra command. The `config` namespace owns operations that read or
// write gh-optivem.yaml — the central per-project config file produced by
// `gh optivem init` and consumed by `gh optivem implement`.
//
//	gh optivem config init      — write a fresh gh-optivem.yaml from CLI flags
//	gh optivem config validate  — parse <CWD>/gh-optivem.yaml and validate it
//	gh optivem config preflight — validate + check on-disk layout exists
//	gh optivem config migrate   — upgrade an outdated config to the current schema-version
//	gh optivem config check-external-system — check an external system is registered
//
// `config init` reuses the same render path as `gh optivem init`
// (steps.WriteOptivemYAMLToPath / config.ValidateAndDeriveForYAML) so a new
// YAML-affecting flag flows to both surfaces with no per-command duplication.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/preflight"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// newConfigCmd builds the `gh optivem config` parent. The parent has no Run,
// so invoking it without a subcommand prints help (Cobra default).
func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage gh-optivem.yaml in a consumer repo",
		Long: `Manage gh-optivem.yaml — the per-project configuration file consumed by
the ATDD pipeline (project URL, repo strategy, scope axes).

Normally produced by ` + "`gh optivem init`" + `; these subcommands let you
write or validate the file standalone (e.g. retrofitting it into a
non-scaffolded repo, or re-validating after a hand edit).`,
	}
	cmd.AddCommand(
		newConfigInitCmd(),
		newConfigValidateCmd(),
		newConfigPreflightCmd(),
		newConfigMigrateCmd(),
		newConfigCheckExternalSystemCmd(),
	)
	return cmd
}

// newConfigInitCmd implements `gh optivem config init`. Writes a fresh
// gh-optivem.yaml from CLI flags. Refuses to overwrite an existing file
// unless --force is passed (the file may be hand-edited; silent overwrite
// is a foot-gun).
//
// The standalone retrofit flow (running `config init` from inside a
// hand-rolled, non-scaffolded repo) is documented in docs/cli-reference.md;
// `gh optivem init` folds in the same prompt via configinit.EnsureExists.
//
// Validations run before the file is written, in two phases: (1) format
// (owner naming rules, license key, arch/repo-strategy enums, project
// URL shape) and (2) existence (owner resolves as a real GitHub user or
// org; the project URL, a repository URL, needs no existence check). The interactive prompt path shares the same
// validators, so flag-driven and interactive `config init` produce the
// same accept/reject decisions on every field.
//
// Target path precedence: persistent --config / -c (or $GH_OPTIVEM_CONFIG)
// > --dir > current working directory. --config names an exact target
// file (any filename); --dir names a parent directory and the canonical
// `gh-optivem.yaml` filename is appended.
func newConfigInitCmd() *cobra.Command {
	f := &config.RawFlags{}
	var (
		force bool
		dir   string
		kind  string
		comp  configinit.ComponentFlags
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a fresh gh-optivem.yaml in the current repo",
		Long: `Write a fresh gh-optivem.yaml from the supplied flags.

--kind selects what the config describes:

  system     (default) a whole system under test — architecture, tiers,
             system tests, channels. Every gh optivem verb applies.
  component  one unit of code that belongs to someone else's system —
             name, path, repo, lang, and nothing else. The verbs that
             need a booted SUT (system start/stop/build/compile,
             system-test setup/run, init, implement) refuse it by name;
             the inner loop (compile, component-test compile/run) works
             exactly as it does for a system project.

--kind component takes --component-name / --component-path /
--component-repo / --component-lang and ignores the system flags
(--owner, --arch, --repo-strategy, the *-lang and *-path flags), which
describe a system it does not have.

Target path precedence: --config <path> (also honored as $GH_OPTIVEM_CONFIG)
> --dir <dir> (writes <dir>/gh-optivem.yaml) > current working directory.

The branching strategy (--branching-strategy, or the interactive question)
goes to .claude/optivem.json next to the YAML, not into it; a value already
there is kept.

Refuses to overwrite an existing file unless --force is passed. The
file is the single source of truth for the tool and may be hand-edited;
silent overwrite would be a foot-gun.`,
		Example: `  # Monolith, Java
  gh optivem config init --owner acme --repo page-turner \
      --repo-strategy monorepo --arch monolith --monolith-lang java \
      --project-url https://github.com/acme/page-turner

  # Write to a non-default filename (for repos with a multi-combination matrix)
  gh optivem -c ./gh-optivem.monolith-java.yaml config init --owner acme ...

  # Overwrite an existing file
  gh optivem config init --owner acme ... --force

  # A component-only project (no system, no system tests)
  gh optivem config init --kind component \
      --component-name backend-clean-java \
      --component-path system/multitier/backend-clean-java \
      --component-repo acme/shop --component-lang java`,
		Run: func(cmd *cobra.Command, args []string) {
			yamlPath, err := configinit.ResolveTarget(projectConfigPath, dir)
			exitOnError(err)
			exitOnError(validateConfigInitKind(kind))
			if kind == projectconfig.KindComponent {
				runConfigInitComponent(comp, yamlPath, force)
				return
			}
			// No required YAML flags + TTY → drop into the same Prompt path
			// EnsureExists uses for missing-file recovery. Non-TTY falls
			// through to configinit.Run and surfaces the existing
			// "required flags" error from ValidateAndDeriveForYAML.
			if noRequiredConfigInitFlagsSet(f) && isatty.IsTerminal(os.Stdin.Fd()) {
				// Fail fast before entering the prompt session: otherwise
				// the operator fills in every field only for runWithBanner
				// to refuse at the very end. Same error string the flag
				// path produces — runWithBanner still re-checks under the
				// covers so this isn't load-bearing for correctness, just
				// UX.
				if f.BranchingStrategy != "" {
					if msg := config.ValidateBranchingStrategy(f.BranchingStrategy); msg != "" {
						exitOnError(fmt.Errorf("--branching-strategy %s", msg))
					}
				}
				if _, statErr := os.Stat(yamlPath); statErr == nil && !force {
					exitOnError(fmt.Errorf("%s already exists; pass --force to overwrite", yamlPath))
				}
				if force {
					fmt.Fprintf(os.Stderr, "Overwriting %s interactively (--force).\n", yamlPath)
				} else {
					fmt.Fprintf(os.Stderr, "Creating %s interactively.\n", yamlPath)
				}
				prompted, perr := configinit.Prompt(os.Stdin, os.Stderr, f.BranchingStrategy)
				exitOnError(perr)
				written, werr := configinit.RunWithBanner(prompted, yamlPath, force, configinit.Banner)
				exitOnError(werr)
				fmt.Printf("Wrote %s\n", written)
				return
			}
			written, err := configinit.Run(f, yamlPath, force)
			exitOnError(err)
			fmt.Printf("Wrote %s\n", written)
		},
	}
	config.BindConfigInitFlags(cmd, f)
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing gh-optivem.yaml")
	cmd.Flags().StringVar(&dir, "dir", "", "Directory to write gh-optivem.yaml into (ignored if --config is set; default: current working directory)")
	cmd.Flags().StringVar(&kind, "kind", projectconfig.KindSystem, "What the config describes: system (a whole SUT) or component (one unit of code, no system)")
	cmd.Flags().StringVar(&comp.Name, "component-name", "", "Component handle that --component <name> selects on (--kind component)")
	cmd.Flags().StringVar(&comp.Path, "component-path", "", "Repo-relative path to the component's code (--kind component)")
	cmd.Flags().StringVar(&comp.Repo, "component-repo", "", "Repo slug the component lives in, e.g. acme/shop (--kind component)")
	cmd.Flags().StringVar(&comp.Lang, "component-lang", "", "Component language: java, dotnet, typescript (--kind component)")
	return cmd
}

// validateConfigInitKind checks the --kind value at the flag layer so an
// operator who typos it is told before any prompt session or file write,
// rather than after filling in every field. The enum itself is
// projectconfig's — this is the same closed set Validate Rule 0a enforces,
// read from the same constants.
func validateConfigInitKind(kind string) error {
	switch kind {
	case projectconfig.KindSystem, projectconfig.KindComponent:
		return nil
	default:
		return fmt.Errorf("--kind %q must be one of %q, %q", kind, projectconfig.KindSystem, projectconfig.KindComponent)
	}
}

// runConfigInitComponent writes a kind: component gh-optivem.yaml. With no
// component flags on a TTY it drops into PromptComponent, mirroring how the
// system arm drops into Prompt — the two arms are symmetric in when they ask
// and in which validators they run, so an operator gets the same accept/reject
// decision whichever surface they use.
func runConfigInitComponent(comp configinit.ComponentFlags, yamlPath string, force bool) {
	comp.Provider = projectconfig.ProviderGitHub
	if noComponentInitFlagsSet(comp) && isatty.IsTerminal(os.Stdin.Fd()) {
		// Fail fast before the prompt session for the same reason the system
		// arm does: filling in four fields only to be refused at the write is
		// bad UX. RunComponent re-checks, so this is not load-bearing.
		if _, statErr := os.Stat(yamlPath); statErr == nil && !force {
			exitOnError(fmt.Errorf("%s already exists; pass --force to overwrite", yamlPath))
		}
		if force {
			fmt.Fprintf(os.Stderr, "Overwriting %s interactively (--force).\n", yamlPath)
		} else {
			fmt.Fprintf(os.Stderr, "Creating %s interactively.\n", yamlPath)
		}
		prompted, perr := configinit.PromptComponent(os.Stdin, os.Stderr)
		exitOnError(perr)
		comp = prompted
	}
	written, err := configinit.RunComponent(comp, yamlPath, force)
	exitOnError(err)
	fmt.Printf("Wrote %s\n", written)
}

// noComponentInitFlagsSet reports whether the operator passed none of the four
// component fields — the trigger for `config init --kind component` to drop
// into the interactive prompt. Mirrors noRequiredConfigInitFlagsSet on the
// system arm.
func noComponentInitFlagsSet(c configinit.ComponentFlags) bool {
	return c.Name == "" && c.Path == "" && c.Repo == "" && c.Lang == ""
}

// newConfigValidateCmd implements `gh optivem config validate`. Reads the
// gh-optivem.yaml at the path resolved by the persistent --config / -c flag
// (or $GH_OPTIVEM_CONFIG, or cwd) and runs it through projectconfig.Validate
// (LoadFromPath invokes Validate internally — successful load = valid file).
// Surfaces the existing-but-otherwise-unreachable Validate capability so
// anyone hand-editing the YAML can check it before running implement-ticket.
func newConfigValidateCmd() *cobra.Command {
	var allConfigs bool
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate gh-optivem.yaml in the current repo",
		Long: `Validate gh-optivem.yaml against the projectconfig schema. Exits 0
when valid, non-zero with the validation error otherwise.

The target file is resolved via the persistent --config / -c flag
(or $GH_OPTIVEM_CONFIG, or ./gh-optivem.yaml).

Coverage includes the SonarCloud block (when system.architecture is
set): sonar.organization plus sonar-project on every code tier (system
or backend+frontend, plus system-test) must be present. The YAML is
the source of truth for these keys — the scaffolder seeds defaults via
DeriveSonarProjects but the values may be hand-edited afterwards (e.g.
multi-stack reference repos that need per-variant SonarCloud projects
the single-stack deriver cannot express).`,
		Example: `  gh optivem config validate
  gh optivem -c ./gh-optivem.myrepo-monolith.yaml config validate
  gh optivem config validate --all-configs`,
		Run: func(cmd *cobra.Command, args []string) {
			if allConfigs {
				exitOnError(runConfigForAll(os.Stdout, ".", "config validate", func(path string) error {
					_, err := runConfigValidate(path)
					if err == nil {
						fmt.Printf("%s is valid\n", path)
					}
					return err
				}))
				return
			}
			path, _ := projectconfig.ResolvePath(projectConfigPath)
			validated, err := runConfigValidate(path)
			exitOnError(err)
			fmt.Printf("%s is valid\n", validated)
		},
	}
	cmd.Flags().BoolVar(&allConfigs, "all-configs", false, allConfigsFlagUsage)
	return cmd
}

// noRequiredConfigInitFlagsSet reports whether the operator passed none of
// the five required YAML-affecting flags. Trigger for `config init` to
// drop into the interactive Prompt (on a TTY) instead of erroring with
// "required flags: --owner, --repo, …". Mirrors the precondition in
// config.ValidateAndDeriveForYAML.
func noRequiredConfigInitFlagsSet(f *config.RawFlags) bool {
	return f.Owner == "" && f.Repo == "" && f.SystemName == "" && f.Arch == "" && f.RepoStrategy == ""
}

// runConfigValidate is the testable core of `gh optivem config validate`. It
// runs EnsureExists (which on a TTY offers to create the file
// interactively) and then validates via projectconfig.LoadFromPath.
// Missing file on a non-TTY returns the terse error pointing the user at
// `gh optivem config init`.
func runConfigValidate(yamlPath string) (string, error) {
	if err := configinit.EnsureExists(yamlPath); err != nil {
		return "", err
	}
	if _, err := configcheck.LoadFromPathAnySchemaVersion(yamlPath); err != nil {
		return "", err
	}
	return yamlPath, nil
}

// newConfigPreflightCmd implements `gh optivem config preflight`. Runs the
// same schema validation as `config validate`, then the on-disk preflight
// check (every declared repo and tier path actually exists in the
// workspace). Surfaces the late "preflight failed" errors that otherwise
// only fire deep inside `implement`.
//
// Schema-only validation stays on `config validate`: that command must keep
// passing for the half-built state right after `gh optivem config init`,
// where the YAML is well-formed but the sibling repos haven't been cloned
// yet. `preflight` is the stronger contract — "I'm about to actually use
// this config" — and is expected to fail in that intermediate state.
func newConfigPreflightCmd() *cobra.Command {
	var workspace string
	var allConfigs bool
	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Validate gh-optivem.yaml and check its declared paths exist on disk",
		Long: `Run schema validation (same as ` + "`config validate`" + `) and additionally
verify that every repo and tier path declared in gh-optivem.yaml resolves
to a real directory on disk. This is the same check ` + "`implement`" + `
runs at startup — run it standalone to catch missing clones or mistyped
paths before kicking off a pipeline.

Exits 0 when both schema and on-disk layout check out, non-zero with one
multi-line error block listing every failure otherwise.`,
		Example: `  gh optivem config preflight
  gh optivem config preflight --workspace /abs/path/to/workspace
  gh optivem -c ./gh-optivem.myrepo-monolith.yaml config preflight
  gh optivem config preflight --all-configs`,
		Run: func(cmd *cobra.Command, args []string) {
			cwd, err := os.Getwd()
			exitOnError(err)
			if allConfigs {
				exitOnError(runConfigPreflightAll(os.Stdout, ".", func(cfg *projectconfig.Config) (preflight.Options, error) {
					return defaultPreflightOptions(cfg, workspace, cwd)
				}))
				return
			}
			path, _ := projectconfig.ResolvePath(projectConfigPath)
			validated, err := runConfigPreflight(path, func(cfg *projectconfig.Config) (preflight.Options, error) {
				return defaultPreflightOptions(cfg, workspace, cwd)
			})
			exitOnError(err)
			fmt.Printf("%s passes preflight\n", validated)
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "Workspace root containing one clone per repo (default: parent directory of CWD). Each clone dir must be named after the repo-name component of its slug; symlink outliers into place.")
	cmd.Flags().BoolVar(&allConfigs, "all-configs", false, allConfigsFlagUsage)
	return cmd
}

// runConfigPreflightAll runs runConfigPreflight over every gh-optivem-*.yaml
// in dir (legacy variants included), prints one summary and returns an error
// when any config fails.
func runConfigPreflightAll(out io.Writer, dir string, optsFor func(*projectconfig.Config) (preflight.Options, error)) error {
	return runConfigForAll(out, dir, "config preflight", func(path string) error {
		validated, err := runConfigPreflight(path, optsFor)
		if err == nil {
			fmt.Fprintf(out, "%s passes preflight\n", validated)
		}
		return err
	})
}

// newConfigMigrateCmd implements `gh optivem config migrate`. It upgrades
// gh-optivem.yaml from the schema-version it carries (absent = 0) to
// projectconfig.CurrentSchemaVersion by running the ordered per-version
// steps in configMigrationSteps, then stamps the new schema-version as the
// first key of the file. A file already at the current version is a no-op;
// a file newer than this binary is refused.
//
// Comment preservation: the file is rewritten via yaml.v3's Node API so
// existing comments and key ordering survive — operators who hand-edited
// their gh-optivem.yaml don't lose context on re-run.
func newConfigMigrateCmd() *cobra.Command {
	var allConfigs bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Upgrade gh-optivem.yaml to the current schema-version",
		Long: `Upgrade gh-optivem.yaml to the current schema-version (` + fmt.Sprint(projectconfig.CurrentSchemaVersion) + `).

The file's schema-version: (absent means 0) says which schema it was
written for. The ATDD runtime (gh optivem implement) refuses any other
version and points here. migrate runs one step per version, in order, and
then writes the new schema-version: as the first key of the file.

v0 → v1 fills the defaults that can be derived from the file itself:

  • kind: system, the explicit form of the top-level discriminator every
    config written before the field existed already means.
  • project.provider (` + "`github`" + ` or ` + "`markdown`" + `), inferred from project.url —
    https://github.com/... → github; everything else → markdown.
  • repos:, inferred from the tier repo slugs for multi-repo projects (one
    ../<repo-name> entry per distinct tier slug). Mono-repo projects keep
    the field absent.
  • system.db-migration-path, when the default system/db/migrations
    directory exists next to the config.
  • schema-version: 1.

The command is idempotent: a file already at the current version is left
untouched and reported as up to date. A file whose schema-version is newer
than this gh-optivem is refused — upgrade gh-optivem instead.

A latest/legacy config pair (gh-optivem-<x>.yaml and gh-optivem-<x>-legacy.yaml,
which differ only in system-test.config) is merged into the latest file: it
gains system-test.suites (latest, legacy) and the legacy file is removed; run
the legacy suite with ` + "`-c gh-optivem-<x>.yaml ... --suite legacy`" + `. A pair
that differs anywhere else (for example a legacy suite with its own dsl-core
path) is kept apart on purpose: both files stay, each is migrated as a config
of its own, and the output names the differing keys.

Existing comments and key ordering are preserved so hand-edited files
keep their context.`,
		Example: `  gh optivem config migrate
  gh optivem -c ./gh-optivem.myrepo.yaml config migrate
  gh optivem config migrate --all-configs`,
		Run: func(cmd *cobra.Command, args []string) {
			if allConfigs {
				exitOnError(runConfigForAll(os.Stdout, ".", "config migrate", migrateAndReport))
				return
			}
			path, _ := projectconfig.ResolvePath(projectConfigPath)
			exitOnError(migrateAndReport(path))
		},
	}
	cmd.Flags().BoolVar(&allConfigs, "all-configs", false, allConfigsFlagUsage)
	return cmd
}

// migrateAndReport migrates one config and says whether it changed. A
// latest/legacy config pair is first merged into the latest file
// (mergeLegacyPair).
func migrateAndReport(path string) error {
	path, err := mergeLegacyPair(os.Stdout, path)
	if err != nil || path == "" {
		return err
	}
	changed, err := runConfigMigrate(path)
	if err != nil {
		return err
	}
	if changed {
		fmt.Printf("%s migrated to schema-version %d\n", path, projectconfig.CurrentSchemaVersion)
	} else {
		fmt.Printf("%s already up to date\n", path)
	}
	return nil
}

// runConfigForAll runs one config verb over every config in dir (legacy
// variants included) in this process, and prints the summary.
func runConfigForAll(out io.Writer, dir, verb string, run func(path string) error) error {
	if err := checkAllConfigsFlag(); err != nil {
		return err
	}
	configs, err := discoverAllConfigs(dir, true)
	if err != nil {
		return err
	}
	return printConfigSummary(out, verb, fanOutConfigs(out, configs, run))
}

// configMigrationStep upgrades the document from schema-version `from` to
// `from+1`. doc is the top-level mapping; configDir is the directory holding
// the config (for steps that derive values from the files next to it). The
// step mutates doc in place; runConfigMigrate stamps the version afterwards.
// A future step that needs operator input gets its own prompt here — no step
// may guess a value it cannot derive deterministically.
type configMigrationStep struct {
	from  int
	apply func(path string, doc *yaml.Node, configDir string) error
}

// configMigrationSteps lists the upgrade steps in version order. Entry i
// upgrades version i to i+1, so len(configMigrationSteps) must equal
// projectconfig.CurrentSchemaVersion (guarded by a test).
var configMigrationSteps = []configMigrationStep{
	{from: 0, apply: migrateV0ToV1},
}

// runConfigMigrate is the testable core of `gh optivem config migrate`. It
// reads <path> via yaml.v3 Node round-trip (so comments survive), reads its
// schema-version (absent = 0), runs every configMigrationSteps entry from
// that version up to projectconfig.CurrentSchemaVersion, stamps the new
// schema-version as the first key, and writes the file back. Returns
// (changed, err): changed=false means the file was already current and was
// left untouched.
func runConfigMigrate(path string) (bool, error) {
	if path == "" {
		return false, fmt.Errorf("config migrate: path is required")
	}
	root, doc, err := readConfigMigrateDoc(path)
	if err != nil {
		return false, err
	}
	version, err := readSchemaVersion(doc)
	if err != nil {
		return false, fmt.Errorf("config migrate: %s: %w", path, err)
	}
	current := projectconfig.CurrentSchemaVersion
	if version > current {
		return false, fmt.Errorf("config migrate: %s has schema-version %d, newer than the %d this gh-optivem supports; upgrade gh-optivem (`gh extension upgrade optivem`) instead of migrating", path, version, current)
	}
	if version == current {
		return false, nil
	}
	if len(configMigrationSteps) != current {
		return false, fmt.Errorf("config migrate: internal error: %d migration steps registered for schema-version %d", len(configMigrationSteps), current)
	}
	// Detach the comment block above the first key (typically the file's
	// header comment) before any step prepends a key, so it can be put back
	// above schema-version and stay at the top of the file.
	header := ""
	if len(doc.Content) > 0 {
		header = doc.Content[0].HeadComment
		doc.Content[0].HeadComment = ""
	}
	configDir := filepath.Dir(path)
	for _, step := range configMigrationSteps[version:] {
		if err := step.apply(path, doc, configDir); err != nil {
			return false, err
		}
	}
	stampSchemaVersion(doc, current, header)
	if err := writeConfigMigrateDoc(path, root); err != nil {
		return false, err
	}
	return true, nil
}

// migrateV0ToV1 back-fills the fields an unversioned (v0) config may lack
// and that can be derived from the file itself: kind:, project.provider,
// repos: (multi-repo only) and system.db-migration-path (only when the
// default directory exists). Each back-fill is a no-op when its field is
// already present.
//
// Per doctrine, migrate does NOT back-fill missing canonical Family B keys
// with DefaultPaths values — `paths:` is explicit-only, the operator owns
// every value. A config that's missing canonical keys surfaces at the next
// `gh optivem` invocation through projectconfig.Validate Rule 22a, which
// names the gap and points at internal/projectconfig/path-keys.md for the
// supported set.
func migrateV0ToV1(path string, doc *yaml.Node, configDir string) error {
	projectNode := mappingValue(doc, "project")
	if projectNode == nil || projectNode.Kind != yaml.MappingNode {
		return fmt.Errorf("config migrate: %s: missing project block (run `gh optivem config init` to seed it)", path)
	}
	backfillKind(doc)
	backfillProjectProvider(projectNode)
	backfillRepos(doc)
	if _, err := backfillDbMigrationPath(doc, configDir); err != nil {
		return fmt.Errorf("config migrate: %s: %w", path, err)
	}
	return nil
}

// readSchemaVersion returns the document's schema-version. Absent means 0
// (the file predates the field). Anything other than a non-negative integer
// scalar is an error naming the bad value — never coerced to a default.
func readSchemaVersion(doc *yaml.Node) (int, error) {
	n := mappingValue(doc, schemaVersionKey)
	if n == nil {
		return 0, nil
	}
	if n.Kind != yaml.ScalarNode {
		return 0, fmt.Errorf("schema-version must be a non-negative integer, got a %s", yamlKindName(n.Kind))
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil || v < 0 || (n.Tag != "" && n.Tag != "!!int") {
		return 0, fmt.Errorf("schema-version must be a non-negative integer, got %q", n.Value)
	}
	return v, nil
}

// yamlKindName names a yaml.Node kind for error messages.
func yamlKindName(k yaml.Kind) string {
	switch k {
	case yaml.MappingNode:
		return "mapping"
	case yaml.SequenceNode:
		return "sequence"
	case yaml.AliasNode:
		return "alias"
	default:
		return "non-scalar node"
	}
}

// stampSchemaVersion sets schema-version to v as the first key of the
// document: an existing entry is removed and re-inserted at the top, so the
// version is always the first thing a reader sees. headComment (the file's
// header comment, detached by the caller) is placed above it.
func stampSchemaVersion(doc *yaml.Node, v int, headComment string) {
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value == schemaVersionKey {
			doc.Content = append(doc.Content[:i], doc.Content[i+2:]...)
			break
		}
	}
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: schemaVersionKey}
	valNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(v)}
	keyNode.HeadComment = headComment
	doc.Content = append([]*yaml.Node{keyNode, valNode}, doc.Content...)
}

// readConfigMigrateDoc reads path and parses it via yaml.v3's Node API,
// returning both the document root (for re-marshaling) and its top-level
// mapping (for field lookups).
func readConfigMigrateDoc(path string) (*yaml.Node, *yaml.Node, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, projectconfig.MissingFileError(path)
		}
		return nil, nil, fmt.Errorf("config migrate: read %s: %w", path, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, nil, fmt.Errorf("config migrate: parse %s: %w", path, err)
	}
	doc := documentMappingNode(&root)
	if doc == nil {
		return nil, nil, fmt.Errorf("config migrate: %s: top-level document is not a mapping", path)
	}
	return &root, doc, nil
}

// writeConfigMigrateDoc marshals root back to YAML and writes it to path.
func writeConfigMigrateDoc(path string, root *yaml.Node) error {
	out, err := yaml.Marshal(root)
	if err != nil {
		return fmt.Errorf("config migrate: marshal: %w", err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return fmt.Errorf("config migrate: write %s: %w", path, err)
	}
	return nil
}

// backfillKind writes an explicit `kind: system` when the top-level
// discriminator is absent. Every config that predates the field describes a
// system — that is exactly why absent defaults to system — so the back-fill is
// unconditional and lossless.
//
// The point is to stop the default from being implicit over time: an operator
// reading a migrated config sees what kind of project it is without having to
// know the default, and a later reader is not left wondering whether the
// absence was a choice. Prepended, so kind: is the first line of the file — it
// is the discriminator that decides how everything below it is read.
//
// Idempotent: a config that already carries kind: (either value) is untouched.
func backfillKind(doc *yaml.Node) bool {
	if mappingValue(doc, "kind") != nil {
		return false
	}
	prependMappingEntry(doc, "kind", projectconfig.KindSystem)
	return true
}

// backfillProjectProvider adds project.provider, inferred from
// project.url, when absent. Reports whether it made a change.
func backfillProjectProvider(projectNode *yaml.Node) bool {
	if mappingValue(projectNode, "provider") != nil {
		return false
	}
	url := scalarValue(mappingValue(projectNode, "url"))
	prependMappingEntry(projectNode, "provider", inferProvider(url))
	return true
}

// backfillRepos adds repos: when absent on a multi-repo project.
// inferRepos returns nil for configs the field shouldn't touch (mono-repo,
// missing architecture, no tier slugs), so this is a no-op for every
// layout that doesn't need iteration. Reports whether it made a change.
func backfillRepos(doc *yaml.Node) bool {
	if mappingValue(doc, "repos") != nil {
		return false
	}
	paths := inferRepos(doc)
	if len(paths) == 0 {
		return false
	}
	appendReposEntry(doc, paths)
	return true
}

// backfillDbMigrationPath adds system.db-migration-path when absent on a
// config whose architecture is set AND whose project is scaffolded shape —
// the default `system/db/migrations` directory exists next to the config.
// The field is optional: a project not scaffolded by gh-optivem may have no
// migration set, and absent means exactly that, so migrate never writes a
// path that does not exist on disk. Operators who set a value (default or
// not) are unaffected — back-fill applies only when the field is absent.
// Reports whether it made a change; a stat failure other than "does not
// exist" is returned, not folded into "absent".
func backfillDbMigrationPath(doc *yaml.Node, configDir string) (bool, error) {
	systemNode := mappingValue(doc, "system")
	if systemNode == nil || systemNode.Kind != yaml.MappingNode {
		return false, nil
	}
	if scalarValue(mappingValue(systemNode, "architecture")) == "" {
		return false, nil
	}
	if mappingValue(systemNode, "db-migration-path") != nil {
		return false, nil
	}
	dir := filepath.Join(configDir, filepath.FromSlash(projectconfig.DefaultDbMigrationPath))
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat %s: %w", dir, err)
	}
	if !info.IsDir() {
		return false, nil
	}
	appendMappingEntry(systemNode, "db-migration-path", projectconfig.DefaultDbMigrationPath)
	return true, nil
}

// inferRepos reads the document mapping and returns the project-internal
// repo paths to write into a back-filled repos: field. Returns nil for
// configs where repos: should remain absent: mono-repo (single-repo
// behavior already covers them), absent or unknown repo-strategy, or no
// tier slug pairs to enumerate.
//
// The inference is structural — it reads only existing fields from the
// node tree, no file I/O. For each non-empty tier repo slug (system,
// system.backend, system.frontend, system-test, plus external-systems'
// stubs/simulators) the function adds one entry per *distinct* slug as
// ../<repo-name(slug)> — matching repolocator's sibling-folder
// convention. Entries are deduplicated and returned in the order the
// tiers appear in the schema so the resulting repos: list is stable.
func inferRepos(doc *yaml.Node) []string {
	strategy := scalarValue(mappingValue(doc, "repo-strategy"))
	if strategy != projectconfig.RepoStrategyMultiRepo {
		return nil
	}

	systemNode := mappingValue(doc, "system")
	testNode := mappingValue(doc, "system-test")
	externalNode := mappingValue(doc, "external-systems")

	// mappingValue is nil- and kind-safe, so absent or non-mapping nodes
	// yield "" and are skipped by the empty-slug filter below.
	candidates := []string{
		scalarValue(mappingValue(systemNode, "repo")),
		scalarValue(mappingValue(mappingValue(systemNode, "backend"), "repo")),
		scalarValue(mappingValue(mappingValue(systemNode, "frontend"), "repo")),
		scalarValue(mappingValue(testNode, "repo")),
		scalarValue(mappingValue(mappingValue(externalNode, "stubs"), "repo")),
		scalarValue(mappingValue(mappingValue(externalNode, "simulators"), "repo")),
	}
	var slugs []string
	for _, s := range candidates {
		if s != "" {
			slugs = append(slugs, s)
		}
	}

	seen := map[string]struct{}{}
	var paths []string
	for _, slug := range slugs {
		name := slug
		if idx := strings.LastIndex(slug, "/"); idx >= 0 && idx < len(slug)-1 {
			name = slug[idx+1:]
		}
		p := "../" + name
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	return paths
}

// appendReposEntry inserts a `repos:` key at the end of the document
// mapping so back-filled multi-repo configs end with the new list
// rather than burying it among existing keys. Each path becomes a
// {path: <value>} block-style mapping inside the sequence so the
// emitted YAML matches the hand-written shape:
//
//	repos:
//	  - path: ../page-turner-backend
//	  - path: ../page-turner-frontend
//	  - path: ../page-turner-tests
func appendReposEntry(doc *yaml.Node, paths []string) {
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "repos"}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: 0}
	for _, p := range paths {
		entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: 0}
		entry.Content = []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "path"},
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: p},
		}
		seq.Content = append(seq.Content, entry)
	}
	doc.Content = append(doc.Content, keyNode, seq)
}

// inferProvider picks the provider that matches the existing project.url.
// HTTPS github URLs route to github; an empty url, a relative path, or
// any non-github URL routes to markdown (the escape-hatch backend).
func inferProvider(url string) string {
	if strings.HasPrefix(url, "https://github.com/") || strings.HasPrefix(url, "http://github.com/") {
		return projectconfig.ProviderGitHub
	}
	return projectconfig.ProviderMarkdown
}

// documentMappingNode returns the top-level mapping inside a yaml.Node
// returned from yaml.Unmarshal. Unmarshal wraps the document in a
// DocumentNode whose first content child is the actual root mapping.
func documentMappingNode(root *yaml.Node) *yaml.Node {
	if root == nil {
		return nil
	}
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	return root
}

// mappingValue returns the value node paired with key inside m, or nil
// when key is absent. Mapping nodes store keys and values as adjacent
// pairs in Content (key0, value0, key1, value1, …).
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// scalarValue returns n.Value when n is a non-nil scalar, else "".
func scalarValue(n *yaml.Node) string {
	if n == nil || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// prependMappingEntry inserts a (key, value) pair at the start of m's
// Content so the new field appears before any existing keys. Used so a
// back-filled `provider:` lands above `url:` in the rewritten file —
// operators reading the diff see the new field at the top of the
// project block, not buried at the end.
func prependMappingEntry(m *yaml.Node, key, value string) {
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	valNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	m.Content = append([]*yaml.Node{keyNode, valNode}, m.Content...)
}

// appendMappingEntry adds a (key, value) pair at the end of m's Content.
// Used by the db-migration-path back-fill so the new field lands after
// the existing scalar fields of the system block (architecture, path,
// repo, lang, sonar-project) rather than splitting them with a top-
// inserted field. Multitier configs may have backend/frontend mapping
// children at the tail; the new scalar still lands cleanly because
// yaml.v3 emits one scalar per line regardless of position.
func appendMappingEntry(m *yaml.Node, key, value string) {
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	valNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	m.Content = append(m.Content, keyNode, valNode)
}

// runConfigPreflight is the testable core of `gh optivem config preflight`.
// Mirrors runConfigValidate's EnsureExists + LoadFromPath chain, then
// delegates to preflight.Run for the on-disk + remote check.
//
// optsFor is a factory invoked once cfg has loaded successfully: the
// cobra command path returns defaultPreflightOptions (real remote
// clients + SONAR_TOKEN check); tests return a bare Options with just
// Workspace/Cwd set, so the test surface stays offline. The factory
// gets to see cfg so it can decide whether SonarCloud wiring applies
// (cfg.Sonar.Organization set) and surface a clean SONAR_TOKEN-missing
// error before any remote calls fire.
func runConfigPreflight(yamlPath string, optsFor func(*projectconfig.Config) (preflight.Options, error)) (string, error) {
	if err := configinit.EnsureExists(yamlPath); err != nil {
		return "", err
	}
	cfg, err := configcheck.LoadFromPath(yamlPath)
	if err != nil {
		return "", err
	}
	opts, err := optsFor(cfg)
	if err != nil {
		return "", err
	}
	if err := errors.Join(preflight.Run(context.Background(), cfg, opts), suiteConfigsPreflight(cfg, opts)); err != nil {
		return "", err
	}
	return yamlPath, nil
}

// suiteConfigsPreflight fails when a tests config named in
// system-test.suites does not exist in the system-test repo's local clone,
// so a missing suite config is found here, not when the suite runs. A
// system-test repo that does not resolve is preflight.Run's failure.
func suiteConfigsPreflight(cfg *projectconfig.Config, opts preflight.Options) error {
	suites := declaredSuiteConfigs(cfg)
	if len(suites) == 0 {
		return nil
	}
	res, err := repolocator.Resolve(cfg, opts.Workspace, opts.Cwd)
	if err != nil {
		return nil
	}
	host := res.Local[cfg.SystemTest.Repo]
	if host == "" {
		return nil
	}
	var missing []string
	for _, sc := range suites {
		if _, err := os.Stat(resolveUnderBase(host, sc.path)); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, "  - "+suiteConfigMissing(sc))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("preflight failed: system-test suite configs do not exist:\n%s", strings.Join(missing, "\n"))
}

// schemaVersionKey is the top-level YAML key holding the config schema version.
const schemaVersionKey = "schema-version"

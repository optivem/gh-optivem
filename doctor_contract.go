// doctor_contract.go is the repo-contract check `gh optivem doctor` runs
// after its git-config check: does the repo in scope carry everything the
// ATDD and runner commands read? The contract itself is documented in
// docs/repo-contract.md; this file checks each item and reports a missing
// one as "missing X, add it like this: Y".
//
// The check only runs when a gh-optivem.yaml is in scope. Doctor stays usable
// outside a consumer repo (its git-config check is machine-level), so an
// absent gh-optivem.yaml is reported as a hint. A missing required item, or
// an item that could not be checked (an indeterminate check must not pass
// silently), makes doctor exit 1; a missing optional item is a warning only.
//
// Relative paths (system.config, system-test.config, spec.yaml, the markdown
// board, component.path) resolve against the working directory, as the
// runner commands and `implement` resolve them.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

// contractItem is one checked contract item.
type contractItem struct {
	// Name is what was checked, e.g. "systems.yaml (system.config)".
	Name string
	// Required items are ones a command cannot run without (shown with ✗);
	// optional ones are tolerated when absent by at least `implement`.
	// A missing required item makes doctor exit 1; an optional one does not.
	Required bool
	// OK is true when the item is present and valid.
	OK bool
	// Unchecked is true when the item could not be checked (e.g. gh failed).
	Unchecked bool
	// Problem says what is missing or wrong ("missing X" / "invalid: ...").
	Problem string
	// Fix says how to add it.
	Fix string
}

// contractRemote reads the GitHub side of the contract. Function fields so
// tests inject fakes; nil skips that check.
type contractRemote struct {
	// Labels returns the label names of the GitHub repo owner/name.
	Labels func(repo string) ([]string, error)
}

// taskSubtypeLabels are the labels a Task ticket must carry exactly one of
// (internal/atdd/process/gates; seeded by `init`).
var taskSubtypeLabels = []string{
	"subtype:system-interface-redesign",
	"subtype:external-system-interface-redesign",
	"subtype:system-implementation-refactoring",
}

// markdownBoardDirs are the status directories of a markdown board, one per
// canonical tracker status (internal/atdd/runtime/tracker/markdown,
// optivem/gh-optivem#389).
var markdownBoardDirs = markdown.StatusDirs()

// ghTimeout bounds each gh call the contract check makes, so an unreachable
// GitHub cannot hang doctor.
const ghTimeout = 15 * time.Second

// defaultContractRemote shells out to the gh CLI.
var defaultContractRemote = contractRemote{
	Labels:        ghRepoLabels,
}

// runRepoContract prints the repo-contract section and returns the number of
// items that fail it: required items that are missing, plus items that could
// not be checked (e.g. gh unreachable), since an indeterminate answer must not
// read as a pass. The caller turns a non-zero count into exit 1.
func runRepoContract(remote contractRemote) int {
	cfgPath, _ := projectconfig.ResolvePath(projectConfigPath)
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	items, found := checkRepoContract(cfgPath, cwd, remote)
	fmt.Println()
	fmt.Println("  Repo contract (docs/repo-contract.md)")
	fmt.Println()
	if !found {
		fmt.Printf("  - no gh-optivem.yaml at %s: repo contract not checked; to use the ATDD commands here, add it like this: `gh optivem config init`\n", cfgPath)
		return 0
	}
	failed := 0
	for _, it := range items {
		fmt.Println(formatContractItem(it))
		if contractItemFails(it) {
			failed++
		}
	}
	return failed
}

// contractItemFails reports whether it makes doctor exit 1: a missing
// required item, or any item that could not be checked.
func contractItemFails(it contractItem) bool {
	if it.OK {
		return false
	}
	return it.Unchecked || it.Required
}

// architectureFix is the "add it like this" text for a missing
// system.architecture, shared by doctor and implement's preflight.
const architectureFix = "`system:\\n  architecture: monolith` (or multitier, microservices) in gh-optivem.yaml, with the keys it unlocks: system.{path,repo,lang}, system-test.{path,repo,lang}, the sonar keys; `gh optivem config init` writes a full example"

// checkArchitecture checks system.architecture, which `implement` requires:
// its preflight resolves every agent's scope paths from it and the keys it
// unlocks.
func checkArchitecture(cfg *projectconfig.Config) contractItem {
	if cfg.System.Architecture != "" {
		return contractItem{Name: "system.architecture: " + cfg.System.Architecture, Required: true, OK: true}
	}
	return contractItem{Name: "system.architecture", Required: true,
		Problem: "missing system.architecture in gh-optivem.yaml (needed by `implement`)",
		Fix:     architectureFix}
}

// formatContractItem renders one item as a doctor line.
func formatContractItem(it contractItem) string {
	switch {
	case it.OK:
		return "  ✓ " + it.Name
	case it.Unchecked:
		return fmt.Sprintf("  ? %s not checked: %s", it.Name, it.Problem)
	}
	mark := "  ✗ "
	if !it.Required {
		mark = "  - optional: "
	}
	line := mark + it.Problem
	if it.Fix != "" {
		line += ", add it like this: " + it.Fix
	}
	return line
}

// checkRepoContract checks the contract for the gh-optivem.yaml at cfgPath,
// resolving relative paths against base (the working directory, as the
// commands that read them do). found is false when there is no file there.
func checkRepoContract(cfgPath, base string, remote contractRemote) (items []contractItem, found bool) {
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		abs = cfgPath
	}
	if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}

	cfg, err := configcheck.LoadFromPathAnySchemaVersion(abs)
	if err != nil {
		return []contractItem{{
			Name: "gh-optivem.yaml", Required: true,
			Problem: fmt.Sprintf("gh-optivem.yaml is invalid (%v)", err),
			Fix:     "fix the named key; `gh optivem config validate` re-checks it",
		}}, true
	}
	items = append(items, contractItem{Name: "gh-optivem.yaml (project.provider: " + cfg.Project.Provider + ")", Required: true, OK: true})
	items = append(items, checkSchemaVersion(cfg))

	if cfg.IsComponent() {
		items = append(items, checkComponentTests(cfg, base))
		return items, true
	}
	items = append(items, checkArchitecture(cfg))
	items = append(items, checkSystems(cfg, base)...)
	items = append(items, checkTests(cfg, base))
	items = append(items, checkSuiteTests(cfg, base)...)
	items = append(items, checkSpec(base, abs)...)
	items = append(items, checkBoard(cfg, base, remote)...)
	return items, true
}

func checkSchemaVersion(cfg *projectconfig.Config) contractItem {
	it := contractItem{Name: fmt.Sprintf("schema-version: %d", projectconfig.CurrentSchemaVersion), Required: true}
	if cfg.SchemaVersion == projectconfig.CurrentSchemaVersion {
		it.OK = true
		return it
	}
	if cfg.SchemaVersion > projectconfig.CurrentSchemaVersion {
		it.Problem = fmt.Sprintf("gh-optivem.yaml has schema-version %d, newer than this gh-optivem supports", cfg.SchemaVersion)
		it.Fix = "`gh extension upgrade optivem`"
		return it
	}
	it.Problem = fmt.Sprintf("missing schema-version: %d in gh-optivem.yaml (found %d)", projectconfig.CurrentSchemaVersion, cfg.SchemaVersion)
	it.Fix = "`gh optivem config migrate`"
	return it
}

func resolveUnderBase(base, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

// checkSystems checks system.config, the systems file it names and the
// compose file(s) that file names. Optional: `implement` skips the system
// block when system.config is empty; `system start/stop/clean/status` and
// `system-test run` need it.
func checkSystems(cfg *projectconfig.Config, base string) []contractItem {
	const fix = "`system:\\n  config: systems.yaml` in gh-optivem.yaml, and a systems.yaml with `systems: [{label: real, composeFile: docker-compose.yml}]`"
	if cfg.System.Config == "" {
		return []contractItem{{Name: "system.config", Problem: "missing system.config in gh-optivem.yaml (path to your systems.yaml; needed by `system start` and `system-test run`)", Fix: fix}}
	}
	path := resolveUnderBase(base, cfg.System.Config)
	sys, err := runner.LoadSystem(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []contractItem{{Name: "systems.yaml", Problem: missingPrefix + cfg.System.Config + " (named by system.config)", Fix: "`systems: [{label: real, composeFile: docker-compose.yml}]`"}}
		}
		return []contractItem{{Name: "systems.yaml", Problem: fmt.Sprintf("%s is invalid (%v)", cfg.System.Config, err), Fix: "each systems[] entry needs label + composeFile; each externalSystems[] entry needs name + url"}}
	}
	items := []contractItem{{Name: cfg.System.Config + " (system.config)", OK: true}}
	dir := filepath.Dir(path)
	for _, s := range sys.Systems {
		compose := resolveUnderBase(dir, s.ComposeFile)
		it := contractItem{Name: "compose file " + s.ComposeFile + " (systems[" + s.Label + "])"}
		if _, err := os.Stat(compose); err == nil {
			it.OK = true
		} else {
			it.Problem = fmt.Sprintf("missing compose file %s (named by systems[%s].composeFile, relative to %s)", s.ComposeFile, s.Label, cfg.System.Config)
			it.Fix = "a docker-compose file that starts your system, or fix the path"
		}
		items = append(items, it)
	}
	return items
}

// checkTests checks system-test.config and the tests file it names.
// Optional: `implement` skips the tests config when system-test.config is
// empty; `system-test run` needs it.
func checkTests(cfg *projectconfig.Config, base string) contractItem {
	it := contractItem{Name: "tests.yaml (system-test.config)"}
	const suiteFix = "`suites: [{id: acceptance-api, name: Acceptance (API), command: npm test, path: ., testReportPath: test-results}]`"
	if cfg.SystemTest.Config == "" {
		it.Problem = "missing system-test.config in gh-optivem.yaml (path to your tests.yaml; needed by `system-test run`)"
		it.Fix = "`system-test:\\n  config: tests.yaml` in gh-optivem.yaml, and a tests.yaml with " + suiteFix
		return it
	}
	_, err := runner.LoadTests(resolveUnderBase(base, cfg.SystemTest.Config))
	switch {
	case err == nil:
		it.Name = cfg.SystemTest.Config + " (system-test.config)"
		it.OK = true
	case errors.Is(err, fs.ErrNotExist):
		it.Problem = missingPrefix + cfg.SystemTest.Config + " (named by system-test.config)"
		it.Fix = suiteFix
	default:
		it.Problem = fmt.Sprintf("%s is invalid (%v)", cfg.SystemTest.Config, err)
		it.Fix = "each suites[] entry needs id, name and command"
	}
	return it
}

// suiteConfig is one system-test.suites entry: the suite name and the tests
// config it names.
type suiteConfig struct{ name, path string }

// declaredSuiteConfigs returns the system-test.suites entries sorted by name.
func declaredSuiteConfigs(cfg *projectconfig.Config) []suiteConfig {
	var out []suiteConfig
	for _, name := range cfg.SystemTest.SuiteNames() {
		if p := cfg.SystemTest.Suites[name]; p != "" {
			out = append(out, suiteConfig{name: name, path: p})
		}
	}
	return out
}

// suiteConfigMissing is the shared wording for a system-test.suites entry
// whose tests config does not exist.
func suiteConfigMissing(sc suiteConfig) string {
	return missingPrefix + sc.path + " (named by system-test.suites." + sc.name + ")"
}

// checkSuiteTests checks the tests config of every system-test.suites entry
// other than system-test.config (checkTests covers that one). Required: the
// config declares the suite, so `system-test run --suite` needs its file.
func checkSuiteTests(cfg *projectconfig.Config, base string) []contractItem {
	var items []contractItem
	for _, sc := range declaredSuiteConfigs(cfg) {
		if sc.path == cfg.SystemTest.Config {
			continue
		}
		it := contractItem{Name: sc.path + " (system-test.suites." + sc.name + ")", Required: true}
		_, err := runner.LoadTests(resolveUnderBase(base, sc.path))
		switch {
		case err == nil:
			it.OK = true
		case errors.Is(err, fs.ErrNotExist):
			it.Problem = suiteConfigMissing(sc)
			it.Fix = "create " + sc.path + " (the " + sc.name + " suite's tests.yaml), or drop system-test.suites." + sc.name
		default:
			it.Problem = fmt.Sprintf("%s is invalid (%v)", sc.path, err)
			it.Fix = "each suites[] entry needs id, name and command"
		}
		items = append(items, it)
	}
	return items
}

// checkSpec checks spec.yaml and the use cases it points at. Both are optional
// for `implement` (it falls back to docs/use-cases); `gh optivem spec` needs them.
// The results path comes from projectFile, the gh-optivem config doctor checks
// (-c / GH_OPTIVEM_CONFIG, or base's gh-optivem.yaml).
func checkSpec(base, projectFile string) []contractItem {
	const fix = "`specDir: docs/use-cases` in spec.yaml (the results path comes from gh-optivem.yaml's system-test)"
	cfg, err := spec.LoadConfig(filepath.Join(base, specConfigFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cfg = spec.Config{SpecDir: spec.DefaultSpecDir}
		return append([]contractItem{{Name: specConfigFile, Problem: "missing spec.yaml (needed by `gh optivem spec`)", Fix: fix}}, checkUseCases(base, cfg.SpecDir))
	case err != nil:
		return []contractItem{{Name: specConfigFile, Problem: fmt.Sprintf("spec.yaml is invalid (%v)", err), Fix: fix}}
	}
	items := []contractItem{}
	if _, rerr := cfg.ResolveResultsFrom(base, projectFile, nil); rerr != nil {
		items = append(items, contractItem{Name: "spec results path", Problem: fmt.Sprintf("no JUnit results path for `gh optivem spec` (%v)", rerr), Fix: "`system-test:` with `lang:` and `path:` in gh-optivem.yaml"})
	} else {
		items = append(items, contractItem{Name: specConfigFile, OK: true})
	}
	return append(items, checkUseCases(base, cfg.SpecDir))
}

func checkUseCases(base, specDir string) contractItem {
	it := contractItem{Name: "use cases in " + specDir}
	ucs, err := spec.LoadDir(resolveUnderBase(base, specDir))
	if err != nil {
		it.Problem = "missing use-case folder " + specDir
		it.Fix = "a markdown file per use case with `id: UC-001` front matter and criteria like `- UC-001.1: ...`"
		return it
	}
	if len(ucs) == 0 {
		it.Problem = "missing use cases in " + specDir
		it.Fix = "a markdown file per use case with `id: UC-001` front matter and criteria like `- UC-001.1: ...`"
		return it
	}
	it.OK = true
	return it
}

// checkBoard checks the board `implement` works from: the repository whose
// issues are tracked (native issue statuses) plus the subtype:* labels, or a
// markdown board directory with its status folders.
func checkBoard(cfg *projectconfig.Config, base string, remote contractRemote) []contractItem {
	if cfg.Project.Provider == projectconfig.ProviderMarkdown {
		return checkMarkdownBoard(cfg, base)
	}
	if cfg.Project.URL == "" {
		return []contractItem{{Name: "project.url", Required: true,
			Problem: "missing project.url in gh-optivem.yaml (the repository URL whose issues `implement` works from, unless you pass --project-url)",
			Fix:     "`project:\\n  provider: github\\n  url: https://github.com/<owner>/<repo>`"}}
	}
	items := []contractItem{checkTrackerURL(cfg.Project.URL)}
	if remote.Labels != nil {
		repos := cfg.Repos()
		if len(repos) == 0 {
			if r := gitOriginRepo(base); r != "" {
				repos = []string{r}
			}
		}
		if len(repos) == 0 {
			items = append(items, contractItem{Name: "subtype:* labels", Unchecked: true,
				Problem: "no repo named in gh-optivem.yaml and no GitHub origin remote"})
		}
		for _, r := range repos {
			items = append(items, checkSubtypeLabels(r, remote.Labels))
		}
	}
	return items
}

// gitOriginRepo returns owner/name of dir's GitHub origin remote, or "".
func gitOriginRepo(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return parseGitHubRemote(strings.TrimSpace(string(out)))
}

// parseGitHubRemote extracts owner/name from a GitHub remote URL
// (https://github.com/o/r(.git) or git@github.com:o/r(.git)); "" otherwise.
func parseGitHubRemote(remote string) string {
	var path string
	switch {
	case strings.HasPrefix(remote, "git@github.com:"):
		path = strings.TrimPrefix(remote, "git@github.com:")
	case strings.HasPrefix(remote, "https://github.com/"):
		path = strings.TrimPrefix(remote, "https://github.com/")
	case strings.HasPrefix(remote, "ssh://git@github.com/"):
		path = strings.TrimPrefix(remote, "ssh://git@github.com/")
	default:
		return ""
	}
	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	if parts := strings.Split(path, "/"); len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		return path
	}
	return ""
}

// checkMarkdownBoard checks the markdown board directory (required: the
// tracker refuses a board root that does not exist) and its status folders
// (required too: implement's preflight runs the tracker's Verify, which refuses
// a board missing any of them).
func checkMarkdownBoard(cfg *projectconfig.Config, base string) []contractItem {
	it := contractItem{Name: "markdown board " + cfg.Project.URL, Required: true}
	if cfg.Project.URL == "" {
		it.Problem = "missing project.url in gh-optivem.yaml (the markdown board directory)"
		it.Fix = "`project:\\n  provider: markdown\\n  url: board`"
		return []contractItem{it}
	}
	dir := resolveUnderBase(base, cfg.Project.URL)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		it.Problem = "missing markdown board directory " + cfg.Project.URL
		it.Fix = fmt.Sprintf("`mkdir -p %s/{%s}`", cfg.Project.URL, strings.Join(markdownBoardDirs, ","))
		return []contractItem{it}
	}
	it.OK = true
	folders := contractItem{Name: "markdown board folders", Required: true}
	var missing []string
	for _, d := range markdownBoardDirs {
		if info, err := os.Stat(filepath.Join(dir, d)); err != nil || !info.IsDir() {
			missing = append(missing, d+"/")
		}
	}
	if len(missing) == 0 {
		folders.OK = true
		return []contractItem{it, folders}
	}
	folders.Problem = fmt.Sprintf("missing %s in markdown board %s (implement's preflight refuses the board without them)", strings.Join(missing, ", "), cfg.Project.URL)
	folders.Fix = fmt.Sprintf("`mkdir -p %s/{%s}`", cfg.Project.URL, strings.Join(markdownBoardDirs, ","))
	return []contractItem{it, folders}
}

// checkTrackerURL checks project.url names the tracked repository,
// https://github.com/<owner>/<repo>. A legacy Projects v2 URL still works
// (the tracker resolves the current directory's repository) but is reported
// as a non-required item to replace.
func checkTrackerURL(u string) contractItem {
	it := contractItem{Name: "project.url " + u, Required: true}
	if repoTrackerURLRe.MatchString(u) {
		it.OK = true
		return it
	}
	it.Problem = fmt.Sprintf("project.url %q is not a repository URL (https://github.com/<owner>/<repo>)", u)
	it.Fix = "`project:\\n  provider: github\\n  url: https://github.com/<owner>/<repo>`"
	if legacyTrackerURLRe.MatchString(u) {
		it.Required = false
		it.Problem = fmt.Sprintf("project.url %q is a legacy Projects v2 URL (the project is not used; issues of the current directory's repository are tracked)", u)
	}
	return it
}

var (
	legacyTrackerURLRe = regexp.MustCompile(`^https://github\.com/(orgs|users)/[A-Za-z0-9][A-Za-z0-9-]*/projects/\d+/?$`)
	repoTrackerURLRe   = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`)
)

func checkSubtypeLabels(repo string, list func(string) ([]string, error)) contractItem {
	it := contractItem{Name: "subtype:* labels in " + repo}
	have, err := list(repo)
	if err != nil {
		it.Unchecked = true
		it.Problem = err.Error()
		return it
	}
	missing := missingOptionNames(have, taskSubtypeLabels)
	if len(missing) == 0 {
		it.OK = true
		return it
	}
	it.Problem = "missing labels " + strings.Join(missing, ", ") + " in " + repo + " (needed to implement Task tickets)"
	cmds := make([]string, len(missing))
	for i, m := range missing {
		cmds[i] = "`gh label create " + m + " -R " + repo + "`"
	}
	it.Fix = strings.Join(cmds, "; ")
	return it
}

// missingOptionNames returns the entries of want not in have (case-insensitive,
// as the tracker compares Status names).
func missingOptionNames(have, want []string) []string {
	set := make(map[string]bool, len(have))
	for _, h := range have {
		set[strings.ToLower(strings.TrimSpace(h))] = true
	}
	var missing []string
	for _, w := range want {
		if !set[strings.ToLower(w)] {
			missing = append(missing, w)
		}
	}
	return missing
}

func ghRepoLabels(repo string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "label", "list", "-R", repo, "--json", "name", "--limit", "500").Output()
	if err != nil {
		return nil, fmt.Errorf("gh label list: %w", err)
	}
	var labels []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &labels); err != nil {
		return nil, fmt.Errorf("parse gh label list: %w", err)
	}
	names := make([]string, len(labels))
	for i, l := range labels {
		names[i] = l.Name
	}
	return names, nil
}

// checkComponentTests checks a kind: component project's component-tests.yaml.
func checkComponentTests(cfg *projectconfig.Config, base string) contractItem {
	path := cfg.Component.Path
	if path == "" {
		path = "."
	}
	rel := filepath.ToSlash(filepath.Join(path, "component-tests.yaml"))
	it := contractItem{Name: rel}
	if _, err := os.Stat(resolveUnderBase(base, rel)); err == nil {
		it.OK = true
		return it
	}
	it.Problem = missingPrefix + rel + " (needed by `gh optivem component-test`)"
	it.Fix = "`suites: [{id: unit, name: Unit, command: npm test}]`"
	return it
}

const (
	// missingPrefix starts every "missing X" problem line.
	missingPrefix = "missing "
	// specConfigFile is the spec configuration file name.
	specConfigFile = "spec.yaml"
)

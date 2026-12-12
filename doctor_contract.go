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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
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
	// StatusOptions returns the option names of the board's Status field.
	StatusOptions func(projectURL string) ([]string, error)
	// Labels returns the label names of the GitHub repo owner/name.
	Labels func(repo string) ([]string, error)
}

// requiredBoardStatuses are the Status options the ATDD runtime reads and
// writes (internal/atdd/runtime/tracker). optionalBoardStatuses are expected by
// the board workflow (the QA hand-off) but never read by the runtime.
var (
	requiredBoardStatuses = []string{"Ready", "In Progress", "In Acceptance"}
	optionalBoardStatuses = []string{"In QA"}
)

// taskSubtypeLabels are the labels a Task ticket must carry exactly one of
// (internal/atdd/process/gates; seeded by `init`).
var taskSubtypeLabels = []string{
	"subtype:system-interface-redesign",
	"subtype:external-system-interface-redesign",
	"subtype:system-implementation-refactoring",
}

// markdownBoardDirs are the canonical status directories of a markdown board
// (internal/atdd/runtime/tracker/markdown). Optional: SetStatus creates a
// missing one on first use.
var markdownBoardDirs = []string{"ready", "in-progress", "in-review-tests", "in-review-code", "in-acceptance", "done"}

// ghTimeout bounds each gh call the contract check makes, so an unreachable
// GitHub cannot hang doctor.
const ghTimeout = 15 * time.Second

// defaultContractRemote shells out to the gh CLI.
var defaultContractRemote = contractRemote{
	StatusOptions: ghBoardStatusOptions,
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
	items = append(items, checkSpec(base)...)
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

// checkSpec checks spec.yaml and the use cases it points at. Both are optional
// for `implement` (it falls back to docs/use-cases); `gh optivem spec` needs them.
func checkSpec(base string) []contractItem {
	const fix = "`specDir: docs/use-cases` and `results: \"**/test-results/**/*.xml\"` in spec.yaml"
	cfg, err := spec.LoadConfig(filepath.Join(base, specConfigFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cfg = spec.Config{SpecDir: spec.DefaultSpecDir}
		return append([]contractItem{{Name: specConfigFile, Problem: "missing spec.yaml (needed by `gh optivem spec`)", Fix: fix}}, checkUseCases(base, cfg.SpecDir))
	case err != nil:
		return []contractItem{{Name: specConfigFile, Problem: fmt.Sprintf("spec.yaml is invalid (%v)", err), Fix: fix}}
	}
	items := []contractItem{}
	if rerr := cfg.RequireResults(); rerr != nil {
		items = append(items, contractItem{Name: "spec.yaml results", Problem: "missing results in spec.yaml (JUnit XML glob, needed by `gh optivem spec`)", Fix: "`results: \"**/test-results/**/*.xml\"`"})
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

// checkBoard checks the board `implement` works from: a GitHub Project with
// the ATDD Status options plus the subtype:* labels, or a markdown board
// directory with its status folders.
func checkBoard(cfg *projectconfig.Config, base string, remote contractRemote) []contractItem {
	if cfg.Project.Provider == projectconfig.ProviderMarkdown {
		return checkMarkdownBoard(cfg, base)
	}
	if cfg.Project.URL == "" {
		return []contractItem{{Name: "project.url", Required: true,
			Problem: "missing project.url in gh-optivem.yaml (the GitHub Project board `implement` works from, unless you pass --project-url)",
			Fix:     "`project:\\n  provider: github\\n  url: https://github.com/users/<owner>/projects/<n>`"}}
	}
	items := []contractItem{{Name: "project.url " + cfg.Project.URL, Required: true, OK: true}}
	if remote.StatusOptions != nil {
		items = append(items, checkBoardStatuses(cfg.Project.URL, remote.StatusOptions)...)
	}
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

func checkBoardStatuses(projectURL string, list func(string) ([]string, error)) []contractItem {
	have, err := list(projectURL)
	if err != nil {
		return []contractItem{{Name: "board Status options", Required: true, Unchecked: true, Problem: err.Error()}}
	}
	fix := "add the option to the board's Status field in the GitHub UI, or re-run `gh optivem init` against the board"
	var items []contractItem
	for _, group := range []struct {
		names    []string
		required bool
	}{{requiredBoardStatuses, true}, {optionalBoardStatuses, false}} {
		for _, m := range missingOptionNames(have, group.names) {
			items = append(items, contractItem{Name: "board Status " + m, Required: group.required, Problem: fmt.Sprintf("missing board Status option %q", m), Fix: fix})
		}
	}
	if len(items) == 0 {
		items = append(items, contractItem{Name: "board Status options (" + strings.Join(append(append([]string{}, requiredBoardStatuses...), optionalBoardStatuses...), ", ") + ")", Required: true, OK: true})
	}
	return items
}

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

// parseBoardURL extracts owner and number from a GitHub Project (v2) URL:
// https://github.com/{users|orgs}/<owner>/projects/<n>.
func parseBoardURL(s string) (string, int, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host != "github.com" {
		return "", 0, fmt.Errorf("project.url %q is not a GitHub Project URL", s)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || (parts[0] != "users" && parts[0] != "orgs") || parts[2] != "projects" {
		return "", 0, fmt.Errorf("project.url %q is not of the form https://github.com/{users|orgs}/<owner>/projects/<n>", s)
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil || n <= 0 {
		return "", 0, fmt.Errorf("project.url %q has no valid project number", s)
	}
	return parts[1], n, nil
}

func ghBoardStatusOptions(projectURL string) ([]string, error) {
	owner, number, err := parseBoardURL(projectURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "project", "field-list", strconv.Itoa(number), "--owner", owner, "--format", "json", "--limit", "200").Output()
	if err != nil {
		return nil, fmt.Errorf("gh project field-list: %w", err)
	}
	var resp struct {
		Fields []struct {
			Name    string `json:"name"`
			Options []struct {
				Name string `json:"name"`
			} `json:"options"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("parse gh project field-list: %w", err)
	}
	for _, f := range resp.Fields {
		if f.Name == "Status" {
			names := make([]string, len(f.Options))
			for i, o := range f.Options {
				names[i] = o.Name
			}
			return names, nil
		}
	}
	return nil, nil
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

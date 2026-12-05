// doctor_contract.go is the repo-contract check `gh optivem doctor` runs
// after its git-config check: does the repo in scope carry everything the
// ATDD and runner commands read? The contract itself is documented in
// docs/repo-contract.md; this file checks each item and reports a missing
// one as "missing X, add it like this: Y".
//
// The check only runs when a gh-optivem.yaml is in scope. Doctor stays usable
// outside a consumer repo (its git-config check is machine-level), so an
// absent gh-optivem.yaml is reported as a hint, not a failure.
package main

import (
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

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

// contractItem is one checked contract item.
type contractItem struct {
	// Name is what was checked, e.g. "systems.yaml (system.config)".
	Name string
	// Required items fail doctor when missing; optional ones only report.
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
	// Labels returns the label names of the repo in dir.
	Labels func(dir string) ([]string, error)
}

// requiredBoardStatuses are the Status options the ATDD runtime reads and
// writes (internal/atdd/runtime/tracker). optionalBoardStatuses are expected by
// the board workflow (the QA hand-off) but not read by the runtime today.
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

// markdownBoardDirs are the status directories a markdown board must have
// (internal/atdd/runtime/tracker/markdown).
var markdownBoardDirs = []string{"ready", "in-progress", "in-acceptance", "done"}

// defaultContractRemote shells out to the gh CLI.
var defaultContractRemote = contractRemote{
	StatusOptions: ghBoardStatusOptions,
	Labels:        ghRepoLabels,
}

// runRepoContract prints the repo-contract section and returns the number of
// missing required items.
func runRepoContract(remote contractRemote) int {
	cfgPath, _ := projectconfig.ResolvePath(projectConfigPath)
	items, found := checkRepoContract(cfgPath, remote)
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
		if it.Required && !it.OK && !it.Unchecked {
			failed++
		}
	}
	return failed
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

// checkRepoContract checks the contract for the gh-optivem.yaml at cfgPath.
// found is false when there is no file there.
func checkRepoContract(cfgPath string, remote contractRemote) (items []contractItem, found bool) {
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		abs = cfgPath
	}
	if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	base := filepath.Dir(abs)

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
// compose file(s) that file names.
func checkSystems(cfg *projectconfig.Config, base string) []contractItem {
	const fix = "`system:\\n  config: systems.yaml` in gh-optivem.yaml, and a systems.yaml with `systems: [{label: real, composeFile: docker-compose.yml}]`"
	if cfg.System.Config == "" {
		return []contractItem{{Name: "system.config", Required: true, Problem: "missing system.config in gh-optivem.yaml (path to your systems.yaml)", Fix: fix}}
	}
	path := resolveUnderBase(base, cfg.System.Config)
	sys, err := runner.LoadSystem(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []contractItem{{Name: "systems.yaml", Required: true, Problem: "missing " + cfg.System.Config + " (named by system.config)", Fix: "`systems: [{label: real, composeFile: docker-compose.yml}]`"}}
		}
		return []contractItem{{Name: "systems.yaml", Required: true, Problem: fmt.Sprintf("%s is invalid (%v)", cfg.System.Config, err), Fix: "each systems[] entry needs label + composeFile; each externalSystems[] entry needs name + url"}}
	}
	items := []contractItem{{Name: cfg.System.Config + " (system.config)", Required: true, OK: true}}
	dir := filepath.Dir(path)
	for _, s := range sys.Systems {
		compose := resolveUnderBase(dir, s.ComposeFile)
		it := contractItem{Name: "compose file " + s.ComposeFile + " (systems[" + s.Label + "])", Required: true}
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
func checkTests(cfg *projectconfig.Config, base string) contractItem {
	it := contractItem{Name: "tests.yaml (system-test.config)", Required: true}
	const suiteFix = "`suites: [{id: acceptance-api, name: Acceptance (API), command: npm test, path: ., testReportPath: test-results}]`"
	if cfg.SystemTest.Config == "" {
		it.Problem = "missing system-test.config in gh-optivem.yaml (path to your tests.yaml)"
		it.Fix = "`system-test:\\n  config: tests.yaml` in gh-optivem.yaml, and a tests.yaml with " + suiteFix
		return it
	}
	_, err := runner.LoadTests(resolveUnderBase(base, cfg.SystemTest.Config))
	switch {
	case err == nil:
		it.Name = cfg.SystemTest.Config + " (system-test.config)"
		it.OK = true
	case errors.Is(err, fs.ErrNotExist):
		it.Problem = "missing " + cfg.SystemTest.Config + " (named by system-test.config)"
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
	cfg, err := spec.LoadConfig(filepath.Join(base, "spec.yaml"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cfg = spec.Config{SpecDir: spec.DefaultSpecDir}
		return append([]contractItem{{Name: "spec.yaml", Problem: "missing spec.yaml (needed by `gh optivem spec`)", Fix: fix}}, checkUseCases(base, cfg.SpecDir))
	case err != nil:
		return []contractItem{{Name: "spec.yaml", Problem: fmt.Sprintf("spec.yaml is invalid (%v)", err), Fix: fix}}
	}
	items := []contractItem{}
	if rerr := cfg.RequireResults(); rerr != nil {
		items = append(items, contractItem{Name: "spec.yaml results", Problem: "missing results in spec.yaml (JUnit XML glob, needed by `gh optivem spec`)", Fix: "`results: \"**/test-results/**/*.xml\"`"})
	} else {
		items = append(items, contractItem{Name: "spec.yaml", OK: true})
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
		return []contractItem{checkMarkdownBoard(cfg, base)}
	}
	if cfg.Project.URL == "" {
		return []contractItem{{Name: "project.url", Required: true,
			Problem: "missing project.url in gh-optivem.yaml (the GitHub Project board `implement` works from)",
			Fix:     "`project:\\n  provider: github\\n  url: https://github.com/users/<owner>/projects/<n>`"}}
	}
	items := []contractItem{{Name: "project.url " + cfg.Project.URL, Required: true, OK: true}}
	if remote.StatusOptions != nil {
		items = append(items, checkBoardStatuses(cfg.Project.URL, remote.StatusOptions)...)
	}
	if remote.Labels != nil {
		items = append(items, checkSubtypeLabels(base, remote.Labels))
	}
	return items
}

func checkMarkdownBoard(cfg *projectconfig.Config, base string) contractItem {
	it := contractItem{Name: "markdown board " + cfg.Project.URL, Required: true}
	if cfg.Project.URL == "" {
		it.Problem = "missing project.url in gh-optivem.yaml (the markdown board directory)"
		it.Fix = "`project:\\n  provider: markdown\\n  url: board`"
		return it
	}
	dir := resolveUnderBase(base, cfg.Project.URL)
	var missing []string
	for _, d := range markdownBoardDirs {
		if info, err := os.Stat(filepath.Join(dir, d)); err != nil || !info.IsDir() {
			missing = append(missing, d+"/")
		}
	}
	if len(missing) == 0 {
		it.OK = true
		return it
	}
	it.Problem = fmt.Sprintf("missing %s in markdown board %s", strings.Join(missing, ", "), cfg.Project.URL)
	it.Fix = fmt.Sprintf("`mkdir -p %s/{%s}`", cfg.Project.URL, strings.Join(markdownBoardDirs, ","))
	return it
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

func checkSubtypeLabels(dir string, list func(string) ([]string, error)) contractItem {
	it := contractItem{Name: "subtype:* labels"}
	have, err := list(dir)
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
	it.Problem = "missing labels " + strings.Join(missing, ", ") + " (needed to implement Task tickets)"
	cmds := make([]string, len(missing))
	for i, m := range missing {
		cmds[i] = "`gh label create " + m + "`"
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
	out, err := exec.Command("gh", "project", "field-list", strconv.Itoa(number), "--owner", owner, "--format", "json", "--limit", "200").Output()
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

func ghRepoLabels(dir string) ([]string, error) {
	cmd := exec.Command("gh", "label", "list", "--json", "name", "--limit", "500")
	cmd.Dir = dir
	out, err := cmd.Output()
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
	it.Problem = "missing " + rel + " (needed by `gh optivem component-test`)"
	it.Fix = "`suites: [{id: unit, name: Unit, command: npm test}]`"
	return it
}

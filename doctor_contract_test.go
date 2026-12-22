package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
)

// writeContractFile writes content to dir/rel, creating parent dirs.
func writeContractFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const contractCfg = `schema-version: 1
project:
  provider: github
  url: https://github.com/acme/shop
repo-strategy: mono-repo
sonar:
  organization: acme
system:
  architecture: monolith
  path: system
  repo: acme/shop
  lang: typescript
  sonar-project: acme_shop-system
  config: systems.yaml
system-test:
  config: tests.yaml
  path: system-test
  repo: acme/shop
  lang: typescript
  sonar-project: acme_shop-system-test
  paths:
    system-driver-port: system-test/p1
    system-driver-adapter: system-test/p2
    external-system-driver-port: system-test/p3
    external-system-driver-adapter: system-test/p4
    at-test: system-test/p5
    dsl-port: system-test/p6
    dsl-core: system-test/p7
    ct-test: system-test/p8
    system-driver-adapter-shared: system-test/p9
    common: system-test/p10
    common-domain: system-test/p11
`

// fullContractRepo writes a repo that meets the whole contract.
func fullContractRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeContractFile(t, dir, "gh-optivem.yaml", contractCfg)
	writeContractFile(t, dir, "systems.yaml", "systems:\n  - label: real\n    composeFile: docker-compose.yml\n")
	writeContractFile(t, dir, "docker-compose.yml", "services: {}\n")
	writeContractFile(t, dir, "tests.yaml", "suites:\n  - id: acceptance-api\n    name: Acceptance\n    command: npm test\n")
	writeContractFile(t, dir, "docs/use-cases/uc-001.md", "---\nid: UC-001\n---\n# Place order\n\n- UC-001.1: an order is placed\n")
	return dir
}

func okRemote() contractRemote {
	return contractRemote{
		Labels: func(string) ([]string, error) { return taskSubtypeLabels, nil },
	}
}

// allLines renders every item.
func allLines(items []contractItem) string {
	var out []string
	for _, it := range items {
		out = append(out, formatContractItem(it))
	}
	return strings.Join(out, "\n")
}

// requiredMissing returns the rendered lines of the required items that are missing.
func requiredMissing(items []contractItem) []string {
	var out []string
	for _, it := range items {
		if it.Required && !it.OK && !it.Unchecked {
			out = append(out, formatContractItem(it))
		}
	}
	return out
}

func TestCheckRepoContract_NoConfig_NotFound(t *testing.T) {
	_, found := checkRepoContract(filepath.Join(t.TempDir(), "gh-optivem.yaml"), t.TempDir(), okRemote())
	if found {
		t.Fatal("found = true for a missing gh-optivem.yaml")
	}
}

func TestCheckRepoContract_FullRepo_AllOK(t *testing.T) {
	dir := fullContractRepo(t)
	items, found := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	if !found {
		t.Fatal("found = false")
	}
	for _, it := range items {
		if !it.OK {
			t.Errorf("item not OK: %s", formatContractItem(it))
		}
	}
}

// systems.yaml and tests.yaml are optional: `implement` skips both when
// their config key is empty; only the runner commands need them.
func TestCheckRepoContract_MissingRunnerFiles_OptionalMissingXAddItLikeThis(t *testing.T) {
	dir := fullContractRepo(t)
	for _, f := range []string{"systems.yaml", "tests.yaml"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			t.Fatal(err)
		}
	}
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	if got := requiredMissing(items); len(got) != 0 {
		t.Fatalf("runner files must be optional, got required missing: %v", got)
	}
	out := allLines(items)
	for _, want := range []string{"- optional: missing systems.yaml", "- optional: missing tests.yaml"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, ", add it like this: ") {
		t.Errorf("no fix shown:\n%s", out)
	}
}

// Relative config paths resolve against the working directory (base), as the
// runner commands and implement resolve them, not against gh-optivem.yaml's dir.
func TestCheckRepoContract_PathsResolveAgainstWorkingDir(t *testing.T) {
	dir := fullContractRepo(t)
	cfgDir := t.TempDir()
	writeContractFile(t, cfgDir, "gh-optivem.yaml", contractCfg)
	items, _ := checkRepoContract(filepath.Join(cfgDir, "gh-optivem.yaml"), dir, okRemote())
	for _, it := range items {
		if !it.OK {
			t.Errorf("item not OK with files under the working dir: %s", formatContractItem(it))
		}
	}
}

func TestCheckRepoContract_MissingConfigKeysAndComposeFile(t *testing.T) {
	dir := fullContractRepo(t)
	writeContractFile(t, dir, "gh-optivem.yaml", "schema-version: 1\nproject:\n  provider: github\n")
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	got := strings.Join(requiredMissing(items), "\n")
	if !strings.Contains(got, "missing project.url") {
		t.Errorf("project.url must be required:\n%s", got)
	}
	out := allLines(items)
	for _, want := range []string{"- optional: missing system.config", "- optional: missing system-test.config"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	dir = fullContractRepo(t)
	if err := os.Remove(filepath.Join(dir, "docker-compose.yml")); err != nil {
		t.Fatal(err)
	}
	items, _ = checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	if got := allLines(items); !strings.Contains(got, "- optional: missing compose file docker-compose.yml") {
		t.Errorf("compose file not reported:\n%s", got)
	}
}

func TestCheckRepoContract_OldSchemaVersion_NamesMigrate(t *testing.T) {
	dir := fullContractRepo(t)
	writeContractFile(t, dir, "gh-optivem.yaml", strings.Replace(contractCfg, "schema-version: 1\n", "", 1))
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	got := strings.Join(requiredMissing(items), "\n")
	if !strings.Contains(got, "missing schema-version: 1") || !strings.Contains(got, "gh optivem config migrate") {
		t.Errorf("schema-version not reported with migrate fix:\n%s", got)
	}
}

func TestCheckRepoContract_SpecOptional(t *testing.T) {
	dir := fullContractRepo(t)
	if err := os.RemoveAll(filepath.Join(dir, "docs")); err != nil {
		t.Fatal(err)
	}
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	if got := requiredMissing(items); len(got) != 0 {
		t.Errorf("spec items must be optional, got required missing: %v", got)
	}
	var lines []string
	for _, it := range items {
		lines = append(lines, formatContractItem(it))
	}
	out := strings.Join(lines, "\n")
	for _, want := range []string{"- optional: missing use-case folder docs/use-cases"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestCheckRepoContract_Labels(t *testing.T) {
	dir := fullContractRepo(t)
	// contractCfg's system-test.repo makes cfg.Repos() name the label repo.
	remote := contractRemote{
		Labels: func(repo string) ([]string, error) {
			if repo != "acme/shop" {
				t.Errorf("labels read from %q, want acme/shop (from gh-optivem.yaml)", repo)
			}
			return []string{"bug"}, nil
		},
	}
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, remote)
	if got := strings.Join(requiredMissing(items), "\n"); strings.Contains(got, "subtype:") {
		t.Errorf("subtype labels must be optional:\n%s", got)
	}
	var all []string
	for _, it := range items {
		all = append(all, formatContractItem(it))
	}
	out := strings.Join(all, "\n")
	if !strings.Contains(out, "gh label create subtype:system-interface-redesign -R acme/shop") {
		t.Errorf("labels fix not shown:\n%s", out)
	}
}

func TestCheckTrackerURL(t *testing.T) {
	if it := checkTrackerURL("https://github.com/acme/shop"); !it.OK {
		t.Errorf("a repository URL must pass: %+v", it)
	}
	legacy := checkTrackerURL("https://github.com/users/acme/projects/3")
	if legacy.OK || legacy.Required || !strings.Contains(legacy.Problem, "legacy Projects v2") {
		t.Errorf("a legacy project URL is an optional problem: %+v", legacy)
	}
	bad := checkTrackerURL("https://example.com/x")
	if bad.OK || !bad.Required {
		t.Errorf("a non-GitHub URL is a required problem: %+v", bad)
	}
}

func TestCheckRepoContract_RemoteError_Unchecked(t *testing.T) {
	dir := fullContractRepo(t)
	remote := contractRemote{
		Labels: func(string) ([]string, error) { return nil, errors.New("gh: not logged in") },
	}
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, remote)
	if got := requiredMissing(items); len(got) != 0 {
		t.Errorf("an unreachable board must not fail doctor: %v", got)
	}
	found := false
	for _, it := range items {
		if it.Unchecked && strings.Contains(formatContractItem(it), "not checked: gh: not logged in") {
			found = true
		}
	}
	if !found {
		t.Error("unchecked board line missing")
	}
}

func TestCheckRepoContract_MarkdownBoard(t *testing.T) {
	dir := fullContractRepo(t)
	writeContractFile(t, dir, "gh-optivem.yaml", strings.Replace(contractCfg,
		"  provider: github\n  url: https://github.com/acme/shop\n", "  provider: markdown\n  url: board\n", 1))
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, contractRemote{})
	if got := strings.Join(requiredMissing(items), "\n"); !strings.Contains(got, "missing markdown board directory board") {
		t.Errorf("missing board dir must be required:\n%s", got)
	}

	writeContractFile(t, dir, "board/acceptance-criteria-approved/.keep", "")
	items, _ = checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, contractRemote{})
	// implement's preflight runs the tracker's Verify, which refuses a board
	// missing any status folder, so the folders are required.
	var missing []string
	for _, d := range markdown.StatusDirs() {
		// The design folders are optional (optivem/gh-optivem#557).
		if d != "acceptance-criteria-approved" && !strings.HasPrefix(d, "design-") {
			missing = append(missing, d+"/")
		}
	}
	if got := strings.Join(requiredMissing(items), "\n"); !strings.Contains(got, "missing "+strings.Join(missing, ", ")+" in markdown board board") {
		t.Errorf("missing status folders must be required:\n%s", got)
	}
	for _, d := range markdown.StatusDirs() {
		writeContractFile(t, dir, "board/"+d+"/.keep", "")
	}
	items, _ = checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, contractRemote{})
	if got := requiredMissing(items); len(got) != 0 {
		t.Errorf("complete markdown board must pass: %v", got)
	}
}

// A missing required contract item makes doctor exit 1.
func TestRunDoctor_RequiredContractMissing_ExitsOne(t *testing.T) {
	withIsolatedGlobalConfig(t)
	if err := runDoctor(doctorOptions{Fix: true}); err != nil {
		t.Fatalf("baseline doctor --fix: %v", err)
	}
	dir := fullContractRepo(t)
	// project.url is required; drop it.
	writeContractFile(t, dir, "gh-optivem.yaml", strings.Replace(contractCfg,
		"  url: https://github.com/acme/shop\n", "", 1))
	t.Setenv("GH_OPTIVEM_CONFIG", filepath.Join(dir, "gh-optivem.yaml"))
	withContractRemote(t, okRemote())

	err := runDoctor(doctorOptions{})
	if err == nil || !strings.Contains(err.Error(), "repo-contract") {
		t.Fatalf("doctor must exit 1 on a missing required contract item, got %v", err)
	}
}

// A missing optional item stays a warning: exit 0.
func TestRunDoctor_OptionalContractMissing_ExitsZero(t *testing.T) {
	withIsolatedGlobalConfig(t)
	if err := runDoctor(doctorOptions{Fix: true}); err != nil {
		t.Fatalf("baseline doctor --fix: %v", err)
	}
	dir := fullContractRepo(t)
	if err := os.RemoveAll(filepath.Join(dir, "docs")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_OPTIVEM_CONFIG", filepath.Join(dir, "gh-optivem.yaml"))
	withContractRemote(t, okRemote())

	if err := runDoctor(doctorOptions{}); err != nil {
		t.Fatalf("doctor must exit 0 on optional findings, got %v", err)
	}
}

// An item that could not be checked (gh unreachable) fails: an indeterminate
// check must not pass silently.
func TestRunDoctor_ContractNotChecked_ExitsOne(t *testing.T) {
	withIsolatedGlobalConfig(t)
	if err := runDoctor(doctorOptions{Fix: true}); err != nil {
		t.Fatalf("baseline doctor --fix: %v", err)
	}
	dir := fullContractRepo(t)
	t.Setenv("GH_OPTIVEM_CONFIG", filepath.Join(dir, "gh-optivem.yaml"))
	remote := okRemote()
	remote.Labels = func(string) ([]string, error) { return nil, errors.New("gh unreachable") }
	withContractRemote(t, remote)

	if err := runDoctor(doctorOptions{}); err == nil {
		t.Fatal("doctor must exit 1 when an item is not checked")
	}
}

func TestCheckRepoContract_MissingArchitecture_Required(t *testing.T) {
	dir := fullContractRepo(t)
	writeContractFile(t, dir, "gh-optivem.yaml", "schema-version: 1\nproject:\n  provider: github\n  url: https://github.com/acme/shop\n")
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	got := strings.Join(requiredMissing(items), "\n")
	if !strings.Contains(got, "missing system.architecture") || !strings.Contains(got, "add it like this") {
		t.Errorf("system.architecture must be required with a fix:\n%s", got)
	}
}

func withContractRemote(t *testing.T, r contractRemote) {
	t.Helper()
	orig := doctorContractRemote
	doctorContractRemote = r
	t.Cleanup(func() { doctorContractRemote = orig })
}

func TestParseGitHubRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/shop.git": "acme/shop",
		"git@github.com:acme/shop.git":     "acme/shop",
		"https://github.com/acme/shop":     "acme/shop",
		"https://gitlab.com/acme/shop.git": "",
	} {
		if got := parseGitHubRemote(in); got != want {
			t.Errorf("parseGitHubRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckRepoContract_SuiteTestsConfig(t *testing.T) {
	dir := fullContractRepo(t)
	cfg := strings.Replace(contractCfg, "system-test:\n  config: tests.yaml\n",
		"system-test:\n  config: tests.yaml\n  suites:\n    latest: tests.yaml\n    legacy: tests.legacy.yaml\n", 1)
	writeContractFile(t, dir, "gh-optivem.yaml", cfg)

	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	missing := strings.Join(requiredMissing(items), "\n")
	if !strings.Contains(missing, "missing tests.legacy.yaml (named by system-test.suites.legacy)") {
		t.Fatalf("want the missing legacy tests config as a required failure, got:\n%s", allLines(items))
	}

	writeContractFile(t, dir, "tests.legacy.yaml", "suites:\n  - id: acceptance-api\n    name: Acceptance\n    command: npm test\n")
	items, _ = checkRepoContract(filepath.Join(dir, "gh-optivem.yaml"), dir, okRemote())
	if got := requiredMissing(items); len(got) != 0 {
		t.Fatalf("want no required failure once the legacy config exists, got:\n%s", strings.Join(got, "\n"))
	}
}

func TestCheckRepoContract_SpecResultsFromNamedConfig(t *testing.T) {
	dir := fullContractRepo(t)
	if err := os.Remove(filepath.Join(dir, "gh-optivem.yaml")); err != nil {
		t.Fatal(err)
	}
	writeContractFile(t, dir, "gh-optivem-monolith-typescript.yaml", contractCfg)
	items, _ := checkRepoContract(filepath.Join(dir, "gh-optivem-monolith-typescript.yaml"), dir, okRemote())
	for _, it := range items {
		if it.Name == "spec results path" {
			t.Errorf("the results path must come from the named config, got: %s", formatContractItem(it))
		}
	}
}

// The spec settings live in the gh-optivem config's spec: section: an invalid
// one is reported, and its specDir is the folder checked for use cases.
func TestCheckRepoContract_SpecSection(t *testing.T) {
	dir := fullContractRepo(t)
	cfg := filepath.Join(dir, "gh-optivem.yaml")
	writeContractFile(t, dir, "gh-optivem.yaml", contractCfg+"spec:\n  specDir: specs\n")
	items, _ := checkRepoContract(cfg, dir, okRemote())
	var lines []string
	for _, it := range items {
		lines = append(lines, formatContractItem(it))
	}
	if out := strings.Join(lines, "\n"); !strings.Contains(out, "missing use-case folder specs") {
		t.Errorf("want the use cases checked in the spec: section's specDir:\n%s", out)
	}
	writeContractFile(t, dir, "gh-optivem.yaml", contractCfg+"spec:\n  threshold: 120\n")
	items, _ = checkRepoContract(cfg, dir, okRemote())
	found := false
	for _, it := range items {
		if it.Name == specSection && strings.Contains(it.Problem, "threshold") {
			found = true
		}
	}
	if !found {
		t.Errorf("want the invalid spec: section reported, got %+v", items)
	}
}

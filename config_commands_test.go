package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/preflight"
	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/config/configinit"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// init replaces the GitHub-side existence checks with pass-everything
// stubs for the duration of the test binary. ValidateAndDeriveForYAML
// — the path every configinit.Run test below reaches — calls
// CheckOwnerExists in production; without these
// stubs every test would shell out to `gh` and fail offline. Tests that
// want to exercise the failure path can re-override the Fn vars
// per-test.
func init() {
	config.CheckOwnerExistsFn = func(string) error { return nil }
}

// offlinePreflightOpts returns a preflight.Options factory that wires
// only workspace + cwd — every remote-check field is left nil so the
// test surface stays local-FS-only. Used by every runConfigPreflight
// test below; the cobra layer's real defaultPreflightOptions adds the
// GitHub / SonarCloud / board-URL wiring plus the state-machine engine
// (scope + suite-existence sweeps).
func offlinePreflightOpts(workspace, cwd string) func(*projectconfig.Config) (preflight.Options, error) {
	return func(*projectconfig.Config) (preflight.Options, error) {
		return preflight.Options{Workspace: workspace, Cwd: cwd}, nil
	}
}

// configinit.Run/runConfigValidate are covered as a pair: round-tripping
// what `config init` writes through `config validate` is the contract
// users care about (write a fresh YAML, hand-edit, re-validate).

// monolithMonorepoFlags returns a RawFlags pre-populated with valid path
// flags matching shop's worktree layout — what the rehearsal script passes
// to `gh optivem config init`. Tests reuse this so the explicit-paths
// contract isn't restated at every call site.
func monolithMonorepoFlags() *config.RawFlags {
	return &config.RawFlags{
		Owner:          "acme",
		Repo:           "page-turner",
		SystemName:     "Page Turner",
		Arch:           "monolith",
		RepoStrategy:   "monorepo",
		Lang:           "java",
		TestLang:       "java",
		SystemPath:     "system/monolith/java",
		SystemTestPath: "system-test/java",
		ProjectURL:     "https://github.com/acme/tracker",
	}
}

func TestRunConfigInit_MonolithRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := monolithMonorepoFlags()
	f.ProjectURL = "https://github.com/acme/tracker"
	path, err := configinit.Run(f, filepath.Join(dir, projectconfig.Path), false)
	if err != nil {
		t.Fatalf("configinit.Run: %v", err)
	}
	want := filepath.Join(dir, projectconfig.Path)
	if path != want {
		t.Errorf("path: got %q, want %q", path, want)
	}
	cfg, err := projectconfig.Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg == nil {
		t.Fatal("Load returned nil — file should exist")
	}
	if cfg.Project.URL != f.ProjectURL {
		t.Errorf("project.url: got %q, want %q", cfg.Project.URL, f.ProjectURL)
	}
	if cfg.RepoStrategy != projectconfig.RepoStrategyMonoRepo {
		t.Errorf("repo-strategy: got %q, want %q", cfg.RepoStrategy, projectconfig.RepoStrategyMonoRepo)
	}
	if cfg.System.Architecture != "monolith" || cfg.System.Lang != "java" {
		t.Errorf("system mismatch: got %+v", cfg.System)
	}
	if cfg.SystemTest.Lang != "java" {
		t.Errorf("system-test.lang: got %q, want java", cfg.SystemTest.Lang)
	}
	// `--system-path` round-trips verbatim — the persisted system.path is
	// the system code root exactly as supplied, with no sut-namespace
	// segment baked in.
	if cfg.System.Path != "system/monolith/java" {
		t.Errorf("system.path: got %q, want verbatim --system-path", cfg.System.Path)
	}
	if cfg.System.Repo != "acme/page-turner" {
		t.Errorf("system.repo: got %q, want acme/page-turner", cfg.System.Repo)
	}
}

// TestRunConfigInit_DefaultsFlatLayoutPaths pins the contract that
// `gh optivem config init` materializes the flat-scaffold path defaults
// into gh-optivem.yaml when the operator passes no path flags — the
// same layout `gh optivem init` itself produces. Covers both arches in
// one parametric pass.
func TestRunConfigInit_DefaultsFlatLayoutPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name             string
		flags            *config.RawFlags
		wantSystemPath   string // empty on multitier
		wantBackendPath  string // empty on monolith
		wantFrontendPath string // empty on monolith
		wantSystemTest   string
	}{
		{
			name: "monolith flat defaults",
			flags: &config.RawFlags{
				Owner: "acme", Repo: "page-turner", SystemName: "Page Turner",
				Arch: "monolith", RepoStrategy: "monorepo", Lang: "java",
				TestLang:   "java",
				ProjectURL: "https://github.com/acme/tracker",
			},
			// system.path is the flat default verbatim ("system"), no
			// sut-namespace segment baked in.
			wantSystemPath: config.DefaultSystemPath,
			wantSystemTest: config.DefaultSystemTestPath,
		},
		{
			name: "multitier flat defaults",
			flags: &config.RawFlags{
				Owner: "acme", Repo: "page-turner", SystemName: "Page Turner",
				Arch: "multitier", RepoStrategy: "multirepo",
				BackendLang: "java", FrontendLang: "typescript",
				TestLang:   "java",
				ProjectURL: "https://github.com/acme/tracker",
			},
			wantBackendPath:  config.DefaultBackendPath,
			wantFrontendPath: config.DefaultFrontendPath,
			wantSystemTest:   config.DefaultSystemTestPath,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if _, err := configinit.Run(tc.flags, filepath.Join(dir, projectconfig.Path), false); err != nil {
				t.Fatalf("configinit.Run: %v", err)
			}
			cfg, err := projectconfig.Load(dir)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if tc.wantSystemPath != "" && cfg.System.Path != tc.wantSystemPath {
				t.Errorf("system.path: got %q, want %q", cfg.System.Path, tc.wantSystemPath)
			}
			if tc.wantBackendPath != "" && cfg.System.Backend.Path != tc.wantBackendPath {
				t.Errorf("system.backend.path: got %q, want %q", cfg.System.Backend.Path, tc.wantBackendPath)
			}
			if tc.wantFrontendPath != "" && cfg.System.Frontend.Path != tc.wantFrontendPath {
				t.Errorf("system.frontend.path: got %q, want %q", cfg.System.Frontend.Path, tc.wantFrontendPath)
			}
			if cfg.SystemTest.Path != tc.wantSystemTest {
				t.Errorf("system-test.path: got %q, want %q", cfg.SystemTest.Path, tc.wantSystemTest)
			}
			// external-systems is operator-owned and not scaffolded by init
			// (plan 20260606-1356, option 1B): the block stays absent.
			if len(cfg.ExternalSystems) != 0 {
				t.Errorf("external-systems should be omitted by init, got: %+v", cfg.ExternalSystems)
			}
		})
	}
}

func TestRunConfigInit_MultitierMultirepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	f := &config.RawFlags{
		Owner:          "acme",
		Repo:           "page-turner",
		SystemName:     "Page Turner",
		Arch:           "multitier",
		RepoStrategy:   "multirepo",
		BackendLang:    "dotnet",
		FrontendLang:   "typescript",
		TestLang:       "typescript",
		BackendPath:    "system/multitier/backend-dotnet",
		FrontendPath:   "system/multitier/frontend-react",
		SystemTestPath: "system-test/typescript",
		ProjectURL:     "https://github.com/acme/tracker2",
	}
	if _, err := configinit.Run(f, filepath.Join(dir, projectconfig.Path), false); err != nil {
		t.Fatalf("configinit.Run: %v", err)
	}
	cfg, err := projectconfig.Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RepoStrategy != projectconfig.RepoStrategyMultiRepo {
		t.Errorf("repo-strategy: got %q", cfg.RepoStrategy)
	}
	wantRepos := []string{"acme/page-turner-backend", "acme/page-turner-frontend"}
	gotRepos := cfg.Repos()
	if len(gotRepos) != 2 || gotRepos[0] != wantRepos[0] || gotRepos[1] != wantRepos[1] {
		t.Errorf("Repos(): got %v, want %v", gotRepos, wantRepos)
	}
	if cfg.System.Backend.Lang != "dotnet" {
		t.Errorf("system.backend.lang: got %q, want dotnet", cfg.System.Backend.Lang)
	}
	if cfg.System.Backend.Repo != "acme/page-turner-backend" {
		t.Errorf("system.backend.repo: got %q", cfg.System.Backend.Repo)
	}
	if cfg.System.Frontend.Lang != "typescript" {
		t.Errorf("system.frontend.lang: got %q, want typescript", cfg.System.Frontend.Lang)
	}
	if cfg.SystemTest.Lang != "typescript" {
		t.Errorf("system-test.lang: got %q", cfg.SystemTest.Lang)
	}
}

func TestRunConfigInit_RefusesOverwrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, projectconfig.Path)
	f := monolithMonorepoFlags()
	if _, err := configinit.Run(f, yamlPath, false); err != nil {
		t.Fatalf("first init: %v", err)
	}
	// Second invocation without --force should refuse.
	_, err := configinit.Run(f, yamlPath, false)
	if err == nil {
		t.Fatal("second init without --force: want error, got nil")
	}
	if !strings.Contains(err.Error(), "--force") {
		t.Errorf("error should hint at --force, got: %v", err)
	}
	// With --force it should succeed.
	if _, err := configinit.Run(f, yamlPath, true); err != nil {
		t.Fatalf("init with --force: %v", err)
	}
}

func TestRunConfigInit_RejectsBadFlags(t *testing.T) {
	t.Parallel()
	// withPaths returns a copy of monolithMonorepoFlags with the given
	// transform applied — used to isolate a single bad-flag scenario from
	// path-validation noise.
	withPaths := func(mutate func(*config.RawFlags)) *config.RawFlags {
		f := monolithMonorepoFlags()
		mutate(f)
		return f
	}
	cases := []struct {
		name string
		f    *config.RawFlags
		want string
	}{
		{
			"missing required flag",
			&config.RawFlags{Owner: "acme"},
			"required flags",
		},
		{
			"bad arch",
			withPaths(func(f *config.RawFlags) { f.Arch = "bogus"; f.Repo = "sky-travel" }),
			"--arch",
		},
		{
			"bad repo-strategy",
			withPaths(func(f *config.RawFlags) { f.RepoStrategy = "bogus"; f.Repo = "sky-travel" }),
			"--repo-strategy",
		},
		{
			"monolith missing lang",
			withPaths(func(f *config.RawFlags) { f.Lang = ""; f.Repo = "sky-travel" }),
			"--monolith-lang",
		},
		{
			"multitier missing backend lang",
			&config.RawFlags{
				Owner: "acme", Repo: "sky-travel", SystemName: "Sky Travel",
				Arch: "multitier", RepoStrategy: "multirepo", FrontendLang: "typescript",
				FrontendPath:   "frontend",
				SystemTestPath: "system-test",
			},
			"--backend-lang",
		},
		{
			"system-path on multitier",
			&config.RawFlags{
				Owner: "acme", Repo: "sky-travel", SystemName: "Sky Travel",
				Arch: "multitier", RepoStrategy: "multirepo",
				BackendLang: "java", FrontendLang: "typescript", TestLang: "java",
				SystemPath:     "system",
				BackendPath:    "backend",
				FrontendPath:   "frontend",
				SystemTestPath: "system-test",
			},
			"--system-path is not valid for --arch multitier",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			_, err := configinit.Run(tc.f, filepath.Join(dir, projectconfig.Path), false)
			if err == nil {
				t.Fatalf("want error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error should mention %q, got: %v", tc.want, err)
			}
		})
	}
}

func TestRunConfigValidate_Missing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := runConfigValidate(filepath.Join(dir, projectconfig.Path))
	if err == nil {
		t.Fatal("want error for missing file, got nil")
	}
	if !strings.Contains(err.Error(), "no gh-optivem.yaml") {
		t.Errorf("error should mention missing file, got: %v", err)
	}
	if !strings.Contains(err.Error(), "config init") {
		t.Errorf("error should hint at `config init`, got: %v", err)
	}
}

func TestRunConfigValidate_Valid(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, projectconfig.Path)
	f := monolithMonorepoFlags()
	f.Repo = "sky-travel"
	if _, err := configinit.Run(f, yamlPath, false); err != nil {
		t.Fatalf("seed init: %v", err)
	}
	path, err := runConfigValidate(yamlPath)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if path != yamlPath {
		t.Errorf("path: got %q", path)
	}
}

func TestRunConfigValidate_InvalidContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, projectconfig.Path)
	// Top-level repo-strategy with a bogus value — exercises the new
	// schema's location for the field (not nested under `project:`).
	bad := []byte("repo-strategy: bogus\n")
	if err := os.WriteFile(yamlPath, bad, 0o644); err != nil {
		t.Fatalf("seed bad yaml: %v", err)
	}
	_, err := runConfigValidate(yamlPath)
	if err == nil {
		t.Fatal("want error for invalid file, got nil")
	}
	if !strings.Contains(err.Error(), "repo-strategy") {
		t.Errorf("error should mention the invalid field, got: %v", err)
	}
}

// TestRunConfigValidate_NonDefaultFilename verifies validate can target a
// file with a non-canonical name (mirroring shop's monolith × multitier
// matrix where multiple gh-optivem.*.yaml live in one repo).
func TestRunConfigValidate_NonDefaultFilename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "gh-optivem.shop-monolith.yaml")
	f := monolithMonorepoFlags()
	if _, err := configinit.Run(f, yamlPath, false); err != nil {
		t.Fatalf("seed init: %v", err)
	}
	path, err := runConfigValidate(yamlPath)
	if err != nil {
		t.Fatalf("validate non-default filename: %v", err)
	}
	if path != yamlPath {
		t.Errorf("path: got %q, want %q", path, yamlPath)
	}
}

// TestRunConfigValidate_RejectsUnknownTaskPrompt is the end-to-end guard
// that the engine-backed task-prompts known-name check still fires at an
// enforcing entry point after the rule moved from projectconfig.Validate
// into configcheck. A typo'd task-prompts: key must fail `config validate`
// with the same wording it always did.
func TestRunConfigValidate_RejectsUnknownTaskPrompt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, projectconfig.Path)
	f := monolithMonorepoFlags()
	if _, err := configinit.Run(f, yamlPath, false); err != nil {
		t.Fatalf("seed init: %v", err)
	}
	// Append a task-prompts block keyed by a non-existent MID task. The
	// schema accepts the field (strict parse passes); only the engine-backed
	// known-name check, wired via configcheck at this entry point, rejects it.
	data, err := os.ReadFile(yamlPath)
	if err != nil {
		t.Fatalf("read seeded config: %v", err)
	}
	data = append(data, []byte("task-prompts:\n  not-a-real-task: config/prompts/x.md\n")...)
	if err := os.WriteFile(yamlPath, data, 0o644); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	_, err = runConfigValidate(yamlPath)
	if err == nil {
		t.Fatal("want error for unknown task-prompts key, got nil")
	}
	if !strings.Contains(err.Error(), "not-a-real-task") {
		t.Errorf("error should name the bad task, got: %v", err)
	}
	if !strings.Contains(err.Error(), "is not a known embedded MID task") {
		t.Errorf("error should preserve the canonical wording, got: %v", err)
	}
}

// TestRunConfigPreflight_Missing mirrors TestRunConfigValidate_Missing:
// preflight's first gate is the same EnsureExists chain validate uses, so a
// missing file surfaces the same hint pointing at `config init`.
func TestRunConfigPreflight_Missing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := runConfigPreflight(filepath.Join(dir, projectconfig.Path), offlinePreflightOpts("", dir))
	if err == nil {
		t.Fatal("want error for missing file, got nil")
	}
	if !strings.Contains(err.Error(), "no gh-optivem.yaml") {
		t.Errorf("error should mention missing file, got: %v", err)
	}
}

// TestRunConfigPreflight_AllPathsExist seeds a workspace whose layout matches
// every directory declared in gh-optivem.yaml — preflight must pass.
func TestRunConfigPreflight_AllPathsExist(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	repoDir := filepath.Join(workspace, "page-turner")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("seed .git: %v", err)
	}
	for _, p := range []string{
		// system.path is the verbatim --system-path ("system/monolith/java",
		// no sut-namespace segment); preflight stats exactly that dir.
		"system/monolith/java",
		"system-test/java",
		"external-systems/stubs",
		"external-systems/simulators",
		// system-test.paths.* — the eleven canonical Family B testkit
		// locations DefaultPaths emits for (java, "system-test/java",
		// "com/acme/pageturner"). The Java source package is a MIDDLE
		// segment (src/main/java/<pkg>/testkit/…, src/test/java/<pkg>/
		// systemtest/…), not a trailing leaf, and externals nest under the
		// driver layer (driver/{port,adapter}/external). Preflight now stats
		// each one (so the runtime scope checker's eventual `path(s) outside
		// scope` failure can't sneak through).
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/port",
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/adapter",
		// system-test.system-driver-adapter-channels.* — the per-channel
		// (api, ui) adapter subfolders the scaffolder emits and preflight
		// now stats (per-channel adapter folders feature).
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/adapter/api",
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/adapter/ui",
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/port/external",
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/adapter/external",
		// system-test.paths.system-driver-adapter-shared — the shared
		// test-transport foundation DefaultPaths now emits; preflight stats it.
		"system-test/java/src/main/java/com/acme/pageturner/testkit/driver/adapter/shared",
		// system-test.paths.common — the shared common primitives
		// (Result/Converter/Closer/ResultAssert) DefaultPaths now emits.
		"system-test/java/src/main/java/com/acme/pageturner/testkit/common",
		// system-test.paths.common-domain — the domain value types
		// (OrderStatus enum, future Money/Sku) nested under common.
		"system-test/java/src/main/java/com/acme/pageturner/testkit/common/domain",
		"system-test/java/src/main/java/com/acme/pageturner/testkit/dsl/port",
		"system-test/java/src/main/java/com/acme/pageturner/testkit/dsl/core",
		"system-test/java/src/test/java/com/acme/pageturner/systemtest/latest/acceptance",
		"system-test/java/src/test/java/com/acme/pageturner/systemtest/latest/contract",
	} {
		if err := os.MkdirAll(filepath.Join(repoDir, p), 0o755); err != nil {
			t.Fatalf("seed dir %s: %v", p, err)
		}
	}
	yamlPath := filepath.Join(repoDir, projectconfig.Path)
	if _, err := configinit.Run(monolithMonorepoFlags(), yamlPath, false); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	path, err := runConfigPreflight(yamlPath, offlinePreflightOpts(workspace, repoDir))
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if path != yamlPath {
		t.Errorf("path: got %q, want %q", path, yamlPath)
	}
}

// TestRunConfigPreflight_MissingTierPath drops the simulator directory
// from the seeded workspace — the exact scenario behind the late "preflight
// failed: external-systems.<name>.simulator.path: ... does not exist" error
// `config preflight` is meant to catch up-front. external-systems is
// operator-owned (init no longer scaffolds it, plan 20260606-1356), so the
// test hand-adds a simulator-backed entry after seeding the config.
func TestRunConfigPreflight_MissingTierPath(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	repoDir := filepath.Join(workspace, "page-turner")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("seed .git: %v", err)
	}
	for _, p := range []string{
		// Verbatim system path (no sut-namespace segment).
		"system/monolith/java",
		"system-test/java",
		"external-systems/stubs",
		// external-systems/simulators intentionally absent.
	} {
		if err := os.MkdirAll(filepath.Join(repoDir, p), 0o755); err != nil {
			t.Fatalf("seed dir %s: %v", p, err)
		}
	}
	yamlPath := filepath.Join(repoDir, projectconfig.Path)
	if _, err := configinit.Run(monolithMonorepoFlags(), yamlPath, false); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	// init omits external-systems (operator-owns); hand-add a simulator-backed
	// entry so preflight has an external tier to check. Reuse the system repo
	// slug so it resolves to the same seeded repo dir.
	cfg, err := projectconfig.LoadFromPath(yamlPath)
	if err != nil {
		t.Fatalf("load seeded config: %v", err)
	}
	cfg.ExternalSystems = projectconfig.ExternalSystems{
		"warehouse": {
			RealKind:  projectconfig.RealKindSimulator,
			Stub:      projectconfig.ExternalSpec{Path: "external-systems/stubs", Repo: cfg.System.Repo},
			Simulator: projectconfig.ExternalSpec{Path: "external-systems/simulators", Repo: cfg.System.Repo},
		},
	}
	if err := projectconfig.WriteToPath(yamlPath, cfg); err != nil {
		t.Fatalf("write config with external-systems: %v", err)
	}
	_, err = runConfigPreflight(yamlPath, offlinePreflightOpts(workspace, repoDir))
	if err == nil {
		t.Fatal("want error for missing simulator path, got nil")
	}
	if !strings.Contains(err.Error(), "external-systems.warehouse.simulator.path") {
		t.Errorf("error should name the missing field, got: %v", err)
	}
	if !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("error should report missing dir, got: %v", err)
	}
}

// TestDefaultPreflightOptions_SonarTokenMissing covers the behavior: when
// cfg declares a SonarCloud org but $SONAR_TOKEN is unset, the helper no
// longer hard-fails. It returns cleanly with the Sonar remote checks left
// unwired (no token to run them with) and reports the missing token via
// opts.MissingEnvVars, so it folds into preflight.Run's aggregated block
// alongside any other missing credential — one restart fixes them all.
func TestDefaultPreflightOptions_SonarTokenMissing(t *testing.T) {
	orig := missingRequiredEnvVars
	t.Cleanup(func() { missingRequiredEnvVars = orig })
	missingRequiredEnvVars = func() ([]string, error) { return []string{"SONAR_TOKEN"}, nil }
	t.Setenv("SONAR_TOKEN", "")
	cfg := &projectconfig.Config{
		Sonar: projectconfig.Sonar{Organization: "acme"},
	}
	opts, err := defaultPreflightOptions(cfg, "", "")
	if err != nil {
		t.Fatalf("want no error when SONAR_TOKEN missing (now reported via MissingEnvVars), got: %v", err)
	}
	if opts.SonarOrgExists != nil || opts.SonarProjectExists != nil {
		t.Error("Sonar remote checks should be left unwired when SONAR_TOKEN is missing")
	}
	if opts.MissingEnvVars == nil {
		t.Fatal("MissingEnvVars should always be wired")
	}
	missing, err := opts.MissingEnvVars()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(missing, "SONAR_TOKEN") {
		t.Errorf("MissingEnvVars should report SONAR_TOKEN, got: %v", missing)
	}
}

// TestDefaultPreflightOptions_NoSonarConfig covers the offline-friendly
// path: when cfg has no sonar.organization, $SONAR_TOKEN is not required
// and the helper returns an Options with SonarOrgExists / SonarProjectExists
// left nil (preflight skips that class).
func TestDefaultPreflightOptions_NoSonarConfig(t *testing.T) {
	t.Setenv("SONAR_TOKEN", "")
	cfg := &projectconfig.Config{}
	opts, err := defaultPreflightOptions(cfg, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.SonarOrgExists != nil {
		t.Error("SonarOrgExists should be nil when cfg has no sonar.organization")
	}
	if opts.SonarProjectExists != nil {
		t.Error("SonarProjectExists should be nil when cfg has no sonar.organization")
	}
	if opts.RepoExists == nil {
		t.Error("RepoExists should always be wired (GitHub check is unconditional)")
	}
	if opts.BoardURLOK == nil {
		t.Error("BoardURLOK should always be wired")
	}
	if opts.Engine == nil {
		t.Error("Engine should always be wired so the scope + suite sweeps run on every surface (implement and config preflight)")
	}
}

// TestDefaultPreflightOptions_SonarTokenPresent covers the happy path:
// $SONAR_TOKEN set + sonar.organization declared → both Sonar checkers
// wired up.
func TestDefaultPreflightOptions_SonarTokenPresent(t *testing.T) {
	t.Setenv("SONAR_TOKEN", "fake-token")
	cfg := &projectconfig.Config{
		Sonar: projectconfig.Sonar{Organization: "acme"},
	}
	opts, err := defaultPreflightOptions(cfg, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if opts.SonarOrgExists == nil {
		t.Error("SonarOrgExists should be wired when token + org are set")
	}
	if opts.SonarProjectExists == nil {
		t.Error("SonarProjectExists should be wired when token + org are set")
	}
}

// TestResolveConfigInitTarget_Precedence covers --config > --dir > cwd.
func TestResolveConfigInitTarget_Precedence(t *testing.T) {
	t.Parallel()
	t.Run("flag wins over dir", func(t *testing.T) {
		t.Parallel()
		got, err := configinit.ResolveTarget("./explicit.yaml", "./somedir")
		if err != nil {
			t.Fatalf("configinit.ResolveTarget: %v", err)
		}
		if got != "./explicit.yaml" {
			t.Errorf("got %q, want ./explicit.yaml (flag wins)", got)
		}
	})
	t.Run("dir falls back to canonical filename", func(t *testing.T) {
		t.Parallel()
		got, err := configinit.ResolveTarget("", "/tmp/somedir")
		if err != nil {
			t.Fatalf("configinit.ResolveTarget: %v", err)
		}
		want := filepath.Join("/tmp/somedir", projectconfig.Path)
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// ---------------------------------------------------------------------------
// runConfigMigrate
// ---------------------------------------------------------------------------

// TestRunConfigMigrate_AddsGitHubProvider — a pre-provider config with a
// github URL is rewritten with provider: github prepended inside the
// project block. The original URL and surrounding fields are preserved
// so an operator's hand edits don't get lost.
func TestRunConfigMigrate_AddsGitHubProvider(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := "project:\n  url: https://github.com/orgs/acme/projects/1\nrepo-strategy: mono-repo\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	changed, err := runConfigMigrate(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !changed {
		t.Fatal("migrate: want changed=true on first run, got false")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !strings.Contains(string(got), "provider: github") {
		t.Errorf("migrated file missing provider: github; got:\n%s", got)
	}
	if !strings.Contains(string(got), "url: https://github.com/orgs/acme/projects/1") {
		t.Errorf("migrated file lost project.url; got:\n%s", got)
	}
	if !strings.Contains(string(got), "repo-strategy: mono-repo") {
		t.Errorf("migrated file lost repo-strategy; got:\n%s", got)
	}
}

// TestRunConfigMigrate_AddsMarkdownProviderForNonGitHubURL — a config
// whose project.url is a directory path (or any non-github URL) gets
// provider: markdown so the markdown adapter takes over.
func TestRunConfigMigrate_AddsMarkdownProviderForNonGitHubURL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := "project:\n  url: ./board\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "provider: markdown") {
		t.Errorf("migrated file missing provider: markdown; got:\n%s", got)
	}
}

// kindSystemPrefix is prepended to the seed body of the migrate tests that
// are scoped to ONE back-fill (repos:, db-migration-path, provider), so the
// kind: back-fill does not add noise to what they assert. The seeds carry no
// schema-version (v0), so migrate still runs the v0→v1 step and stamps the
// version; each test asserts on its own field.
const kindSystemPrefix = "kind: system\n"

// TestRunConfigMigrate_IsIdempotent — running migrate a second time on
// an already-migrated file is a no-op (changed=false, file untouched).
func TestRunConfigMigrate_IsIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := kindSystemPrefix + "project:\n  provider: github\n  url: https://github.com/orgs/acme/projects/1\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if changed, err := runConfigMigrate(path); err != nil || !changed {
		t.Fatalf("first migrate: want changed=true on an unversioned file, got changed=%v err=%v", changed, err)
	}
	before, _ := os.ReadFile(path)
	changed, err := runConfigMigrate(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if changed {
		t.Error("migrate: want changed=false on already-migrated file, got true")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Errorf("file mutated despite no-op migrate;\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestRunConfigMigrate_RoundTripsThroughLoad — what migrate writes must
// pass projectconfig.Load. Catches schema drift between the migrated
// shape and what Validate accepts.
func TestRunConfigMigrate_RoundTripsThroughLoad(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := "project:\n  url: https://github.com/orgs/acme/projects/1\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if cfg.Project.Provider != projectconfig.ProviderGitHub {
		t.Errorf("loaded provider: got %q, want %q", cfg.Project.Provider, projectconfig.ProviderGitHub)
	}
}

// ---------------------------------------------------------------------------
// runConfigMigrate — repos: back-fill (Phase 3 item 13)
// ---------------------------------------------------------------------------

// multiRepoMonolithBody is a pre-repos:-field config of the canonical
// multi-repo monolith shape: the system code and the system-test code
// live in two separate repos. Used to seed migrate tests that exercise
// the repos: back-fill on a config without that field.
const multiRepoMonolithBody = `project:
  provider: github
  url: https://github.com/orgs/optivem/projects/20

repo-strategy: multi-repo

sonar:
  organization: optivem

system:
  architecture: monolith
  path: .
  repo: optivem/shop-system
  lang: java
  sonar-project: optivem_shop-system
  db-migration-path: system/db/migrations

system-test:
  path: system-test
  repo: optivem/shop-tests
  lang: java
  sonar-project: optivem_shop-system-test
  paths:
    system-driver-port: system-test/src/main/java/testkit/driver/port/shop-tests
    system-driver-adapter: system-test/src/main/java/testkit/driver/adapter/shop-tests
    external-system-driver-port: system-test/src/main/java/testkit/external/port/shop-tests
    external-system-driver-adapter: system-test/src/main/java/testkit/external/adapter/shop-tests
    at-test: system-test/src/test/java/shop-tests/latest/acceptance
    dsl-port: system-test/src/main/java/testkit/dsl/port/shop-tests
    dsl-core: system-test/src/main/java/testkit/dsl/core/shop-tests
    ct-test: system-test/src/test/java/shop-tests/latest/contract
    system-driver-adapter-shared: system-test/src/main/java/testkit/driver/adapter/shop-tests/shared
    common: system-test/src/main/java/testkit/common/shop-tests
    common-domain: system-test/src/main/java/testkit/domainvaluetypes/shop-tests
`

// multiRepoMultitierBody is a pre-repos:-field config of the canonical
// multi-repo multitier shape: three independent repos (backend,
// frontend, system-test). Mirrors the sample in projectconfig tests
// minus the repos: field.
const multiRepoMultitierBody = `project:
  provider: github
  url: https://github.com/orgs/optivem/projects/20

repo-strategy: multi-repo

sonar:
  organization: optivem

system:
  architecture: multitier
  backend:
    path: .
    repo: optivem/shop-backend
    lang: java
    sonar-project: optivem_shop-backend
  frontend:
    path: .
    repo: optivem/shop-frontend
    lang: typescript
    sonar-project: optivem_shop-frontend
  db-migration-path: system/db/migrations

system-test:
  path: system-test
  repo: optivem/shop-tests
  lang: java
  sonar-project: optivem_shop-system-test
  paths:
    system-driver-port: system-test/src/main/java/testkit/driver/port/shop-tests
    system-driver-adapter: system-test/src/main/java/testkit/driver/adapter/shop-tests
    external-system-driver-port: system-test/src/main/java/testkit/external/port/shop-tests
    external-system-driver-adapter: system-test/src/main/java/testkit/external/adapter/shop-tests
    at-test: system-test/src/test/java/shop-tests/latest/acceptance
    dsl-port: system-test/src/main/java/testkit/dsl/port/shop-tests
    dsl-core: system-test/src/main/java/testkit/dsl/core/shop-tests
    ct-test: system-test/src/test/java/shop-tests/latest/contract
    system-driver-adapter-shared: system-test/src/main/java/testkit/driver/adapter/shop-tests/shared
    common: system-test/src/main/java/testkit/common/shop-tests
    common-domain: system-test/src/main/java/testkit/domainvaluetypes/shop-tests
`

// monoRepoMonolithBody is the canonical mono-repo monolith config —
// repos: should NOT be back-filled because the single-repo cascade row
// already covers it.
const monoRepoMonolithBody = `project:
  provider: github
  url: https://github.com/orgs/optivem/projects/20

repo-strategy: mono-repo

sonar:
  organization: optivem

system:
  architecture: monolith
  path: system/monolith/java
  repo: optivem/shop
  lang: java
  sonar-project: optivem_shop-system
  db-migration-path: system/db/migrations

system-test:
  path: system-test/java
  repo: optivem/shop
  lang: java
  sonar-project: optivem_shop-system-test
`

// TestRunConfigMigrate_BackfillsReposForMultiRepoMonolith pins the
// monolith side of the new back-fill: two ../<name> entries, one per
// tier slug.
func TestRunConfigMigrate_BackfillsReposForMultiRepoMonolith(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	if err := os.WriteFile(path, []byte(multiRepoMonolithBody), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	changed, err := runConfigMigrate(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !changed {
		t.Fatal("migrate: want changed=true (repos: should be back-filled)")
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	want := []string{"../shop-system", "../shop-tests"}
	got := make([]string, 0, len(cfg.LocalRepos))
	for _, r := range cfg.LocalRepos {
		got = append(got, r.Path)
	}
	if !equalSliceUnordered(got, want) {
		t.Errorf("repos paths: got %v, want %v (any order)", got, want)
	}
}

// TestRunConfigMigrate_BackfillsReposForMultiRepoMultitier pins the
// multitier side: backend + frontend + system-test → three entries.
func TestRunConfigMigrate_BackfillsReposForMultiRepoMultitier(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	if err := os.WriteFile(path, []byte(multiRepoMultitierBody), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"../shop-backend", "../shop-frontend", "../shop-tests"}
	got := make([]string, 0, len(cfg.LocalRepos))
	for _, r := range cfg.LocalRepos {
		got = append(got, r.Path)
	}
	if !equalSliceUnordered(got, want) {
		t.Errorf("repos paths: got %v, want %v (any order)", got, want)
	}
}

// TestRunConfigMigrate_SkipsReposForMonoRepo pins that mono-repo
// configs are left untouched on the repos: front — they already work
// via the single-repo cascade row (repos: stays absent after migrate).
//
// Body extends monoRepoMonolithBody with a fully-populated paths:
// block so the unrelated paths back-fill (Family B Item 3) doesn't
// pollute this test's signal — the assertion is repos-specific.
func TestRunConfigMigrate_SkipsReposForMonoRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	// Append the paths: block nested under system-test:. monoRepoMonolithBody
	// ends with the system-test: tier (no trailing repos: / paths:), so we
	// can extend it with indented entries directly.
	body := kindSystemPrefix + monoRepoMonolithBody + `  paths:
    system-driver-port: system-test/java/src/main/java/testkit/driver/port
    system-driver-adapter: system-test/java/src/main/java/testkit/driver/adapter
    external-system-driver-port: system-test/java/src/main/java/testkit/external/port
    external-system-driver-adapter: system-test/java/src/main/java/testkit/external/adapter
    at-test: system-test/java/src/test/java/latest/acceptance
    dsl-port: system-test/java/src/main/java/testkit/dsl/port
    dsl-core: system-test/java/src/main/java/testkit/dsl/core
    ct-test: system-test/java/src/test/java/latest/contract
    system-driver-adapter-shared: system-test/java/src/main/java/testkit/driver/adapter/shared
    common: system-test/java/src/main/java/testkit/common
    common-domain: system-test/java/src/main/java/testkit/domainvaluetypes
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if len(cfg.LocalRepos) != 0 {
		t.Errorf("repos: want absent on mono-repo config (not needed), got %+v", cfg.LocalRepos)
	}
}

// TestRunConfigMigrate_ReposIsIdempotent pins running migrate twice on
// a multi-repo config is a no-op the second time — the back-filled
// repos: list survives unchanged.
func TestRunConfigMigrate_ReposIsIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	if err := os.WriteFile(path, []byte(multiRepoMultitierBody), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	firstPass, _ := os.ReadFile(path)
	changed, err := runConfigMigrate(path)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if changed {
		t.Error("second migrate: want changed=false, got true")
	}
	secondPass, _ := os.ReadFile(path)
	if string(firstPass) != string(secondPass) {
		t.Errorf("file changed on second migrate:\nbefore:\n%s\nafter:\n%s", firstPass, secondPass)
	}
}

// TestRunConfigMigrate_BackfillsBothProviderAndRepos pins the combined
// migration: a config older than both schema bumps gets provider AND
// repos: in one run. Models the realistic upgrade path for a project
// that has been dormant since before the provider field was added.
func TestRunConfigMigrate_BackfillsBothProviderAndRepos(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	// Pre-provider, pre-repos body — only url is set on the project
	// block. Mirrors the shape of a really-old config.
	body := strings.Replace(multiRepoMultitierBody,
		"  provider: github\n", "", 1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if cfg.Project.Provider != projectconfig.ProviderGitHub {
		t.Errorf("provider: got %q, want github", cfg.Project.Provider)
	}
	if len(cfg.LocalRepos) != 3 {
		t.Errorf("repos: got %d entries, want 3 (backend + frontend + tests)", len(cfg.LocalRepos))
	}
}

// TestRunConfigMigrate_RespectsExistingRepos pins that an
// already-populated repos: list survives migration — operators may
// have hand-edited the paths to match an outlier on-disk layout, and
// migrate must not clobber that work.
func TestRunConfigMigrate_RespectsExistingRepos(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	// multiRepoMultitierBody now carries a paths: block of its own (post
	// Rule 22a — architecture set requires paths). Add only the custom
	// repos list here; the test is scoped to the repos: front.
	body := kindSystemPrefix + multiRepoMultitierBody + `
repos:
  - path: ./custom-backend
  - path: ./custom-frontend
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.LocalRepos) != 2 ||
		cfg.LocalRepos[0].Path != "./custom-backend" ||
		cfg.LocalRepos[1].Path != "./custom-frontend" {
		t.Errorf("hand-edited repos: clobbered, got %+v", cfg.LocalRepos)
	}
}

// ---------------------------------------------------------------------------
// runConfigMigrate — system.db-migration-path back-fill (one-shot)
// ---------------------------------------------------------------------------

// TestRunConfigMigrate_BackfillsDbMigrationPathWhenAbsent pins the
// back-fill for a scaffolded-shape project: no system.db-migration-path in
// the config, but the default system/db/migrations directory exists next to
// it, so the doctrinal default is inserted into the system: block.
// dbMigrationPathTestBody extends monoRepoMonolithBody with a fully-
// populated paths: block so the LoadFromPath call after migrate doesn't
// fail on the unrelated Rule 22a (paths: required). Tests append/replace
// the db-migration-path line on this body.
const dbMigrationPathTestBody = monoRepoMonolithBody + `  paths:
    system-driver-port: system-test/java/src/main/java/testkit/driver/port
    system-driver-adapter: system-test/java/src/main/java/testkit/driver/adapter
    external-system-driver-port: system-test/java/src/main/java/testkit/external/port
    external-system-driver-adapter: system-test/java/src/main/java/testkit/external/adapter
    at-test: system-test/java/src/test/java/latest/acceptance
    dsl-port: system-test/java/src/main/java/testkit/dsl/port
    dsl-core: system-test/java/src/main/java/testkit/dsl/core
    ct-test: system-test/java/src/test/java/latest/contract
    system-driver-adapter-shared: system-test/java/src/main/java/testkit/driver/adapter/shared
    common: system-test/java/src/main/java/testkit/common
    common-domain: system-test/java/src/main/java/testkit/domainvaluetypes
`

func TestRunConfigMigrate_BackfillsDbMigrationPathWhenAbsent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	// Strip the db-migration-path line that the modern sample body carries
	// so we exercise the pre-this-plan shape.
	body := strings.Replace(dbMigrationPathTestBody,
		"  db-migration-path: system/db/migrations\n", "", 1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "system", "db", "migrations"), 0o755); err != nil {
		t.Fatalf("seed migrations dir: %v", err)
	}
	changed, err := runConfigMigrate(path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !changed {
		t.Fatal("migrate: want changed=true (db-migration-path should be back-filled)")
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if cfg.System.DbMigrationPath != projectconfig.DefaultDbMigrationPath {
		t.Errorf("db-migration-path: got %q, want %q",
			cfg.System.DbMigrationPath, projectconfig.DefaultDbMigrationPath)
	}
}

// TestRunConfigMigrate_DbMigrationPathNotBackfilledWithoutMigrationsDir pins
// that the optional field stays absent for a project with no migration set:
// migrate never writes a path that does not exist on disk.
func TestRunConfigMigrate_DbMigrationPathNotBackfilledWithoutMigrationsDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := kindSystemPrefix + strings.Replace(dbMigrationPathTestBody,
		"  db-migration-path: system/db/migrations\n", "", 1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if cfg.System.DbMigrationPath != "" {
		t.Errorf("db-migration-path: got %q, want empty (no migrations dir on disk)", cfg.System.DbMigrationPath)
	}
}

// TestRunConfigMigrate_DbMigrationPathBackfillIsIdempotent pins the
// SSoT-join contract: once back-filled, subsequent migrate runs leave
// the field untouched — even if the operator has since edited the value
// away from the default.
func TestRunConfigMigrate_DbMigrationPathBackfillIsIdempotent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := kindSystemPrefix + strings.Replace(dbMigrationPathTestBody,
		"  db-migration-path: system/db/migrations\n",
		"  db-migration-path: legacy/sql/migrations\n", 1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if cfg.System.DbMigrationPath != "legacy/sql/migrations" {
		t.Errorf("db-migration-path: got %q, want %q (operator's override must survive migrate)",
			cfg.System.DbMigrationPath, "legacy/sql/migrations")
	}
}

// TestRunConfigMigrate_DbMigrationPathBackfillSkippedWhenArchitectureUnset
// pins the gating: partial configs (no architecture chosen yet) carry no
// system block worth back-filling.
func TestRunConfigMigrate_DbMigrationPathBackfillSkippedWhenArchitectureUnset(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	body := kindSystemPrefix + `project:
  provider: github
  url: https://github.com/orgs/optivem/projects/20
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cfg, err := projectconfig.LoadFromPath(path)
	if err != nil {
		t.Fatalf("load after migrate: %v", err)
	}
	if cfg.System.DbMigrationPath != "" {
		t.Errorf("db-migration-path: got %q, want absent on a partial config (no architecture)", cfg.System.DbMigrationPath)
	}
}

// ---------------------------------------------------------------------------
// runConfigMigrate — paths: is operator-owned (no back-fill)
// ---------------------------------------------------------------------------

// TestRunConfigMigrate_DoesNotBackfillPaths pins the "no defaults" doctrine:
// a config that's missing canonical Family B keys is left untouched by
// migrate. The gap surfaces at the next `gh optivem` invocation through
// projectconfig.Validate Rule 22a; the operator fills paths: by hand.
func TestRunConfigMigrate_DoesNotBackfillPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, projectconfig.Path)
	if err := os.WriteFile(path, []byte(monoRepoMonolithBody), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before, _ := os.ReadFile(path)
	if _, err := runConfigMigrate(path); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	after, _ := os.ReadFile(path)
	if strings.Contains(string(after), "paths:") {
		t.Errorf("migrate should not synthesise a paths: block; got:\n%s", after)
	}
	if !strings.Contains(string(before), "paths:") && strings.Contains(string(after), "paths:") {
		t.Errorf("migrate grew a paths: block where there was none:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// equalSliceUnordered compares two []string for set equality (order
// independent). Migrate's repos[] insertion order is structural — it
// follows the tier traversal — but tests pin only the membership so
// future tier reorderings don't break them.
func equalSliceUnordered(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		seen[s]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

func TestSuiteConfigsPreflight_MissingSuiteConfig(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	repoDir := filepath.Join(workspace, "page-turner")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("seed .git: %v", err)
	}
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Repo = "acme/page-turner"
	cfg.SystemTest.Config = "tests.yaml"
	cfg.SystemTest.Suites = map[string]string{projectconfig.SuiteLatest: "tests.yaml", projectconfig.SuiteLegacy: "tests.legacy.yaml"}
	if err := os.WriteFile(filepath.Join(repoDir, "tests.yaml"), []byte("suites: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := preflight.Options{Workspace: workspace, Cwd: repoDir}

	err := suiteConfigsPreflight(cfg, opts)
	if err == nil || !strings.Contains(err.Error(), "missing tests.legacy.yaml (named by system-test.suites.legacy)") {
		t.Fatalf("want the missing legacy config named, got: %v", err)
	}
	if strings.Contains(err.Error(), "named by system-test.suites.latest") {
		t.Errorf("the existing latest config must not be reported, got: %v", err)
	}

	if err := os.WriteFile(filepath.Join(repoDir, "tests.legacy.yaml"), []byte("suites: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := suiteConfigsPreflight(cfg, opts); err != nil {
		t.Fatalf("want no failure once every suite config exists, got: %v", err)
	}
}

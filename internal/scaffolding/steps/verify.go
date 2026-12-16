package steps

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/optivem/gh-optivem/internal/build/compiler"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/build/sonar"
	"github.com/optivem/gh-optivem/internal/build/stacklock"
	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
	"github.com/optivem/gh-optivem/internal/userstate"
	"gopkg.in/yaml.v3"
)

const (
	systemTestDir_name = "system-test"
	dockerDir_name     = "docker"

	msgStagePassed = "%s passed!"
	msgStageFailed = "%s failed!"

	commitStageWorkflowFile = "commit-stage.yml"

	// watchIntervalSecs is how often `gh run watch` polls a run for these
	// stages. At the previous 300s the poll granularity dominated the wait:
	// two runs of ~1 minute of real job time cost 10m20s of Phase 9 wall
	// clock. 60s matches what the commit-stage and cleanup watches already
	// used and reclaims that latency. Safe against rate limiting: each watch
	// is preceded by CheckRateLimit(), and one `gh run watch` per minute per
	// stage is negligible against the 5000/hour core budget.
	watchIntervalSecs = 60
)

// VerifyCompileSystem compiles the system tier(s) locally to catch broken
// imports, type errors, and case-sensitive path mismatches before pushing.
func VerifyCompileSystem(cfg *config.Config) {
	log.Info("Compiling system...")
	if cfg.Arch == "monolith" {
		compileComponent("system source", cfg.Lang, systemDir(cfg))
	} else {
		compileComponent("backend", cfg.BackendLang, backendDir(cfg))
		compileComponent("frontend", cfg.FrontendLang, frontendDir(cfg))
	}
}

// VerifyCompileTests compiles the system-test/ tier in cfg.TestLang.
func VerifyCompileTests(cfg *config.Config) {
	log.Info("Compiling tests...")
	compileComponent("system tests", cfg.TestLang, systemTestDir(cfg))
}

// compileComponent dispatches to the shared internal/compiler package so the
// init-time verify pass and the runtime `gh optivem compile` use the same
// per-language command tables.
func compileComponent(label, lang, dir string) {
	if err := compiler.CompileIn(lang, dir); err != nil {
		log.Fatalf("Compilation failed for %s in %s: %v", label, dir, err)
	}
	log.Successf("Compiled %s (%s)", label, lang)
}

func systemDir(cfg *config.Config) string {
	if cfg.RepoStrategy == "multirepo" {
		return filepath.Join(cfg.SystemRepoDir, "system")
	}
	return filepath.Join(cfg.RepoDir, "system")
}

func backendDir(cfg *config.Config) string {
	if cfg.RepoStrategy == "multirepo" {
		return filepath.Join(cfg.BackendRepoDir, "backend")
	}
	return filepath.Join(cfg.RepoDir, "backend")
}

func frontendDir(cfg *config.Config) string {
	if cfg.RepoStrategy == "multirepo" {
		return filepath.Join(cfg.FrontendRepoDir, "frontend")
	}
	return filepath.Join(cfg.RepoDir, "frontend")
}

func systemTestDir(cfg *config.Config) string {
	return filepath.Join(cfg.RepoDir, systemTestDir_name)
}

// VerifyScaffoldWorkflows lints the scaffolded workflows with actionlint.
// Catches broken `uses: ./.github/workflows/*.yml` references, invalid syntax,
// and other static issues that would otherwise only surface 10+ minutes into
// the verification pipeline at workflow-dispatch time (HTTP 422 "workflow was
// not found"). Runs after apply_template has rewritten filenames and content,
// before any push or workflow trigger.
func VerifyScaffoldWorkflows(cfg *config.Config) {
	log.Info("Linting scaffolded workflows with actionlint...")

	if _, err := exec.LookPath("actionlint"); err != nil {
		// CI must have actionlint (the gh-acceptance composite action installs
		// it). On dev machines it's optional — warn and skip rather than
		// blocking the whole scaffold flow.
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			log.Fatalf("actionlint not found on PATH but GITHUB_ACTIONS=true — install step missing from the runner")
		}
		// @v1, not a patch tag: this is a human install hint, so it should track
		// the major line and pick up patches. CI pins a commit instead — see the
		// Install actionlint steps in .github — because there the three install
		// sites must stay in lockstep.
		log.Warnf("actionlint not found on PATH — skipping workflow lint. Install: go install github.com/rhysd/actionlint/cmd/actionlint@v1")
		return
	}

	for _, repoDir := range scaffoldRepoDirs(cfg) {
		wfDir := filepath.Join(repoDir, ".github", "workflows")
		if _, err := os.Stat(wfDir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		out, err := shell.Run("actionlint -color", true, repoDir)
		if err != nil {
			log.Fatalf("actionlint failed in %s:\n%s", wfDir, out)
		}
		log.Successf("Linted scaffolded workflows in %s", repoDir)
	}
}

// scaffoldRepoDirs returns every scaffolded repo directory that has its own
// .github/workflows/. For monorepo strategies that's just RepoDir; for
// multirepo, additionally the per-component repos that received commit-stage
// and bump-patch-version workflows.
func scaffoldRepoDirs(cfg *config.Config) []string {
	dirs := []string{cfg.RepoDir}
	if cfg.RepoStrategy != "multirepo" {
		return dirs
	}
	if cfg.Arch == "monolith" {
		if cfg.SystemRepoDir != "" {
			dirs = append(dirs, cfg.SystemRepoDir)
		}
		return dirs
	}
	if cfg.BackendRepoDir != "" {
		dirs = append(dirs, cfg.BackendRepoDir)
	}
	if cfg.FrontendRepoDir != "" {
		dirs = append(dirs, cfg.FrontendRepoDir)
	}
	return dirs
}

// keycloakRealmMountPattern matches a compose bind mount into Keycloak's
// realm-import directory, capturing the host-side path so it can be resolved
// against the compose file that carries it.
var keycloakRealmMountPattern = regexp.MustCompile(`-\s*['"]?([^\s:'"]+):/opt/keycloak/data/import/`)

// composeIncludePattern matches an include: entry or an extends file: that
// names another compose file by a relative path, capturing the path so it can
// be resolved against the compose file that carries it. Shop's per-language
// compose files include docker/shared/compose.yml this way.
var composeIncludePattern = regexp.MustCompile(`(?m)^\s*(?:-\s*|file:\s*)['"]?(\.{1,2}/[^\s'"]*compose[^\s'"]*\.ya?ml)`)

// isScaffoldComposeFile reports whether a file name is a compose file the
// scaffold carries: docker-compose*.yml, or shop's shared compose.yml.
func isScaffoldComposeFile(name string) bool {
	return strings.HasPrefix(name, "docker-compose") && filepath.Ext(name) == ".yml" || name == sharedComposeFile
}

// VerifyKeycloakRealmMounts checks that every Keycloak realm bind mount, and
// every compose include, in the scaffolded compose files (the per-stack
// docker-compose files and docker/shared/compose.yml) resolves to a file that exists in the
// generated repo.
//
// This is a drift guard on keycloakRealmPathReplacements and the
// docker/keycloak copy in copySystemTests. Shop's mount is a relative path that
// only resolves inside shop; if shop moves it, the rewrite matches nothing and
// the scaffold ships a compose file whose Keycloak container exits 1 on a
// missing realm -- surfaced only as a red Smoke job after a CI round-trip.
// Runs before commit+push so the drift fails at scaffold time instead.
func VerifyKeycloakRealmMounts(cfg *config.Config) {
	log.Info("Verifying Keycloak realm mounts...")
	for _, repoDir := range scaffoldRepoDirs(cfg) {
		if repoDir == "" {
			continue
		}
		violations, err := findKeycloakRealmMountViolations(repoDir)
		if err != nil {
			log.Fatalf("cannot verify Keycloak realm mounts in %s: %v", repoDir, err)
		}
		if len(violations) == 0 {
			continue
		}
		for _, v := range violations {
			log.Errorf("Keycloak realm mount or compose include %q in %s resolves to %s, which does not exist", v.Literal, v.File, v.Resolved)
		}
		log.Errorf("  expected: %s", filepath.Join(repoDir, dockerDir_name, "keycloak", "shop-realm.json"))
		log.Fatalf("Scaffolded Keycloak realm mount does not resolve to a file in the repo -- " +
			"shop likely moved the realm file or its mount line, so keycloakRealmPathReplacements " +
			"/ copySystemTests (internal/scaffolding/steps/apply_template.go) no longer match.")
	}
	log.Success("Keycloak realm mounts resolve to existing files")
}

// keycloakMountViolation is one realm bind mount whose host path is missing.
type keycloakMountViolation struct {
	File     string // compose file carrying the mount
	Literal  string // host path as written
	Resolved string // where it actually points
}

// findKeycloakRealmMountViolations is VerifyKeycloakRealmMounts' pure core. A
// repo with no Keycloak mount passes.
func findKeycloakRealmMountViolations(repoDir string) ([]keycloakMountViolation, error) {
	var violations []keycloakMountViolation
	walkErr := filepath.WalkDir(repoDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if !isScaffoldComposeFile(d.Name()) {
			return nil
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return fmt.Errorf("cannot read %s: %w", p, readErr)
		}
		for _, m := range composeIncludePattern.FindAllStringSubmatch(string(data), -1) {
			got, absErr := filepath.Abs(filepath.Join(filepath.Dir(p), filepath.FromSlash(m[1])))
			if absErr != nil {
				return fmt.Errorf("cannot resolve %q from %s: %w", m[1], p, absErr)
			}
			if info, statErr := os.Stat(got); statErr == nil && !info.IsDir() {
				continue
			}
			violations = append(violations, keycloakMountViolation{File: p, Literal: m[1], Resolved: got})
		}
		for _, m := range keycloakRealmMountPattern.FindAllStringSubmatch(string(data), -1) {
			got, absErr := filepath.Abs(filepath.Join(filepath.Dir(p), filepath.FromSlash(m[1])))
			if absErr != nil {
				return fmt.Errorf("cannot resolve %q from %s: %w", m[1], p, absErr)
			}
			if info, statErr := os.Stat(got); statErr == nil && !info.IsDir() {
				continue
			}
			violations = append(violations, keycloakMountViolation{File: p, Literal: m[1], Resolved: got})
		}
		return nil
	})
	return violations, walkErr
}

// tsMigrationsDirPattern matches the TypeScript migrations-helper literal
// `path.resolve(__dirname, '<rel>/db/migrations')`, capturing <rel> so the
// target can be resolved against the file that carries it. Both quote styles
// are accepted because Prettier config, not gh-optivem, decides which one the
// scaffolded source ends up with.
var tsMigrationsDirPattern = regexp.MustCompile(`path\.resolve\(__dirname,\s*['"]([^'"]*?/db/migrations)['"]\)`)

// VerifyMigrationsPaths checks that every TypeScript MIGRATIONS_DIR literal in
// the scaffolded repos resolves to that repo's own db/migrations directory —
// the one copyDbMigrations lands at the repo root.
//
// This is a drift guard on tsMigrationsPathReplacements. That rewrite is a
// literal string replacement against shop's source, so a shop refactor that
// moves the helper (changing its `../` depth) makes the rule match nothing and
// silently ship a repo whose narrow-integration tests scandir a path outside
// the checkout. That is exactly how shop's move of the multitier helper into
// test/support/migrations.ts broke the multitier/monorepo/typescript smoke:
// ENOENT on <parent-of-repo>/db/migrations, four scaffold steps and one CI
// round-trip away from the actual cause.
//
// Runs before commit+push so the drift surfaces as a scaffold-time error
// naming the file and the resolved path, not as a red commit stage in a repo
// the user already owns. No-op on Java / .NET, which reach migrations through
// Flyway's filesystem: locations (see flywayPathReplacements) instead.
func VerifyMigrationsPaths(cfg *config.Config) {
	log.Info("Verifying TypeScript migrations paths...")
	for _, repoDir := range scaffoldRepoDirs(cfg) {
		if repoDir == "" {
			continue
		}
		checkMigrationsPaths(repoDir)
	}
	log.Success("TypeScript migrations paths resolve to db/migrations")
}

// migrationsPathViolation is one TypeScript MIGRATIONS_DIR literal that does
// not resolve to the scaffolded repo's db/migrations directory.
type migrationsPathViolation struct {
	File     string // path to the .ts file carrying the literal
	Literal  string // the literal as written, e.g. ../../../../db/migrations
	Resolved string // where it actually points
}

// checkMigrationsPaths walks one scaffolded repo's .ts sources and fails hard
// on any literal that does not resolve to <repoDir>/db/migrations. A repo with
// no such literal passes: only the TypeScript flavors carry one.
func checkMigrationsPaths(repoDir string) {
	violations, want, err := findMigrationsPathViolations(repoDir)
	if err != nil {
		log.Fatalf("cannot verify migrations paths in %s: %v", repoDir, err)
	}
	if len(violations) == 0 {
		return
	}
	for _, v := range violations {
		log.Errorf("MIGRATIONS_DIR %q in %s points at %s", v.Literal, v.File, v.Resolved)
	}
	log.Errorf("  expected: %s", want)
	log.Fatalf("Scaffolded migrations path does not resolve to the repo's db/migrations -- " +
		"shop likely moved the TypeScript migrations helper, so tsMigrationsPathReplacements " +
		"(internal/scaffolding/steps/apply_template.go) no longer matches its literal.")
}

// findMigrationsPathViolations is checkMigrationsPaths' pure core: it returns
// every offending literal plus the directory they were all expected to resolve
// to, and reports I/O problems as an error instead of exiting, so the guard is
// testable without a subprocess.
func findMigrationsPathViolations(repoDir string) ([]migrationsPathViolation, string, error) {
	want, err := filepath.Abs(filepath.Join(repoDir, "db", "migrations"))
	if err != nil {
		return nil, "", fmt.Errorf("cannot resolve db/migrations under %s: %w", repoDir, err)
	}

	var violations []migrationsPathViolation
	walkErr := filepath.WalkDir(repoDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if filepath.Ext(p) != ".ts" {
			return nil
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return fmt.Errorf("cannot read %s: %w", p, readErr)
		}
		for _, m := range tsMigrationsDirPattern.FindAllStringSubmatch(string(data), -1) {
			got, absErr := filepath.Abs(filepath.Join(filepath.Dir(p), filepath.FromSlash(m[1])))
			if absErr != nil {
				return fmt.Errorf("cannot resolve %q from %s: %w", m[1], p, absErr)
			}
			if got == want {
				continue
			}
			violations = append(violations, migrationsPathViolation{File: p, Literal: m[1], Resolved: got})
		}
		return nil
	})
	if walkErr != nil {
		return nil, want, walkErr
	}
	return violations, want, nil
}

// VerifyPushPathsFilter checks that every commit-stage workflow in each
// scaffolded repo has an on.push.paths filter that matches at least one
// file the upcoming commit will include in that repo. Runs before push so a
// misconfigured filter surfaces as a precise scaffold-time error rather than
// a silent GitHub trigger drop (which at runtime would be misread as a flake).
func VerifyPushPathsFilter(cfg *config.Config) {
	log.Info("Verifying commit-stage push path filters...")
	for _, repoDir := range scaffoldRepoDirs(cfg) {
		wfDir := filepath.Join(repoDir, ".github", "workflows")
		if _, err := os.Stat(wfDir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		entries, err := os.ReadDir(wfDir)
		if err != nil {
			log.Fatalf("cannot read workflow dir %s: %v", wfDir, err)
		}
		for _, e := range entries {
			if !isCommitStageWorkflow(e.Name()) {
				continue
			}
			checkPushPathsFilter(filepath.Join(wfDir, e.Name()), repoDir)
		}
	}
}

func isCommitStageWorkflow(name string) bool {
	return name == commitStageWorkflowFile || strings.HasSuffix(name, "-commit-stage.yml")
}

type pushPathsFilter struct {
	On pushPathsFilterOn `yaml:"on"`
}

type pushPathsFilterOn struct {
	Push pushPathsFilterPush `yaml:"push"`
}

type pushPathsFilterPush struct {
	Paths []string `yaml:"paths"`
}

func checkPushPathsFilter(wfPath, repoDir string) {
	data, err := os.ReadFile(wfPath)
	if err != nil {
		log.Fatalf("cannot read workflow %s: %v", wfPath, err)
	}
	var wf pushPathsFilter
	if err := yaml.Unmarshal(data, &wf); err != nil {
		log.Fatalf("cannot parse workflow %s: %v", wfPath, err)
	}
	patterns := wf.On.Push.Paths
	if len(patterns) == 0 {
		return
	}
	var positive []string
	for _, p := range patterns {
		if !strings.HasPrefix(p, "!") {
			positive = append(positive, p)
		}
	}
	if len(positive) == 0 {
		return
	}

	// Enumerate the file set the upcoming commit will contain: tracked
	// (--cached) plus new untracked-but-not-ignored (--others
	// --exclude-standard). This step runs in phaseApplyTemplate, before
	// CommitAndPush stages anything, so plain `git ls-files` (index only)
	// would see none of the freshly scaffolded files and every filter would
	// falsely "match no file".
	out, runErr := shell.Run("git ls-files --cached --others --exclude-standard", true, repoDir)
	if runErr != nil {
		log.Fatalf("git ls-files failed in %s: %v", repoDir, runErr)
	}
	for _, rawLine := range strings.Split(out, "\n") {
		f := filepath.ToSlash(strings.TrimSpace(rawLine))
		if f == "" {
			continue
		}
		for _, p := range positive {
			if matchGlobPath(p, f) {
				log.Successf("Push path filter OK: %s", filepath.Base(wfPath))
				return
			}
		}
	}
	log.Fatalf(
		"commit-stage workflow %s has an on.push.paths filter matching no committable file in %s.\nPatterns: %v\nRun `git ls-files --cached --others --exclude-standard` in %s to inspect the file set the commit will include.",
		filepath.Base(wfPath), repoDir, positive, repoDir)
}

// matchGlobPath reports whether the GitHub Actions glob pattern p matches
// filePath. Supports ** (zero or more path segments) as well as the standard
// ?, *, and [...] wildcards from path.Match.
func matchGlobPath(p, filePath string) bool {
	p = filepath.ToSlash(p)
	filePath = filepath.ToSlash(filePath)
	if !strings.Contains(p, "**") {
		matched, _ := path.Match(p, filePath)
		return matched
	}
	return matchDoublestar(strings.Split(p, "/"), strings.Split(filePath, "/"))
}

// matchDoublestar implements ** glob matching by recursively aligning **
// against zero or more path segments.
func matchDoublestar(pat, fil []string) bool {
	for len(pat) > 0 && len(fil) > 0 {
		if pat[0] == "**" {
			return matchAnySuffix(pat[1:], fil)
		}
		if m, _ := path.Match(pat[0], fil[0]); !m {
			return false
		}
		pat, fil = pat[1:], fil[1:]
	}
	for len(pat) > 0 && pat[0] == "**" {
		pat = pat[1:]
	}
	return len(pat) == 0 && len(fil) == 0
}

// matchAnySuffix reports whether pat matches fil with zero or more leading
// segments of fil consumed (the expansion of a ** segment).
func matchAnySuffix(pat, fil []string) bool {
	for i := 0; i <= len(fil); i++ {
		if matchDoublestar(pat, fil[i:]) {
			return true
		}
	}
	return false
}

// VerifyCommitStage waits for commit stage workflow to pass.
func VerifyCommitStage(cfg *config.Config, gh *shell.GitHub) {
	log.Info("Verifying commit stage workflow...")

	time.Sleep(5 * time.Second)

	if cfg.Arch == "monolith" {
		if cfg.RepoStrategy == "monorepo" {
			verifyNamedWorkflow(gh, "Commit stage", commitStageWorkflowFile, watchIntervalSecs)
		} else {
			ghSystem := gh.ForRepo(cfg.SystemFullRepo)
			verifyNamedWorkflow(ghSystem, "Commit stage", commitStageWorkflowFile, watchIntervalSecs)
		}
	} else if cfg.RepoStrategy == "monorepo" {
		verifyNamedWorkflow(gh, "Backend commit stage", "backend-commit-stage.yml", watchIntervalSecs)
		verifyNamedWorkflow(gh, "Frontend commit stage", "frontend-commit-stage.yml", watchIntervalSecs)
	} else {
		ghBackend := gh.ForRepo(cfg.BackendFullRepo)
		ghFrontend := gh.ForRepo(cfg.FrontendFullRepo)
		verifyNamedWorkflow(ghBackend, "Backend commit stage", "backend-commit-stage.yml", watchIntervalSecs)
		verifyNamedWorkflow(ghFrontend, "Frontend commit stage", "frontend-commit-stage.yml", watchIntervalSecs)
	}
}

// VerifyAcceptanceStages triggers the latest and legacy Docker Compose
// acceptance gates and watches both runs in parallel. Legacy runs only when
// --include-legacy is set. The cloud acceptance stage (acceptance-stage.yml) is not
// run: it needs GCP set up. Downstream stages (QA, prod) resolve the latest RC
// internally when dispatched with an empty version, so no RC lookup is needed
// here.
func VerifyAcceptanceStages(cfg *config.Config, gh *shell.GitHub) {
	gh = scopeToThisRun(gh)
	includeLegacy := cfg.IncludeLegacy

	if includeLegacy {
		log.Info("Triggering acceptance stage (latest + legacy in parallel)...")
	} else {
		log.Info("Triggering acceptance stage (latest)...")
	}

	triggerAcceptanceStages(gh, includeLegacy)

	// Give GitHub a moment to register both runs before we start watching,
	// otherwise the `gh run list` lookup can return an older run.
	time.Sleep(5 * time.Second)

	var wg sync.WaitGroup
	var latestErr, legacyErr error

	wg.Add(1)
	go func() {
		defer wg.Done()
		shell.CheckRateLimit()
		latestErr = gh.RunWatchWorkflow(acceptanceGateWf, nil, watchIntervalSecs)
	}()

	if includeLegacy {
		wg.Add(1)
		go func() {
			defer wg.Done()
			shell.CheckRateLimit()
			legacyErr = gh.RunWatchWorkflow(Names.DestLegacyAcceptWf, nil, watchIntervalSecs)
		}()
	}

	wg.Wait()

	reportAcceptanceResults(gh, includeLegacy, latestErr, legacyErr)
}

// acceptanceGateWf is the scaffolded Docker Compose acceptance gate (latest suites).
const acceptanceGateWf = stageAcceptanceDockerCompose + ".yml"

// triggerAcceptanceStages dispatches the latest (and optionally legacy)
// acceptance-stage workflows.
func triggerAcceptanceStages(gh *shell.GitHub, includeLegacy bool) {
	shell.CheckRateLimit()
	gh.WorkflowRun(acceptanceGateWf, nil)

	if includeLegacy {
		shell.CheckRateLimit()
		gh.WorkflowRun(Names.DestLegacyAcceptWf, nil)
	}
}

// reportAcceptanceResults reports both results before any fatal, so the user
// sees the legacy status even when latest failed first (or vice versa).
func reportAcceptanceResults(gh *shell.GitHub, includeLegacy bool, latestErr, legacyErr error) {
	reportParallelResult(latestErr, "Acceptance stage", gh.Repo)
	if includeLegacy {
		reportParallelResult(legacyErr, "Acceptance stage legacy", gh.Repo)
	}
	if latestErr != nil {
		handleWorkflowResult(latestErr, "Acceptance stage", gh.Repo)
	}
	if legacyErr != nil {
		handleWorkflowResult(legacyErr, "Acceptance stage legacy", gh.Repo)
	}
}

// reportParallelResult prints the status of one half of a parallel pair
// without fataling, so the other half's result can also be printed before
// the caller decides whether to fatal.
func reportParallelResult(err error, label, repo string) {
	if err == nil {
		log.Successf(msgStagePassed, label)
		return
	}
	log.Errorf("%s failed! See: https://github.com/%s/actions", label, repo)
}

// VerifyQA runs the QA stage followed by the QA signoff. Each workflow
// resolves the latest relevant RC internally when dispatched with an empty
// version.
func VerifyQA(cfg *config.Config, gh *shell.GitHub) {
	VerifyQAStage(cfg, gh)
	VerifyQASignoff(cfg, gh)
}

// VerifyQAStage triggers and verifies QA stage.
func VerifyQAStage(cfg *config.Config, gh *shell.GitHub) {
	log.Info("Triggering and verifying QA stage...")

	verifyWorkflow(gh, "QA stage", "qa-stage.yml", nil, watchIntervalSecs)
}

// VerifyQASignoff triggers and verifies QA signoff.
func VerifyQASignoff(cfg *config.Config, gh *shell.GitHub) {
	log.Info("Triggering and verifying QA signoff...")

	verifyWorkflow(gh, "QA signoff", "qa-signoff.yml", map[string]string{"result": "approved"}, watchIntervalSecs)
}

// VerifyProdStage triggers and verifies production stage.
func VerifyProdStage(cfg *config.Config, gh *shell.GitHub) {
	log.Info("Triggering and verifying production stage...")

	verifyWorkflow(gh, "Production stage", "prod-stage.yml", nil, watchIntervalSecs)
}

// VerifyCleanup triggers cleanup.yml in dry-run mode in every repo where it
// was scaffolded. cleanup.yml is otherwise only fired by its nightly schedule,
// so a syntax error or stale action reference would silently slip past init
// and surface the next night when the student isn't looking. Dry-run prevents
// it from touching the freshly published v1.0.0 release. In multirepo setups
// cleanup.yml is also copied to the sister repos (system / backend+frontend),
// so each is exercised in turn — apply_template.go writes the same template
// content to all of them but each repo has its own actions enablement and
// permissions, so we still verify each.
func VerifyCleanup(cfg *config.Config, gh *shell.GitHub) {
	log.Info("Triggering and verifying cleanup workflow (dry-run)...")

	verifyCleanupIn(gh, "Cleanup")

	if cfg.RepoStrategy != "multirepo" {
		return
	}
	if cfg.Arch == "monolith" {
		verifyCleanupIn(gh.ForRepo(cfg.SystemFullRepo), "Cleanup (system repo)")
	} else {
		verifyCleanupIn(gh.ForRepo(cfg.BackendFullRepo), "Cleanup (backend repo)")
		verifyCleanupIn(gh.ForRepo(cfg.FrontendFullRepo), "Cleanup (frontend repo)")
	}
}

func verifyCleanupIn(gh *shell.GitHub, label string) {
	verifyWorkflow(gh, label, "cleanup.yml", map[string]string{"dry-run": "true"}, watchIntervalSecs)
}

// verifyNamedWorkflow watches a commit-stage workflow whose run is fired by the
// scaffold's initial push. It uses RunWatchPushWorkflow so a dropped first-push
// trigger (GitHub startup_failure flake) is recovered via workflow_dispatch
// rather than failing the whole scaffold.
func verifyNamedWorkflow(gh *shell.GitHub, label, workflowFile string, intervalSecs int) {
	if skipUnchangedPushStage(gh.Repo, label) {
		return
	}
	gh = scopeToThisRun(gh)
	shell.CheckRateLimit()
	err := gh.RunWatchPushWorkflow(workflowFile, intervalSecs)
	handleWorkflowResult(err, label, gh.Repo)
}

// verifyWorkflow dispatches a workflow and watches its run. fields is handed to
// the watcher as well as the dispatch: a startup_failure recovery re-dispatches
// with those same inputs, and dropping them would re-fire cleanup.yml without
// its `dry-run=true`.
func verifyWorkflow(gh *shell.GitHub, label, triggerWorkflow string, fields map[string]string, intervalSecs int) {
	gh = scopeToThisRun(gh)
	shell.CheckRateLimit()
	if triggerWorkflow != "" {
		gh.WorkflowRun(triggerWorkflow, fields)
		time.Sleep(5 * time.Second)
	}

	shell.CheckRateLimit()
	err := gh.RunWatchWorkflow(triggerWorkflow, fields, intervalSecs)
	handleWorkflowResult(err, label, gh.Repo)
}

func handleWorkflowResult(err error, label, repo string) {
	if err == nil {
		log.Successf(msgStagePassed, label)
		return
	}
	var rle *shell.RateLimitExceeded
	if errors.As(err, &rle) {
		log.Errorf("%s failed due to GitHub API rate limiting (the workflow itself may have succeeded)!", label)
		log.Fatalf("Rate limit exceeded while watching %s workflow. The workflow run may still be passing — check manually: https://github.com/%s/actions", label, repo)
	}
	log.Errorf(msgStageFailed, label)
	log.Errorf("Underlying error from gh run watch: %v", err)
	log.Fatalf("%s workflow failed. Check: https://github.com/%s/actions", label, repo)
}

// dockerDir locates systems.yaml + compose files (always cfg.RepoDir/docker,
// even in multirepo). Counterpart to systemTestDir.
func dockerDir(cfg *config.Config) string {
	return filepath.Join(cfg.RepoDir, dockerDir_name)
}

func loadSys(cfg *config.Config) *runner.SystemConfig {
	sys, err := runner.LoadSystem(filepath.Join(dockerDir(cfg), "systems.yaml"))
	if err != nil {
		log.Fatalf("load systems.yaml: %v", err)
	}
	return sys
}

func loadTests(cfg *config.Config, testsFile string) *runner.TestsConfig {
	tests, err := runner.LoadTests(filepath.Join(systemTestDir(cfg), testsFile))
	if err != nil {
		log.Fatalf("load %s: %v", testsFile, err)
	}
	return tests
}

// verifyStackLock is the per-stack lock the verify lifecycle holds between
// "Start system" and "Stop system" (the same lock `gh optivem system start`,
// `system-test run` and `gh optivem test` take), so a verify run cannot collide
// with another command driving the same compose project.
var verifyStackLock func()

// verifyStackLockDir is where the stack locks live (the same dir
// `gh optivem system start` uses). A var so tests can point it at a temp dir.
var verifyStackLockDir = func() (string, error) {
	dir, err := userstate.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "stacks"), nil
}

// ensureVerifyStackLock takes the stack lock unless this run already holds it.
// A stack held by another live command is waited for (--wait behaviour); a
// stale lock is replaced with a notice. The lock is held from Start system to
// Stop/Clean system, so a failing step must not strand it: runInit releases it
// through ReleaseVerifyStackLock on every exit path (deferred, and as an exit
// hook for os.Exit paths).
func ensureVerifyStackLock(cfg *config.Config) error {
	if verifyStackLock != nil {
		return nil
	}
	dir, err := verifyStackLockDir()
	if err != nil {
		return fmt.Errorf("locate stack lock dir: %w", err)
	}
	sys, dd := loadSys(cfg), dockerDir(cfg)
	var keys []string
	for _, s := range sys.Systems {
		keys = append(keys, runner.ComposeProjectName(s, dd))
	}
	release, err := stacklock.AcquireForCommand(dir, keys, "gh optivem init (verify)", true)
	if err != nil {
		return err
	}
	verifyStackLock = release
	return nil
}

func releaseVerifyStackLock() {
	if verifyStackLock != nil {
		verifyStackLock()
		verifyStackLock = nil
	}
}

// ReleaseVerifyStackLock releases the verify stack lock if this run holds it.
// Safe to call repeatedly; callers use it as a defer and an exit hook so a
// failed verify never leaves the stack locked.
func ReleaseVerifyStackLock() { releaseVerifyStackLock() }

// VerifyBuildSystem builds the docker images declared in systems.yaml.
// In multirepo mode it first symlinks the component repos into the root repo
// so that compose build contexts resolve.
func VerifyBuildSystem(cfg *config.Config) {
	log.Info("Building system...")
	setupMultirepoSymlinks(cfg)
	if err := runner.Build(loadSys(cfg), dockerDir(cfg), runner.BuildOptions{}); err != nil {
		log.Fatalf("Build system failed: %v", err)
	}
	log.Success("System built")
}

// VerifySetupTests runs the setupCommands from tests.yaml (npm ci,
// npx playwright install chromium, ...). Mirrors `gh optivem system-test setup`.
func VerifySetupTests(cfg *config.Config) {
	log.Info("Setting up tests...")
	if err := runner.RunSetup(loadTests(cfg, "tests.yaml"), systemTestDir(cfg)); err != nil {
		log.Fatalf("Setup tests failed: %v", err)
	}
	log.Success("Tests set up")
}

// VerifyStartSystem brings up the docker stacks declared in systems.yaml and
// waits for each to pass its health probe. Mirrors `gh optivem system start
// --restart`: the verify/init flow always runs immediately after a fresh
// image build, so any containers still running from a previous scaffold of
// the same system must be recreated to pick up the new images.
func VerifyStartSystem(cfg *config.Config) {
	log.Info("Starting system...")
	if err := ensureVerifyStackLock(cfg); err != nil {
		log.Fatalf("Start system failed: %v", err)
	}
	if err := runner.Up(loadSys(cfg), dockerDir(cfg), runner.SystemOptions{Restart: true}); err != nil {
		log.Fatalf("Start system failed: %v", err)
	}
	log.Success("System started")
}

// VerifyRunTests runs the suites declared in testsFile against the already-
// running system. Used twice in the pipeline: once with "tests.yaml" (latest)
// and once with "tests.legacy.yaml" (legacy, when --include-legacy is set).
func VerifyRunTests(cfg *config.Config, testsFile string) {
	label := "Run tests (" + strings.TrimSuffix(testsFile, ".yaml") + ")"
	log.Infof("%s...", label)
	if err := ensureVerifyStackLock(cfg); err != nil {
		log.Errorf(msgLabelErr, label, err)
		log.Fatalf(msgStageFailed, label)
	}
	sys := loadSys(cfg)
	tests := loadTests(cfg, testsFile)
	if err := runner.RequireLocalPlaywright(tests, systemTestDir(cfg)); err != nil {
		log.Errorf(msgLabelErr, label, err)
		log.Fatalf(msgStageFailed, label)
	}
	if err := runner.RunTests(sys, tests, dockerDir(cfg), systemTestDir(cfg), runner.TestOptions{}); err != nil {
		log.Errorf(msgLabelErr, label, err)
		log.Fatalf(msgStageFailed, label)
	}
	log.Successf(msgStagePassed, label)
}

// VerifyStopSystem tears down the docker stacks. Mirrors `gh optivem system stop`.
func VerifyStopSystem(cfg *config.Config) {
	log.Info("Stopping system...")
	if err := ensureVerifyStackLock(cfg); err != nil {
		log.Fatalf("Stop system failed: %v", err)
	}
	defer releaseVerifyStackLock()
	if err := runner.Down(loadSys(cfg), dockerDir(cfg)); err != nil {
		log.Fatalf("Stop system failed: %v", err)
	}
	log.Success("System stopped")
}

// VerifyCleanSystem removes the locally-built images + volumes from the stacks.
// Mirrors `gh optivem system clean`.
func VerifyCleanSystem(cfg *config.Config) {
	log.Info("Cleaning system...")
	if err := ensureVerifyStackLock(cfg); err != nil {
		log.Fatalf("Clean system failed: %v", err)
	}
	defer releaseVerifyStackLock()
	if err := runner.Clean(loadSys(cfg), dockerDir(cfg)); err != nil {
		log.Fatalf("Clean system failed: %v", err)
	}
	log.Success("System cleaned")
}

// setupMultirepoSymlinks creates symlinks inside the root repo so that Docker Compose
// build contexts (e.g. ../backend, ../frontend, ../system) resolve to the component
// repos cloned in separate directories.
func setupMultirepoSymlinks(cfg *config.Config) {
	if cfg.RepoStrategy != "multirepo" {
		return
	}

	var links [][2]string // {linkPath, target}
	if cfg.Arch == "multitier" {
		links = [][2]string{
			{filepath.Join(cfg.RepoDir, "backend"), filepath.Join(cfg.BackendRepoDir, "backend")},
			{filepath.Join(cfg.RepoDir, "frontend"), filepath.Join(cfg.FrontendRepoDir, "frontend")},
		}
	} else {
		links = [][2]string{
			{filepath.Join(cfg.RepoDir, "system"), filepath.Join(cfg.SystemRepoDir, "system")},
		}
	}

	for _, link := range links {
		linkPath, target := link[0], link[1]
		if _, err := os.Stat(linkPath); err == nil {
			continue // already exists (e.g. monorepo layout)
		}
		if err := createDirLink(linkPath, target); err != nil {
			log.Fatalf("Cannot link %s -> %s: %v\nPass --no-local-tests to skip local verification.",
				linkPath, target, err)
		}
	}
}

// createDirLink links linkPath to the target directory. It tries a real
// symlink first (works on Linux/macOS, and on Windows when SeCreateSymbolicLinkPrivilege
// is held — i.e. admin or Developer Mode). On Windows, when the symlink is
// rejected for privilege reasons, falls back to a directory junction
// (mklink /J), which is the standard NTFS reparse point used by pnpm/Yarn/WSL
// for the same problem. Junctions don't require any privilege and are resolved
// transparently by Docker, Go, and modern Windows tooling.
func createDirLink(linkPath, target string) error {
	err := os.Symlink(target, linkPath)
	if err == nil {
		log.Successf("Symlinked %s -> %s", linkPath, target)
		return nil
	}
	if runtime.GOOS != "windows" || !isWindowsPrivilegeError(err) {
		return err
	}
	if jerr := mklinkJ(linkPath, target); jerr != nil {
		return fmt.Errorf("symlink failed for privilege reasons (Developer Mode off?); junction fallback also failed: %w", jerr)
	}
	log.Successf("Junctioned %s -> %s (symlink privilege not held; junction fallback)", linkPath, target)
	return nil
}

// mklinkJ creates a Windows directory junction at link pointing to target,
// using the cmd builtin "mklink /J". Junctions are NTFS reparse points that
// require no special privilege (unlike symlinks). Same-volume only.
func mklinkJ(link, target string) error {
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("mklink /J: %v: %s", err, out)
	}
	return nil
}

// isWindowsPrivilegeError reports whether err is ERROR_PRIVILEGE_NOT_HELD (1314),
// the Windows error returned by os.Symlink when the user lacks
// SeCreateSymbolicLinkPrivilege (not admin, Developer Mode off).
func isWindowsPrivilegeError(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == 1314
}

// VerifyLocalSonar runs `gh optivem sonar`'s analysis (in process, the
// internal/build/sonar package) against each scaffolded component, pushing
// analysis to the SonarCloud project created earlier in the same run. The
// language, project key, organization and extra scanner settings come from
// the project config pc; the token is cfg.SonarToken (else $SONAR_TOKEN).
// The scaffold needs no run-sonar.sh. Skipped entirely when --no-local-sonar
// is set (the gate lives in main.go). A SonarCloud step retries transient
// faults; when every attempt ends on an HTTP 5xx (an outage) the component
// is skipped with a warning; any other failure is fatal. See runSonarScan.
func VerifyLocalSonar(cfg *config.Config, pc *projectconfig.Config) {
	log.Info("Running local SonarCloud scans...")

	token := cfg.SonarToken
	if token == "" {
		token = os.Getenv("SONAR_TOKEN")
	}
	org := pc.Sonar.Organization
	tier := func(t projectconfig.TierSpec, role string) sonar.Project {
		return sonar.Project{Path: t.Path, Lang: t.Lang, Key: t.SonarProject, Organization: org, Role: role, Properties: t.SonarProperties}
	}
	if cfg.Arch == "monolith" {
		s := pc.System
		sonarComponent("system source", systemDir(cfg), token, sonar.Project{Path: s.Path, Lang: s.Lang, Key: s.SonarProject, Organization: org, Role: sonar.RoleSystem, Properties: s.SonarProperties})
	} else {
		sonarComponent("backend", backendDir(cfg), token, tier(pc.System.Backend, sonar.RoleSystem))
		sonarComponent("frontend", frontendDir(cfg), token, tier(pc.System.Frontend, sonar.RoleSystem))
	}
	sonarComponent("system tests", systemTestDir(cfg), token, tier(pc.SystemTest, sonar.RoleSystemTest))
}

// sonarExec and sonarSleep are the seams for the scanner subprocess and the
// retry backoff; tests substitute them.
var (
	sonarExec  sonar.Exec = sonar.ExecStep
	sonarSleep            = time.Sleep
)

// runSonarScan runs p's SonarCloud analysis in dir, the same steps, retries
// and outage handling as `gh optivem sonar`, with the scanner output to out.
func runSonarScan(p sonar.Project, dir, token string, out io.Writer) (sonar.Result, error) {
	switch {
	case p.Key == "":
		return sonar.Result{}, fmt.Errorf("no sonar-project key in the project config")
	case p.Organization == "":
		return sonar.Result{}, fmt.Errorf("no sonar.organization in the project config")
	case token == "":
		return sonar.Result{}, fmt.Errorf("SONAR_TOKEN is not set")
	}
	return sonar.Scan(p, dir, token, sonar.Runner{Exec: sonarExec, Sleep: sonarSleep, Out: out})
}

func sonarComponent(label, dir, token string, p sonar.Project) {
	var out bytes.Buffer
	res, err := runSonarScan(p, dir, token, &out)
	if err != nil {
		log.Fatalf("SonarCloud scan failed for %s in %s: %v\n%s", label, dir, err, out.String())
	}
	if res.Skipped {
		log.Warnf("SonarCloud scan skipped for %s: %s", label, res.Warning)
		return
	}
	log.Successf("SonarCloud scanned %s", label)
}

// EnsureVerifyStackLock takes the verify stack lock (a no-op when this run
// already holds it). It is what Start system does first; exported so the
// init step executor's failure path can be tested.
func EnsureVerifyStackLock(cfg *config.Config) error { return ensureVerifyStackLock(cfg) }

const msgLabelErr = "%s: %v"

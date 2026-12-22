package steps

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/scaffolding/files"
	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
	"github.com/optivem/gh-optivem/internal/spec"
)

const (
	// Substring fragments still consumed by the content-replacement helpers
	// (monolithContentReplacements, multitierContentReplacements, etc.).
	// Filename and folder-path templates live in Names; see names.go.
	suffixAcceptanceStage         = "-acceptance-stage"
	suffixQAStage                 = "-qa-stage"
	suffixQASignoff               = "-qa-signoff"
	suffixProdStage               = "-prod-stage"
	suffixCommitStage             = "-commit-stage"
	prefixMonolith                = "monolith-"
	prefixMultitier               = "multitier-"
	prefixMultitierBackend        = "multitier-backend-"
	prefixMultitierFrontend       = "multitier-frontend-"
	prefixMonolithSystem          = "monolith-system-"
	envPrefixYAML                 = "environment: "
	wdPrefixYAML                  = "working-directory: "
	dirSystemTest                 = "system-test"
	dirDocker                     = "docker"
	dirSimulators                 = "simulators"
	dirStubs                      = "stubs"
	dirErpImages                  = "erp-images"
	templateSystemPrefix          = "../../../system/"
	templateExternalSystemsPrefix = "../../../external-systems"
	systemMonolithDir             = "system/monolith/"
	systemMultitierDir            = "system/multitier/"
	systemMultitierBackend        = systemMultitierDir + "backend-"

	// Config-filename prefix and per-language sonar-key suffixes.
	prefixGhOptivem       = "gh-optivem-"
	suffixTestsJava       = "-tests-java"
	suffixTestsDotnet     = "-tests-dotnet"
	suffixTestsTypeScript = "-tests-typescript"
	suffixSystemTest      = "-system-test"

	// Flattened workflow/stage names (templates rename "<prefix>-name" → "name").
	stageAcceptance = "acceptance-stage"
	// Docker Compose acceptance gate (latest suites); the legacy gate is
	// Names.*LegacyAcceptWf.
	stageAcceptanceDockerCompose = "acceptance-stage-docker-compose"
	stageQA                      = "qa-stage"
	stageProd                    = "prod-stage"
	stageQASignoff               = "qa-signoff"

	wfBumpPatchVersion     = "bump-patch-version"
	suffixBumpPatchVersion = "-bump-patch-version"
	suffixVersionFile      = "/VERSION"

	infoCopyingExternals    = "Copying external simulators..."
	infoCopyingDbMigrations = "Copying Flyway db migrations..."
	infoCopyingContracts    = "Copying Pact contracts..."
	infoCopyingSystemTests  = "Copying system-tests..."
	infoCopyingDocs         = "Copying docs..."
)

// erp-images/ holds the product photos both the simulator and the stub images
// COPY at build time (their docker context is external-systems/), so it must
// travel with them.
var externalDirs = []string{dirSimulators, dirStubs, dirErpImages}

// copyExternals copies the external-system directories (simulators/, stubs/, erp-images/)
// from the template to repo, preserving the template's external-systems/ parent. Source and
// destination both live at <root>/external-systems/<dir>; gh-optivem.yaml's
// external-systems.{stubs,simulators}.path values match this layout.
func copyExternals(templateDir, repoDir string) {
	for _, dir := range externalDirs {
		src := filepath.Join(templateDir, "external-systems", dir)
		if _, err := os.Stat(src); err == nil {
			copyDir(src, filepath.Join(repoDir, "external-systems", dir))
		}
	}
}

// copyDbMigrations copies the template's system/db/migrations/ to <dst>/db/migrations/.
// Called for every scaffolded repo that contains either a docker-compose
// referencing the db-migrate Flyway sidecar or Java backend code that runs
// Flyway+Testcontainers in its commit stage. The os.Stat guard keeps the
// scaffolder compatible with pre-meta-v1.0.89 template refs (system/db/migrations
// did not exist then; the copy is just skipped).
func copyDbMigrations(templateDir, dst string) {
	src := filepath.Join(templateDir, "system", "db", "migrations")
	if _, err := os.Stat(src); err == nil {
		copyDir(src, filepath.Join(dst, "db", "migrations"))
	}
}

// copyContracts copies the template's contracts/ to <dst>/contracts/ so the flattened
// frontend (consumer) and backend (provider) modules both resolve ../contracts
// (see contractsPathReplacements). Broker-less pact sharing: the file is
// committed into each repo that runs a Pact tier. The os.Stat guard keeps the
// scaffolder compatible with template refs predating the committed pact. Multitier
// only — monolith carries no consumer/provider split.
func copyContracts(templateDir, dst string) {
	src := filepath.Join(templateDir, "contracts")
	if _, err := os.Stat(src); err == nil {
		copyDir(src, filepath.Join(dst, "contracts"))
	}
}

// copyIssueTemplates copies the template's .github/ISSUE_TEMPLATE/ into the scaffolded
// repo. Issue forms have no templated content (no language / arch / lang
// substitutions), so a plain directory copy is the whole job.
func copyIssueTemplates(templateDir, repoDir string) {
	src := filepath.Join(templateDir, ".github", "ISSUE_TEMPLATE")
	if _, err := os.Stat(src); err == nil {
		copyDir(src, filepath.Join(repoDir, ".github", "ISSUE_TEMPLATE"))
	}
}

// copySystemTests copies system-test/{testLang}/ -> system-test/ (tests +
// README only) and docker/{testLang}/{arch}/ -> docker/ (systems.yaml +
// compose files for the selected arch). composeVariant is "single" (monolith)
// or "multi" (multitier). systemLang identifies the per-system VERSION file
// to copy from the template (cfg.Lang for monolith, cfg.BackendLang for multitier);
// the file at the template's system/<arch>/<systemLang>/VERSION becomes repoDir/VERSION.
// noLegacy (the default, without --include-legacy) strips the legacy suites config and sources from the
// copied system-test tree (see removeLegacyTests).
func copySystemTests(templateDir, repoDir, testLang, composeVariant, systemLang string, noLegacy bool) string {
	arch := "monolith"
	if composeVariant != "single" {
		arch = "multitier"
	}
	vars := map[string]string{"testLang": testLang, "arch": arch}

	testDst := filepath.Join(repoDir, Names.TargetSystemTestDir)
	copyDir(filepath.Join(templateDir, Expand(Names.TemplateSystemTestDir, vars)), testDst)
	if noLegacy {
		removeLegacyTests(testDst, testLang)
	}

	dockerDst := filepath.Join(repoDir, Names.TargetDockerDir)
	copyDir(filepath.Join(templateDir, Expand(Names.TemplateDockerDir, vars)), dockerDst)

	// Shared Keycloak realm import: lives beside the per-lang/arch dirs in the template
	// (docker/keycloak/), so the dir copy above does not carry it. Land it at
	// docker/keycloak/ so keycloakRealmPathReplacements' ./keycloak mount resolves.
	// The os.Stat guard skips template refs that predate Keycloak; VerifyKeycloakRealmMounts
	// still fails hard if a compose file references a realm that was not copied.
	if src := filepath.Join(templateDir, Names.TemplateKeycloakDir); dirExists(src) {
		copyDir(src, filepath.Join(dockerDst, "keycloak"))
	}

	copySharedCompose(templateDir, dockerDst)

	templates.CopyVersion(templateDir, repoDir, arch, systemLang)

	// The spec-coverage gate's use-case markdown lands at the repo root; its
	// settings go into gh-optivem.yaml's spec: section (WriteOptivemYAML), where
	// `gh optivem spec check` and `spec generate` read them.
	copySpec(templateDir, repoDir)

	// Regenerate ChannelType from the declared channel set (the SSoT), replacing
	// the verbatim copy. DefaultChannels() is the scaffold-authoritative set —
	// the same source BuildOptivemYAML writes into gh-optivem.yaml's channels:.
	templates.WriteChannelType(testDst, testLang, projectconfig.DefaultChannels())
	return testDst
}

// templateSharedComposeInclude is how the template's per-language compose files reach the
// shared compose file (docker/<lang>/<arch>/ -> docker/shared/); the scaffold
// flattens them to docker/, so it is ./shared/compose.yml there.
const (
	templateSharedComposeInclude = "../../shared/compose.yml"
	scaffoldSharedComposeRef     = "./shared/compose.yml"
	sharedComposeDir             = "shared"
	sharedComposeFile            = "compose.yml"
)

// sharedComposeReplacements rewrites the paths in the template's docker/shared/compose.yml
// that leave docker/shared/ for the scaffold layout: the template reaches the Flyway
// migrations via ../../system/db/migrations, the scaffold keeps them at the repo
// root (db/migrations). The Keycloak realm (../keycloak/) and the external-systems
// mounts (../../external-systems/) resolve the same in both layouts.
func sharedComposeReplacements() [][2]string {
	return [][2]string{{"../../system/db/migrations", "../../db/migrations"}}
}

// copySharedCompose carries the template's docker/shared/ (the services every stack
// includes: postgres, db-migrate, keycloak with its realm mount, wiremock) to
// dockerDst/shared/ and points the flattened compose files' include: at it. A
// template ref that predates the shared file has no docker/shared/ and is left alone.
func copySharedCompose(templateDir, dockerDst string) {
	src := filepath.Join(templateDir, "docker", sharedComposeDir)
	if !dirExists(src) {
		return
	}
	dst := filepath.Join(dockerDst, sharedComposeDir)
	copyDir(src, dst)
	for _, r := range sharedComposeReplacements() {
		files.ReplaceInFile(filepath.Join(dst, sharedComposeFile), r[0], r[1])
	}
	templates.FixupDockerComposeContent(dockerDst, [][2]string{{templateSharedComposeInclude, scaffoldSharedComposeRef}})
}

// specPathReplacements rewrites the template's per-language system-test paths in the
// spec: section (e.g. exclude globs) to the scaffold's flat system-test/
// layout. The template's configs may name system-test/java/ whatever the scaffold's
// test language is, so every language is rewritten, not just testLang.
func specPathReplacements() [][2]string {
	var out [][2]string
	for _, l := range scaffoldLangs {
		out = append(out, [2]string{dirSystemTest + "/" + l + "/", Names.TargetSystemTestDir + "/"})
	}
	return out
}

// templateSpecSection returns the spec: section of the template's gh-optivem configs (the
// first gh-optivem*.yaml at the template's root, sorted, that has one) with the template's
// system-test/<lang>/ paths flattened to the scaffold layout, or nil when no
// config has one and no spec file either (the defaults then apply). A template
// that still has spec.yaml (or spec-<lang>.yaml) and no spec: section has its
// spec files migrated on a temporary copy (migratedSpecSection), so its
// settings are never dropped. An unreadable or malformed config is fatal.
func templateSpecSection(templateDir string) *yaml.Node {
	if templateDir == "" {
		return nil
	}
	if sec, ok := configSpecSection(templateDir); ok {
		return sec
	}
	if old, _ := filepath.Glob(filepath.Join(templateDir, "spec*.yaml")); len(old) > 0 {
		return migratedSpecSection(templateDir, old)
	}
	return nil
}

// migratedSpecSection reads the spec settings of a template that still has
// spec files (oldSpec) and no spec: section: it copies the template's
// gh-optivem*.yaml and spec files to a temporary folder, runs the migrate-spec
// logic there (the template itself is never changed: it may be the user's own
// checkout) and returns the resulting spec: section, with a warning.
//
// TODO(optivem/greeter#178): remove this fallback (back to a fatal error) once
// the greeter release that gh-optivem pins has the spec: section; it exists so
// a gh-optivem release can ship before greeter migrates (optivem/gh-optivem#503).
func migratedSpecSection(templateDir string, oldSpec []string) *yaml.Node {
	tmp, err := os.MkdirTemp("", "gh-optivem-spec-migrate-")
	if err != nil {
		log.Fatalf("Make a folder to migrate the template's spec files: %v", err)
	}
	defer os.RemoveAll(tmp)
	configs, err := filepath.Glob(filepath.Join(templateDir, "gh-optivem*.yaml"))
	if err != nil {
		log.Fatalf("List the template's gh-optivem configs: %v", err)
	}
	for _, src := range append(configs, oldSpec...) {
		data, err := os.ReadFile(src)
		if err != nil {
			log.Fatalf("Read %s: %v", src, err)
		}
		if err := os.WriteFile(filepath.Join(tmp, filepath.Base(src)), data, 0o644); err != nil {
			log.Fatalf("Copy %s to migrate it: %v", src, err)
		}
	}
	if _, err := spec.MigrateDir(tmp); err != nil {
		log.Fatalf("The template at %s still has %s and no gh-optivem*.yaml with a spec: section, and migrating it failed: %v. Run `gh optivem migrate spec` in the template repo and scaffold from a ref that has the spec: section.", templateDir, filepath.Base(oldSpec[0]), err)
	}
	log.Warnf("The template at %s still has %s and no spec: section in its gh-optivem configs; its spec settings were migrated for this scaffold. Run `gh optivem migrate spec` in the template repo.", templateDir, filepath.Base(oldSpec[0]))
	sec, _ := configSpecSection(tmp)
	return sec
}

// configSpecSection returns the spec: section of the first gh-optivem*.yaml in
// dir (sorted) that has one, its system-test/<lang>/ paths flattened, and
// whether one was found. An unreadable or malformed config is fatal.
func configSpecSection(dir string) (*yaml.Node, bool) {
	files, err := filepath.Glob(filepath.Join(dir, "gh-optivem*.yaml"))
	if err != nil {
		log.Fatalf("List the template's gh-optivem configs: %v", err)
	}
	sort.Strings(files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			log.Fatalf("Read %s: %v", f, err)
		}
		var doc struct {
			Spec yaml.Node `yaml:"spec"`
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			log.Fatalf("Parse %s: %v", f, err)
		}
		if doc.Spec.Kind != yaml.MappingNode {
			continue
		}
		out, err := yaml.Marshal(&doc.Spec)
		if err != nil {
			log.Fatalf("Read the spec: section of %s: %v", f, err)
		}
		var flat yaml.Node
		if err := yaml.Unmarshal([]byte(flattenSpecPaths(string(out))), &flat); err != nil || len(flat.Content) != 1 {
			log.Fatalf("Flatten the spec: section of %s: %v", f, err)
		}
		if _, err := spec.ParseSection(flat.Content[0]); err != nil {
			log.Fatalf("%s: %v", f, err)
		}
		return flat.Content[0], true
	}
	return nil, false
}

// copySpec copies the use-case markdown of the spec-coverage gate from the
// specDir the template's spec: section names (the default folder when the template sets
// none) into repoDir, so a template move of that folder is followed rather than
// silently dropped. The settings themselves go into the scaffold's
// gh-optivem.yaml (WriteOptivemYAML). A template with no use cases in the default
// folder is skipped, but a specDir the template names and does not have is fatal: the
// gate would ship with no use cases. System-name placeholders are rewritten
// later by ReplaceSystemName, like every other scaffolded text file.
func copySpec(templateDir, repoDir string) {
	sec := templateSpecSection(templateDir)
	cfg, err := spec.ParseSection(sec)
	if err != nil {
		log.Fatalf("the template's spec: section: %v", err)
	}
	ucSrc := filepath.Join(templateDir, filepath.FromSlash(cfg.SpecDir))
	if !dirExists(ucSrc) {
		if sec != nil && cfg.SpecDir != spec.DefaultSpecDir {
			log.Fatalf("the template's spec: section names specDir %s, which is not in the template -- the scaffold would ship the spec gate without use cases", cfg.SpecDir)
		}
		return
	}
	copyDir(ucSrc, filepath.Join(repoDir, filepath.FromSlash(cfg.SpecDir)))
}

// flattenSpecPaths rewrites the template's system-test/<lang>/ paths (e.g. in
// exclude) to the flat system-test/ layout.
func flattenSpecPaths(content string) string {
	for _, r := range specPathReplacements() {
		content = strings.ReplaceAll(content, r[0], r[1])
	}
	return content
}

// legacyTestsConfigFile is the legacy suites config the template ships per test language.
const legacyTestsConfigFile = "tests.legacy.yaml"

// legacyTestPaths lists, per test language, the legacy artifacts the template ships
// under system-test/<testLang>/: the mod-numbered suites config plus the
// self-contained legacy source tree (latest tests never import from it).
var legacyTestPaths = map[string][]string{
	"java":       {legacyTestsConfigFile, filepath.Join("src", "test", "java", "com", "mycompany", "mygreeter", "systemtest", "legacy")},
	"dotnet":     {legacyTestsConfigFile, filepath.Join("SystemTests", "Legacy")},
	"typescript": {legacyTestsConfigFile, filepath.Join("tests", "legacy")},
}

// removeLegacyTests deletes the legacy suites config and legacy test sources
// from a copied system-test tree. Absent paths are tolerated (older template refs,
// or a layout that never carried them); any other removal error is fatal.
func removeLegacyTests(testDst, testLang string) {
	for _, rel := range legacyTestPaths[testLang] {
		if err := os.RemoveAll(filepath.Join(testDst, rel)); err != nil {
			log.Fatalf("Remove legacy test artifact %s: %v", rel, err)
		}
	}
}

// pipelineWorkflows builds the workflow source->dest map for the per-flavor
// pipeline-stage callers: the manual cloud acceptance stage, the Docker
// Compose acceptance gate (latest suites), QA, QA signoff and production. The
// legacy Docker Compose gate is added by addLegacyWorkflow; the shared
// reusable workflows they call by copySharedPipeline.
func pipelineWorkflows(srcTmpl string, baseVars map[string]string) map[string]string {
	out := map[string]string{}
	for _, stage := range []string{stageAcceptance, stageAcceptanceDockerCompose, stageQA, stageQASignoff, stageProd} {
		v := MergeVars(baseVars, map[string]string{"stage": stage})
		out[Expand(srcTmpl, v)] = Expand(Names.DestPipelineStageWf, v)
	}
	return out
}

func monolithPipelineWorkflows(vars map[string]string) map[string]string {
	return pipelineWorkflows(Names.MonolithPipelineStageWf, vars)
}

func multitierPipelineWorkflows(vars map[string]string) map[string]string {
	return pipelineWorkflows(Names.MultitierPipelineStageWf, vars)
}

// addLegacyWorkflow adds the legacy Docker Compose acceptance gate
// (acceptance-stage-docker-compose-legacy.yml). Without --include-legacy, the scaffold omits it from the
// scaffolded output entirely, and with it the legacy suite-set branch of
// _acceptance-stage-docker-compose.yml is simply never called. (The template's
// _prerelease-pipeline.yml, which dispatches the legacy gate there, is never
// scaffolded: copySharedPipeline copies only what the callers reference.)
func addLegacyWorkflow(wfMap map[string]string, srcTmpl string, vars map[string]string, cfg *config.Config) {
	if cfg.IncludeLegacy {
		wfMap[Expand(srcTmpl, vars)] = Names.DestLegacyAcceptWf
	}
}

// ApplyTemplate copies template files into the cloned repo(s).
func ApplyTemplate(cfg *config.Config) {
	log.Info("Applying template files...")
	useTemplateLangs(cfg)

	EnsureWorkflowDir(cfg.RepoDir)

	// The side check on each push to trunk (optivem/gh-optivem#292, #397): a
	// story's test-side push changes only the test side, its code-side push no
	// test-side file beyond its disable annotations; paths from gh-optivem.yaml.
	log.Info("Writing push side workflow...")
	if err := templates.WritePushSideWorkflow(cfg.RepoDir); err != nil {
		log.Warnf("could not write the push side workflow: %v", err)
	}

	// Copy architecture-independent workflows
	log.Info("Copying cleanup workflow...")
	templates.CopyWorkflows(map[string]string{
		Names.CleanupWf: Names.CleanupWf,
	}, cfg.TemplatePath, cfg.RepoDir)

	// Issue forms (.github/ISSUE_TEMPLATE/*.yml) — same files in every
	// scaffolded repo regardless of arch / lang.
	log.Info("Copying issue templates...")
	copyIssueTemplates(cfg.TemplatePath, cfg.RepoDir)

	switch cfg.Arch {
	case "monolith":
		if cfg.RepoStrategy == "monorepo" {
			applyMonolithMonorepo(cfg)
		} else {
			applyMonolithMultirepo(cfg)
		}
	case "microservices":
		// Microservices is backend-multiplicity (D7, YAML-authored): scaffold
		// one backend per declared service location plus the single frontend.
		// Same mono-repo/multi-repo split as the others, resolved per-service
		// inside the routine.
		applyMicroservices(cfg)
	default:
		if cfg.RepoStrategy == "monorepo" {
			applyMultitierMonorepo(cfg)
		} else {
			applyMultitierMultirepo(cfg)
		}
	}

	log.Success("Applied template files")
}

// ── Monolith Monorepo ──────────────────────────────────────────────────────

func applyMonolithMonorepo(cfg *config.Config) {
	lang := cfg.Lang
	testLang := cfg.TestLang
	templateDir := cfg.TemplatePath
	repoDir := cfg.RepoDir
	vars := VarsForCfg(cfg)

	// Workflows: rename to language-agnostic names
	log.Info("Copying pipeline and commit-stage workflows...")
	wfMap := monolithPipelineWorkflows(vars)
	wfMap[Expand(Names.MonolithCommitStageWf, vars)] = Names.DestCommitStageWf
	wfMap[Expand(Names.MonolithBumpPatchVersionWf, vars)] = Names.DestBumpPatchVersionWf
	addLegacyWorkflow(wfMap, Names.MonolithLegacyAcceptWf, vars, cfg)
	templates.CopyWorkflows(wfMap, templateDir, repoDir)
	scaffoldPipeline(templateDir, repoDir, projectPathRewrites("monolith", lang))

	// System code: system/monolith/{lang}/ -> system/
	log.Info("Copying system code...")
	copyDir(
		filepath.Join(templateDir, Expand(Names.TemplateSystemMonolithDir, vars)),
		filepath.Join(repoDir, Names.TargetSystemDir),
	)
	// Monolith scaffolds collapse to one root VERSION (via CopyVersion in
	// copySystemTests below); the per-flavor VERSION dragged in by the CopyDir
	// above has no corresponding entry in the scaffolded bump-patch-version.yml
	// and would sit stale forever, so drop it.
	os.Remove(filepath.Join(repoDir, Names.TargetSystemDir, "VERSION"))

	log.Info(infoCopyingExternals)
	copyExternals(templateDir, repoDir)

	log.Info(infoCopyingDbMigrations)
	copyDbMigrations(templateDir, repoDir)
	copyDbImage(templateDir, repoDir)

	log.Info(infoCopyingSystemTests)
	copySystemTests(templateDir, repoDir, testLang, "single", lang, !cfg.IncludeLegacy)

	// Fix workflow content: paths, image names, workflow names
	log.Info("Fixing up workflow and docker-compose content...")
	contentReplacements := monolithContentReplacements(lang, testLang)
	// Polyglot: bump-patch-version.yml (system-language-keyed) watches
	// "monolith-<lang>-v"; collapse it to "v" too.
	contentReplacements = append(contentReplacements, systemPrefixDropReplacements(uniq(prefixMonolith+testLang, prefixMonolith+lang)...)...)
	templates.FixupWorkflowContent(repoDir, contentReplacements)
	templates.FixupDockerComposeContent(repoDir, monolithDockerComposeReplacements(lang, testLang))

	// Fix SonarCloud key suffixes in build files (build.gradle, .csproj, etc.)
	log.Info("Fixing up SonarCloud keys...")
	templates.FixupAllTextFiles(repoDir, monolithSonarKeyReplacements(lang))
	templates.FixupAllTextFiles(repoDir, systemTestSonarKeyReplacements())

	// Flyway: rewrite Java application-test.yml from the template's deeper layout
	// (system/monolith/java → ../../db/migrations) to the flattened scaffold
	// layout (system → ../db/migrations). No-op on .NET / TS.
	templates.FixupAllTextFiles(repoDir, flywayPathReplacements())

	// TS: rewrite the integration spec's MIGRATIONS_DIR (4→3 up).
	templates.FixupSourceFiles(repoDir, tsMigrationsPathReplacements())

	scheduleLegacyGate(repoDir)

	log.Info(infoCopyingDocs)
	copyDocs(templateDir, repoDir, "monolith")
	log.Success("Applied template files (monolith monorepo)")
}

// ── Monolith Multirepo ─────────────────────────────────────────────────────

func applyMonolithMultirepo(cfg *config.Config) {
	lang := cfg.Lang
	testLang := cfg.TestLang
	templateDir := cfg.TemplatePath
	repoDir := cfg.RepoDir
	sysDir := cfg.SystemRepoDir
	vars := VarsForCfg(cfg)

	// Root repo: pipeline stage workflows + system-test
	log.Info("Copying root repo pipeline workflows...")
	rootWfMap := monolithPipelineWorkflows(vars)
	rootWfMap[Names.BumpPatchVersionMultirepoWf] = Names.DestBumpPatchVersionWf
	addLegacyWorkflow(rootWfMap, Names.MonolithLegacyAcceptWf, vars, cfg)
	templates.CopyWorkflows(rootWfMap, templateDir, repoDir)
	scaffoldPipeline(templateDir, repoDir, projectPathRewrites("monolith", lang))

	log.Info(infoCopyingExternals)
	copyExternals(templateDir, repoDir)

	// Flyway migrations land at root repo's db/migrations/ so the compose
	// volume mount (../db/migrations) resolves from docker/.
	log.Info(infoCopyingDbMigrations)
	copyDbMigrations(templateDir, repoDir)
	copyDbImage(templateDir, repoDir)

	log.Info(infoCopyingSystemTests)
	copySystemTests(templateDir, repoDir, testLang, "single", lang, !cfg.IncludeLegacy)

	// Fix root repo workflow content
	log.Info("Fixing up root repo workflow and docker-compose content...")
	contentReplacements := monolithContentReplacements(lang, testLang)
	// Polyglot: bump-patch-version.yml (system-language-keyed) watches
	// "monolith-<lang>-v"; collapse it to "v" too.
	contentReplacements = append(contentReplacements, systemPrefixDropReplacements(uniq(prefixMonolith+testLang, prefixMonolith+lang)...)...)
	templates.FixupWorkflowContent(repoDir, contentReplacements)
	templates.FixupDockerComposeContent(repoDir, monolithDockerComposeReplacements(lang, testLang))

	log.Info("Fixing up SonarCloud keys in root repo...")
	templates.FixupAllTextFiles(repoDir, monolithSonarKeyReplacements(lang))
	templates.FixupAllTextFiles(repoDir, systemTestSonarKeyReplacements())

	log.Info(infoCopyingDocs)
	copyDocs(templateDir, repoDir, "monolith")

	// Fix multirepo image URLs and tokens
	log.Info("Fixing up multirepo image URLs and tokens...")
	templates.FixupMonolithMultirepoImageURLs(repoDir, cfg.SystemRepo)
	templates.FixupMultirepoToken(repoDir)

	// Rewrite the bump-patch-version-multirepo dispatcher's __SIBLING_REPOS__
	// placeholder to the system repo's full name (single sibling).
	log.Info("Wiring bump-patch-version-multirepo dispatcher with sibling repo...")
	templates.FixupWorkflowContent(repoDir, [][2]string{
		{"__SIBLING_REPOS__", cfg.SystemFullRepo},
	})
	templates.FixupWorkflowContent(repoDir, multirepoSharedWorkflowRewrites(cfg.Owner, map[string]string{"system": cfg.SystemRepo}))
	scheduleLegacyGate(repoDir)

	log.Success("Applied root repo template (monolith multirepo)")

	// System repo: system code + commit stage + bump-patch-version (per-component)
	EnsureWorkflowDir(sysDir)

	log.Info("Copying system code to system repo...")
	systemSrc := filepath.Join(templateDir, Expand(Names.TemplateSystemMonolithDir, vars))
	copyDir(systemSrc, filepath.Join(sysDir, Names.TargetSystemDir))
	// Same stray-VERSION cleanup as applyMonolithMonorepo: the system repo
	// collapses to one root VERSION (CopyVersion below), so the per-flavor
	// VERSION dragged in by CopyDir has no reference and would go stale.
	os.Remove(filepath.Join(sysDir, Names.TargetSystemDir, "VERSION"))
	templates.CopyVersion(templateDir, sysDir, "monolith", lang)

	// Flyway migrations also land in the system repo so the Java
	// application-test.yml's filesystem:../db/migrations resolves from system/.
	log.Info(infoCopyingDbMigrations)
	copyDbMigrations(templateDir, sysDir)

	log.Info("Copying commit-stage and bump-patch-version workflows to system repo...")
	systemWfMap := map[string]string{
		Expand(Names.MonolithCommitStageWf, vars):      Names.DestCommitStageWf,
		Expand(Names.MonolithBumpPatchVersionWf, vars): Names.DestBumpPatchVersionWf,
		Names.CleanupWf: Names.CleanupWf,
	}
	templates.CopyWorkflows(systemWfMap, templateDir, sysDir)
	scaffoldPipeline(templateDir, sysDir, projectPathRewrites("monolith", lang))

	log.Info("Fixing up system repo workflow content and SonarCloud keys...")
	// Prefix-drop first: bump-patch-version.yml's git-tag signal
	// "monolith-<lang>-v" must become "v", the tag prod-stage publishes.
	sysContentReplacements := append(systemPrefixDropReplacements(Expand(Names.MonolithFlavorPrefix, vars)),
		[][2]string{
			{ExpandRef(Names.MonolithCommitStageWf, vars), "commit-stage"},
			{ExpandRef(Names.MonolithBumpPatchVersionWf, vars), wfBumpPatchVersion},
			{Expand(Names.MonolithFlavorPrefix, vars) + suffixProdStage, stageProd},
			// Same precedence rule as monolithContentReplacements: VERSION-specific
			// rule before the broader system/monolith/<lang> -> system rule.
			{Expand(Names.TemplateVersionFile, vars), "VERSION"},
			{Expand(Names.TemplateSystemMonolithDir, vars), Names.TargetSystemDir},
			{Expand(Names.MonolithImageRef, vars), Names.TargetSystemDir},
		}...)
	// Flatten the commit-stage GH_OPTIVEM_CONFIG name (system-language-keyed) to
	// the canonical gh-optivem.yaml; WriteOptivemYAML writes that pair into the
	// split system repo. Without this the system repo's commit-stage references a
	// per-flavor config name that does not exist there.
	sysContentReplacements = append(sysContentReplacements, optivemConfigRewrites("monolith", testLang)...)
	templates.FixupWorkflowContent(sysDir, sysContentReplacements)
	templates.FixupAllTextFiles(sysDir, monolithSonarKeyReplacements(lang))
	templates.FixupAllTextFiles(sysDir, systemTestSonarKeyReplacements())
	templates.FixupAllTextFiles(sysDir, flywayPathReplacements())
	// TS: rewrite the integration spec's MIGRATIONS_DIR (4→3 up).
	templates.FixupSourceFiles(sysDir, tsMigrationsPathReplacements())
	log.Success("Applied system repo template (monolith multirepo)")
}

// ── Multitier Monorepo ─────────────────────────────────────────────────────

func applyMultitierMonorepo(cfg *config.Config) {
	backendLang := cfg.BackendLang
	// "react" is the template-side framework directory token (frontend-react/,
	// multitier-frontend-react-*.yml). cfg.FrontendLang is the user-facing
	// source language ("typescript") and is not used for template-path lookups.
	frontendLang := "react"
	testLang := cfg.TestLang
	templateDir := cfg.TemplatePath
	repoDir := cfg.RepoDir
	vars := VarsForCfg(cfg)

	// Workflows: rename to language-agnostic names
	log.Info("Copying pipeline and commit-stage workflows...")
	wfMap := multitierPipelineWorkflows(vars)
	wfMap[Expand(Names.MultitierBackendCommitStageWf, vars)] = Names.DestBackendCommitStageWf
	wfMap[Expand(Names.MultitierFrontendCommitStageWf, vars)] = Names.DestFrontendCommitStageWf
	wfMap[Expand(Names.MultitierBumpPatchVersionWf, vars)] = Names.DestBumpPatchVersionWf
	addLegacyWorkflow(wfMap, Names.MultitierLegacyAcceptWf, vars, cfg)
	templates.CopyWorkflows(wfMap, templateDir, repoDir)
	scaffoldPipeline(templateDir, repoDir, projectPathRewrites("multitier", backendLang))
	ensureStageDomains(repoDir)

	// Backend code: system/multitier/backend-{lang}/ -> backend/
	log.Info("Copying backend code...")
	backendSrc := filepath.Join(templateDir, Expand(Names.TemplateSystemMultitierBackend, vars))
	copyDir(backendSrc, filepath.Join(repoDir, Names.TargetBackendDir))
	log.Success("Applied backend template")

	// Frontend code: system/multitier/frontend-{lang}/ -> frontend/
	log.Info("Copying frontend code...")
	frontendSrc := filepath.Join(templateDir, Expand(Names.TemplateSystemMultitierFrontend, vars))
	copyDir(frontendSrc, filepath.Join(repoDir, Names.TargetFrontendDir))
	log.Success("Applied frontend template")

	log.Info(infoCopyingExternals)
	copyExternals(templateDir, repoDir)

	log.Info(infoCopyingDbMigrations)
	copyDbMigrations(templateDir, repoDir)
	copyDbImage(templateDir, repoDir)

	log.Info(infoCopyingContracts)
	copyContracts(templateDir, repoDir)

	log.Info(infoCopyingSystemTests)
	copySystemTests(templateDir, repoDir, testLang, "multi", backendLang, !cfg.IncludeLegacy)

	// Fix workflow content: paths and image names
	log.Info("Fixing up workflow and docker-compose content...")
	contentReplacements := multitierContentReplacements(backendLang, frontendLang, testLang)
	// Prepend prefix-drops so 3-segment "multitier-backend-{lang}-v" / "multitier-frontend-react-v"
	// collapse to "v" before the bare 3-segment image-name rules in
	// multitierContentReplacements partial-match them into "backend-v"/"frontend-v".
	contentReplacements = append(
		systemPrefixDropReplacements(
			prefixMultitier+testLang,
			prefixMultitierBackend+backendLang,
			prefixMultitierFrontend+frontendLang,
		),
		contentReplacements...,
	)
	templates.FixupWorkflowContent(repoDir, contentReplacements)
	templates.FixupDockerComposeContent(repoDir, multitierDockerComposeReplacements(backendLang, frontendLang, testLang))

	log.Info("Fixing up SonarCloud keys...")
	templates.FixupAllTextFiles(repoDir, multitierSonarKeyReplacements(backendLang, frontendLang))
	templates.FixupAllTextFiles(repoDir, systemTestSonarKeyReplacements())

	// Flyway path rewrite for Java backend application-test.yml (no-op on TS).
	templates.FixupAllTextFiles(repoDir, flywayPathReplacements())

	// External-simulator docker context path rewrite for Java backend build.gradle (no-op on TS/.NET).
	templates.FixupAllTextFiles(repoDir, simulatorContextPathReplacements())

	// TS: rewrite the backend migrations helper's MIGRATIONS_DIR (4→3 up).
	templates.FixupSourceFiles(repoDir, tsMigrationsPathReplacements())

	// Pact contracts-folder path rewrite (flattened backend/ + frontend/).
	// Targets source files (.java/.tsx) — the path lives in @PactFolder and the
	// consumer's PactV3 dir, neither of which FixupAllTextFiles covers.
	templates.FixupSourceFiles(repoDir, contractsPathReplacements())
	// .NET backend provider verification: deeper path, .cs-scoped (7→5 `../`).
	templates.FixupDotnetSourceFiles(repoDir, dotnetContractsPathReplacements())

	scheduleLegacyGate(repoDir)

	log.Info(infoCopyingDocs)
	copyDocs(templateDir, repoDir, "multitier")
	log.Success("Applied template files (multitier monorepo)")
}

// ── Multitier Multirepo ────────────────────────────────────────────────────

func applyMultitierMultirepo(cfg *config.Config) {
	backendLang := cfg.BackendLang
	// See applyMultitierMonorepo: template-side framework token, not cfg.FrontendLang.
	frontendLang := "react"
	testLang := cfg.TestLang
	templateDir := cfg.TemplatePath
	repoDir := cfg.RepoDir
	bDir := cfg.BackendRepoDir
	fDir := cfg.FrontendRepoDir
	vars := VarsForCfg(cfg)

	// Root repo: pipeline stage workflows + system-test + externals
	log.Info("Copying root repo pipeline workflows...")
	rootWfMap := multitierPipelineWorkflows(vars)
	rootWfMap[Names.BumpPatchVersionMultirepoWf] = Names.DestBumpPatchVersionWf
	addLegacyWorkflow(rootWfMap, Names.MultitierLegacyAcceptWf, vars, cfg)
	templates.CopyWorkflows(rootWfMap, templateDir, repoDir)
	scaffoldPipeline(templateDir, repoDir, projectPathRewrites("multitier", backendLang))
	ensureStageDomains(repoDir)

	log.Info(infoCopyingExternals)
	copyExternals(templateDir, repoDir)

	// Flyway migrations land in the root repo so the compose volume mount
	// (../db/migrations) resolves from docker/.
	log.Info(infoCopyingDbMigrations)
	copyDbMigrations(templateDir, repoDir)
	copyDbImage(templateDir, repoDir)

	log.Info(infoCopyingSystemTests)
	copySystemTests(templateDir, repoDir, testLang, "multi", backendLang, !cfg.IncludeLegacy)

	// Fix root repo workflow content
	log.Info("Fixing up root repo workflow and docker-compose content...")
	contentReplacements := multitierContentReplacements(backendLang, frontendLang, testLang)
	// Prepend prefix-drops; see comment in applyMultitierMonorepo for rationale.
	contentReplacements = append(
		systemPrefixDropReplacements(
			prefixMultitier+testLang,
			prefixMultitierBackend+backendLang,
			prefixMultitierFrontend+frontendLang,
		),
		contentReplacements...,
	)
	templates.FixupWorkflowContent(repoDir, contentReplacements)
	templates.FixupDockerComposeContent(repoDir, multitierDockerComposeReplacements(backendLang, frontendLang, testLang))

	log.Info("Fixing up SonarCloud keys in root repo...")
	templates.FixupAllTextFiles(repoDir, multitierSonarKeyReplacements(backendLang, frontendLang))
	templates.FixupAllTextFiles(repoDir, systemTestSonarKeyReplacements())

	log.Info(infoCopyingDocs)
	copyDocs(templateDir, repoDir, "multitier")

	// Fix multirepo image URLs and tokens
	log.Info("Fixing up multirepo image URLs and tokens...")
	templates.FixupMultirepoImageURLs(repoDir, cfg.FrontendRepo, cfg.BackendRepo)
	templates.FixupMultirepoToken(repoDir)

	// Rewrite read-base-versions entries to fetch VERSIONs cross-repo via API
	log.Info("Fixing up multirepo VERSION entries to fetch cross-repo...")
	templates.FixupMultirepoVersionEntries(repoDir, cfg.Owner, cfg.FrontendRepo, cfg.BackendRepo)

	// Rewrite the bump-patch-version-multirepo dispatcher's __SIBLING_REPOS__
	// placeholder to the backend + frontend full names (space-separated list
	// consumed by the dispatcher's shell loop).
	log.Info("Wiring bump-patch-version-multirepo dispatcher with sibling repos...")
	templates.FixupWorkflowContent(repoDir, [][2]string{
		{"__SIBLING_REPOS__", cfg.BackendFullRepo + " " + cfg.FrontendFullRepo},
	})
	templates.FixupWorkflowContent(repoDir, multirepoSharedWorkflowRewrites(cfg.Owner,
		map[string]string{"backend": cfg.BackendRepo, "frontend": cfg.FrontendRepo}))
	scheduleLegacyGate(repoDir)

	log.Success("Applied root repo template (multitier multirepo)")

	// Backend repo: code + commit stage
	EnsureWorkflowDir(bDir)
	log.Info("Copying backend code to backend repo...")
	backendSrc := filepath.Join(templateDir, Expand(Names.TemplateSystemMultitierBackend, vars))
	copyDir(backendSrc, filepath.Join(bDir, Names.TargetBackendDir))

	// External-system simulators also land in the backend repo so the Java
	// externalSimulatorImage docker build has a context to build from. Reusing
	// copyExternals (ships both simulators/ and stubs/) rather than a
	// simulators-only helper is a symmetry choice, not a correctness one: the
	// stub suite runs entirely in-process on WireMock and needs no
	// external-systems/ present (proven by run 32006353486), but mirroring the
	// root repo's copyExternals call avoids a second near-identical helper.
	log.Info(infoCopyingExternals)
	copyExternals(templateDir, bDir)

	// Flyway migrations also land in the backend repo so the Java
	// application-test.yml's filesystem:../db/migrations resolves from backend/.
	log.Info(infoCopyingDbMigrations)
	copyDbMigrations(templateDir, bDir)

	// Pact contract lands in the backend repo so the provider verification
	// (@PactFolder ../contracts, run in the backend commit stage) has a pact.
	log.Info(infoCopyingContracts)
	copyContracts(templateDir, bDir)

	log.Info("Copying commit-stage and bump-patch-version workflows to backend repo...")
	backendWfMap := map[string]string{
		Expand(Names.MultitierBackendCommitStageWf, vars): Names.DestBackendCommitStageWf,
		Expand(Names.MultitierBackendBumpPatchWf, vars):   Names.DestBumpPatchVersionWf,
		Names.CleanupWf: Names.CleanupWf,
	}
	templates.CopyWorkflows(backendWfMap, templateDir, bDir)
	scaffoldPipeline(templateDir, bDir, projectPathRewrites("multitier", backendLang))

	log.Info("Fixing up backend repo workflow content and SonarCloud keys...")
	// Prepend prefix-drop so "multitier-backend-{lang}-v" (in bump-patch-version.yml's
	// git-tag value) collapses to "v" before the bare 3-segment "multitier-backend-{lang}"
	// → "backend" rule below partial-matches it into "backend-v".
	backendReplacements := append(
		systemPrefixDropReplacements(Expand(Names.MultitierBackendRef, vars)),
		[2]string{ExpandRef(Names.MultitierBackendCommitStageWf, vars), "backend-commit-stage"},
		[2]string{Expand(Names.TemplateSystemMultitierBackend, vars), Names.TargetBackendDir},
		[2]string{Expand(Names.MultitierBackendRef, vars), Names.TargetBackendDir},
		[2]string{"backend-bump-patch-version", wfBumpPatchVersion},
	)
	// Flatten the backend commit-stage GH_OPTIVEM_CONFIG name (backendLang-keyed)
	// to the canonical gh-optivem.yaml written into the split backend repo.
	backendReplacements = append(backendReplacements, optivemConfigRewrites("multitier", testLang)...)
	templates.FixupWorkflowContent(bDir, backendReplacements)
	templates.FixupAllTextFiles(bDir, multitierSonarKeyReplacements(backendLang, frontendLang))
	templates.FixupAllTextFiles(bDir, systemTestSonarKeyReplacements())
	templates.FixupAllTextFiles(bDir, flywayPathReplacements())
	templates.FixupAllTextFiles(bDir, simulatorContextPathReplacements())
	templates.FixupSourceFiles(bDir, contractsPathReplacements())
	// .NET backend provider verification: deeper path, .cs-scoped (7→5 `../`).
	templates.FixupDotnetSourceFiles(bDir, dotnetContractsPathReplacements())
	// TS: rewrite the backend migrations helper's MIGRATIONS_DIR (4→3 up).
	templates.FixupSourceFiles(bDir, tsMigrationsPathReplacements())
	log.Success("Applied backend repo template")

	// Frontend repo: code + commit stage
	EnsureWorkflowDir(fDir)
	log.Info("Copying frontend code to frontend repo...")
	frontendSrc := filepath.Join(templateDir, Expand(Names.TemplateSystemMultitierFrontend, vars))
	copyDir(frontendSrc, filepath.Join(fDir, Names.TargetFrontendDir))

	// Pact contract lands in the frontend repo so the consumer test regenerates
	// it in place (../contracts) rather than writing outside the repo.
	log.Info(infoCopyingContracts)
	copyContracts(templateDir, fDir)

	log.Info("Copying commit-stage and bump-patch-version workflows to frontend repo...")
	frontendWfMap := map[string]string{
		Expand(Names.MultitierFrontendCommitStageWf, vars): Names.DestFrontendCommitStageWf,
		Expand(Names.MultitierFrontendBumpPatchWf, vars):   Names.DestBumpPatchVersionWf,
		Names.CleanupWf: Names.CleanupWf,
	}
	templates.CopyWorkflows(frontendWfMap, templateDir, fDir)
	scaffoldPipeline(templateDir, fDir, projectPathRewrites("multitier", backendLang))

	log.Info("Fixing up frontend repo workflow content and SonarCloud keys...")
	// Prepend prefix-drop so "multitier-frontend-react-v" (in bump-patch-version.yml's
	// git-tag value) collapses to "v" before the bare 3-segment "multitier-frontend-react"
	// → "frontend" rule below partial-matches it into "frontend-v".
	frontendReplacements := append(
		systemPrefixDropReplacements(Expand(Names.MultitierFrontendRef, vars)),
		[2]string{ExpandRef(Names.MultitierFrontendCommitStageWf, vars), "frontend-commit-stage"},
		[2]string{Expand(Names.TemplateSystemMultitierFrontend, vars), Names.TargetFrontendDir},
		[2]string{Expand(Names.MultitierFrontendRef, vars), Names.TargetFrontendDir},
		[2]string{"frontend-bump-patch-version", wfBumpPatchVersion},
	)
	// Flatten the frontend commit-stage GH_OPTIVEM_CONFIG name (the template hardcodes the
	// multitier-java config here) to the canonical gh-optivem.yaml written into the
	// split frontend repo.
	frontendReplacements = append(frontendReplacements, optivemConfigRewrites("multitier", testLang)...)
	templates.FixupWorkflowContent(fDir, frontendReplacements)
	templates.FixupAllTextFiles(fDir, multitierSonarKeyReplacements(backendLang, frontendLang))
	templates.FixupAllTextFiles(fDir, systemTestSonarKeyReplacements())
	templates.FixupSourceFiles(fDir, contractsPathReplacements())
	log.Success("Applied frontend repo template")
}

// ── Content replacement helpers ────────────────────────────────────────────

// monolithContentReplacements returns workflow content replacements for monolith.
// scaffoldLangs is every language the template's template.yaml names (system
// tiers and test languages, cfg.Template.AllLangs): the per-language names the
// scaffold flattens — the GH_OPTIVEM_CONFIG names (commit-stage workflows name
// the config by the backend/system language, pipeline stages by testLang) and
// the system-test/<lang>/ dirs the spec: section's globs may name. Set from the
// manifest by useTemplateLangs at the start of ApplyTemplate and
// ValidateNoLeftoverTemplateRefs; there is no built-in list
// (optivem/gh-optivem#427).
var scaffoldLangs []string

// useTemplateLangs sets scaffoldLangs from cfg.Template. A config without the
// manifest is a programming error (ParseAndValidate always loads it), so it
// fails loud instead of flattening nothing.
func useTemplateLangs(cfg *config.Config) {
	if cfg.Template == nil {
		log.FatalExit("internal error: the template's template.yaml was not loaded before applying the template")
	}
	scaffoldLangs = cfg.Template.AllLangs()
}

// optivemConfigRewrites flattens every per-flavor GH_OPTIVEM_CONFIG name to the
// canonical scaffolded pair. The legacy (testLang-keyed) rule comes first so the
// "-<testLang>-legacy.yaml" name doesn't partially match the bare
// "-<testLang>.yaml" rule; then every per-language latest name maps to
// gh-optivem.yaml. Only one legacy file exists (testLang), so one legacy rule
// suffices. arch is "monolith" or "multitier".
func optivemConfigRewrites(arch, testLang string) [][2]string {
	r := [][2]string{
		{prefixGhOptivem + arch + "-" + testLang + "-legacy.yaml", "gh-optivem.legacy.yaml"},
	}
	for _, lang := range scaffoldLangs {
		r = append(r, [2]string{prefixGhOptivem + arch + "-" + lang + ".yaml", "gh-optivem.yaml"})
	}
	return r
}

func monolithContentReplacements(lang, testLang string) [][2]string {
	mono := prefixMonolith
	monoTest := mono + testLang
	// The template's pipeline-stage env names derive from the workflow filename, which
	// is monolith-<testLang>-*-stage.yml. So the env prefix is testLang, not lang.
	envPrefix := monoTest + "-"
	r := [][2]string{
		// Environment references — scaffolded repos have unprefixed env names
		// (SetupEnvironments creates bare `acceptance`/`qa`/`production`).
		{envPrefixYAML + envPrefix + "acceptance", envPrefixYAML + "acceptance"},
		{envPrefixYAML + envPrefix + "qa", envPrefixYAML + "qa"},
		{envPrefixYAML + envPrefix + "production", envPrefixYAML + "production"},
		// Workflow names (longer patterns first to avoid partial matches)
		{mono + lang + suffixCommitStage, "commit-stage"},
		{mono + lang + suffixBumpPatchVersion, wfBumpPatchVersion},
		// Filename form used in `uses: ./.github/workflows/<flavor>-bump-patch-version.yml`
		// references inside prod-stage. Same shape as the rule above but keyed by
		// testLang because the prod-stage source is `monolith-<testLang>-prod-stage.yml`
		// and its `uses:` line hardcodes the same flavor's bump-patch-version filename —
		// `monolith-<testLang>-bump-patch-version.yml`. Without this, polyglot scaffolds
		// (lang != testLang) leave the template filename in place and actionlint fails with
		// "could not read reusable workflow file".
		{mono + testLang + suffixBumpPatchVersion, wfBumpPatchVersion},
		{monoTest + suffixAcceptanceStage, stageAcceptance},
		{monoTest + suffixQAStage, stageQA},
		{monoTest + suffixQASignoff, stageQASignoff},
		{monoTest + suffixProdStage, stageProd},
		// QA caller's header comment names the per-flavor QA environment.
		{monoTest + "-qa environment", "qa environment"},
		// bump-patch-version.yml (system-language-keyed) names its prod-stage
		// trigger in a comment; differs from the rule above when polyglot.
		{mono + lang + suffixProdStage, stageProd},
		{monoTest + "-verify", "verify"},
		// VERSION file: the template holds per-flavor system/monolith/<lang>/VERSION,
		// scaffolded student repos hold one root VERSION. Must precede the
		// broader system/monolith/<lang> -> system rule below; otherwise the
		// path collapses to "system/VERSION" instead of "VERSION".
		{systemMonolithDir + lang + suffixVersionFile, "VERSION"},
		// Working directory
		{systemMonolithDir + lang, "system"},
		// System-test path
		{dirSystemTest + "/" + testLang + "/", dirSystemTest + "/"},
		{dirSystemTest + "/" + testLang, dirSystemTest},
		// Docker working-directory: the template keeps per-lang/arch subdirs under
		// docker/, but the scaffolder copies only the selected lang/arch up
		// into docker/, so "working-directory: docker/<testLang>/<arch>" must
		// flatten to "working-directory: docker".
		{wdPrefixYAML + dirDocker + "/" + testLang + "/monolith", wdPrefixYAML + dirDocker},
		// Same flattening for unprefixed CLI-arg forms (e.g. "--system-config
		// docker/<testLang>/monolith/systems.yaml" in per-suite acceptance-stage
		// `run:` lines), which the working-directory rule above does not cover.
		{dirDocker + "/" + testLang + "/monolith/", dirDocker + "/"},
		// Docker image names
		{prefixMonolithSystem + lang, "system"},
	}
	// GH_OPTIVEM_CONFIG: the template's workflows reference the template's own per-flavor config
	// file name. Scaffolded repos have a canonical pair — gh-optivem.yaml (latest)
	// and gh-optivem.legacy.yaml. The commit-stage workflow names the config by
	// the system language (not testLang), so flatten every per-language name, not
	// just testLang's.
	r = append(r, optivemConfigRewrites("monolith", testLang)...)
	if lang != testLang {
		r = append(r,
			[2]string{prefixMonolithSystem + testLang, "system"},
			// Pipeline-stage workflows (acceptance/qa/prod) come from the testLang
			// template, so their `read-base-version` step references
			// system/monolith/<testLang>/VERSION. Scaffolded repos hold one root
			// VERSION (CopyVersion → VERSION; system/monolith/<testLang>/ does not
			// exist in the scaffold), so collapse this path to root VERSION too.
			[2]string{systemMonolithDir + testLang + suffixVersionFile, "VERSION"},
		)
	}
	return r
}

// systemPrefixDropReplacements strips system tag prefixes from workflow
// content. Each input is a tag prefix (the part before "-v") whose
// "<prefix>-v" form should collapse to "v" and whose "prefix: <prefix>"
// form should collapse to "prefix: ”".
//
// Callers pass:
//   - 2-segment prefixes (e.g. "monolith-typescript", "multitier-java") —
//     the flavor-level tag prefix used by every prod-stage's flavor-tag
//     publish and prerelease-version step.
//   - 3-segment per-component prefixes (e.g. "multitier-backend-dotnet",
//     "multitier-frontend-react") — the per-component release tags that
//     multitier prod-stages publish in addition to the flavor tag, and
//     that bump-patch-version files probe via the git-tag signal.
//
// Multi-prefix multitier callers (monorepo and multirepo root) must
// **prepend** the result before multitierContentReplacements: the bare
// 3-segment "multitier-backend-{lang}" → "backend" rule there is a
// substring of "multitier-backend-{lang}-v" and would partial-match into
// "backend-v" otherwise.
//
// Single-prefix monolith callers can keep appending — monolith content
// replacements have no bare 2-segment rule to collide with.
//
// Ordering inside the function: each prefix's "-v" form is emitted before
// its bare "prefix:" form so that "prefix: monolith-typescript" is not
// consumed early as a partial match of "tag-prefix: monolith-typescript-v".
func systemPrefixDropReplacements(archTests ...string) [][2]string {
	r := make([][2]string, 0, 2*len(archTests))
	for _, at := range archTests {
		r = append(r,
			// tag: / tag-prefix: inputs and description examples — rewrites
			// "<prefix>-v" to "v".
			[2]string{at + "-v", "v"},
			// compose-prerelease-version step — explicit empty string preserves
			// the key so the YAML shape matches what the action expects.
			[2]string{"prefix: " + at, "prefix: ''"},
		)
	}
	return r
}

// monolithDockerComposeReplacements returns docker-compose content replacements for monolith.
func monolithDockerComposeReplacements(lang, testLang string) [][2]string {
	r := [][2]string{
		{dirSystemTest + "/" + testLang + "/", dirSystemTest + "/"},
		{dirSystemTest + "/" + testLang, dirSystemTest},
		{prefixMonolithSystem + lang, "system"},
		// Docker build context: the template has system-test/{lang}/<arch>/ so ../../../system/monolith/{lang} is correct
		// there, but scaffold flattens arch subdir → system-test/, so the context becomes ../system.
		{templateSystemPrefix + "monolith/" + lang, "../system"},
		// External-system volume mounts + build contexts: the template's compose lives at
		// docker/<lang>/<arch>/, so it reaches external-systems/ via ../../../external-systems/.
		// Scaffold flattens that to docker/, so it reaches external-systems/ via ../external-systems/.
		// No trailing slash: the simulators' build context is the bare directory
		// (context: ../../../external-systems), which a slash-suffixed match would skip.
		{templateExternalSystemsPrefix, "../external-systems"},
		// Flyway db-migrate sidecar volume mount: the template's compose at docker/<lang>/<arch>/
		// reaches system/db/migrations/ via ../../../system/db/migrations. Scaffold
		// flattens compose to docker/ and lifts migrations to <repo>/db/migrations,
		// so the mount becomes ../db/migrations.
		{templateSystemPrefix + "db/migrations", "../db/migrations"},
	}
	r = append(r, keycloakRealmPathReplacements()...)
	if lang != testLang {
		r = append(r, [2]string{templateSystemPrefix + "monolith/" + testLang, "../system"})
		r = append(r, [2]string{prefixMonolithSystem + testLang, "system"})
	}
	return r
}

// multitierContentReplacements returns workflow content replacements for multitier.
func multitierContentReplacements(backendLang, frontendLang, testLang string) [][2]string {
	multiTest := prefixMultitier + testLang
	// The template's pipeline-stage env names derive from the workflow filename, which
	// is multitier-<testLang>-*-stage.yml. So the env prefix is testLang, not backendLang.
	envPrefix := multiTest + "-"
	r := [][2]string{
		// Environment references — scaffolded repos have unprefixed env names.
		{envPrefixYAML + envPrefix + "acceptance", envPrefixYAML + "acceptance"},
		{envPrefixYAML + envPrefix + "qa", envPrefixYAML + "qa"},
		{envPrefixYAML + envPrefix + "production", envPrefixYAML + "production"},
		// Workflow names for pipeline stages (longer patterns first)
		{multiTest + suffixAcceptanceStage, stageAcceptance},
		{multiTest + suffixQAStage, stageQA},
		{multiTest + suffixQASignoff, stageQASignoff},
		{multiTest + suffixProdStage, stageProd},
		// QA caller's header comment names the per-flavor QA environment.
		{multiTest + "-qa environment", "qa environment"},
		{multiTest + "-verify", "verify"},
		// bump-patch-version variant is keyed by backendLang (frontend is always react),
		// distinct from the pipeline-stage rewrites above which use testLang. This rule
		// catches the `name:` / `concurrency.group:` form inside the bump-patch-version
		// source itself (`multitier-<backendLang>-bump-patch-version.yml`).
		{prefixMultitier + backendLang + suffixBumpPatchVersion, wfBumpPatchVersion},
		// Filename form used in `uses: ./.github/workflows/<flavor>-bump-patch-version.yml`
		// references inside prod-stage. Same shape as the rule above but keyed by
		// testLang because the prod-stage source is `multitier-<testLang>-prod-stage.yml`
		// and its `uses:` line hardcodes the same flavor's bump-patch-version filename —
		// `multitier-<testLang>-bump-patch-version.yml`. Without this, polyglot scaffolds
		// (backendLang != testLang) leave the template filename in place and actionlint fails
		// with "could not read reusable workflow file".
		{prefixMultitier + testLang + suffixBumpPatchVersion, wfBumpPatchVersion},
		// Docker working-directory: the template keeps per-lang/arch subdirs under
		// docker/, but the scaffolder copies only the selected lang/arch up
		// into docker/, so "working-directory: docker/<testLang>/<arch>" must
		// flatten to "working-directory: docker".
		{wdPrefixYAML + dirDocker + "/" + testLang + "/multitier", wdPrefixYAML + dirDocker},
		// Same flattening for unprefixed CLI-arg forms (e.g. "--system-config
		// docker/<testLang>/multitier/systems.yaml" in per-suite acceptance-stage
		// `run:` lines), which the working-directory rule above does not cover.
		{dirDocker + "/" + testLang + "/multitier/", dirDocker + "/"},
		// VERSION file: the template holds per-flavor system/multitier/<backendLang>/VERSION
		// (the system bundle), scaffolded multitier monorepo student repos hold
		// one root VERSION. Must precede the broader system/multitier/<lang>
		// rules below.
		{systemMultitierDir + backendLang + suffixVersionFile, "VERSION"},
		// Working directories (these also transform commit stage workflow names:
		// backend-{lang}-commit-stage -> backend-commit-stage, etc.)
		{systemMultitierBackend + backendLang, "backend"},
		{"system/multitier/frontend-" + frontendLang, "frontend"},
		// System-test path
		{dirSystemTest + "/" + testLang + "/", dirSystemTest + "/"},
		{dirSystemTest + "/" + testLang, dirSystemTest},
		// Docker image names (also transforms remaining workflow name references)
		{prefixMultitierBackend + backendLang, "backend"},
		{prefixMultitierFrontend + frontendLang, "frontend"},
	}
	// GH_OPTIVEM_CONFIG: the template's workflows reference the template's own per-flavor config
	// file name. Scaffolded repos have a canonical pair — gh-optivem.yaml (latest)
	// and gh-optivem.legacy.yaml. The backend commit-stage workflow names the
	// config by backendLang (not testLang), so flatten every per-language name.
	r = append(r, optivemConfigRewrites("multitier", testLang)...)
	// Pipeline-stage workflows (cloned from multitier-<testLang>-*-stage.yml) reference
	// backend-<testLang> in image URLs and VERSION paths — the template authors them assuming
	// backendLang == testLang. When the scaffold runs with a different backendLang, we
	// need the testLang variant too, in addition to the backendLang variant above (which
	// handles the backend commit-stage workflow).
	if backendLang != testLang {
		r = append(r,
			[2]string{systemMultitierBackend + testLang, "backend"},
			[2]string{prefixMultitierBackend + testLang, "backend"},
			// Pipeline-stage workflows (acceptance/qa/prod) come from the testLang
			// template, so their `read-base-version` step references
			// system/multitier/<testLang>/VERSION. Scaffolded repos hold one root
			// VERSION (CopyVersion → VERSION; system/multitier/<testLang>/ does not
			// exist in the scaffold), so collapse this path to root VERSION too.
			[2]string{systemMultitierDir + testLang + suffixVersionFile, "VERSION"},
		)
	}
	return r
}

// multitierDockerComposeReplacements returns docker-compose content replacements for multitier.
func multitierDockerComposeReplacements(backendLang, frontendLang, testLang string) [][2]string {
	r := [][2]string{
		{dirSystemTest + "/" + testLang + "/", dirSystemTest + "/"},
		{dirSystemTest + "/" + testLang, dirSystemTest},
		{prefixMultitierBackend + backendLang, "backend"},
		{prefixMultitierFrontend + frontendLang, "frontend"},
		// External-system volume mounts + build contexts: the template's compose lives at
		// docker/<lang>/<arch>/, so it reaches external-systems/ via ../../../external-systems/.
		// Scaffold flattens that to docker/, so it reaches external-systems/ via ../external-systems/.
		// No trailing slash: the simulators' build context is the bare directory
		// (context: ../../../external-systems), which a slash-suffixed match would skip.
		{templateExternalSystemsPrefix, "../external-systems"},
		// Flyway db-migrate sidecar volume mount; same shape as monolith: the template's
		// compose at docker/<lang>/<arch>/ reaches system/db/migrations/ via
		// ../../../system/db/migrations, scaffold flattens to docker/ and the
		// mount becomes ../db/migrations.
		{templateSystemPrefix + "db/migrations", "../db/migrations"},
	}
	r = append(r, keycloakRealmPathReplacements()...)
	// Docker build contexts always reference the test-lang backend and the frontend lang in the
	// template layout (e.g. backend-typescript, frontend-react). After scaffolding these become
	// ../backend and ../frontend respectively, so we always need both replacements.
	r = append(r, [2]string{"../../../" + systemMultitierBackend + testLang, "../backend"})
	r = append(r, [2]string{prefixMultitierBackend + testLang, "backend"})
	r = append(r, [2]string{templateSystemPrefix + "multitier/frontend-" + frontendLang, "../frontend"})
	r = append(r, [2]string{prefixMultitierFrontend + frontendLang, "frontend"})
	return r
}

// keycloakRealmPathReplacements rewrites the Keycloak realm bind mount. The template's
// compose at docker/<lang>/<arch>/ reaches the shared realm via
// ../../keycloak/shop-realm.json (docker/keycloak/); the scaffold flattens
// compose to docker/ and copies the realm to docker/keycloak/ (copySystemTests),
// so the mount becomes ./keycloak/shop-realm.json. Drift guard:
// VerifyKeycloakRealmMounts.
func keycloakRealmPathReplacements() [][2]string {
	return [][2]string{
		{"../../keycloak/shop-realm.json", "./keycloak/shop-realm.json"},
	}
}

// flywayPathReplacements rewrites Spring's filesystem:../../db/migrations
// (template layout: system/monolith/java/ → up 2 → system/ → db/migrations) to
// filesystem:../db/migrations (scaffold layout: system/ → up 1 → root →
// db/migrations). Applied to all text files so the same call works for
// monolith (system/) and multitier backend (backend/) — both Gradle roots sit
// one directory above the scaffold's db/migrations/. No-op on .NET / TS,
// which don't carry this literal today.
func flywayPathReplacements() [][2]string {
	return [][2]string{
		{"filesystem:../../db/migrations", "filesystem:../db/migrations"},
	}
}

// simulatorContextPathReplacements rewrites the Java backend's
// externalSimulatorImage docker-build workingDir from the template's monorepo depth
// (template layout: system/multitier/backend-java/ → up 3 → the template root, where
// external-systems/simulators/ lives) to the flattened scaffold layout
// (backend/ → up 1 → repo root). Applied to all text files via
// FixupAllTextFiles, which already covers .gradle. No-op on the .NET / TS
// multitier backends, which don't carry this literal.
func simulatorContextPathReplacements() [][2]string {
	return [][2]string{
		{`file("${rootDir}/../../..")`, `file("${rootDir}/..")`},
	}
}

// tsMigrationsPathReplacements rewrites the TypeScript MIGRATIONS_DIR relative
// path from the template's deep tree to the flattened scaffold, where copyDbMigrations
// lands the migrations at the repo root (db/migrations). Both template helpers sit
// 4 levels up from system/db/migrations and both scaffold targets need 3:
//
//	multitier: system/multitier/backend-typescript/test/support → backend/test/support
//	monolith:  system/monolith/typescript/src/__tests__         → system/src/__tests__
//
// Arch-independent: the per-arch split existed only to stop a global replace
// from double-shortening multitier's then-5-up literal, which the template retired when
// it moved the helper into test/support/migrations.ts. Quote-anchored, so the
// rewrite is idempotent and leaves unrelated db/migrations paths (the compose
// mount's ../db/migrations) alone. Applied via FixupSourceFiles, which covers
// .ts. No-op on .NET / Java.
//
// Drift guard: VerifyMigrationsPaths fails the scaffold if a template move ever
// leaves this literal unmatched again.
func tsMigrationsPathReplacements() [][2]string {
	return [][2]string{
		{"'../../../../db/migrations'", "'../../../db/migrations'"},
	}
}

// contractsPathReplacements rewrites the Pact contracts-folder path from
// ../../../contracts (template layout: system/multitier/{backend,frontend}-* → up 3
// → root → contracts) to ../contracts (scaffold layout: {backend,frontend}/ →
// up 1 → repo root → contracts). Applied via FixupSourceFiles so the rewrite
// reaches the Java provider's @PactFolder and the React consumer's PactV3 dir,
// both of which live in source files outside FixupAllTextFiles' allowlist.
// No-op on monolith. The .NET provider verification uses a deeper relative path
// and is handled separately by dotnetContractsPathReplacements.
func contractsPathReplacements() [][2]string {
	return [][2]string{
		{"../../../contracts", "../contracts"},
	}
}

// dotnetContractsPathReplacements rewrites the .NET provider-verification pact
// path from the template layout to the scaffold layout. BackendPactVerificationTest.cs
// resolves the pact relative to the test assembly's BaseDirectory
// (backend-dotnet/Tests/bin/Debug/net8.0): seven `../` reach the template root's
// contracts/. The flatten swaps system/multitier/backend-dotnet (3 levels) for
// backend (1 level) — two fewer — so the flattened path needs five `../`. Applied
// via FixupDotnetSourceFiles because the literal lives only in .cs, outside both
// the FixupAllTextFiles allowlist and the .java/.ts/.tsx source-file set; kept
// distinct from contractsPathReplacements so the Java 3-`../` rule never
// partial-matches (and mangles) this deeper path.
func dotnetContractsPathReplacements() [][2]string {
	return [][2]string{
		{"../../../../../../../contracts", "../../../../../contracts"},
	}
}

// monolithSonarKeyReplacements returns SonarCloud key suffix replacements for monolith.
// Applied to all text files (build.gradle, .csproj, etc.), not just workflows.
func monolithSonarKeyReplacements(lang string) [][2]string {
	return [][2]string{
		{"-monolith-" + lang, "-system"},
	}
}

// multitierSonarKeyReplacements returns SonarCloud key suffix replacements for multitier.
func multitierSonarKeyReplacements(backendLang, frontendLang string) [][2]string {
	return [][2]string{
		{"-" + prefixMultitierBackend + backendLang, "-backend"},
		{"-" + prefixMultitierFrontend + frontendLang, "-frontend"},
	}
}

// systemTestSonarKeyReplacements returns the language-stripping replacement
// for the system-test Sonar key suffix. The template carries
// -tests-{java,dotnet,typescript} per its multi-suite CI; scaffolded repos
// host only one suite and use the language-agnostic -system-test suffix,
// matching the existing -system / -backend / -frontend pattern.
func systemTestSonarKeyReplacements() [][2]string {
	return [][2]string{
		{suffixTestsJava, suffixSystemTest},
		{suffixTestsDotnet, suffixSystemTest},
		{suffixTestsTypeScript, suffixSystemTest},
	}
}

// copyDocs copies arch-specific and shared docs templates into {repoDir}/docs/.
// The use case diagram is not among them: the template ships it as use-cases.md in its
// specDir, which copySpec copies into the use cases folder.
func copyDocs(templateDir, repoDir, arch string) {
	dst := filepath.Join(repoDir, Names.TargetDocsDir)
	copyDir(filepath.Join(templateDir, Expand(Names.TemplateDocsArchDir, map[string]string{"arch": arch})), dst)
	// Shared docs are shop-only: greeter, the template since
	// optivem/gh-optivem#165, ships per-arch docs only.
	if shared := filepath.Join(templateDir, Names.TemplateDocsSharedDir); dirExists(shared) {
		copyDir(shared, dst)
	}
}

// ── Post-condition validation ──────────────────────────────────────────────

// ValidateNoLeftoverTemplateRefs checks that ApplyTemplate's content
// replacements covered every case. Each forbidden substring is a literal
// that the replacement rules promise to rewrite — if any remain anywhere in
// the scaffolded repo (workflows, source, tests, docs, build files), a
// replacement rule is missing a case. Fail with the concrete paths so the
// gap is obvious.
//
// Scanning the whole repo (not just workflows/compose) is intentional: these
// substrings have no legitimate place in a scaffolded project. A leftover in
// source or tests is just as much a bug as one in a workflow — it means a
// user's clone will reference paths or names that don't exist.
//
// Meant to run after commit+push, so broken output stays visible in the
// remote for troubleshooting.
func ValidateNoLeftoverTemplateRefs(cfg *config.Config) {
	log.Info("Validating no leftover template references...")
	useTemplateLangs(cfg)

	refs := forbiddenTemplateRefs(cfg)
	for _, repoDir := range collectRepoDirs(cfg) {
		if repoDir == "" {
			continue
		}
		checkNoTemplateRefs(repoDir, refs)
	}

	log.Success("No leftover template references")
}

// forbiddenTemplateRefs returns substrings that must not appear anywhere in
// the scaffolded repo after ApplyTemplate. Each is a literal the replacement
// rules target; any survivor indicates a missed case or an unhandled file
// extension.
func forbiddenTemplateRefs(cfg *config.Config) []string {
	if cfg.Arch == "monolith" {
		return append(monolithForbiddenRefs(cfg.Lang, cfg.TestLang), leftoverSharedWorkflowRefs...)
	}
	// "react" is the template-side framework token in forbidden refs
	// (multitier-frontend-react, system/multitier/frontend-react), not
	// cfg.FrontendLang ("typescript").
	return append(multitierForbiddenRefs(cfg.BackendLang, "react", cfg.TestLang), leftoverSharedWorkflowRefs...)
}

func monolithForbiddenRefs(lang, testLang string) []string {
	refs := []string{
		prefixMonolith + lang + "-",          // commit-stage workflow refs
		prefixMonolith + testLang + "-",      // pipeline-stage refs + sweep residue
		prefixMonolithSystem + lang,          // docker image name
		systemMonolithDir,                    // template source path
		"-" + prefixMonolith + lang,          // sonar key suffix
		dirSystemTest + "/" + testLang + "/", // un-flattened system-test path
		dirDocker + "/" + testLang + "/",     // un-flattened docker path
		suffixTestsJava,                      // system-test sonar key suffix
		suffixTestsDotnet,
		suffixTestsTypeScript,
	}
	// Un-rewritten GH_OPTIVEM_CONFIG filenames — any per-language flavor, not just
	// testLang (commit-stage names the config by system language).
	for _, l := range scaffoldLangs {
		refs = append(refs, prefixGhOptivem+prefixMonolith+l)
	}
	// Post-Sonar-mangle residual: monolithSonarKeyReplacements rewrites
	// "-monolith-<lang>" -> "-system" across all text files, and checkNoTemplateRefs
	// runs after that pass. So a config name that survives the content pass reaches
	// this guardrail already mangled to "gh-optivem-system.yaml" — which the per-lang
	// "gh-optivem-monolith-<lang>" needles above never match. Forbid it explicitly.
	refs = append(refs, "gh-optivem-system.yaml")
	if lang != testLang {
		refs = append(refs, prefixMonolithSystem+testLang)
	}
	return refs
}

func multitierForbiddenRefs(backendLang, frontendLang, testLang string) []string {
	refs := []string{
		prefixMultitierBackend + backendLang + "-",
		prefixMultitierFrontend + frontendLang + "-",
		prefixMultitier + testLang + "-",
		systemMultitierDir,
		"-" + prefixMultitierBackend + backendLang,   // sonar key suffix
		"-" + prefixMultitierFrontend + frontendLang, // sonar key suffix
		dirSystemTest + "/" + testLang + "/",
		dirDocker + "/" + testLang + "/", // un-flattened docker path
		suffixTestsJava,                  // system-test sonar key suffix
		suffixTestsDotnet,
		suffixTestsTypeScript,
	}
	// Un-rewritten GH_OPTIVEM_CONFIG filenames — any per-language flavor, not just
	// testLang (the backend commit-stage names the config by backendLang, the
	// frontend by hardcoded java). Multitier has no Sonar-mangle analogue: the
	// suffix "-multitier-backend-<lang>" is not a substring of
	// "gh-optivem-multitier-<lang>.yaml", so no "-system" residual arises.
	for _, l := range scaffoldLangs {
		refs = append(refs, prefixGhOptivem+prefixMultitier+l)
	}
	if backendLang != testLang {
		refs = append(refs, prefixMultitierBackend+testLang)
	}
	return refs
}

func checkNoTemplateRefs(repoDir string, refs []string) {
	var failed bool
	for _, needle := range refs {
		hits := files.FindInTree(repoDir, needle)
		if len(hits) == 0 {
			continue
		}
		log.Warnf("Leftover template ref %q in %d file(s):", needle, len(hits))
		for _, f := range hits {
			log.Warnf("  %s", f)
		}
		failed = true
	}
	if failed {
		log.Fatalf("Template replacement incomplete in %s: leftover template references found.", repoDir)
	}
}

// uniq returns ss without repeats, in first-seen order.
func uniq(ss ...string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// copyDir copies a template folder into the scaffold and stops the scaffold when
// the copy fails, so a half-copied tree never ships.
func copyDir(src, dst string) {
	if err := files.CopyDir(src, dst); err != nil {
		log.Fatalf("Copy %s -> %s: %v", src, dst, err)
	}
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

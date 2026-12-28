package steps

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
	"github.com/optivem/gh-optivem/internal/scaffolding/files"
)

// TestScaffoldAgainstTemplateCheckout runs ApplyTemplate against a real template
// checkout (GH_OPTIVEM_TEMPLATE_PATH, e.g. a clone of greeter main) for every
// monolith / multitier flavor and both repo strategies, with and without
// and without --include-legacy, then checks the scaffolded workflow set, the leftover-template
// guard over .github/ and (when actionlint is on PATH) actionlint. Skipped without the env
// var: it needs the network-free checkout but not GitHub.
func TestScaffoldAgainstTemplateCheckout(t *testing.T) {
	templateDir := os.Getenv("GH_OPTIVEM_TEMPLATE_PATH")
	if templateDir == "" {
		t.Skip("GH_OPTIVEM_TEMPLATE_PATH not set")
	}
	actionlint, _ := exec.LookPath("actionlint")

	template := checkoutTemplateManifest(t, templateDir)
	for _, arch := range template.Archs() {
		for _, lang := range template.SystemLangs(arch) {
			for _, strategy := range []string{"monorepo", "multirepo"} {
				for _, noLegacy := range []bool{false, true} {
					name := arch + "-" + lang + "-" + strategy
					if noLegacy {
						name += "-nolegacy"
					}
					t.Run(name, func(t *testing.T) {
						cfg := templateScaffoldConfig(t, templateDir, arch, lang, lang, strategy, noLegacy)
						ApplyTemplate(cfg)
						checkScaffoldedPipeline(t, cfg, actionlint)
					})
				}
			}
		}
	}
	// Polyglot: system tests in a different language than the system.
	t.Run("monolith-dotnet-tests-java-monorepo", func(t *testing.T) {
		cfg := templateScaffoldConfig(t, templateDir, "monolith", "dotnet", "java", "monorepo", false)
		ApplyTemplate(cfg)
		checkScaffoldedPipeline(t, cfg, actionlint)
	})
}

// checkoutTemplateManifest reads the checkout's own template.yaml, the file
// init fetches from GitHub at the pinned ref.
func checkoutTemplateManifest(t *testing.T, templateDir string) *config.TemplateManifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(templateDir, "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := config.ParseTemplateManifest(data, filepath.Join(templateDir, "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func templateScaffoldConfig(t *testing.T, templateDir, arch, lang, testLang, strategy string, noLegacy bool) *config.Config {
	root := t.TempDir()
	cfg := &config.Config{
		Arch: arch, RepoStrategy: strategy, TestLang: testLang,
		Owner: "acme", Repo: "shopx", FullRepo: "acme/shopx", SystemName: "shopx",
		IncludeLegacy: !noLegacy, TemplatePath: templateDir, Template: checkoutTemplateManifest(t, templateDir),
		RepoDir: filepath.Join(root, "shopx"),
	}
	if arch == "monolith" {
		cfg.Lang = lang
		if strategy == "multirepo" {
			cfg.SystemRepo, cfg.SystemFullRepo = "shopx-system", "acme/shopx-system"
			cfg.SystemRepoDir = filepath.Join(root, "shopx-system")
		}
	} else {
		cfg.Lang, cfg.BackendLang, cfg.FrontendLang = lang, lang, "typescript"
		if strategy == "multirepo" {
			cfg.BackendRepo, cfg.BackendFullRepo = "shopx-backend", "acme/shopx-backend"
			cfg.FrontendRepo, cfg.FrontendFullRepo = "shopx-frontend", "acme/shopx-frontend"
			cfg.BackendRepoDir = filepath.Join(root, "shopx-backend")
			cfg.FrontendRepoDir = filepath.Join(root, "shopx-frontend")
		}
	}
	for _, d := range []string{cfg.RepoDir, cfg.SystemRepoDir, cfg.BackendRepoDir, cfg.FrontendRepoDir} {
		if d != "" {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	return cfg
}

func checkScaffoldedPipeline(t *testing.T, cfg *config.Config, actionlint string) {
	t.Helper()
	stubOwnerType(t, "Organization\n", nil)
	WritePipelineBugWorkflow(cfg)
	want := []string{
		"_acceptance-stage-docker-compose.yml", "_acceptance-stage.yml", "_deploy-stage.yml",
		"_prod-stage.yml", "_qa-stage.yml",
		"acceptance-stage-docker-compose.yml", "acceptance-stage.yml",
		"bump-patch-version.yml", "cleanup.yml", "pipeline-bug.yml", "prod-stage.yml", "push-side.yml", "qa-signoff.yml", "qa-stage.yml",
	}
	if cfg.IncludeLegacy {
		want = append(want, "acceptance-stage-docker-compose-legacy.yml")
	}
	if cfg.RepoStrategy == "monorepo" {
		if cfg.Arch == "monolith" {
			want = append(want, "commit-stage.yml")
		} else {
			want = append(want, "backend-commit-stage.yml", "frontend-commit-stage.yml")
		}
	}
	sort.Strings(want)
	got, err := listFilesWithExt(filepath.Join(cfg.RepoDir, ".github", "workflows"), ".yml")
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		got[i] = filepath.Base(got[i])
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("workflows:\n got  %v\n want %v", got, want)
	}
	checkScaffoldedSpec(t, cfg.TemplatePath, cfg.RepoDir, cfg.TestLang)

	// Multitier QA and production pass their custom domain (optivem/gh-optivem#478).
	if cfg.Arch == "multitier" {
		for _, s := range stageDomains {
			data, err := os.ReadFile(filepath.Join(cfg.RepoDir, ".github", "workflows", s.workflow))
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(data), "domain: ${{ vars."+s.variable+" }}"); n != 1 {
				t.Errorf("%s passes vars.%s %d times, want 1", s.workflow, s.variable, n)
			}
		}
	}

	legacyWf := filepath.Join(cfg.RepoDir, ".github", "workflows", Names.DestLegacyAcceptWf)
	if data, err := os.ReadFile(legacyWf); err == nil && !strings.Contains(string(data), "schedule:") {
		t.Errorf("legacy gate has no schedule")
	}

	// Every environment the scaffolded workflows reference must be one
	// SetupEnvironments creates.
	wfDir := filepath.Join(cfg.RepoDir, ".github")
	filepath.Walk(wfDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !(strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".yaml")) {
			return nil
		}
		data, _ := os.ReadFile(path)
		if bad := unknownEnvironmentRefs(string(data)); len(bad) > 0 {
			t.Errorf("%s references environments init does not create: %v", filepath.Base(path), bad)
		}
		return nil
	})

	// No cloud setup files: `gh optivem cloud` runs the bundled copy.
	for _, f := range []string{"setup-gcp.sh", "teardown-gcp.sh", "check-prereqs.sh", "setup-custom-domains.sh", "terraform"} {
		if _, err := os.Stat(filepath.Join(cfg.RepoDir, f)); err == nil {
			t.Errorf("cloud setup file %s scaffolded; gh optivem cloud runs the bundled copy", f)
		}
	}

	// forbiddenTemplateRefs names literal template paths (docker/java/, ...). The template's
	// shared workflows also build them from expressions, e.g. _deploy-stage.yml's
	// post-deploy smoke job writes docker/${TEST_LANGUAGE}/${ARCHITECTURE}/systems.yaml
	// and sets GH_OPTIVEM_CONFIG to gh-optivem-${{ inputs.architecture }}-....yaml.
	// The scaffold flattens docker/ and system-test/ and has one gh-optivem.yaml,
	// so an expression-built per-language path left in .github/ points nowhere.
	refs := append(forbiddenTemplateRefs(cfg),
		"docker/${{", "docker/${TEST_LANGUAGE}", "system-test/${{", "system-test/${TEST_LANGUAGE}", "gh-optivem-${{")
	for _, dir := range scaffoldRepoDirs(cfg) {
		if state, unwatched := pipelines.Watched(dir); state != pipelines.WatchOK || len(unwatched) > 0 {
			t.Errorf("pipeline-bug in %s: %s, unwatched %v", filepath.Base(dir), state, unwatched)
		}
		// Only .github/: the leftover guard also flags template-path comments in
		// source and test READMEs (pre-existing, not part of the pipeline).
		for _, needle := range refs {
			if hits := files.FindInTree(filepath.Join(dir, ".github"), needle); len(hits) > 0 {
				t.Errorf("leftover %q in %s: %v", needle, filepath.Base(dir), hits)
			}
		}
		if actionlint == "" {
			continue
		}
		// actionlint resolves ./.github/workflows/* and ./.github/actions/*
		// references only inside a project, which it finds by .git.
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		wfs, _ := listFilesWithExt(filepath.Join(dir, ".github", "workflows"), ".yml")
		cmd := exec.Command(actionlint, append([]string{"-no-color"}, wfs...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("actionlint in %s: %v\n%s", dir, err, out)
		}
	}
}

// environmentRefRe matches a non-comment "environment:" key with a value on
// the same line (a job's GitHub environment, or an action input naming one)
// and captures that value. environmentBlockRefRe matches the block form
// ("environment:" then an indented "name: <env>", optivem/shop#313) and
// captures the name. An "environment:" key with neither (an action's input
// declaration) is not a reference.
var (
	environmentRefRe      = regexp.MustCompile(`(?m)^[ \t]*(?:-[ \t]*)?environment:[ \t]*([^\s#].*?)[ \t]*$`)
	environmentBlockRefRe = regexp.MustCompile(`(?m)^[ \t]*(?:-[ \t]*)?environment:[ \t]*\n[ \t]+name:[ \t]*(\S.*?)[ \t]*$`)
)

// unknownEnvironmentRefs returns the environment values in a workflow that
// are neither a SetupEnvironments name nor ${{ inputs.stage }} (which the
// shared _deploy-stage.yml gets as qa or production).
func unknownEnvironmentRefs(workflow string) []string {
	known := map[string]bool{"${{ inputs.stage }}": true}
	for _, e := range scaffoldEnvironments {
		known[e] = true
	}
	var bad []string
	refs := append(environmentRefRe.FindAllStringSubmatch(workflow, -1),
		environmentBlockRefRe.FindAllStringSubmatch(workflow, -1)...)
	for _, m := range refs {
		v := strings.Trim(m[1], `'"`)
		if !known[v] {
			bad = append(bad, v)
		}
	}
	return bad
}

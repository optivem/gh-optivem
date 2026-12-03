package steps

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/scaffolding/files"
	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
)

// TestReplaceNamespacesAndSystemNameGeneric asserts that the generic
// placeholder passes rewrite content in all text files, filenames, and
// directories for every casing variant, without needing any language-specific
// rules.
func TestReplaceNamespacesAndSystemNameGeneric(t *testing.T) {
	const owner = "sky-traveler"
	repoDir := t.TempDir()
	seedGenericFixtures(t, repoDir)

	cfg := &config.Config{
		Owner:          owner,
		OwnerLower:     owner,
		Repo:           "sky-travel",
		FullRepo:       owner + "/sky-travel",
		Arch:           "monolith",
		RepoStrategy:   "monorepo",
		RepoDir:        repoDir,
		OwnerCasings:   config.OwnerCasings(owner),
		SysNameCasings: config.SystemCasings("Sky Travel"),
	}

	ReplaceNamespaces(cfg)
	ReplaceSystemName(cfg)

	assertNoLiteralSurvives(t, repoDir, []string{
		"MyCompany", "myCompany", "my-company", "mycompany", "my_company", "MY_COMPANY",
		"MyShop", "myShop", "my-shop", "myshop", "my_shop", "MY_SHOP",
	})

	// Spot-check a handful of the rewritten values.
	expect := map[string]string{
		filepath.Join("system", "Program.cs"):                                                "SkyTraveler.SkyTravel.Monolith",
		filepath.Join("src", "main", "java", "com", "skytraveler", "skytravel", "Main.java"): "package com.skytraveler.skytravel;",
		filepath.Join("system-test", "src", "skyTravel", "dsl.ts"):                           "class SkyTravelDsl",
		filepath.Join("SkyTraveler.SkyTravel.Monolith.sln"):                                  "SkyTraveler.SkyTravel.Monolith",
		filepath.Join("sky-travel-api-driver.ts"):                                            "const skyTravelUiBaseUrl",
	}
	for rel, substr := range expect {
		full := filepath.Join(repoDir, rel)
		data, err := os.ReadFile(full)
		if err != nil {
			t.Errorf("expected file %s to exist: %v", rel, err)
			continue
		}
		if !strings.Contains(string(data), substr) {
			t.Errorf("file %s missing expected substring %q; got:\n%s", rel, substr, string(data))
		}
	}
}

func seedGenericFixtures(t *testing.T, repoDir string) {
	t.Helper()
	fixtures := map[string]string{
		// Content: .NET namespace, Java package, TS identifier.
		"system/Program.cs":                            "namespace MyCompany.MyShop.Monolith;",
		"src/main/java/com/mycompany/myshop/Main.java": "package com.mycompany.myshop;",
		"system-test/src/myShop/dsl.ts":                "class MyShopDsl {}",
		// Filenames to be renamed.
		"MyCompany.MyShop.Monolith.sln": "MyCompany.MyShop.Monolith contents",
		"my-shop-api-driver.ts":         "const myShopUiBaseUrl = '/';",
		// Env-style and snake-style variants.
		".env": "DB_PREFIX=my_shop\nAPP=MY_SHOP",
	}
	for rel, content := range fixtures {
		p := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
}

func assertNoLiteralSurvives(t *testing.T, repoDir string, literals []string) {
	t.Helper()
	filepath.Walk(repoDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		rel, _ := filepath.Rel(repoDir, path)
		content := string(data)
		for _, lit := range literals {
			if strings.Contains(content, lit) {
				t.Errorf("leftover placeholder %q in file %s", lit, rel)
			}
			if strings.Contains(rel, lit) {
				t.Errorf("leftover placeholder %q in path %s", lit, rel)
			}
		}
		return nil
	})
}

// TestRewritePublisherRefsSonar asserts the hardcoded publisher-real passes
// rewrite optivem/shop, optivem_shop, and sonar.organization for a fresh
// scaffold (owner != optivem). Covers the three Apr-23 failure fixtures plus
// the 2026-04-24 revert state where Sonar identifiers stay optivem_shop-*.
// Also exercises the system-test sonar-key suffix replacement applied next
// to ReplaceRepoReferences in apply_template.go — asserting that the
// language-suffixed -tests-{java,dotnet,typescript} forms land as the
// language-agnostic -system-test post-rewrite, matching the existing
// -monolith-<lang> / -multitier-backend-<lang> language-stripping pattern.
func TestRewritePublisherRefsSonar(t *testing.T) {
	cases := []struct {
		name string
		repo string
	}{
		{"single word", "horizon"},
		{"hyphenated two words", "blue-horizon"},
		{"multirepo backend suffix", "blue-horizon-backend"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoDir := t.TempDir()
			seedPublisherFixtures(t, repoDir)

			cfg := &config.Config{
				Owner:        "valentinajemuovic",
				OwnerLower:   "valentinajemuovic",
				Repo:         tc.repo,
				FullRepo:     "valentinajemuovic/" + tc.repo,
				Arch:         "monolith",
				RepoStrategy: "monorepo",
				RepoDir:      repoDir,
			}

			ReplaceRepoReferences(cfg)
			// Mirror apply_template.go's call alongside the existing
			// monolith/multitier sonar-key replacements: strip the
			// -tests-<lang> suffix from system-test build files.
			templates.FixupAllTextFiles(repoDir, systemTestSonarKeyReplacements())

			assertNoLiteralSurvives(t, repoDir, []string{
				"optivem/shop",
				"optivem_shop",
				"api.optivem.com",
				"@optivem/shop-system-test",
				"-tests-java",
				"-tests-dotnet",
				"-tests-typescript",
			})

			// Confirm the system-test sonar key landed in the
			// language-agnostic form. The owner_repo prefix is rewritten by
			// ReplaceRepoReferences; the suffix is rewritten by the
			// system-test sonar-key pass.
			underscoreFull := "valentinajemuovic_" + tc.repo
			expected := underscoreFull + "-system-test"
			assertLiteralPresent(t, repoDir, "system-test/java/build.gradle", expected)
			assertLiteralPresent(t, repoDir, "system-test/dotnet/run-sonar.sh", expected)
			assertLiteralPresent(t, repoDir, "system-test/typescript/run-sonar.sh", expected)
		})
	}
}

func seedPublisherFixtures(t *testing.T, repoDir string) {
	t.Helper()
	fixtures := map[string]string{
		".github/workflows/commit-stage.yml": `name: commit-stage
jobs:
  check:
    steps:
      - uses: optivem/actions/validate-env-vars-defined@v1
      - run: |
          sonar-scanner \
            -Dsonar.projectKey=optivem_shop-system \
            -Dsonar.projectName=shop-system \
            -Dsonar.organization=optivem
`,
		"docker/docker-compose.pipeline.monolith.real.yml": `services:
  system:
    image: ghcr.io/optivem/shop/system:latest
`,
		"system-test/typescript/package-lock.json": `{"name": "@optivem/shop-system-test", "version": "1.0.0"}`,
		"README.md": `See https://api.optivem.com/errors/validation`,
		// System-test build files carry per-language Sonar keys in the
		// shop template (one project per suite); scaffolded repos host
		// one suite and must collapse to the language-agnostic suffix.
		"system-test/java/build.gradle": `sonarqube {
  properties {
    property 'sonar.projectKey', 'optivem_shop-tests-java'
    property 'sonar.projectName', 'shop-tests-java'
  }
}
`,
		"system-test/dotnet/run-sonar.sh": `projectKey="optivem_shop-tests-dotnet"
projectName="shop-tests-dotnet"
`,
		"system-test/typescript/run-sonar.sh": `npx sonar-scanner \
    "-Dsonar.projectKey=optivem_shop-tests-typescript" \
    "-Dsonar.projectName=shop-tests-typescript"
`,
	}
	for rel, content := range fixtures {
		p := filepath.Join(repoDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
}

func assertLiteralPresent(t *testing.T, repoDir, rel, literal string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
	if err != nil {
		t.Errorf("read %s: %v", rel, err)
		return
	}
	if !strings.Contains(string(data), literal) {
		t.Errorf("file %s missing expected literal %q; got:\n%s", rel, literal, string(data))
	}
}

// TestContentReplacementsStripsEnvPrefix asserts that monolith/multitier
// content replacements produce pairs that strip the arch-lang prefix from
// `environment: <name>` references. Regression guard for the Apr 17 scaffolds
// where workflows shipped with `environment: monolith-dotnet-acceptance`
// instead of the bare `acceptance` expected by GitHub's environment config.
func TestContentReplacementsStripsEnvPrefix(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "monolith-dotnet acceptance",
			in:       "    environment: monolith-dotnet-acceptance\n",
			pairs:    monolithContentReplacements("dotnet", "dotnet"),
			expected: "    environment: acceptance\n",
		},
		{
			name:     "monolith-java qa",
			in:       "    environment: monolith-java-qa\n",
			pairs:    monolithContentReplacements("java", "java"),
			expected: "    environment: qa\n",
		},
		{
			name:     "monolith-typescript production",
			in:       "    environment: monolith-typescript-production\n",
			pairs:    monolithContentReplacements("typescript", "typescript"),
			expected: "    environment: production\n",
		},
		{
			name:     "multitier-dotnet acceptance",
			in:       "    environment: multitier-dotnet-acceptance\n",
			pairs:    multitierContentReplacements("dotnet", "react", "dotnet"),
			expected: "    environment: acceptance\n",
		},
		{
			name:     "multitier-java qa",
			in:       "    environment: multitier-java-qa\n",
			pairs:    multitierContentReplacements("java", "react", "java"),
			expected: "    environment: qa\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestContentReplacementsRenamesBumpPatchVersion asserts that the per-flavor
// bump-patch-version workflow name and concurrency group get rewritten to the
// scaffolded name `bump-patch-version` (matching the renamed file). Regression
// guard for student repos receiving a `bump-patch-version.yml` whose internal
// `name:` and `concurrency.group:` still reference the shop flavor variant.
func TestContentReplacementsRenamesBumpPatchVersion(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "monolith-dotnet name",
			in:       "name: monolith-dotnet-bump-patch-version\n",
			pairs:    monolithContentReplacements("dotnet", "dotnet"),
			expected: "name: bump-patch-version\n",
		},
		{
			name:     "monolith-java concurrency group",
			in:       "  group: monolith-java-bump-patch-version\n",
			pairs:    monolithContentReplacements("java", "java"),
			expected: "  group: bump-patch-version\n",
		},
		{
			name:     "monolith-typescript name",
			in:       "name: monolith-typescript-bump-patch-version\n",
			pairs:    monolithContentReplacements("typescript", "typescript"),
			expected: "name: bump-patch-version\n",
		},
		{
			name:     "multitier-dotnet name",
			in:       "name: multitier-dotnet-bump-patch-version\n",
			pairs:    multitierContentReplacements("dotnet", "react", "dotnet"),
			expected: "name: bump-patch-version\n",
		},
		{
			name:     "multitier-java concurrency group",
			in:       "  group: multitier-java-bump-patch-version\n",
			pairs:    multitierContentReplacements("java", "react", "java"),
			expected: "  group: bump-patch-version\n",
		},
		{
			name:     "multitier-typescript name",
			in:       "name: multitier-typescript-bump-patch-version\n",
			pairs:    multitierContentReplacements("typescript", "react", "typescript"),
			expected: "name: bump-patch-version\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestContentReplacementsRewritesBumpPatchVersionUsesReference is a regression
// guard for the filename form `<flavor>-bump-patch-version.yml` used inside
// `uses: ./.github/workflows/...` references in prod-stage. The first rule
// catches the lang-keyed form (when lang == testLang); this testLang-keyed
// rule covers polyglot scaffolds where the prod-stage's `uses:` line hardcodes
// the testLang flavor. Without it the scaffolded prod-stage kept the shop
// filename in its `uses:` line and `gh workflow run` failed at dispatch with
// HTTP 422 "workflow was not found". See gh-optivem run 25158207965 phase 8.
func TestContentReplacementsRewritesBumpPatchVersionUsesReference(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "monolith-dotnet uses reference",
			in:       "    uses: ./.github/workflows/monolith-dotnet-bump-patch-version.yml\n",
			pairs:    monolithContentReplacements("dotnet", "dotnet"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "monolith-java uses reference",
			in:       "    uses: ./.github/workflows/monolith-java-bump-patch-version.yml\n",
			pairs:    monolithContentReplacements("java", "java"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "monolith-typescript uses reference",
			in:       "    uses: ./.github/workflows/monolith-typescript-bump-patch-version.yml\n",
			pairs:    monolithContentReplacements("typescript", "typescript"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "multitier-dotnet uses reference",
			in:       "    uses: ./.github/workflows/multitier-dotnet-bump-patch-version.yml\n",
			pairs:    multitierContentReplacements("dotnet", "react", "dotnet"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "multitier-java uses reference",
			in:       "    uses: ./.github/workflows/multitier-java-bump-patch-version.yml\n",
			pairs:    multitierContentReplacements("java", "react", "java"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "multitier-typescript uses reference",
			in:       "    uses: ./.github/workflows/multitier-typescript-bump-patch-version.yml\n",
			pairs:    multitierContentReplacements("typescript", "react", "typescript"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		// Polyglot cases (lang != testLang). Source prod-stage is the testLang flavor
		// and references `<arch>-<testLang>-bump-patch-version.yml`, so the rewrite
		// must key off testLang, not the system lang.
		{
			name:     "monolith polyglot java/typescript uses reference",
			in:       "    uses: ./.github/workflows/monolith-typescript-bump-patch-version.yml\n",
			pairs:    monolithContentReplacements("java", "typescript"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "monolith polyglot dotnet/typescript uses reference",
			in:       "    uses: ./.github/workflows/monolith-typescript-bump-patch-version.yml\n",
			pairs:    monolithContentReplacements("dotnet", "typescript"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "multitier polyglot java/typescript uses reference",
			in:       "    uses: ./.github/workflows/multitier-typescript-bump-patch-version.yml\n",
			pairs:    multitierContentReplacements("java", "react", "typescript"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
		{
			name:     "multitier polyglot dotnet/typescript uses reference",
			in:       "    uses: ./.github/workflows/multitier-typescript-bump-patch-version.yml\n",
			pairs:    multitierContentReplacements("dotnet", "react", "typescript"),
			expected: "    uses: ./.github/workflows/bump-patch-version.yml\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestContentReplacementsFlattensDockerCLIArgs asserts that unprefixed
// docker/<testLang>/<arch>/ paths embedded in `run:` CLI args (e.g. the
// per-suite acceptance-stage workflow's `gh optivem test run --system-config
// docker/<lang>/<arch>/systems.json`) get flattened to `docker/`, matching the
// scaffolder's flattened on-disk layout. Regression guard for the per-suite
// migration in shop where these paths bypass the existing `working-directory:`
// rule.
func TestContentReplacementsFlattensDockerCLIArgs(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "monolith-dotnet --system-config",
			in:       "    run: gh optivem test run --system-config docker/dotnet/monolith/systems.yaml --test-config system-test/dotnet/tests.yaml\n",
			pairs:    monolithContentReplacements("dotnet", "dotnet"),
			expected: "    run: gh optivem test run --system-config docker/systems.yaml --test-config system-test/tests.yaml\n",
		},
		{
			name:     "monolith-java --system-config",
			in:       "    run: gh optivem test run --system-config docker/java/monolith/systems.yaml\n",
			pairs:    monolithContentReplacements("java", "java"),
			expected: "    run: gh optivem test run --system-config docker/systems.yaml\n",
		},
		{
			name:     "monolith-typescript --system-config",
			in:       "    run: gh optivem test run --system-config docker/typescript/monolith/systems.yaml\n",
			pairs:    monolithContentReplacements("typescript", "typescript"),
			expected: "    run: gh optivem test run --system-config docker/systems.yaml\n",
		},
		{
			name:     "multitier-dotnet --system-config",
			in:       "    run: gh optivem test run --system-config docker/dotnet/multitier/systems.yaml --test-config system-test/dotnet/tests.yaml\n",
			pairs:    multitierContentReplacements("dotnet", "react", "dotnet"),
			expected: "    run: gh optivem test run --system-config docker/systems.yaml --test-config system-test/tests.yaml\n",
		},
		{
			name:     "multitier-java --system-config",
			in:       "    run: gh optivem test run --system-config docker/java/multitier/systems.yaml\n",
			pairs:    multitierContentReplacements("java", "react", "java"),
			expected: "    run: gh optivem test run --system-config docker/systems.yaml\n",
		},
		{
			name:     "multitier-typescript --system-config",
			in:       "    run: gh optivem test run --system-config docker/typescript/multitier/systems.yaml\n",
			pairs:    multitierContentReplacements("typescript", "react", "typescript"),
			expected: "    run: gh optivem test run --system-config docker/systems.yaml\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestMonolithCrossLangVersionPathCollapsesToRoot asserts that for cross-lang
// monolith scaffolds (lang != testLang) the testLang-flavored
// system/monolith/<testLang>/VERSION path embedded in the testLang pipeline
// stage workflows (acceptance/qa/prod) collapses to root VERSION. Regression
// guard for scaffolded acceptance-stage shipping with `file:
// system/monolith/typescript/VERSION` against a Java monolith repo (where
// CopyDir flattened system/monolith/java/ to system/ and CopyVersion put the
// VERSION at root).
func TestMonolithCrossLangVersionPathCollapsesToRoot(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "java system, typescript tests",
			in:       "          file: system/monolith/typescript/VERSION\n",
			pairs:    monolithContentReplacements("java", "typescript"),
			expected: "          file: VERSION\n",
		},
		{
			name:     "dotnet system, java tests",
			in:       "          file: system/monolith/java/VERSION\n",
			pairs:    monolithContentReplacements("dotnet", "java"),
			expected: "          file: VERSION\n",
		},
		{
			name:     "typescript system, dotnet tests",
			in:       "          file: system/monolith/dotnet/VERSION\n",
			pairs:    monolithContentReplacements("typescript", "dotnet"),
			expected: "          file: VERSION\n",
		},
		{
			name:     "lang VERSION still collapses (commit-stage path) for cross-lang",
			in:       "          file: system/monolith/java/VERSION\n",
			pairs:    monolithContentReplacements("java", "typescript"),
			expected: "          file: VERSION\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestMultitierCrossLangVersionPathCollapsesToRoot asserts that for cross-lang
// multitier scaffolds (backendLang != testLang) the testLang-flavored
// system/multitier/<testLang>/VERSION path embedded in the testLang pipeline
// stage workflows (acceptance/qa/prod) collapses to root VERSION. Regression
// guard for scaffolded acceptance-stage shipping with `file:
// system/multitier/typescript/VERSION` against a Java multitier repo (where
// CopyDir flattened system/multitier/java/ to system/ and CopyVersion put the
// VERSION at root).
func TestMultitierCrossLangVersionPathCollapsesToRoot(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "java backend, typescript tests",
			in:       "          file: system/multitier/typescript/VERSION\n",
			pairs:    multitierContentReplacements("java", "react", "typescript"),
			expected: "          file: VERSION\n",
		},
		{
			name:     "dotnet backend, java tests",
			in:       "          file: system/multitier/java/VERSION\n",
			pairs:    multitierContentReplacements("dotnet", "react", "java"),
			expected: "          file: VERSION\n",
		},
		{
			name:     "typescript backend, dotnet tests",
			in:       "          file: system/multitier/dotnet/VERSION\n",
			pairs:    multitierContentReplacements("typescript", "react", "dotnet"),
			expected: "          file: VERSION\n",
		},
		{
			name:     "backendLang VERSION still collapses (commit-stage path) for cross-lang",
			in:       "          file: system/multitier/java/VERSION\n",
			pairs:    multitierContentReplacements("java", "react", "typescript"),
			expected: "          file: VERSION\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestSystemPrefixDropReplacementsCollapsesPerComponent3SegmentTags asserts
// that systemPrefixDropReplacements collapses 3-segment per-component
// release-tag prefixes (introduced when multitier prod-stage started
// publishing per-component git tags alongside the flavor tag) — both in
// `tag:` step inputs (prod-stage publish-tag) and in `value:` JSON entries
// (bump-patch-version git-tag signal).
func TestSystemPrefixDropReplacementsCollapsesPerComponent3SegmentTags(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name:     "multitier-backend-dotnet tag in prod-stage",
			in:       "          tag: multitier-backend-dotnet-v${{ steps.x.outputs.backend }}\n",
			pairs:    systemPrefixDropReplacements("multitier-backend-dotnet"),
			expected: "          tag: v${{ steps.x.outputs.backend }}\n",
		},
		{
			name:     "multitier-frontend-react tag in prod-stage",
			in:       "          tag: multitier-frontend-react-v${{ steps.x.outputs.frontend }}\n",
			pairs:    systemPrefixDropReplacements("multitier-frontend-react"),
			expected: "          tag: v${{ steps.x.outputs.frontend }}\n",
		},
		{
			name:     "multitier-backend-java git-tag value in bump-patch-version",
			in:       `              {"path": "system/multitier/backend-java/VERSION", "value": "multitier-backend-java-v"}` + "\n",
			pairs:    systemPrefixDropReplacements("multitier-backend-java"),
			expected: `              {"path": "system/multitier/backend-java/VERSION", "value": "v"}` + "\n",
		},
		{
			name: "multi-prefix variadic call collapses both backend and frontend",
			in: `              {"path": "system/multitier/backend-typescript/VERSION", "value": "multitier-backend-typescript-v"},
              {"path": "system/multitier/frontend-react/VERSION",     "signal": "git-tag", "value": "multitier-frontend-react-v"}` + "\n",
			pairs: systemPrefixDropReplacements(
				"multitier-typescript",
				"multitier-backend-typescript",
				"multitier-frontend-react",
			),
			expected: `              {"path": "system/multitier/backend-typescript/VERSION", "value": "v"},
              {"path": "system/multitier/frontend-react/VERSION",     "signal": "git-tag", "value": "v"}` + "\n",
		},
		{
			name:     "2-segment monolith form unchanged (regression guard)",
			in:       "          tag: monolith-typescript-v${{ steps.x.outputs.version }}\n",
			pairs:    systemPrefixDropReplacements("monolith-typescript"),
			expected: "          tag: v${{ steps.x.outputs.version }}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestMultitierPrefixDropAndContentReplacementsOrderingFixesPartialMatch
// asserts that prepending systemPrefixDropReplacements (with the 3-segment
// per-component prefixes) before multitierContentReplacements collapses
// "multitier-backend-{lang}-v" / "multitier-frontend-react-v" to "v" instead
// of letting the bare "multitier-backend-{lang}" → "backend" /
// "multitier-frontend-react" → "frontend" rules in
// multitierContentReplacements partial-match them into "backend-v" /
// "frontend-v". Mirrors the call-site composition in applyMultitierMonorepo
// and applyMultitierMultirepo (root repo).
func TestMultitierPrefixDropAndContentReplacementsOrderingFixesPartialMatch(t *testing.T) {
	cases := []struct {
		name         string
		in           string
		backendLang  string
		frontendLang string
		testLang     string
		expected     string
	}{
		{
			name:         "multitier-dotnet bump-patch-version git-tag values",
			in:           `              {"path": "system/multitier/backend-dotnet/VERSION", "value": "multitier-backend-dotnet-v"},` + "\n              " + `{"path": "system/multitier/frontend-react/VERSION",  "signal": "git-tag", "value": "multitier-frontend-react-v"}` + "\n",
			backendLang:  "dotnet",
			frontendLang: "react",
			testLang:     "dotnet",
			expected:     `              {"path": "backend/VERSION", "value": "v"},` + "\n              " + `{"path": "frontend/VERSION",  "signal": "git-tag", "value": "v"}` + "\n",
		},
		{
			name:         "multitier-typescript prod-stage per-component publish-tag",
			in:           "          tag: multitier-backend-typescript-v${{ steps.x.outputs.backend }}\n          tag: multitier-frontend-react-v${{ steps.x.outputs.frontend }}\n",
			backendLang:  "typescript",
			frontendLang: "react",
			testLang:     "typescript",
			expected:     "          tag: v${{ steps.x.outputs.backend }}\n          tag: v${{ steps.x.outputs.frontend }}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Compose pairs in the same order as applyMultitierMonorepo /
			// applyMultitierMultirepo: prefix-drops first, then content.
			pairs := append(
				systemPrefixDropReplacements(
					"multitier-"+tc.testLang,
					"multitier-backend-"+tc.backendLang,
					"multitier-frontend-"+tc.frontendLang,
				),
				multitierContentReplacements(tc.backendLang, tc.frontendLang, tc.testLang)...,
			)
			got := tc.in
			for _, p := range pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestOptivemConfigRewritesFlattensCommitStageConfig asserts that the commit-
// stage GH_OPTIVEM_CONFIG name — which shop keys by the backend/system language,
// not testLang — is flattened to the canonical gh-optivem.yaml for polyglot
// scaffolds (lang/backendLang != testLang). Regression guard for the reported
// incidents: multitier run 28102942986 (gh-optivem-multitier-java.yaml left in
// backend + frontend commit-stage) and the monolith second-hop run 28113696564
// (gh-optivem-monolith-java.yaml). Before the all-langs rewrite, the testLang-
// keyed rule missed these and the scaffolded commit stage failed at runtime with
// "no gh-optivem.yaml at <per-flavor-name>".
func TestOptivemConfigRewritesFlattensCommitStageConfig(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			// backend=java, tests=typescript. The backend commit-stage names the
			// config gh-optivem-multitier-java.yaml; the frontend commit-stage
			// hardcodes the same java name. Both must flatten.
			name:     "multitier polyglot java/typescript commit-stage config",
			in:       "  GH_OPTIVEM_CONFIG: gh-optivem-multitier-java.yaml\n",
			pairs:    multitierContentReplacements("java", "react", "typescript"),
			expected: "  GH_OPTIVEM_CONFIG: gh-optivem.yaml\n",
		},
		{
			name:     "monolith polyglot java/typescript commit-stage config (CI incident)",
			in:       "  GH_OPTIVEM_CONFIG: gh-optivem-monolith-java.yaml\n",
			pairs:    monolithContentReplacements("java", "typescript"),
			expected: "  GH_OPTIVEM_CONFIG: gh-optivem.yaml\n",
		},
		{
			// The single legacy file is testLang-keyed; the legacy rule stays
			// testLang-keyed and must still map to the legacy canonical name.
			name:     "monolith legacy config still maps to legacy canonical",
			in:       "  GH_OPTIVEM_CONFIG: gh-optivem-monolith-typescript-legacy.yaml\n",
			pairs:    monolithContentReplacements("java", "typescript"),
			expected: "  GH_OPTIVEM_CONFIG: gh-optivem.legacy.yaml\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// TestMonolithFullApplyFlattensConfigNoSystemResidual exercises the real two-pass
// ordering used by the monolith apply paths (content pass, then the Sonar-key
// pass) against an on-disk commit-stage workflow carrying shop's
// gh-optivem-monolith-java.yaml. It asserts the config is flattened to
// gh-optivem.yaml and — crucially — that the post-Sonar-mangle residual
// gh-optivem-system.yaml never appears (the Sonar pass rewrites "-monolith-java"
// -> "-system", so a name surviving the content pass would mangle into it).
func TestMonolithFullApplyFlattensConfigNoSystemResidual(t *testing.T) {
	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, ".github/workflows/commit-stage.yml",
		"  GH_OPTIVEM_CONFIG: gh-optivem-monolith-java.yaml\n")

	// Mirror applyMonolith*'s pass ordering.
	templates.FixupWorkflowContent(repoDir, monolithContentReplacements("java", "typescript"))
	templates.FixupAllTextFiles(repoDir, monolithSonarKeyReplacements("java"))

	assertNoLiteralSurvives(t, repoDir, []string{
		"gh-optivem-monolith-java.yaml",
		"gh-optivem-system.yaml",
	})
	assertLiteralPresent(t, repoDir, ".github/workflows/commit-stage.yml", "gh-optivem.yaml")
}

// TestMultitierForbiddenRefsCatchesResidualConfig asserts that the broadened
// guardrail flags a per-flavor multitier config name that escaped the content
// pass — turning this class of bug into a scaffold-time hard failure rather than
// a CI-time surprise. Simulates the regression by writing the un-rewritten name
// directly, then scanning with the real forbidden-refs list.
func TestMultitierForbiddenRefsCatchesResidualConfig(t *testing.T) {
	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, ".github/workflows/backend-commit-stage.yml",
		"  GH_OPTIVEM_CONFIG: gh-optivem-multitier-java.yaml\n")

	hits := scanForbiddenRefs(repoDir, multitierForbiddenRefs("java", "react", "typescript"))
	if !slices.Contains(hits, "gh-optivem-multitier-java") {
		t.Errorf("expected forbidden-ref scan to catch residual gh-optivem-multitier-java; hits=%v", hits)
	}
}

// TestMonolithForbiddenRefsCatchesPostMangleResidual asserts the monolith
// guardrail catches the *post-Sonar-mangle* residual. checkNoTemplateRefs runs
// after the Sonar-key pass, so a monolith-java config name surviving the content
// pass reaches the guardrail already rewritten to gh-optivem-system.yaml — which
// the per-lang gh-optivem-monolith-<lang> needles do not match. Only the explicit
// gh-optivem-system.yaml needle catches it. Regression guard for run 28113696564.
func TestMonolithForbiddenRefsCatchesPostMangleResidual(t *testing.T) {
	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, ".github/workflows/commit-stage.yml",
		"  GH_OPTIVEM_CONFIG: gh-optivem-monolith-java.yaml\n")
	// Simulate a content-pass regression: only the Sonar-key pass runs, mangling
	// "-monolith-java" -> "-system".
	templates.FixupAllTextFiles(repoDir, monolithSonarKeyReplacements("java"))
	assertLiteralPresent(t, repoDir, ".github/workflows/commit-stage.yml", "gh-optivem-system.yaml")

	hits := scanForbiddenRefs(repoDir, monolithForbiddenRefs("java", "typescript"))
	if !slices.Contains(hits, "gh-optivem-system.yaml") {
		t.Errorf("expected monolithForbiddenRefs to catch post-mangle gh-optivem-system.yaml; hits=%v", hits)
	}
}

// writeRepoFile writes content to repoDir/rel, creating parent dirs.
func writeRepoFile(t *testing.T, repoDir, rel, content string) {
	t.Helper()
	p := filepath.Join(repoDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// scanForbiddenRefs mirrors checkNoTemplateRefs' detection without its Fatalf:
// it returns the subset of needles that have at least one hit under repoDir.
func scanForbiddenRefs(repoDir string, refs []string) []string {
	var hits []string
	for _, needle := range refs {
		if len(files.FindInTree(repoDir, needle)) > 0 {
			hits = append(hits, needle)
		}
	}
	return hits
}

// TestMonolithDockerComposeReplacementsIncludesFlywayPath asserts that the
// monolith compose replacement set rewrites shop's
// ../../../system/db/migrations Flyway sidecar volume mount to the scaffold
// layout's ../db/migrations. Regression guard for the meta-v1.0.89 Flyway
// adoption: without this rule the db-migrate sidecar mounts a path that
// overshoots two levels above the repo and reports "No migrations found".
func TestMonolithDockerComposeReplacementsIncludesFlywayPath(t *testing.T) {
	in := "      - ../../../system/db/migrations:/migrations:ro\n"
	expected := "      - ../db/migrations:/migrations:ro\n"
	got := in
	for _, p := range monolithDockerComposeReplacements("java", "java") {
		got = strings.ReplaceAll(got, p[0], p[1])
	}
	if got != expected {
		t.Errorf("got  %q\nwant %q", got, expected)
	}
}

// TestMultitierDockerComposeReplacementsIncludesFlywayPath is the multitier
// counterpart of the above. Same shape, same target — db-migrate runs in every
// compose variant regardless of language.
func TestMultitierDockerComposeReplacementsIncludesFlywayPath(t *testing.T) {
	in := "      - ../../../system/db/migrations:/migrations:ro\n"
	expected := "      - ../db/migrations:/migrations:ro\n"
	got := in
	for _, p := range multitierDockerComposeReplacements("java", "react", "java") {
		got = strings.ReplaceAll(got, p[0], p[1])
	}
	if got != expected {
		t.Errorf("got  %q\nwant %q", got, expected)
	}
}

// TestDockerComposeReplacementsRewriteExternalSystemsContext asserts that both
// compose replacement sets rewrite the simulators' bare build context
// (context: ../../../external-systems, no trailing slash) as well as the
// slash-suffixed volume mounts. Left unrewritten, the context resolves above
// the scaffolded repo and buildx bake refuses the build with
// `additional privileges requested: pass "--allow=fs.read=/tmp"`.
func TestDockerComposeReplacementsRewriteExternalSystemsContext(t *testing.T) {
	in := "      context: ../../../external-systems\n" +
		"      - ../../../external-systems/stubs:/home/wiremock\n"
	expected := "      context: ../external-systems\n" +
		"      - ../external-systems/stubs:/home/wiremock\n"
	sets := map[string][][2]string{
		"monolith":  monolithDockerComposeReplacements("java", "java"),
		"multitier": multitierDockerComposeReplacements("java", "react", "java"),
	}
	for arch, pairs := range sets {
		got := in
		for _, p := range pairs {
			got = strings.ReplaceAll(got, p[0], p[1])
		}
		if got != expected {
			t.Errorf("%s: got  %q\nwant %q", arch, got, expected)
		}
	}
}

// TestFlywayPathReplacementsRewritesAndIsIdempotent asserts that the Java
// test-config Flyway location rewrites from the shop's two-levels-up form to
// the scaffold's one-level-up form, and that a second pass over the already-
// rewritten content is a no-op (idempotency — the rule must not match its
// own output and double-shorten the path).
func TestFlywayPathReplacementsRewritesAndIsIdempotent(t *testing.T) {
	in := "  flyway:\n    locations: filesystem:../../db/migrations\n"
	expected := "  flyway:\n    locations: filesystem:../db/migrations\n"

	pairs := flywayPathReplacements()
	got := in
	for _, p := range pairs {
		got = strings.ReplaceAll(got, p[0], p[1])
	}
	if got != expected {
		t.Errorf("first pass got  %q\nwant %q", got, expected)
	}

	// Idempotency: applying the same replacements to the already-rewritten
	// content must not change it. Catches a class of bug where the
	// replacement's target is a substring of its source.
	second := got
	for _, p := range pairs {
		second = strings.ReplaceAll(second, p[0], p[1])
	}
	if second != expected {
		t.Errorf("second pass changed result\nfirst:  %q\nsecond: %q", got, second)
	}
}

// TestSimulatorContextPathReplacementsRewritesAndIsIdempotent asserts that
// the Java build.gradle's externalSimulatorImage docker-build workingDir
// rewrites from shop's three-levels-up form to the scaffold's one-level-up
// form, and that a second pass over the already-rewritten content is a
// no-op.
func TestSimulatorContextPathReplacementsRewritesAndIsIdempotent(t *testing.T) {
	in := "\tworkingDir = file(\"${rootDir}/../../..\")\n"
	expected := "\tworkingDir = file(\"${rootDir}/..\")\n"

	pairs := simulatorContextPathReplacements()
	got := applyPairs(in, pairs)
	if got != expected {
		t.Errorf("first pass got  %q\nwant %q", got, expected)
	}

	second := applyPairs(got, pairs)
	if second != expected {
		t.Errorf("second pass changed result\nfirst:  %q\nsecond: %q", got, second)
	}
}

// TestMultitierFullApplyRewritesSimulatorContextBothLayouts asserts that
// simulatorContextPathReplacements, applied the way applyMultitierMonorepo
// and applyMultitierMultirepo wire it in, rewrites the scaffolded
// backend/build.gradle in both layouts and leaves no trace of the
// unrewritten shop-depth literal. Regression guard for the multitier
// monorepo/multirepo external-simulator docker-context bug.
func TestMultitierFullApplyRewritesSimulatorContextBothLayouts(t *testing.T) {
	gradleContent := "\tworkingDir = file(\"${rootDir}/../../..\")\n" +
		"\tcommandLine 'docker', 'build', '-t', 'myshop/external-system-simulators:contract-test', 'external-systems/simulators'\n"

	cases := []struct {
		name string
		rel  string
	}{
		{"monorepo", "backend/build.gradle"},
		{"multirepo backend repo", "backend/build.gradle"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoDir := t.TempDir()
			writeRepoFile(t, repoDir, tc.rel, gradleContent)

			templates.FixupAllTextFiles(repoDir, simulatorContextPathReplacements())

			assertLiteralPresent(t, repoDir, tc.rel, `file("${rootDir}/..")`)
			assertNoLiteralSurvives(t, repoDir, []string{`file("${rootDir}/../../..")`})
		})
	}
}

// TestMultirepoBackendRepoGetsExternalSimulators asserts that copyExternals,
// wired into applyMultitierMultirepo's backend-repo block, lands
// external-systems/simulators/ (the externalSimulatorImage docker-build
// context) in the split backend repo. Regression guard: before this call
// was added, the split backend repo built its contract-test image against a
// docker context that did not exist in the repo at all.
func TestMultirepoBackendRepoGetsExternalSimulators(t *testing.T) {
	shop := t.TempDir()
	writeRepoFile(t, shop, "external-systems/simulators/Dockerfile", "FROM node:20\n")

	bDir := t.TempDir()
	copyExternals(shop, bDir)

	assertLiteralPresent(t, bDir, "external-systems/simulators/Dockerfile", "FROM node:20")
}

// TestCopyExternalsIncludesErpImages guards the shared docker context: the
// simulator and stub Dockerfiles COPY erp-images/ (product photos), so a
// scaffolded repo without it fails to build both images.
func TestCopyExternalsIncludesErpImages(t *testing.T) {
	shop := t.TempDir()
	writeRepoFile(t, shop, "external-systems/erp-images/HP-15.jpg", "jpeg")

	dst := t.TempDir()
	copyExternals(shop, dst)

	assertLiteralPresent(t, dst, "external-systems/erp-images/HP-15.jpg", "jpeg")
}

// TestMultirepoBackendAndFrontendReplacementsCollapseGitTagValue asserts
// that the backendReplacements / frontendReplacements lists composed in
// applyMultitierMultirepo (per-component repo path) collapse the 3-segment
// "multitier-backend-{lang}-v" / "multitier-frontend-react-v" git-tag value
// in bump-patch-version.yml to "v". Without the prepended
// systemPrefixDropReplacements call, the bare "multitier-backend-{lang}" →
// "backend" rule would partial-match and leave a "backend-v" fragment.
func TestMultirepoBackendAndFrontendReplacementsCollapseGitTagValue(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pairs    [][2]string
		expected string
	}{
		{
			name: "backend repo (multitier-backend-dotnet)",
			in:   `              {"path": "system/multitier/backend-dotnet/VERSION", "value": "multitier-backend-dotnet-v"}` + "\n",
			// Mirrors backendReplacements composition in applyMultitierMultirepo.
			pairs: append(
				systemPrefixDropReplacements("multitier-backend-dotnet"),
				[2]string{"multitier-backend-dotnet-commit-stage", "backend-commit-stage"},
				[2]string{"system/multitier/backend-dotnet", "backend"},
				[2]string{"multitier-backend-dotnet", "backend"},
				[2]string{"backend-bump-patch-version", "bump-patch-version"},
			),
			expected: `              {"path": "backend/VERSION", "value": "v"}` + "\n",
		},
		{
			name: "frontend repo (multitier-frontend-react)",
			in:   `              {"path": "system/multitier/frontend-react/VERSION", "value": "multitier-frontend-react-v"}` + "\n",
			// Mirrors frontendReplacements composition in applyMultitierMultirepo.
			pairs: append(
				systemPrefixDropReplacements("multitier-frontend-react"),
				[2]string{"multitier-frontend-react-commit-stage", "frontend-commit-stage"},
				[2]string{"system/multitier/frontend-react", "frontend"},
				[2]string{"multitier-frontend-react", "frontend"},
				[2]string{"frontend-bump-patch-version", "bump-patch-version"},
			),
			expected: `              {"path": "frontend/VERSION", "value": "v"}` + "\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			for _, p := range tc.pairs {
				got = strings.ReplaceAll(got, p[0], p[1])
			}
			if got != tc.expected {
				t.Errorf("got  %q\nwant %q", got, tc.expected)
			}
		})
	}
}

// applyPairs applies every replacement pair to s, left to right.
func applyPairs(s string, pairs [][2]string) string {
	for _, p := range pairs {
		s = strings.ReplaceAll(s, p[0], p[1])
	}
	return s
}

// TestTsMigrationsPathRewriteFlattensToRepoRoot asserts that the TypeScript
// MIGRATIONS_DIR literal both shop helpers carry today (4 `../` up to
// system/db/migrations) is shortened to 3, which is what the flattened scaffold
// needs to reach its repo-root db/migrations. Both arches share one literal
// since shop moved the multitier helper into test/support/migrations.ts, so one
// rule covers both. The strings below are copied verbatim from shop:
//
//	system/multitier/backend-typescript/test/support/migrations.ts
//	system/monolith/typescript/src/__tests__/db.integration.spec.ts
//
// Regression guard for the scaffold shipping backend/test/support/migrations.ts
// pointing one level above the repo root, which failed the multitier/monorepo/
// typescript smoke with ENOENT on scandir db/migrations.
func TestTsMigrationsPathRewriteFlattensToRepoRoot(t *testing.T) {
	const (
		multitierIn = "const MIGRATIONS_DIR = path.resolve(__dirname, '../../../../db/migrations');\n"
		monolithIn  = "const MIGRATIONS_DIR = path.resolve(__dirname, '../../../../db/migrations');\n"
		want        = "const MIGRATIONS_DIR = path.resolve(__dirname, '../../../db/migrations');\n"
	)

	r := tsMigrationsPathReplacements()

	// Both shop helpers: 4→3 up.
	if got := applyPairs(multitierIn, r); got != want {
		t.Errorf("multitier rewrite got  %q\nwant %q", got, want)
	}
	if got := applyPairs(monolithIn, r); got != want {
		t.Errorf("monolith rewrite got  %q\nwant %q", got, want)
	}

	// Idempotent: the quote-anchored pattern no longer matches after one pass,
	// so repeated application (monorepo repoDir, multirepo bDir) can't
	// double-shorten the path.
	if got := applyPairs(want, r); got != want {
		t.Errorf("rewrite not idempotent: %q", got)
	}

	// Unrelated db/migrations paths stay untouched: the compose sidecar mount
	// and the Flyway locations are rewritten by their own rules.
	const composeMount = "      - ../db/migrations:/migrations:ro\n"
	if got := applyPairs(composeMount, r); got != composeMount {
		t.Errorf("compose mount corrupted: %q", got)
	}
	const flyway = "    locations: filesystem:../db/migrations\n"
	if got := applyPairs(flyway, r); got != flyway {
		t.Errorf("flyway locations corrupted: %q", got)
	}
}

// TestDotnetContractsPathRewriteOnFlatten asserts that the .NET provider-
// verification pact path in BackendPactVerificationTest.cs is shortened from the
// shop's seven `../` (backend-dotnet/Tests/bin/Debug/net8.0 → shop root contracts/)
// to the scaffold's five `../` (backend/Tests/... → flattened repo root contracts/),
// that the rewrite is idempotent, and that it is wired through a .cs-scoped fixup —
// FixupSourceFiles (.java/.ts/.tsx only) must leave .cs untouched. A regression on
// any of these reproduces the runtime failure
//
//	Failed to load pact '/home/runner/work/contracts/frontend-backend.json'
//
// (seven `../` from the flattened repo overshoots two levels above the repo root).
func TestDotnetContractsPathRewriteOnFlatten(t *testing.T) {
	const (
		shopLine = `            "../../../../../../../contracts/frontend-backend.json"));` + "\n"
		// Two levels shallower after the flatten swaps backend-dotnet/ for backend/.
		scaffoldLine = `            "../../../../../contracts/frontend-backend.json"));` + "\n"
	)

	// 1. Unit: the helper shortens 7→5 and is idempotent.
	dn := dotnetContractsPathReplacements()
	if got := applyPairs(shopLine, dn); got != scaffoldLine {
		t.Errorf("dotnet rewrite got %q\nwant %q", got, scaffoldLine)
	}
	if got := applyPairs(scaffoldLine, dn); got != scaffoldLine {
		t.Errorf("dotnet rewrite not idempotent: %q", got)
	}

	// 2. Why a dedicated rule (not just adding .cs to FixupSourceFiles): the
	//    Java/React rule ../../../contracts→../contracts is a suffix of the deeper
	//    .NET path, so it is NOT idempotent on it — one pass coincidentally yields
	//    the correct 5×, but a second over-shortens to a broken 3×. The dedicated
	//    7→5 rule has no such overlap and stays stable on re-application.
	jOnce := applyPairs(shopLine, contractsPathReplacements())
	jTwice := applyPairs(jOnce, contractsPathReplacements())
	if jTwice == scaffoldLine {
		t.Fatalf("expected the Java rule to be non-idempotent on the .NET path, but it stayed stable")
	}

	// 3. End-to-end on a temp tree: a .cs file is rewritten by FixupDotnetSourceFiles
	//    but left untouched by FixupSourceFiles (which covers only .java/.ts/.tsx).
	dir := t.TempDir()
	csPath := filepath.Join(dir, "BackendPactVerificationTest.cs")
	if err := os.WriteFile(csPath, []byte(shopLine), 0o644); err != nil {
		t.Fatal(err)
	}

	templates.FixupSourceFiles(dir, contractsPathReplacements())
	if got, _ := os.ReadFile(csPath); string(got) != shopLine {
		t.Errorf("FixupSourceFiles must not touch .cs, but file changed to:\n%q", got)
	}

	templates.FixupDotnetSourceFiles(dir, dotnetContractsPathReplacements())
	if got, _ := os.ReadFile(csPath); string(got) != scaffoldLine {
		t.Errorf("FixupDotnetSourceFiles got %q\nwant %q", got, scaffoldLine)
	}
}

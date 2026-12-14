package steps

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/scaffolding/templates"
)

// shopRealmMountCompose is a compose file in shop's per-lang/arch layout
// (docker/<lang>/<arch>/) with the Keycloak realm mount shop's compose files
// carried before shop moved the shared services into docker/shared/compose.yml.
// The scaffold still rewrites this literal (keycloakRealmPathReplacements), so
// the test keeps a fixture of it rather than reading a sibling shop checkout
// whose compose files no longer contain it.
const shopRealmMountCompose = "services:\n  keycloak:\n    volumes:\n      - ../../keycloak/shop-realm.json:/opt/keycloak/data/import/shop-realm.json:ro\n"

// scaffoldComposeFixture mimics the scaffold's docker/ layout: the flattened
// compose file plus the shared docker/keycloak copy.
func scaffoldComposeFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	writeRepoFile(t, repo, Names.TargetDockerDir+"/docker-compose.local.stub.yml", shopRealmMountCompose)
	writeRepoFile(t, repo, Names.TargetDockerDir+"/keycloak/shop-realm.json", "{}")
	return repo
}

func TestKeycloakRealmMountsResolveAfterRewrite(t *testing.T) {
	for _, lang := range []string{"java", "dotnet", "typescript"} {
		for _, arch := range []string{"monolith", "multitier"} {
			t.Run(lang+"/"+arch, func(t *testing.T) {
				repo := scaffoldComposeFixture(t)

				// Before the rewrite, shop's literal escapes the repo.
				before, err := findKeycloakRealmMountViolations(repo)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(before) != 1 || before[0].Literal != "../../keycloak/shop-realm.json" {
					t.Fatalf("want 1 violation for shop's realm mount before the rewrite, got %+v", before)
				}

				var pairs [][2]string
				if arch == "monolith" {
					pairs = monolithDockerComposeReplacements(lang, lang)
				} else {
					pairs = multitierDockerComposeReplacements(lang, "react", lang)
				}
				templates.FixupDockerComposeContent(repo, pairs)

				after, err := findKeycloakRealmMountViolations(repo)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(after) != 0 {
					t.Errorf("want no violations after rewrite, got %+v", after)
				}
			})
		}
	}
}

func TestFindKeycloakRealmMountViolationsMissingRealm(t *testing.T) {
	repo := t.TempDir()
	compose := "services:\n  keycloak:\n    volumes:\n      - ./keycloak/shop-realm.json:/opt/keycloak/data/import/shop-realm.json:ro\n"
	writeRepoFile(t, repo, "docker/docker-compose.local.stub.yml", compose)

	violations, err := findKeycloakRealmMountViolations(repo)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(violations) != 1 || violations[0].Literal != "./keycloak/shop-realm.json" {
		t.Fatalf("want 1 violation for the missing realm, got %+v", violations)
	}

	if err := os.MkdirAll(filepath.Join(repo, "docker", "keycloak"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, repo, "docker/keycloak/shop-realm.json", "{}")
	violations, err = findKeycloakRealmMountViolations(repo)
	if err != nil || len(violations) != 0 {
		t.Errorf("want clean once the realm exists, got %+v, err %v", violations, err)
	}
}

package steps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	shopSharedCompose = "services:\n  keycloak:\n    volumes:\n      - ../keycloak/shop-realm.json:/opt/keycloak/data/import/shop-realm.json:ro\n" +
		"  db-migrate:\n    volumes:\n      - ../../system/db/migrations:/migrations:ro\n"
	shopStackCompose = "include:\n  - ../../shared/compose.yml\nservices:\n  system:\n    extends:\n      file: ../../shared/compose.yml\n      service: wiremock\n"
)

// fakeShopSharedCompose is a shop checkout with the shared compose file, one
// per-stack compose file that includes it and the shared Keycloak realm.
func fakeShopSharedCompose(t *testing.T, withRealm bool) string {
	t.Helper()
	shop := t.TempDir()
	writeRepoFile(t, shop, "docker/shared/compose.yml", shopSharedCompose)
	writeRepoFile(t, shop, "docker/java/monolith/docker-compose.local.stub.yml", shopStackCompose)
	writeRepoFile(t, shop, "system-test/java/README.md", "x")
	if withRealm {
		writeRepoFile(t, shop, "docker/keycloak/shop-realm.json", "{}")
	}
	return shop
}

func TestCopySystemTests_CarriesSharedCompose(t *testing.T) {
	shop := fakeShopSharedCompose(t, true)
	repo := t.TempDir()
	copySystemTests(shop, repo, "java", "single", "java", false)

	shared := filepath.Join(repo, "docker", "shared", "compose.yml")
	data, err := os.ReadFile(shared)
	if err != nil {
		t.Fatalf("shared compose not scaffolded: %v", err)
	}
	if !strings.Contains(string(data), "../../db/migrations:/migrations") || strings.Contains(string(data), "system/db/migrations") {
		t.Errorf("shared compose migrations mount not rewritten:\n%s", data)
	}
	stack, _ := os.ReadFile(filepath.Join(repo, "docker", "docker-compose.local.stub.yml"))
	if strings.Contains(string(stack), "../../shared/compose.yml") || strings.Count(string(stack), "./shared/compose.yml") != 2 {
		t.Errorf("include and extends not pointed at ./shared/compose.yml:\n%s", stack)
	}
	violations, err := findKeycloakRealmMountViolations(repo)
	if err != nil || len(violations) != 0 {
		t.Errorf("includes and realm mount should resolve, got %+v, %v", violations, err)
	}
}

func TestVerifyKeycloakRealmMounts_SharedComposeMissingRealmFails(t *testing.T) {
	shop := fakeShopSharedCompose(t, false)
	repo := t.TempDir()
	copySystemTests(shop, repo, "java", "single", "java", false)

	violations, err := findKeycloakRealmMountViolations(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 1 || violations[0].Literal != "../keycloak/shop-realm.json" {
		t.Errorf("want 1 violation for the shared compose's missing realm mount, got %+v", violations)
	}
}

func TestVerifyKeycloakRealmMounts_MissingIncludeFails(t *testing.T) {
	repo := t.TempDir()
	writeRepoFile(t, repo, "docker/docker-compose.local.stub.yml", shopStackCompose)
	violations, err := findKeycloakRealmMountViolations(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 2 {
		t.Errorf("want 2 unresolved shared-compose references, got %+v", violations)
	}
}

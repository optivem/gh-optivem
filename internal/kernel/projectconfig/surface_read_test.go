package projectconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func touchFile(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// system.surface-paths, when set, is the surface as written (any
// architecture); nothing is discovered.
func TestSystemSurfaceReadPaths_ConfiguredKeyWins(t *testing.T) {
	root := t.TempDir()
	touchFile(t, root, "system/monolith/java/src/controller/OrderController.java")
	c := &Config{System: System{Architecture: ArchMonolith, Path: "system/monolith/java",
		SurfacePaths: []string{"system/monolith/java/src/api/*.java"}}}
	if got := c.SystemSurfaceReadPaths(root); !slices.Equal(got, []string{"system/monolith/java/src/api/*.java"}) {
		t.Errorf("got %q, want the configured surface", got)
	}
}

// Monolith default: the API route and UI page directories and the API route
// files under system.path; services, domain, persistence and the system's own
// tests stay out.
func TestSystemSurfaceReadPaths_MonolithDefault(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{
		"system/monolith/java/src/main/java/shop/controller/OrderController.java",
		"system/monolith/java/src/main/java/shop/web/ProductController.java",
		"system/monolith/java/src/main/resources/templates/order.html",
		"system/monolith/java/src/main/java/shop/service/OrderService.java",
		"system/monolith/java/src/main/java/shop/repository/OrderRepository.java",
		"system/monolith/java/src/test/java/shop/controller/OrderControllerTest.java",
		"system/monolith/java/node_modules/x/routes/r.js",
	} {
		touchFile(t, root, f)
	}
	c := &Config{System: System{Architecture: ArchMonolith, Path: "system/monolith/java"}}
	want := []string{
		"system/monolith/java/src/main/java/shop/controller",
		"system/monolith/java/src/main/java/shop/web/ProductController.java",
		"system/monolith/java/src/main/resources/templates",
	}
	if got := c.SystemSurfaceReadPaths(root); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Multitier default: API routes from the backend, UI pages from the frontend;
// a frontend `controllers` folder is not API surface, a backend `pages` folder
// is not UI surface.
func TestSystemSurfaceReadPaths_MultitierDefault(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{
		"system/multitier/backend/src/Controllers/OrdersController.cs",
		"system/multitier/backend/src/pages/x.cs",
		"system/multitier/backend/src/Services/OrderService.cs",
		"system/multitier/frontend/src/pages/Order.tsx",
		"system/multitier/frontend/src/controllers/x.ts",
		"system/multitier/frontend/src/state/store.ts",
	} {
		touchFile(t, root, f)
	}
	c := &Config{System: System{Architecture: ArchMultitier,
		Backend:  TierSpec{Path: "system/multitier/backend"},
		Frontend: TierSpec{Path: "system/multitier/frontend"}}}
	want := []string{"system/multitier/backend/src/Controllers", "system/multitier/frontend/src/pages"}
	if got := c.SystemSurfaceReadPaths(root); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A tier that is not under the repo root (a multi-repo sibling) and a nil
// config contribute nothing.
func TestSystemSurfaceReadPaths_NothingFound(t *testing.T) {
	c := &Config{System: System{Architecture: ArchMonolith, Path: "system/missing"}}
	if got := c.SystemSurfaceReadPaths(t.TempDir()); len(got) != 0 {
		t.Errorf("got %q, want none", got)
	}
	var nilCfg *Config
	if got := nilCfg.SystemSurfaceReadPaths("."); got != nil {
		t.Errorf("nil config: got %q", got)
	}
}

// The optional key parses from gh-optivem.yaml (strict decoding knows it), and
// a config without it still loads (existing configs are unaffected).
func TestSystemSurfacePaths_YAML(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "shop", "gh-optivem-monolith-java.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parse(src, "monolith-java"); err != nil {
		t.Fatalf("config without surface-paths: %v", err)
	}
	withKey := []byte(strings.Replace(string(src), "    db-migration-path: system/db/migrations\n",
		"    db-migration-path: system/db/migrations\n    surface-paths: [system/monolith/java/src/main/java/shop/controller]\n", 1))
	cfg, err := parse(withKey, "monolith-java+surface")
	if err != nil {
		t.Fatalf("config with surface-paths: %v", err)
	}
	if !slices.Equal(cfg.System.SurfacePaths, []string{"system/monolith/java/src/main/java/shop/controller"}) {
		t.Errorf("SurfacePaths = %q", cfg.System.SurfacePaths)
	}
}

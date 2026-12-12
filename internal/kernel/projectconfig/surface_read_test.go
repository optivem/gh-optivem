package projectconfig

import (
	"fmt"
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
	if got := mustSurface(t, c, root); !slices.Equal(got, []string{"system/monolith/java/src/api/*.java"}) {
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
	if got := mustSurface(t, c, root); !slices.Equal(got, want) {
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
	if got := mustSurface(t, c, root); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A tier that is not under the repo root (a multi-repo sibling) and a nil
// config contribute nothing.
func TestSystemSurfaceReadPaths_NothingFound(t *testing.T) {
	c := &Config{System: System{Architecture: ArchMonolith, Path: "system/missing"}}
	if got := mustSurface(t, c, t.TempDir()); len(got) != 0 {
		t.Errorf("got %q, want none", got)
	}
	var nilCfg *Config
	if got := mustSurface(t, nilCfg, "."); got != nil {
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

func mustSurface(t *testing.T, c *Config, root string) []string {
	t.Helper()
	got, err := c.SystemSurfaceReadPaths(root)
	if err != nil {
		t.Fatalf("SystemSurfaceReadPaths: %v", err)
	}
	return got
}

// A configured entry that would open the whole system is an error naming the
// entry, never an allow-all; entries inside a tier path are fine.
func TestSystemSurfaceReadPaths_RejectsEntriesOpeningTheSystem(t *testing.T) {
	sys := System{Architecture: ArchMonolith, Path: "system/monolith/java", DbMigrationPath: "system/db/migrations"}
	for _, e := range []string{"**", "*", ".", "./", "", "system/monolith/java", "system/monolith/java/", "system", "system/*",
		"system/**/controller", "system/db/migrations", "system/db", "/etc", "../other"} {
		c := &Config{System: sys}
		c.System.SurfacePaths = []string{"system/monolith/java/src/controller", e}
		_, err := c.SystemSurfaceReadPaths(t.TempDir())
		if err == nil {
			t.Errorf("entry %q: no error, want a config error", e)
			continue
		}
		if !strings.Contains(err.Error(), "system.surface-paths") || !strings.Contains(err.Error(), fmt.Sprintf("%q", e)) {
			t.Errorf("entry %q: error %q must name the key and the entry", e, err)
		}
	}
	mt := &Config{System: System{Architecture: ArchMultitier, Backend: TierSpec{Path: "backend"}, Frontend: TierSpec{Path: "frontend"},
		SurfacePaths: []string{"frontend"}}}
	if _, err := mt.SystemSurfaceReadPaths("."); err == nil {
		t.Error("multitier: the frontend tier path itself must be rejected")
	}
	ok := &Config{System: sys}
	ok.System.SurfacePaths = []string{"system/monolith/java/src/*/controller", "system/monolith/java/src/main/resources/templates"}
	if _, err := ok.SystemSurfaceReadPaths("."); err != nil {
		t.Errorf("entries inside the system path: %v", err)
	}
}

func TestSystemImplementationPaths(t *testing.T) {
	mt := &Config{System: System{Architecture: ArchMultitier, Backend: TierSpec{Path: "backend"}, Frontend: TierSpec{Path: "frontend"}}}
	if got := strings.Join(mt.SystemImplementationPaths(), ","); got != "backend,frontend" {
		t.Errorf("multitier: %q", got)
	}
	ms := &Config{System: System{Architecture: ArchMicroservices, Frontend: TierSpec{Path: "web"},
		BackendServices: map[string]TierSpec{"orders": {Path: "svc/orders"}, "billing": {Path: "svc/billing"}}}}
	if got := strings.Join(ms.SystemImplementationPaths(), ","); got != "web,svc/billing,svc/orders" {
		t.Errorf("microservices: %q", got)
	}
	mono := &Config{System: System{Architecture: ArchMonolith, Path: "system"}}
	if got := strings.Join(mono.SystemImplementationPaths(), ","); got != "system" {
		t.Errorf("monolith: %q", got)
	}
	var nilCfg *Config
	if nilCfg.SystemImplementationPaths() != nil {
		t.Error("nil config must yield nil")
	}
}

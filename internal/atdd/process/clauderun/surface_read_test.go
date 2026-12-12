package clauderun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// optivem/gh-optivem#285 item 3: characterize's acceptance test agent
// (write-legacy-acceptance-tests, optivem/gh-optivem#309) may read the
// system's outside surface (an API route, a UI page) and nothing else of the
// system. Its real flow scope, the default surface the driver wires in, and
// the path hook decide one allowed surface read and one refused
// implementation read.
func TestAcceptanceTestAgent_ReadsOnlyTheSystemSurface(t *testing.T) {
	eng, err := process.Load()
	if err != nil {
		t.Fatal(err)
	}
	read, write, ok := eng.Scope("write-legacy-acceptance-tests")
	if !ok {
		t.Fatal("write-legacy-acceptance-tests declares no scope")
	}
	root := t.TempDir()
	const sys = "system/monolith/java"
	route := sys + "/src/main/java/shop/controller/OrderController.java"
	page := sys + "/src/main/resources/templates/order.html"
	service := sys + "/src/main/java/shop/service/OrderService.java"
	for _, f := range []string{route, page, service} {
		full := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &projectconfig.Config{System: projectconfig.System{Architecture: projectconfig.ArchMonolith, Path: sys}}
	placeholders := map[string]string{
		"system-path":                  sys,
		"system-db-migration-path":     "system/db/migrations",
		"use-cases-path":               "docs/use-cases",
		"at-test":                      "system-test/at",
		"dsl-port":                     "system-test/dsl/port",
		"dsl-core":                     "system-test/dsl/core",
		"system-driver-port":           "system-test/driver/port",
		"system-driver-adapter":        "system-test/driver/adapter",
		"system-driver-adapter-shared": "system-test/driver/adapter/shared",
		"external-system-driver-port":  "system-test/driver/port/external",
		"common":                       "system-test/common",
		"common-domain":                "system-test/common/domain",
	}
	p, err := buildPathPolicy(Options{
		RepoPath: root, ScopeRead: read, ScopeWrite: write, Placeholders: placeholders,
		SurfaceReadPaths: mustSurface(t, cfg, root),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{route, page} {
		if code, msg := runHook(t, p, hookPayload(t, root, "Read", map[string]any{"file_path": filepath.Join(root, f)})); code != 0 {
			t.Errorf("Read %s (outside surface): exit %d (%s), want 0", f, code, msg)
		}
	}
	code, msg := runHook(t, p, hookPayload(t, root, "Read", map[string]any{"file_path": filepath.Join(root, service)}))
	if code != 2 {
		t.Fatalf("Read %s (implementation): exit %d, want 2 (refused)", service, code)
	}
	for _, want := range []string{"inside the system's implementation", sys + "/src/main/java/shop/controller", sys + "/src/main/resources/templates"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal %q lacks %q (it names the surface the agent may read)", msg, want)
		}
	}
}

func mustSurface(t *testing.T, cfg *projectconfig.Config, root string) []string {
	t.Helper()
	paths, err := cfg.SystemSurfaceReadPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// When the step may read the surface but none was found, the refusal says to
// set system.surface-paths, and the flag reaches the hook command.
func TestPathHook_SurfaceNotFoundRefusalSaysSetSurfacePaths(t *testing.T) {
	root := t.TempDir()
	opts := Options{RepoPath: root, ScopeRead: []string{"at-test"}, ScopeWrite: []string{"at-test"},
		Placeholders: map[string]string{"at-test": "system-test/at", "system-path": "system"}, SurfaceNotFound: true}
	p, err := buildPathPolicy(opts)
	if err != nil {
		t.Fatal(err)
	}
	code, msg := runHook(t, p, hookPayload(t, root, "Read", map[string]any{"file_path": filepath.Join(root, "system/src/Service.java")}))
	if code != 2 || !strings.Contains(msg, "set system.surface-paths") {
		t.Errorf("exit %d, refusal %q; want 2 and the system.surface-paths hint", code, msg)
	}
	settings, err := HookSettingsJSON("/bin/gh-optivem", p)
	if err != nil || !strings.Contains(settings, "--surface-not-found") {
		t.Errorf("hook settings %q (err %v) lack --surface-not-found", settings, err)
	}
	// A found surface carries no hint.
	opts.SurfaceReadPaths = []string{"system/src/api"}
	if p, _ := buildPathPolicy(opts); p.SurfaceNotFound {
		t.Error("SurfaceNotFound set although a surface was found")
	}
}

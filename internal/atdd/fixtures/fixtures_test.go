package fixtures

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/preflight"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestFixtures_CoverRequiredShapes pins the fixture set the ATDD release gate
// relies on: the shop shape in both architectures (fixture A) and the
// black-box legacy shape (fixture B).
func TestFixtures_CoverRequiredShapes(t *testing.T) {
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, f := range all {
		have[f.Name] = true
	}
	for _, want := range []string{
		"shop/gh-optivem-monolith-java.yaml",
		"shop/gh-optivem-multitier-java.yaml",
		"ep/gh-optivem.yaml",
	} {
		if !have[want] {
			t.Errorf("fixture %s missing from testdata/", want)
		}
	}
}

// TestFixtures_ConfigValidates loads every fixture config through the same
// load + Validate path `gh optivem config validate` uses.
func TestFixtures_ConfigValidates(t *testing.T) {
	for _, f := range mustAll(t) {
		t.Run(f.Name, func(t *testing.T) {
			if _, err := f.Load(); err != nil {
				t.Fatalf("config load/validate: %v", err)
			}
		})
	}
}

// TestFixtures_PathKeysResolveToFixtureDirs resolves every path-shaped
// placeholder key (Family A, Family B, registry-projected, tier, defaulted)
// through the scope-layer resolver the runtime uses, and checks each resolved
// path is a directory in the fixture tree. Optional keys may resolve to
// nothing. Per-channel adapter members and the per-channel system surface are
// checked the same way.
func TestFixtures_PathKeysResolveToFixtureDirs(t *testing.T) {
	for _, f := range mustAll(t) {
		t.Run(f.Name, func(t *testing.T) {
			cfg, err := f.Load()
			if err != nil {
				t.Fatalf("config load/validate: %v", err)
			}
			checkPathKeys(t, f, cfg)
			for ch, p := range cfg.SystemTest.SystemDriverAdapterChannels {
				assertFixtureDir(t, f, "system-test.system-driver-adapter-channels."+ch, p)
			}
			checkSystemSurfaces(t, f, cfg)
		})
	}
}

func checkPathKeys(t *testing.T, f Fixture, cfg *projectconfig.Config) {
	t.Helper()
	for _, key := range pathKeys(cfg) {
		paths, err := actions.ResolveLayerPaths([]string{key}, cfg)
		if err != nil {
			t.Errorf("path key %s: %v", key, err)
			continue
		}
		if createdOnDemand(key) {
			// The use cases and guidelines folders start absent and are
			// created by the first agent that writes them; they only
			// need to resolve.
			if len(paths) == 0 {
				t.Errorf("path key %s resolved to nothing (it has a default)", key)
			}
			continue
		}
		for _, p := range paths {
			assertFixtureDir(t, f, key, p)
		}
	}
}

func checkSystemSurfaces(t *testing.T, f Fixture, cfg *projectconfig.Config) {
	t.Helper()
	for _, ch := range append([]string{""}, cfg.ExecutionChannels()...) {
		surface, ok := cfg.SystemSurfacePaths(ch)
		if !ok {
			t.Errorf("system surface for channel %q does not resolve", ch)
			continue
		}
		for _, p := range surface {
			assertFixtureDir(t, f, "system surface ("+ch+")", p)
		}
	}
}

// TestFixtures_PreflightPasses runs the real preflight against each staged
// fixture with the embedded process engine wired (scope-resolution sweep,
// scope-block render, suite existence, effective-suite resolution) and every
// network-touching check stubbed to "exists".
func TestFixtures_PreflightPasses(t *testing.T) {
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("load process engine: %v", err)
	}
	for _, f := range mustAll(t) {
		t.Run(f.Name, func(t *testing.T) {
			cfg, err := f.Load()
			if err != nil {
				t.Fatalf("config load/validate: %v", err)
			}
			root, err := f.Stage(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			opts := preflight.Options{
				Cwd:                root,
				Engine:             eng,
				RepoExists:         func(context.Context, string) (bool, error) { return true, nil },
				SonarOrgExists:     func(context.Context, string) (bool, error) { return true, nil },
				SonarProjectExists: func(context.Context, string) (bool, error) { return true, nil },
				BoardURLOK:         func(context.Context, string) error { return nil },
				MissingEnvVars:     func() ([]string, error) { return nil, nil },
				ClaudeCheck:        func(context.Context) error { return nil },
			}
			if err := preflight.Run(context.Background(), cfg, opts); err != nil {
				t.Fatalf("preflight: %v", err)
			}
		})
	}
}

func mustAll(t *testing.T) []Fixture {
	t.Helper()
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// pathKeys returns every path-shaped scope key the runtime can resolve
// against cfg: the Family A, registry-projected, tier and defaulted key sets,
// the canonical Family B keys, and any extra Family B key the config declares.
func pathKeys(cfg *projectconfig.Config) []string {
	set := map[string]bool{}
	for _, m := range []map[string]bool{
		atdd.FamilyAPathKeysInScope,
		atdd.ExternalRegistryPathKeysInScope,
		atdd.TierPathKeysInScope,
		atdd.GuidelinesPathKeysInScope,
		atdd.UseCasesPathKeysInScope,
	} {
		for k := range m {
			set[k] = true
		}
	}
	for _, k := range projectconfig.CanonicalPathKeys() {
		set[k] = true
	}
	for k := range cfg.SystemTest.Paths {
		set[k] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func createdOnDemand(key string) bool {
	return atdd.GuidelinesPathKeysInScope[key] || atdd.UseCasesPathKeysInScope[key] || key == projectconfig.PrototypePathKey
}

func assertFixtureDir(t *testing.T, f Fixture, key, rel string) {
	t.Helper()
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "..") {
		t.Errorf("%s: %q is not a repo-relative path", key, rel)
		return
	}
	info, err := os.Stat(filepath.Join(f.Dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Errorf("%s: %s: %v", key, rel, err)
		return
	}
	if !info.IsDir() {
		t.Errorf("%s: %s is not a directory", key, rel)
	}
}

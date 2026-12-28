package projectconfig

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// SurfacePathsKey is the optional system.surface-paths key: the system's
// outside surface (API routes, UI pages) a test-side agent may read.
const SurfacePathsKey = "surface-paths"

// apiSurfaceDirs and uiSurfaceDirs are the directory names (lower case) that
// hold a system's API routes and UI pages in the common stacks: Spring and
// ASP.NET controllers, Express/Nest routes, server-rendered views and
// templates, and SPA pages.
var (
	apiSurfaceDirs = map[string]bool{"controller": true, "controllers": true, "routes": true, "router": true, "routers": true, "endpoints": true}
	uiSurfaceDirs  = map[string]bool{"pages": true, "views": true, "templates": true, "routes": true}
	// apiSurfaceFileSuffixes match API route files outside such a directory
	// (e.g. a Spring OrderController.java in a `web` package), on the base
	// name without its extension, lower case.
	apiSurfaceFileSuffixes = []string{"controller", "endpoints", "routes", "router"}
	// surfaceSkipDirs are never searched: build output, dependencies and the
	// system's own tests.
	surfaceSkipDirs = map[string]bool{".git": true, "node_modules": true, "bin": true, "obj": true, "build": true, "target": true, "dist": true, "out": true, ".next": true, "vendor": true, "test": true, "tests": true, "__tests__": true}
)

// SystemSurfaceReadPaths returns the system's outside surface (API routes and
// UI pages) as repo-relative paths, for the PreToolUse path hook's read
// allow-list (optivem/gh-optivem#285). system.surface-paths wins when set;
// each entry is checked by validateSurfacePath (an entry that would open the
// whole system is an error, never an allow-all). Otherwise the default per
// architecture is found under repoRoot:
//
//   - monolith: the API route and UI page directories (and API route files)
//     under system.path;
//   - multitier: the API ones under system.backend.path, the UI ones under
//     system.frontend.path;
//   - microservices: the API ones under every backend service's path, the UI
//     ones under system.frontend.path.
//
// A tier path that does not exist under repoRoot (a multi-repo sibling clone)
// contributes nothing. The result is sorted and has no duplicates; empty
// means the whole implementation stays hidden.
func (c *Config) SystemSurfaceReadPaths(repoRoot string) ([]string, error) {
	if c == nil {
		return nil, nil
	}
	if len(c.System.SurfacePaths) > 0 {
		for _, e := range c.System.SurfacePaths {
			if err := c.validateSurfacePath(e); err != nil {
				return nil, err
			}
		}
		return append([]string(nil), c.System.SurfacePaths...), nil
	}
	if repoRoot == "" {
		repoRoot = "."
	}
	set := map[string]bool{}
	add := func(tier string, api, ui bool) {
		if strings.TrimSpace(tier) == "" {
			return
		}
		for _, p := range findSurface(repoRoot, tier, api, ui) {
			set[p] = true
		}
	}
	switch c.System.Architecture {
	case ArchMonolith:
		add(c.System.Path, true, true)
	case ArchMultitier:
		add(c.System.Backend.Path, true, false)
		add(c.System.Frontend.Path, false, true)
	case ArchMicroservices:
		for _, svc := range c.System.BackendServices {
			add(svc.Path, true, false)
		}
		add(c.System.Frontend.Path, false, true)
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// SystemTier is one part of the system's code, and the repo it is in.
type SystemTier struct{ Key, Path, Repo string }

// SystemTiers returns every tier of the system that has a path, whatever the
// architecture: system, system.backend, system.frontend, and then the backend
// services by name. Key is its place in gh-optivem.yaml. Nil receiver → nil.
func (c *Config) SystemTiers() []SystemTier {
	if c == nil {
		return nil
	}
	tiers := []SystemTier{
		{"system", c.System.Path, c.System.Repo},
		{"system.backend", c.System.Backend.Path, c.System.Backend.Repo},
		{"system.frontend", c.System.Frontend.Path, c.System.Frontend.Repo},
	}
	names := make([]string, 0, len(c.System.BackendServices))
	for name := range c.System.BackendServices {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		svc := c.System.BackendServices[name]
		tiers = append(tiers, SystemTier{"system.backend-services." + name, svc.Path, svc.Repo})
	}
	var out []SystemTier
	for _, t := range tiers {
		if t.Path = strings.TrimSpace(t.Path); t.Path != "" {
			out = append(out, t)
		}
	}
	return out
}

// SystemImplementationPaths returns every non-empty tier path of the system,
// whatever the architecture: system.path, system.backend.path,
// system.frontend.path and every backend service's path, in that order with
// no duplicates. The PreToolUse path hook hides all of them from a test-side
// agent (optivem/gh-optivem#338), so an agent dispatched for one channel
// cannot read another tier's implementation. Nil receiver → nil.
func (c *Config) SystemImplementationPaths() []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range c.SystemTiers() {
		if !seen[t.Path] {
			seen[t.Path] = true
			out = append(out, t.Path)
		}
	}
	return out
}

// validateSurfacePath rejects a system.surface-paths entry that would open
// the system's whole implementation: an empty or bare wildcard entry (`*`,
// `**`, `.`), an absolute or escaping path, or one whose literal part (the
// segments before the first glob character) is the system path (any tier),
// system.db-migration-path or an ancestor of one. An entry inside a tier
// path (its routes or pages folder) is what the key is for.
func (c *Config) validateSurfacePath(entry string) error {
	e := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(entry))), "./")
	lit := surfaceLiteralPrefix(e)
	bad := func(why string) error {
		return fmt.Errorf("system.%s entry %q %s; list only the system's API route and UI page paths (e.g. <system path>/src/.../controller)", SurfacePathsKey, entry, why)
	}
	if lit == "." || lit == "" {
		return bad("would let the test agent read the whole repository")
	}
	if path.IsAbs(e) || lit == ".." || strings.HasPrefix(lit, "../") {
		return bad("is not a repo-relative path inside the repository")
	}
	protected := []string{c.System.Path, c.System.Backend.Path, c.System.Frontend.Path, c.System.DbMigrationPath}
	for _, svc := range c.System.BackendServices {
		protected = append(protected, svc.Path)
	}
	for _, p := range protected {
		p = strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(p))), "./")
		if p == "" || p == "." {
			continue
		}
		if lit == p || strings.HasPrefix(p, lit+"/") {
			return bad(fmt.Sprintf("covers %s, the system's implementation, not only its outside surface", p))
		}
	}
	return nil
}

// surfaceLiteralPrefix returns the leading segments of e before the first
// segment holding a glob character ("." when the first one does).
func surfaceLiteralPrefix(e string) string {
	var keep []string
	for _, seg := range strings.Split(e, "/") {
		if strings.ContainsAny(seg, "*?[") {
			break
		}
		keep = append(keep, seg)
	}
	if len(keep) == 0 {
		return "."
	}
	return strings.Join(keep, "/")
}

// findSurface walks tier (repo-relative) under repoRoot and returns the
// repo-relative, slash-form surface directories and API route files. A
// matched directory covers everything under it, so the walk does not descend
// into it.
func findSurface(repoRoot, tier string, api, ui bool) []string {
	var out []string
	base := filepath.Join(repoRoot, filepath.FromSlash(tier))
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == base {
				return filepath.SkipAll
			}
			return nil
		}
		name := strings.ToLower(d.Name())
		rel, relErr := filepath.Rel(repoRoot, p)
		if relErr != nil {
			return nil
		}
		rel = path.Clean(filepath.ToSlash(rel))
		if d.IsDir() {
			if p == base {
				return nil
			}
			if surfaceSkipDirs[name] {
				return filepath.SkipDir
			}
			if (api && apiSurfaceDirs[name]) || (ui && uiSurfaceDirs[name]) {
				out = append(out, rel)
				return filepath.SkipDir
			}
			return nil
		}
		if api && d.Type().IsRegular() {
			stem := strings.TrimSuffix(name, path.Ext(name))
			for _, suf := range apiSurfaceFileSuffixes {
				if strings.HasSuffix(stem, suf) {
					out = append(out, rel)
					break
				}
			}
		}
		return nil
	})
	return out
}

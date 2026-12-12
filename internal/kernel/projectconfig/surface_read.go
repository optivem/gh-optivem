package projectconfig

import (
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
// allow-list (optivem/gh-optivem#285). system.surface-paths wins when set.
// Otherwise the default per architecture is found under repoRoot:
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
func (c *Config) SystemSurfaceReadPaths(repoRoot string) []string {
	if c == nil {
		return nil
	}
	if len(c.System.SurfacePaths) > 0 {
		return append([]string(nil), c.System.SurfacePaths...)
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
	return out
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

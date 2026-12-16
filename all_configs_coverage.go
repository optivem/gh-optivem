package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The coverage check of `compile --all-configs`: the fan-out is only as
// complete as the set of configs, so a project directory no config names
// would be compiled by nobody while the summary still says every config
// passed. Before compiling, every project directory must be claimed by some
// config (legacy included: a legacy config declares coverage too), and
// every path a config declares must exist.

// coverageProjectGlobs are where project directories live, relative to the
// repo root.
var coverageProjectGlobs = []string{"system/monolith/*", "system/multitier/*", "system-test/*", "external-systems/*"}

// coveragePathPrefixes mark a config value as a project path.
var coveragePathPrefixes = []string{"system/", "system-test/", "external-systems/"}

// projectBuildFiles mark a directory as a project; a directory holding none
// (e.g. a VERSION-only marker) is not one.
var projectBuildFiles = []string{"build.gradle*", "package.json", "*.csproj", "*.sln", "*.slnx"}

// declaredConfigPaths returns every scalar value of the config at path that
// is a project path (starts with a coveragePathPrefixes entry).
func declaredConfigPaths(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	var out []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode {
			v := strings.TrimSuffix(strings.TrimSpace(n.Value), "/")
			for _, p := range coveragePathPrefixes {
				if strings.HasPrefix(v, p) {
					out = append(out, v)
					break
				}
			}
			return
		}
		for i, c := range n.Content {
			// A mapping's keys are names, not paths.
			if n.Kind == yaml.MappingNode && i%2 == 0 {
				continue
			}
			walk(c)
		}
	}
	walk(&doc)
	return out, nil
}

func isProjectDir(d string) bool {
	for _, pat := range projectBuildFiles {
		if m, _ := filepath.Glob(filepath.Join(d, pat)); len(m) > 0 {
			return true
		}
	}
	return false
}

// checkConfigCoverage compares the project directories under root with the
// paths the configs declare, both ways, and returns an error naming every
// uncovered project and every declared path that does not exist.
func checkConfigCoverage(root string, configs []string) error {
	var declared []string
	var missing []string
	for _, cfg := range configs {
		paths, err := declaredConfigPaths(cfg)
		if err != nil {
			return err
		}
		for _, p := range paths {
			declared = append(declared, p)
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
				missing = append(missing, filepath.Base(cfg)+" -> "+p)
			}
		}
	}
	if len(declared) == 0 {
		return fmt.Errorf("coverage check: no project paths in any %s", allConfigsGlob)
	}
	var uncovered []string
	for _, g := range coverageProjectGlobs {
		dirs, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(g)))
		for _, d := range dirs {
			if info, err := os.Stat(d); err != nil || !info.IsDir() || !isProjectDir(d) {
				continue
			}
			rel, _ := filepath.Rel(root, d)
			rel = filepath.ToSlash(rel)
			if !pathCovered(rel, declared) {
				uncovered = append(uncovered, rel)
			}
		}
	}
	if len(uncovered) == 0 && len(missing) == 0 {
		return nil
	}
	sort.Strings(uncovered)
	sort.Strings(missing)
	var b strings.Builder
	b.WriteString(allConfigsGlob + " coverage does not match the repo layout.")
	if len(uncovered) > 0 {
		b.WriteString("\n  Project directories claimed by no config (compile --all-configs would never compile them):")
		for _, d := range uncovered {
			b.WriteString("\n    " + d)
		}
		b.WriteString("\n  Fix: add the path to a config, or give a project with no system under test its own config with 'kind: component'.")
	}
	if len(missing) > 0 {
		b.WriteString("\n  Configs declaring a path that does not exist:")
		for _, p := range missing {
			b.WriteString("\n    " + p)
		}
		b.WriteString("\n  Fix: update the path in the config, or drop the entry.")
	}
	return fmt.Errorf("%s", b.String())
}

// pathCovered reports whether dir is a declared path or holds one.
func pathCovered(dir string, declared []string) bool {
	for _, p := range declared {
		if p == dir || strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

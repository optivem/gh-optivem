// Package hooks holds the logic behind the git hooks gh optivem installs.
//
// The pre-commit hook (`gh optivem hooks install --pre-commit`) reads the
// projects declared in gh-optivem.yaml, picks the ones whose files are staged,
// and runs each one's compile command. Any failure blocks the commit.
package hooks

import (
	"fmt"
	"io"
	"strings"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// Project is one compilable unit declared in gh-optivem.yaml: a tier (system,
// backend, frontend, a backend service, system-test) or a kind: component
// project's component. Path is relative to the directory holding
// gh-optivem.yaml, with forward slashes; "" or "." is that directory itself.
type Project struct {
	Name string
	Path string
	Lang string
}

// Projects lists the compilable projects declared in cfg, in a fixed order:
// component, system (monolith), backend, frontend, backend services (sorted by
// name), system-test. Undeclared tiers are left out.
func Projects(cfg *projectconfig.Config) []Project {
	if cfg == nil {
		return nil
	}
	var out []Project
	add := func(name string, t projectconfig.TierSpec) {
		if t.IsEmpty() {
			return
		}
		out = append(out, Project{Name: name, Path: cleanPath(t.Path), Lang: t.Lang})
	}
	if cfg.IsComponent() {
		name := cfg.Component.Name
		if name == "" {
			name = "component"
		}
		add(name, projectconfig.TierSpec{Path: cfg.Component.Path, Repo: cfg.Component.Repo, Lang: cfg.Component.Lang})
	}
	add("system", projectconfig.TierSpec{Path: cfg.System.Path, Repo: cfg.System.Repo, Lang: cfg.System.Lang})
	add("backend", cfg.System.Backend)
	add("frontend", cfg.System.Frontend)
	for _, name := range cfg.BackendServiceNames() {
		add("backend-services/"+name, cfg.System.BackendServices[name])
	}
	add("system-test", cfg.SystemTest)
	return out
}

// Compiler runs one project's compile command and reports its failure.
type Compiler func(p Project) error

// Run compiles every project in order with compile, writing one line per
// project to out. It runs them all, so one run shows every failing project,
// and returns an error naming the failed ones (nil when all passed).
func Run(projects []Project, compile Compiler, out io.Writer) error {
	var failed []string
	for _, p := range projects {
		fmt.Fprintf(out, "gh-optivem pre-commit: compiling %s (%s) in %s\n", p.Name, p.Lang, displayPath(p.Path))
		if err := compile(p); err != nil {
			fmt.Fprintf(out, "gh-optivem pre-commit: %s failed: %v\n", p.Name, err)
			failed = append(failed, p.Name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("pre-commit: compile failed for %s; commit blocked", strings.Join(failed, ", "))
	}
	return nil
}

// cleanPath normalises a config path to forward slashes with no leading "./"
// or trailing "/"; the config directory itself becomes "".
func cleanPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "./")
	}
	p = strings.TrimRight(p, "/")
	if p == "." {
		return ""
	}
	return p
}

func displayPath(p string) string {
	if p == "" {
		return "."
	}
	return p
}

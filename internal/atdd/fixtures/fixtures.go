// Package fixtures locates and stages the ATDD fixture projects under the
// module's testdata/ directory: each is a gh-optivem.yaml plus the minimal
// directory tree it describes. The deterministic ATDD checks (config validate,
// path resolution, preflight, prompt render dry-run) run against every
// fixture config, so a newer ATDD is exercised against the project shapes it
// must support without any LLM call or network access.
package fixtures

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// Fixture is one gh-optivem.yaml config inside a fixture project tree. One
// tree may carry several configs (shop ships one per architecture and
// system-test language), all describing the same on-disk layout.
type Fixture struct {
	// Name is "<project>/<config file>", e.g. "shop/gh-optivem-monolith-java.yaml".
	Name string
	// Dir is the absolute path of the fixture project tree in testdata/.
	Dir string
	// ConfigFile is the config file name inside Dir.
	ConfigFile string
}

// TestdataDir returns the module's testdata/ directory, found by walking up
// from the working directory to the directory holding go.mod.
func TestdataDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("fixtures: getwd: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			td := filepath.Join(dir, "testdata")
			if info, err := os.Stat(td); err != nil || !info.IsDir() {
				return "", fmt.Errorf("fixtures: module root %s has no testdata/ directory", dir)
			}
			return td, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("fixtures: no go.mod found above the working directory")
		}
		dir = parent
	}
}

// All returns every fixture config (testdata/<project>/gh-optivem*.yaml),
// sorted by name. It errors when none is found, so a moved testdata/ tree
// fails the checks instead of silently skipping them.
func All() ([]Fixture, error) {
	td, err := TestdataDir()
	if err != nil {
		return nil, err
	}
	matches, err := filepath.Glob(filepath.Join(td, "*", "gh-optivem*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("fixtures: glob: %w", err)
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("fixtures: no testdata/*/gh-optivem*.yaml under %s", td)
	}
	out := make([]Fixture, 0, len(matches))
	for _, m := range matches {
		dir := filepath.Dir(m)
		file := filepath.Base(m)
		out = append(out, Fixture{Name: filepath.Base(dir) + "/" + file, Dir: dir, ConfigFile: file})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Load parses and validates the fixture's config the way `gh optivem config
// validate` and the ATDD driver do (schema rules plus the engine-derived
// task-prompts rule).
func (f Fixture) Load() (*projectconfig.Config, error) {
	return configcheck.LoadFromPath(filepath.Join(f.Dir, f.ConfigFile))
}

// Stage copies the fixture project tree into dest/<project> and marks it as a
// git clone (an empty .git directory, which testdata/ cannot carry), so the
// repo locator and preflight treat it like a real local clone outside this
// module's own repository. Placeholder .gitkeep files are not copied. Returns
// the staged project root.
func (f Fixture) Stage(dest string) (string, error) {
	root := filepath.Join(dest, filepath.Base(f.Dir))
	err := filepath.WalkDir(f.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(f.Dir, p)
		if err != nil {
			return err
		}
		target := filepath.Join(root, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.EqualFold(d.Name(), ".gitkeep") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		return "", fmt.Errorf("fixtures: stage %s: %w", f.Name, err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		return "", fmt.Errorf("fixtures: stage %s: mark git clone: %w", f.Name, err)
	}
	return root, nil
}

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// LangsFromConfigs returns the languages the configs at paths use, sorted and
// deduped: every tier's lang (system, backend, frontend, backend services,
// system tests) and a kind: component config's component. Only languages
// with a toolchain check (java, dotnet, typescript) are returned. The files
// are read leniently, without schema validation: deriving the toolchain must
// not fail on a config that `config validate` would reject.
func LangsFromConfigs(paths []string) ([]string, error) {
	seen := map[string]bool{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var cfg projectconfig.Config
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(p), err)
		}
		for _, l := range configLangs(&cfg) {
			if IsValidLang(l) {
				seen[l] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for l := range seen {
		out = append(out, l)
	}
	sort.Strings(out)
	return out, nil
}

// configLangs lists every lang field of cfg, empty ones included.
func configLangs(cfg *projectconfig.Config) []string {
	s := cfg.System
	langs := []string{s.Lang, s.Backend.Lang, s.Frontend.Lang, cfg.SystemTest.Lang, cfg.Component.Lang}
	for _, t := range s.BackendServices {
		langs = append(langs, t.Lang)
	}
	return langs
}

// config_migrate_suites.go holds the `config migrate` step that merges a
// latest/legacy config pair (gh-optivem-<x>.yaml and gh-optivem-<x>-legacy.yaml,
// which differ only in system-test.config) into the one config: the latest
// file gains system-test.suites (latest, legacy) and the legacy file is
// removed. A pair that differs anywhere else is kept apart on purpose (a whole
// parallel test setup, e.g. its own dsl-core path): both files stay and each
// is migrated as a config of its own.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// legacyPairOf returns the latest and legacy config of the pair path belongs
// to: gh-optivem-<x>.yaml and gh-optivem-<x>-legacy.yaml.
func legacyPairOf(path string) (latest, legacy string) {
	if strings.HasSuffix(path, legacyConfigSuffix) {
		return strings.TrimSuffix(path, legacyConfigSuffix) + ".yaml", path
	}
	return path, strings.TrimSuffix(path, ".yaml") + legacyConfigSuffix
}

// fileExists reports whether path names an existing file.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// mergeLegacyPair merges path's latest/legacy pair when both files exist and
// returns the config the rest of the migration runs on: the latest file. A
// legacy file already merged away earlier in the same run returns "". Any
// other config is returned unchanged.
func mergeLegacyPair(out io.Writer, path string) (string, error) {
	latest, legacy := legacyPairOf(path)
	switch {
	case !fileExists(legacy) && path == legacy && fileExists(latest):
		fmt.Fprintf(out, "%s already merged into %s\n", legacy, latest)
		return "", nil
	case !fileExists(legacy) || !fileExists(latest):
		return path, nil
	}
	latestRoot, latestDoc, err := readConfigMigrateDoc(latest)
	if err != nil {
		return "", err
	}
	if mappingValue(mappingValue(latestDoc, "system-test"), "suites") != nil {
		// Already has a suites: map: the operator keeps the legacy file on
		// purpose, so it is migrated as a config of its own.
		return path, nil
	}
	latestCfg, legacyCfg, err := comparePair(latest, legacy)
	var kept *keptPairError
	if errors.As(err, &kept) {
		fmt.Fprintf(out, "%s kept apart from %s: they differ beyond system-test.config (in %s), so it stays a config of its own\n",
			path, otherOf(path, latest, legacy), strings.Join(kept.keys, ", "))
		return path, nil
	}
	if err != nil {
		return "", err
	}
	addSuites(mappingValue(latestDoc, "system-test"), latestCfg, legacyCfg)
	if err := writeConfigMigrateDoc(latest, latestRoot); err != nil {
		return "", err
	}
	if err := os.Remove(legacy); err != nil {
		return "", fmt.Errorf("config migrate: remove %s: %w", legacy, err)
	}
	fmt.Fprintf(out, "%s merged into %s as system-test.suites.%s; removed %s (run it with `-c %s ... --suite %s`)\n",
		legacy, latest, projectconfig.SuiteLegacy, legacy, latest, projectconfig.SuiteLegacy)
	return latest, nil
}

// comparePair checks that the two configs differ only in system-test.config
// (schema-version aside) and returns both tests configs.
func comparePair(latest, legacy string) (string, string, error) {
	a, aCfg, err := pairContent(latest)
	if err != nil {
		return "", "", err
	}
	b, bCfg, err := pairContent(legacy)
	if err != nil {
		return "", "", err
	}
	if aCfg == "" || bCfg == "" {
		return "", "", fmt.Errorf("config migrate: cannot merge %s into %s: both need system-test.config", legacy, latest)
	}
	if !reflect.DeepEqual(a, b) {
		return "", "", &keptPairError{latest: latest, legacy: legacy, keys: differingKeys(a, b)}
	}
	return aCfg, bCfg, nil
}

// keptPairError says a latest/legacy pair differs beyond system-test.config,
// so it is kept as two configs instead of merged.
type keptPairError struct {
	latest, legacy string
	keys           []string
}

func (e *keptPairError) Error() string {
	return fmt.Sprintf("config migrate: %s and %s differ beyond system-test.config (in %s), so they stay separate configs", e.latest, e.legacy, strings.Join(e.keys, ", "))
}

// otherOf returns the file of the pair that is not path.
func otherOf(path, latest, legacy string) string {
	if path == legacy {
		return latest
	}
	return legacy
}

// pairContent reads a config as plain data without schema-version and
// system-test.config, and returns that system-test.config.
func pairContent(path string) (map[string]any, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", projectconfig.MissingFileError(path)
		}
		return nil, "", fmt.Errorf("config migrate: read %s: %w", path, err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return nil, "", fmt.Errorf("config migrate: parse %s: %w", path, err)
	}
	delete(m, schemaVersionKey)
	st, _ := m["system-test"].(map[string]any)
	cfg, _ := st["config"].(string)
	delete(st, "config")
	return m, cfg, nil
}

// differingKeys names the top-level keys whose values differ.
func differingKeys(a, b map[string]any) []string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if !reflect.DeepEqual(a[k], b[k]) {
			out = append(out, k)
		}
	}
	return out
}

// addSuites inserts suites: (latest, legacy) into the system-test mapping,
// right after its config: entry.
func addSuites(st *yaml.Node, latestCfg, legacyCfg string) {
	str := func(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }
	suites := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		str(projectconfig.SuiteLatest), str(latestCfg),
		str(projectconfig.SuiteLegacy), str(legacyCfg),
	}}
	at := len(st.Content)
	for i := 0; i+1 < len(st.Content); i += 2 {
		if st.Content[i].Value == "config" {
			at = i + 2
		}
	}
	st.Content = slices.Insert(st.Content, at, str("suites"), suites)
}

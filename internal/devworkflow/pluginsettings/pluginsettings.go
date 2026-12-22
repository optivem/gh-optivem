// Package pluginsettings reads the effective settings of a clone from
// ~/.claude/optivem.json and <repo>/.claude/optivem.json (the repo's file
// wins, key by key, nested objects merged).
package pluginsettings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The branching strategies a clone can declare.
const (
	TrunkBased       = "trunk-based"
	ScaledTrunkBased = "scaled-trunk-based"
	FeatureBranching = "feature-branching"
)

// Settings is the merged settings object.
type Settings map[string]any

// Load merges the user's settings file and repo's own. A missing file is
// empty; an unreadable or malformed one is an error, never a default.
func Load(repo string) (Settings, error) {
	merged := Settings{}
	if home, err := os.UserHomeDir(); err == nil {
		if err := mergeFile(merged, filepath.Join(home, ".claude", "optivem.json")); err != nil {
			return nil, err
		}
	}
	if err := mergeFile(merged, filepath.Join(repo, ".claude", "optivem.json")); err != nil {
		return nil, err
	}
	return merged, nil
}

func mergeFile(into Settings, path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the settings %s: %w", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &m); err != nil {
		return fmt.Errorf("%s is not a JSON object: %w", path, err)
	}
	if m == nil {
		return fmt.Errorf("%s is not a JSON object", path)
	}
	merge(into, m)
	return nil
}

func merge(into, from map[string]any) {
	for k, v := range from {
		if sub, ok := v.(map[string]any); ok {
			if have, ok := into[k].(map[string]any); ok {
				merge(have, sub)
				continue
			}
		}
		into[k] = v
	}
}

// BranchingStrategy is the branchingStrategy setting, trunk-based when unset.
// An unknown value is an error.
func (s Settings) BranchingStrategy() (string, error) {
	v, ok := s["branchingStrategy"]
	if !ok || v == nil {
		return TrunkBased, nil
	}
	switch v {
	case TrunkBased, ScaledTrunkBased, FeatureBranching:
		return v.(string), nil
	}
	return "", fmt.Errorf("unknown branchingStrategy '%v' (%s, %s or %s); fix it in .claude/optivem.json", v, TrunkBased, ScaledTrunkBased, FeatureBranching)
}

// value is the setting at key, a dotted path for a nested one.
func (s Settings) value(key string) any {
	var v any = map[string]any(s)
	for part := range strings.SplitSeq(key, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}

// String is the text setting at key, or def when unset or empty.
func (s Settings) String(key, def string) string {
	if v, ok := s.value(key).(string); ok && v != "" {
		return v
	}
	return def
}

// Int is the whole-number setting at key, or def when unset, negative or not a
// whole number.
func (s Settings) Int(key string, def int) int {
	if v, ok := s.value(key).(float64); ok && v >= 0 && v == float64(int(v)) {
		return int(v)
	}
	return def
}

// Bool is the setting at key, false when unset.
func (s Settings) Bool(key string) bool {
	v, _ := s.value(key).(bool)
	return v
}

// Strings is the list setting at key.
func (s Settings) Strings(key string) []string {
	list, _ := s.value(key).([]any)
	var out []string
	for _, v := range list {
		if t, ok := v.(string); ok {
			out = append(out, t)
		}
	}
	return out
}

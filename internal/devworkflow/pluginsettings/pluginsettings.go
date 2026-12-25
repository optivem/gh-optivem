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
	"slices"
	"strings"
)

// The branching strategies a clone can declare.
const (
	TrunkBased       = "trunk-based"
	ScaledTrunkBased = "scaled-trunk-based"
	FeatureBranching = "feature-branching"
)

// BranchingStrategies are the accepted strategies, the default first.
var BranchingStrategies = []string{TrunkBased, ScaledTrunkBased, FeatureBranching}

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
	if name, ok := v.(string); ok && slices.Contains(BranchingStrategies, name) {
		return name, nil
	}
	return "", fmt.Errorf("unknown branchingStrategy '%v' (%s, %s or %s); fix it in .claude/optivem.json", v, TrunkBased, ScaledTrunkBased, FeatureBranching)
}

// repoFile is the settings file of a repo itself.
func repoFile(repo string) string { return filepath.Join(repo, ".claude", "optivem.json") }

// DeclaredBranchingStrategy is the branchingStrategy the repo's own settings
// file names, "" when it names none. The user's file is not read. An unreadable
// file or an unknown value is an error.
func DeclaredBranchingStrategy(repo string) (string, error) {
	s := Settings{}
	if err := mergeFile(s, repoFile(repo)); err != nil {
		return "", err
	}
	v, ok := s["branchingStrategy"]
	if !ok {
		return "", nil
	}
	if v == nil {
		return "", fmt.Errorf("branchingStrategy is null in %s; set it to %s, %s or %s, or remove it", repoFile(repo), TrunkBased, ScaledTrunkBased, FeatureBranching)
	}
	return s.BranchingStrategy()
}

// EnsureBranchingStrategy writes strategy to the repo's own settings file when
// that names none, and returns the one the file holds afterwards: a value
// already there is kept. The rest of an existing file stays as it was.
func EnsureBranchingStrategy(repo, strategy string) (string, error) {
	have, err := DeclaredBranchingStrategy(repo)
	if err != nil || have != "" {
		return have, err
	}
	if _, err := (Settings{"branchingStrategy": strategy}).BranchingStrategy(); err != nil {
		return "", err
	}
	path := repoFile(repo)
	entry := fmt.Sprintf("  %q: %q", "branchingStrategy", strategy)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", fmt.Errorf("create the settings folder: %w", err)
		}
		data = []byte("{\n" + entry + "\n}\n")
	case err != nil:
		return "", fmt.Errorf("read the settings %s: %w", path, err)
	default:
		// DeclaredBranchingStrategy parsed the file, so it holds one JSON object
		// and its first brace opens it. Adding the entry there keeps the other
		// keys, their order and their layout.
		open := bytes.IndexByte(data, '{') + 1
		rest := data[open:]
		if bytes.HasPrefix(bytes.TrimSpace(rest), []byte("}")) {
			entry += "\n"
			rest = bytes.TrimSpace(rest)
		} else {
			entry += ","
			if !bytes.HasPrefix(bytes.TrimLeft(rest, " \t\r"), []byte("\n")) {
				entry += "\n "
			}
		}
		data = slices.Concat(data[:open], []byte("\n"+entry), rest)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("write the settings %s: %w", path, err)
	}
	return strategy, nil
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

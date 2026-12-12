package runner

import (
	"fmt"
	"strings"
)

// SuiteSystems returns the system labels the given suites run against (each
// suite's `system:` field), de-duplicated in first-seen order. ok is false
// when suites is empty or any suite declares no system: the run then needs
// every system, as before the field existed.
func SuiteSystems(suites []Suite) (labels []string, ok bool) {
	if len(suites) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	for _, s := range suites {
		label := strings.TrimSpace(s.System)
		if label == "" {
			return nil, false
		}
		if !seen[label] {
			seen[label] = true
			labels = append(labels, label)
		}
	}
	return labels, true
}

// SystemsForSuites resolves suite ids (already expanded from group aliases)
// to the system labels they run against. ok is false when a suite declares no
// system, so the caller falls back to every system. An unknown id is an error,
// never a silent fallback.
func (t *TestsConfig) SystemsForSuites(ids []string) (labels []string, ok bool, err error) {
	if len(ids) == 0 {
		return nil, false, nil
	}
	picked, err := selectSuites(t, ids)
	if err != nil {
		return nil, false, err
	}
	labels, ok = SuiteSystems(picked)
	return labels, ok, nil
}

// Limit returns a copy of the config holding only the systems whose label is
// in labels, in declaration order. Empty labels means no limit: the config is
// returned unchanged. A label that matches no system is an error naming the
// available labels.
func (c *SystemConfig) Limit(labels []string) (*SystemConfig, error) {
	if len(labels) == 0 {
		return c, nil
	}
	want := map[string]bool{}
	for _, l := range labels {
		want[strings.TrimSpace(l)] = true
	}
	known := map[string]bool{}
	var available []string
	out := &SystemConfig{}
	for _, s := range c.Systems {
		known[s.Label] = true
		available = append(available, s.Label)
		if want[s.Label] {
			out.Systems = append(out.Systems, s)
		}
	}
	var missing []string
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if !known[l] {
			missing = append(missing, l)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("system(s) not found: %s. Available: %s",
			strings.Join(missing, ", "), strings.Join(available, ", "))
	}
	return out, nil
}

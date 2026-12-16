package projectconfig

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// SuiteLatest is the default system-test suite: the one a command runs when
// no suite is picked.
const SuiteLatest = "latest"

// SuiteLegacy is the legacy system-test suite (tests.legacy.yaml).
const SuiteLegacy = "legacy"

// SuiteNames lists the suites the tier declares, SuiteLatest first and the
// rest sorted. A tier without a suites: map has the one suite SuiteLatest
// (its config:), or none when config: is empty too.
func (t TierSpec) SuiteNames() []string {
	var out []string
	if t.Config != "" || t.Suites[SuiteLatest] != "" {
		out = append(out, SuiteLatest)
	}
	for _, name := range slices.Sorted(maps.Keys(t.Suites)) {
		if name != SuiteLatest {
			out = append(out, name)
		}
	}
	return out
}

// HasSuite reports whether the tier declares the named suite.
func (t TierSpec) HasSuite(name string) bool {
	return slices.Contains(t.SuiteNames(), name)
}

// TestsConfig returns the tests config path of the named suite. An empty
// name is SuiteLatest: suites.latest when set, else config:. Any other name
// must be a key of suites:.
func (t TierSpec) TestsConfig(suite string) (string, error) {
	if suite == "" {
		suite = SuiteLatest
	}
	if p := t.Suites[suite]; p != "" {
		return p, nil
	}
	if suite == SuiteLatest {
		return t.Config, nil
	}
	names := t.SuiteNames()
	if len(names) == 0 {
		return "", fmt.Errorf("system-test suite %q: the config declares no system-test suites (system-test.config: is empty)", suite)
	}
	return "", fmt.Errorf("system-test suite %q is not declared; system-test.suites: has %s", suite, strings.Join(names, ", "))
}

// validateSuites checks system-test.suites: every entry names a repo-relative
// tests config, config: is set (it is the latest suite), suites.latest agrees
// with config: when both are set, and the
// map is not used on any other tier.
func (c *Config) validateSuites() error {
	for _, name := range slices.Sorted(maps.Keys(c.SystemTest.Suites)) {
		p := c.SystemTest.Suites[name]
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("config: system-test.suites has an empty suite name")
		}
		if p == "" {
			return fmt.Errorf("config: system-test.suites.%s is empty; name its tests config (e.g. tests.yaml)", name)
		}
		if err := validatePath("system-test.suites."+name, p); err != nil {
			return err
		}
	}
	if len(c.SystemTest.Suites) > 0 && c.SystemTest.Config == "" {
		return fmt.Errorf("config: system-test.suites needs system-test.config: set to the latest suite's tests config")
	}
	if latest := c.SystemTest.Suites[SuiteLatest]; latest != "" && c.SystemTest.Config != "" && latest != c.SystemTest.Config {
		return fmt.Errorf("config: system-test.suites.latest %q differs from system-test.config %q; the latest suite is the config's default, so set them to the same file (or drop one)", latest, c.SystemTest.Config)
	}
	misplaced := map[string]TierSpec{"system.backend": c.System.Backend, "system.frontend": c.System.Frontend}
	for name, svc := range c.System.BackendServices {
		misplaced["system.backend-services."+name] = svc
	}
	for _, field := range slices.Sorted(maps.Keys(misplaced)) {
		if len(misplaced[field].Suites) > 0 {
			return fmt.Errorf("config: %s.suites is not a supported field (system-test-only; use system-test.suites)", field)
		}
	}
	return nil
}

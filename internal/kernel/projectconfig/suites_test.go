package projectconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTestsConfig_NoSuitesMapIsConfig(t *testing.T) {
	t.Parallel()
	tier := TierSpec{Config: "system-test/java/tests.yaml"}
	for _, suite := range []string{"", SuiteLatest} {
		got, err := tier.TestsConfig(suite)
		if err != nil || got != tier.Config {
			t.Errorf("TestsConfig(%q) = %q, %v; want %q", suite, got, err, tier.Config)
		}
	}
	if _, err := tier.TestsConfig(SuiteLegacy); err == nil || !strings.Contains(err.Error(), `"legacy" is not declared`) {
		t.Errorf("TestsConfig(legacy) err = %v; want not declared", err)
	}
	if got := tier.SuiteNames(); !slices.Equal(got, []string{SuiteLatest}) {
		t.Errorf("SuiteNames = %v", got)
	}
}

func TestTestsConfig_SuitesMap(t *testing.T) {
	t.Parallel()
	tier := TierSpec{
		Config: "tests.yaml",
		Suites: map[string]string{SuiteLatest: "tests.yaml", SuiteLegacy: "tests.legacy.yaml"},
	}
	cases := map[string]string{"": "tests.yaml", SuiteLatest: "tests.yaml", SuiteLegacy: "tests.legacy.yaml"}
	for suite, want := range cases {
		got, err := tier.TestsConfig(suite)
		if err != nil || got != want {
			t.Errorf("TestsConfig(%q) = %q, %v; want %q", suite, got, err, want)
		}
	}
	if got := tier.SuiteNames(); !slices.Equal(got, []string{SuiteLatest, SuiteLegacy}) {
		t.Errorf("SuiteNames = %v", got)
	}
	if !tier.HasSuite(SuiteLegacy) || tier.HasSuite("nightly") {
		t.Error("HasSuite: want legacy declared and nightly not")
	}
}

func TestTestsConfig_SuitesMapWithoutConfigDefaultsToLatest(t *testing.T) {
	t.Parallel()
	tier := TierSpec{Suites: map[string]string{SuiteLatest: "a.yaml", SuiteLegacy: "b.yaml"}}
	if got, _ := tier.TestsConfig(""); got != "a.yaml" {
		t.Errorf("default suite = %q; want a.yaml", got)
	}
}

func TestValidate_Suites(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(c *Config)
		want   string
	}{
		{"valid pair", func(c *Config) {
			c.SystemTest.Config = "tests.yaml"
			c.SystemTest.Suites = map[string]string{SuiteLatest: "tests.yaml", SuiteLegacy: "tests.legacy.yaml"}
		}, ""},
		{"legacy only", func(c *Config) {
			c.SystemTest.Config = "tests.yaml"
			c.SystemTest.Suites = map[string]string{SuiteLegacy: "tests.legacy.yaml"}
		}, ""},
		{"latest differs from config", func(c *Config) {
			c.SystemTest.Config = "tests.yaml"
			c.SystemTest.Suites = map[string]string{SuiteLatest: "other.yaml"}
		}, "differs from system-test.config"},
		{"suites without config", func(c *Config) {
			c.SystemTest.Suites = map[string]string{SuiteLatest: "tests.yaml"}
		}, "needs system-test.config"},
		{"empty path", func(c *Config) {
			c.SystemTest.Config = "tests.yaml"
			c.SystemTest.Suites = map[string]string{SuiteLegacy: ""}
		}, "system-test.suites.legacy is empty"},
		{"absolute path", func(c *Config) {
			c.SystemTest.Config = "tests.yaml"
			c.SystemTest.Suites = map[string]string{SuiteLegacy: "/abs/tests.yaml"}
		}, "must be repo-relative"},
	}
	for _, tc := range cases {
		cfg := validMonolithBase()
		tc.mutate(cfg)
		err := cfg.Validate()
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: Validate = %v; want nil", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate = %v; want %q", tc.name, err, tc.want)
		}
	}
}

func TestValidate_RejectsSuitesOnBackend(t *testing.T) {
	t.Parallel()
	cfg := validMultitierBase()
	cfg.System.Backend.Suites = map[string]string{SuiteLegacy: "tests.legacy.yaml"}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "system.backend.suites is not a supported field") {
		t.Errorf("Validate = %v; want backend suites rejected", err)
	}
}

func TestLoadFromPath_ReadsSuitesMap(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "gh-optivem.yaml")
	body := `project:
  provider: github
  url: https://github.com/acme/page-turner
system-test:
  path: system-test
  repo: acme/page-turner
  lang: java
  config: system-test/tests.yaml
  suites:
    latest: system-test/tests.yaml
    legacy: system-test/tests.legacy.yaml
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatalf("LoadFromPath: %v", err)
	}
	if got, _ := cfg.SystemTest.TestsConfig(SuiteLegacy); got != "system-test/tests.legacy.yaml" {
		t.Errorf("legacy = %q", got)
	}
}

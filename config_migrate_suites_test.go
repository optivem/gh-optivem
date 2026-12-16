package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/configcheck"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// seedLegacyPair writes gh-optivem-<name>.yaml and its -legacy sibling, which
// differ only in system-test.config, and returns both paths.
func seedLegacyPair(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	latest := filepath.Join(dir, "gh-optivem-"+name+".yaml")
	legacy := filepath.Join(dir, "gh-optivem-"+name+"-legacy.yaml")
	seedSuitesConfig(t, latest, false)
	raw, err := os.ReadFile(latest)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(raw), "config: system-test/tests.yaml", "config: system-test/tests.legacy.yaml", 1)
	if err := os.WriteFile(legacy, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return latest, legacy
}

func assertMerged(t *testing.T, latest, legacy string) {
	t.Helper()
	if fileExists(legacy) {
		t.Errorf("%s still exists after the merge", filepath.Base(legacy))
	}
	cfg, err := configcheck.LoadFromPathAnySchemaVersion(latest)
	if err != nil {
		t.Fatalf("merged config does not load: %v", err)
	}
	for suite, want := range map[string]string{"": "system-test/tests.yaml", projectconfig.SuiteLegacy: "system-test/tests.legacy.yaml"} {
		if got, err := cfg.SystemTest.TestsConfig(suite); err != nil || got != want {
			t.Errorf("suite %q = %q, %v; want %q", suite, got, err, want)
		}
	}
}

func TestMergeLegacyPair_FromLatestOrLegacy(t *testing.T) {
	for _, from := range []string{"latest", "legacy"} {
		dir := t.TempDir()
		latest, legacy := seedLegacyPair(t, dir, "monolith-java")
		path := latest
		if from == "legacy" {
			path = legacy
		}
		var out bytes.Buffer
		got, err := mergeLegacyPair(&out, path)
		if err != nil || got != latest {
			t.Fatalf("from %s: mergeLegacyPair = %q, %v", from, got, err)
		}
		if !strings.Contains(out.String(), "--suite legacy") {
			t.Errorf("from %s: output %q names no --suite legacy", from, out.String())
		}
		assertMerged(t, latest, legacy)

		// Run again: nothing left to merge, the legacy file is reported gone.
		out.Reset()
		if got, err := mergeLegacyPair(&out, legacy); err != nil || got != "" || !strings.Contains(out.String(), "already merged") {
			t.Errorf("from %s, rerun on legacy: %q, %v, %q", from, got, err, out.String())
		}
		if got, err := mergeLegacyPair(&out, latest); err != nil || got != latest {
			t.Errorf("from %s, rerun on latest: %q, %v", from, got, err)
		}
	}
}

func TestMergeLegacyPair_RefusesPairThatDiffers(t *testing.T) {
	dir := t.TempDir()
	latest, legacy := seedLegacyPair(t, dir, "monolith-java")
	raw, _ := os.ReadFile(legacy)
	if err := os.WriteFile(legacy, append(raw, []byte("\nlegacy-note: kept apart\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(latest)
	_, err := mergeLegacyPair(&bytes.Buffer{}, latest)
	if err == nil || !strings.Contains(err.Error(), "differ beyond system-test.config") || !strings.Contains(err.Error(), "legacy-note") {
		t.Errorf("err = %v; want a refusal naming legacy-note", err)
	}
	after, _ := os.ReadFile(latest)
	if !bytes.Equal(before, after) || !fileExists(legacy) {
		t.Error("a refused merge must leave both files untouched")
	}
}

func TestMergeLegacyPair_LoneConfigUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gh-optivem-monolith-java.yaml")
	seedSuitesConfig(t, path, false)
	before, _ := os.ReadFile(path)
	if got, err := mergeLegacyPair(&bytes.Buffer{}, path); err != nil || got != path {
		t.Errorf("mergeLegacyPair = %q, %v", got, err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("a config without a legacy sibling must not change")
	}
}

func TestConfigMigrateAllConfigs_MergesPairs(t *testing.T) {
	dir := t.TempDir()
	aLatest, aLegacy := seedLegacyPair(t, dir, "monolith-java")
	bLatest, bLegacy := seedLegacyPair(t, dir, "multitier-java")
	t.Chdir(dir)
	prev := projectConfigPath
	t.Cleanup(func() { projectConfigPath = prev })
	projectConfigPath = ""
	var out bytes.Buffer
	if err := runConfigForAll(&out, dir, "config migrate", migrateAndReport); err != nil {
		t.Fatalf("migrate --all-configs: %v\n%s", err, out.String())
	}
	assertMerged(t, aLatest, aLegacy)
	assertMerged(t, bLatest, bLegacy)
}

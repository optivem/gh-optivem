package cloudsetup

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// settingsTools skips the test without bash, or (needYq) without yq, which
// the reader needs once cloud.yaml exists.
func settingsTools(t *testing.T, needYq bool) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	if needYq {
		if _, err := exec.LookPath("yq"); err != nil {
			t.Skip("yq not on PATH")
		}
	}
	bundle, ok := Bundle()
	if !ok {
		t.Skip("no cloud setup files bundled")
	}
	if _, err := os.Stat(filepath.Join("bundle", filepath.FromSlash(settingsReader))); err != nil {
		t.Skipf("bundle has no %s", settingsReader)
	}
	_ = bundle
	return bash
}

func settingsMap(t *testing.T, s []Setting) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, kv := range s {
		m[kv.Key] = kv.Value
	}
	if len(m) != len(SettingKeys) {
		t.Fatalf("want %d settings, got %v", len(SettingKeys), s)
	}
	return m
}

func TestSettings_NoCloudYamlGivesDefaults(t *testing.T) {
	bash := settingsTools(t, false)
	bundle, _ := Bundle()
	var errOut bytes.Buffer
	s, err := Settings(bundle, SettingsOptions{RepoDir: t.TempDir(), Environment: "qa", Bash: bash, Stderr: &errOut})
	if err != nil {
		t.Fatalf("settings: %v\n%s", err, errOut.String())
	}
	m := settingsMap(t, s)
	want := map[string]string{"file-present": "false", "database-provider": "neon", "memory": "1Gi", "cpu": "1",
		"min-instances": "0", "gcp-region": "us-central1", "has-keycloak": "false", "kill-switch-amount": "5"}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s: want %q, got %q", k, v, m[k])
		}
	}
	for i, k := range SettingKeys {
		if s[i].Key != k[0] {
			t.Errorf("setting %d: want %s, got %s", i, k[0], s[i].Key)
		}
	}
}

func TestSettings_EnvironmentOverDefaults(t *testing.T) {
	bash := settingsTools(t, true)
	bundle, _ := Bundle()
	repo := t.TempDir()
	yaml := "database:\n  provider: none\ndefaults:\n  cloud-run:\n    memory: 512Mi\nenvironments:\n  production:\n    cloud-run:\n      memory: 2Gi\n      min-instances: 1\n"
	if err := os.WriteFile(filepath.Join(repo, "cloud.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	for env, want := range map[string][2]string{"production": {"2Gi", "1"}, "qa": {"512Mi", "0"}, "": {"512Mi", "0"}} {
		var errOut bytes.Buffer
		s, err := Settings(bundle, SettingsOptions{RepoDir: repo, Environment: env, Bash: bash, Stderr: &errOut})
		if err != nil {
			t.Fatalf("env %q: %v\n%s", env, err, errOut.String())
		}
		m := settingsMap(t, s)
		if m["memory"] != want[0] || m["min-instances"] != want[1] || m["database-provider"] != "none" || m["file-present"] != "true" {
			t.Errorf("env %q: got %v", env, m)
		}
	}
}

func TestSettings_InvalidFileFails(t *testing.T) {
	bash := settingsTools(t, true)
	bundle, _ := Bundle()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "cloud.yaml"), []byte("database:\n  provider: mysql\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	_, err := Settings(bundle, SettingsOptions{RepoDir: repo, Environment: "qa", Bash: bash, Stderr: &errOut})
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("want the reader's exit error, got %v", err)
	}
	if !strings.Contains(errOut.String(), "database.provider 'mysql' is not supported") {
		t.Errorf("want the reader's reason on stderr, got %q", errOut.String())
	}
}

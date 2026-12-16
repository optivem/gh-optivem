package cloudsetup

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// settingsReader is the bundled reader of cloud.yaml: the setup scripts
// source it, and `gh optivem cloud settings` runs it for the pipelines.
const settingsReader = "terraform/cloud-settings.sh"

// SettingKeys are the names `gh optivem cloud settings` prints, in order,
// each with the reader variable that holds its value.
var SettingKeys = [][2]string{
	{"system", "CS_SYSTEM"},
	{"file-present", "CS_FILE_PRESENT"},
	{"database-provider", "CS_DB_PROVIDER"},
	{"database-region", "CS_DB_REGION"},
	{"auth-provider", "CS_AUTH_PROVIDER"},
	{"auth-domain", "CS_AUTH_DOMAIN"},
	{"has-keycloak", "CS_HAS_KEYCLOAK"},
	{"kill-switch-amount", "CS_KILL_SWITCH_AMOUNT"},
	{"gcp-region", "CS_GCP_REGION"},
	{"memory", "CS_RUN_MEMORY"},
	{"cpu", "CS_RUN_CPU"},
	{"min-instances", "CS_RUN_MIN_INSTANCES"},
}

// SettingsOptions is one read of a repo's cloud settings.
type SettingsOptions struct {
	// RepoDir holds cloud.yaml (and docker/keycloak/Dockerfile, which the
	// sign-in check reads).
	RepoDir string
	// Environment is the section read over defaults (acceptance, qa,
	// production, ...); "" reads the defaults only.
	Environment string
	// Bash is the bash to run the reader with; "" looks it up on PATH.
	Bash string
	// Stderr gets the reader's errors and warnings.
	Stderr io.Writer
}

// Setting is one name=value the reader gives.
type Setting struct {
	Key, Value string
}

// Settings reads the repo's cloud.yaml for one environment through the
// bundled cloud-settings.sh, so the pipelines get the same values, defaults
// and errors as `gh optivem cloud setup`. An invalid file returns the
// reader's *exec.ExitError, its reason on Stderr.
func Settings(bundle fs.FS, o SettingsOptions) ([]Setting, error) {
	data, err := fs.ReadFile(bundle, settingsReader)
	if err != nil {
		return nil, fmt.Errorf("the bundled cloud setup files have no %s: %w", settingsReader, err)
	}
	bash := o.Bash
	if bash == "" {
		if bash, err = findBash(); err != nil {
			return nil, err
		}
	}
	repo, err := filepath.Abs(o.RepoDir)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "gh-optivem-cloud-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	reader := filepath.Join(tmp, "cloud-settings.sh")
	if err := os.WriteFile(reader, data, 0o755); err != nil {
		return nil, err
	}

	var script strings.Builder
	script.WriteString("set -euo pipefail\nCLOUD_SETTINGS_FILE=\"$1/cloud.yaml\"\nsource \"$2\"\ncloud_settings_load \"$3\"\n")
	for _, k := range SettingKeys {
		fmt.Fprintf(&script, "printf '%%s=%%s\\n' %s \"${%s}\"\n", k[0], k[1])
	}
	var out bytes.Buffer
	cmd := exec.Command(bash, "-c", script.String(), "cloud-settings",
		filepath.ToSlash(repo), filepath.ToSlash(reader), o.Environment)
	cmd.Dir = repo
	cmd.Stdout, cmd.Stderr = &out, o.Stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	var settings []Setting
	for _, line := range strings.Split(strings.TrimRight(out.String(), "\r\n"), "\n") {
		key, value, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if !ok {
			return nil, fmt.Errorf("cloud settings reader printed %q, not name=value", line)
		}
		settings = append(settings, Setting{Key: key, Value: value})
	}
	if len(settings) != len(SettingKeys) {
		return nil, fmt.Errorf("cloud settings reader printed %d settings, want %d:\n%s", len(settings), len(SettingKeys), out.String())
	}
	return settings, nil
}

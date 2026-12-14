package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// optivem/gh-optivem#359: each system's logs land in their own file; a
// failing system is reported, the others are still saved.
func TestSaveLogs(t *testing.T) {
	orig := composeLogs
	t.Cleanup(func() { composeLogs = orig })
	composeLogs = func(cwd, file string) ([]byte, error) {
		if file == "bad.yml" {
			return nil, errors.New("daemon down")
		}
		return []byte("logs of " + file), nil
	}
	dir := filepath.Join(t.TempDir(), "system-logs")
	sys := &SystemConfig{Systems: []SystemEntry{{Label: "Shop (monolith)", ComposeFile: "a.yml"}, {Label: "bad", ComposeFile: "bad.yml"}}}
	if err := SaveLogs(sys, ".", dir); err == nil {
		t.Error("want the failing system reported")
	}
	got, err := os.ReadFile(filepath.Join(dir, "Shop--monolith-.log"))
	if err != nil || string(got) != "logs of a.yml" {
		t.Errorf("saved logs = %q, %v", got, err)
	}
}

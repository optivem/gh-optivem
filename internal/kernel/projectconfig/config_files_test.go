package projectconfig

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestConfigFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(names ...string) {
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("x: 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(want ...string) {
		t.Helper()
		files, err := ConfigFiles(dir)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range files {
			got = append(got, filepath.Base(f))
		}
		if !slices.Equal(got, want) {
			t.Errorf("configs = %v, want %v", got, want)
		}
	}
	write(ProgressPath, "other.yaml")
	check()
	write("gh-optivem-b.yaml", "gh-optivem-a.yaml", "gh-optivem-a-legacy.yaml")
	check("gh-optivem-a-legacy.yaml", "gh-optivem-a.yaml", "gh-optivem-b.yaml")
	write(Path)
	check(Path, "gh-optivem-a-legacy.yaml", "gh-optivem-a.yaml", "gh-optivem-b.yaml")
}

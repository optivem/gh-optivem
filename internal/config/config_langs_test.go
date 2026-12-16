package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLangsFromConfigs(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"a.yaml": "system:\n    architecture: multitier\n    backend:\n        lang: dotnet\n    frontend:\n        lang: typescript\nsystem-test:\n    lang: java\n",
		"b.yaml": "system:\n    architecture: microservices\n    backend-services:\n        orders:\n            lang: java\n",
		"c.yaml": "kind: component\ncomponent:\n    lang: typescript\n",
		"d.yaml": "system:\n    lang: cobol\n", // no toolchain check: ignored
	}
	var paths []string
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	got, err := LangsFromConfigs(paths)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dotnet", "java", "typescript"}; !reflect.DeepEqual(got, want) {
		t.Errorf("LangsFromConfigs = %v, want %v", got, want)
	}
	if got, _ := LangsFromConfigs(paths[3:3]); len(got) != 0 {
		t.Errorf("no configs: %v", got)
	}
	bad := filepath.Join(dir, "bad.yaml")
	os.WriteFile(bad, []byte("system: [\n"), 0o644)
	if _, err := LangsFromConfigs([]string{bad}); err == nil {
		t.Error("unparsable config: want an error")
	}
}

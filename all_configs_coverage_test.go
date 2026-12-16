package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckConfigCoverage(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"system/monolith/java/build.gradle":    "",
		"system/multitier/java/VERSION":        "1.0.0", // marker dir: not a project
		"system-test/java/build.gradle.kts":    "",
		"external-systems/stubs/package.json":  "{}",
		"gh-optivem-monolith-java.yaml":        "system:\n    path: system/monolith/java\n    config: \"system/monolith/java/x.yml\" # c\nsystem-test:\n    path: system-test/java\n",
		"gh-optivem-monolith-java-legacy.yaml": "external-systems:\n    s:\n        stub:\n            path: external-systems/stubs/\n",
		"system/monolith/java/x.yml":           "",
	})
	cfgs, _ := discoverAllConfigs(root, true)
	if err := checkConfigCoverage(root, cfgs); err != nil {
		t.Fatalf("covered tree: %v", err)
	}

	writeTree(t, root, map[string]string{"system/monolith/dotnet/App.csproj": ""})
	err := checkConfigCoverage(root, cfgs)
	if err == nil || !strings.Contains(err.Error(), "system/monolith/dotnet") {
		t.Errorf("uncovered project: want it named, got %v", err)
	}
	os.RemoveAll(filepath.Join(root, "system", "monolith", "dotnet"))

	writeTree(t, root, map[string]string{"gh-optivem-multitier-java.yaml": "system:\n    backend:\n        path: system/multitier/backend-java\n"})
	cfgs, _ = discoverAllConfigs(root, true)
	err = checkConfigCoverage(root, cfgs)
	if err == nil || !strings.Contains(err.Error(), "gh-optivem-multitier-java.yaml -> system/multitier/backend-java") {
		t.Errorf("missing path: want it named, got %v", err)
	}
}

func TestDeclaredConfigPaths_IgnoresKeys(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"c.yaml": "system/odd-key: other\nx:\n    path: system-test/ts\n"})
	got, err := declaredConfigPaths(filepath.Join(root, "c.yaml"))
	if err != nil || len(got) != 1 || got[0] != "system-test/ts" {
		t.Errorf("got %v, %v", got, err)
	}
}

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const greeterManifest = `architectures:
  monolith:
    languages: [dotnet, java, typescript]
  multitier:
    backend: [dotnet, java, typescript]
    frontend: [react]
test-languages: [dotnet, java, typescript]
`

// seedTemplateRepo writes manifest as template.yaml and creates dirs under a
// temp root, which it returns.
func seedTemplateRepo(t *testing.T, manifest string, dirs ...string) string {
	t.Helper()
	root := t.TempDir()
	if manifest != "" {
		if err := os.WriteFile(filepath.Join(root, templateManifestName), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

var greeterDirs = []string{
	"system/monolith/dotnet", "system/monolith/java", "system/monolith/typescript",
	"system/multitier/backend-dotnet", "system/multitier/backend-java", "system/multitier/backend-typescript",
	"system/multitier/frontend-react", "system/multitier/dotnet",
	"system-test/dotnet", "system-test/java", "system-test/typescript",
}

func TestTemplateCheck_MatchingFoldersPass(t *testing.T) {
	root := seedTemplateRepo(t, greeterManifest, greeterDirs...)
	var out bytes.Buffer
	if err := runTemplateCheck(&out, "", root); err != nil {
		t.Fatalf("runTemplateCheck: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "matches the folders") {
		t.Errorf("output %q", out.String())
	}
}

func TestTemplateCheck_BlockListsPass(t *testing.T) {
	manifest := strings.Replace(greeterManifest, "test-languages: [dotnet, java, typescript]",
		"test-languages:\n  - typescript\n  - dotnet\n  - java", 1)
	root := seedTemplateRepo(t, manifest, greeterDirs...)
	if err := runTemplateCheck(&bytes.Buffer{}, "", root); err != nil {
		t.Fatalf("runTemplateCheck: %v", err)
	}
}

func TestTemplateCheck_Failures(t *testing.T) {
	without := func(drop string) []string {
		var out []string
		for _, d := range greeterDirs {
			if d != drop {
				out = append(out, d)
			}
		}
		return out
	}
	cases := []struct {
		name     string
		manifest string
		dirs     []string
		want     string
	}{
		{"extra monolith folder", greeterManifest, append(greeterDirs, "system/monolith/go"),
			"MISMATCH monolith languages: manifest=[dotnet java typescript] folders=[dotnet go java typescript]"},
		{"missing backend folder", greeterManifest, without("system/multitier/backend-java"),
			"MISMATCH multitier backend: manifest=[dotnet java typescript] folders=[dotnet typescript]"},
		{"frontend not in manifest", strings.Replace(greeterManifest, "[react]", "[react, angular]", 1), greeterDirs,
			"MISMATCH multitier frontend"},
		{"missing list", strings.Replace(greeterManifest, "test-languages: [dotnet, java, typescript]\n", "", 1), greeterDirs,
			"ERROR test-languages: manifest has no test-languages list"},
		{"empty list", strings.Replace(greeterManifest, "frontend: [react]", "frontend: []", 1), greeterDirs,
			"ERROR multitier frontend: manifest architectures.multitier.frontend list is empty"},
		{"no folders", greeterManifest, without("system/multitier/frontend-react"),
			"ERROR multitier frontend: no matching folders under system/multitier"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := seedTemplateRepo(t, c.manifest, c.dirs...)
			var out bytes.Buffer
			err := runTemplateCheck(&out, "", root)
			if err == nil {
				t.Fatalf("want a failure, got none:\n%s", out.String())
			}
			if !strings.Contains(out.String(), c.want) {
				t.Errorf("output %q does not contain %q", out.String(), c.want)
			}
		})
	}
}

func TestTemplateCheck_MissingManifestFails(t *testing.T) {
	root := seedTemplateRepo(t, "", greeterDirs...)
	err := runTemplateCheck(&bytes.Buffer{}, "", root)
	if err == nil || !strings.Contains(err.Error(), "manifest not found") {
		t.Errorf("err = %v; want manifest not found", err)
	}
}

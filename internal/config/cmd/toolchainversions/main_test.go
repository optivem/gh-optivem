package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
)

const manifest = "architectures:\n  monolith:\n    languages: [java]\ntest-languages: [java]\n"

func stubTemplate(t *testing.T, body string) *string {
	t.Helper()
	var gotRef string
	restore := config.SetTemplateManifestSource(
		func(ref string) ([]byte, error) { gotRef = ref; return []byte(body), nil },
		func(raw string) (string, error) {
			if raw == "" {
				return "meta-v9", nil
			}
			return raw, nil
		})
	t.Cleanup(restore)
	return &gotRef
}

func TestRunWritesTheVersionsOfTheRefUnderTest(t *testing.T) {
	for raw, want := range map[string]string{"main": "main", "": "meta-v9"} {
		gotRef := stubTemplate(t, manifest+"toolchains: {java: 31, dotnet: 32, node: 33}\n")
		out := filepath.Join(t.TempDir(), "output")
		if err := os.WriteFile(out, []byte("before=1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run(io.Discard, raw, out); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "before=1\njava=31\ndotnet=32\nnode=33\n" || *gotRef != want {
			t.Errorf("ref %q: read at %q, wrote %q", raw, *gotRef, got)
		}
	}
}

func TestRunFailsNamingTheFileAndKey(t *testing.T) {
	for name, tc := range map[string]struct{ body, key string }{
		"no block": {manifest, "toolchains.java"},
		"no key":   {manifest + "toolchains: {java: 31, node: 33}\n", "toolchains.dotnet"},
	} {
		stubTemplate(t, tc.body)
		out := filepath.Join(t.TempDir(), "output")
		err := run(io.Discard, "main", out)
		if err == nil || !strings.Contains(err.Error(), "optivem/greeter@main:template.yaml") || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: want an error naming the file and %s, got %v", name, tc.key, err)
		}
		if _, statErr := os.Stat(out); statErr == nil {
			t.Errorf("%s: wrote versions despite the error", name)
		}
	}
}

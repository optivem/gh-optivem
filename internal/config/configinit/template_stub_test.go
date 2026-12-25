package configinit

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/config/configtest"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// init keeps the prompt and ValidateAndDeriveForYAML off the network: the
// template manifest is greeter's, served from memory.
func init() {
	configtest.StubTemplateManifest(configtest.GreeterManifest)
}

// A missing manifest stops the prompt before the first question, naming
// the file and the ref.
func TestPrompt_MissingManifestFailsLoud(t *testing.T) {
	restore := config.SetTemplateManifestSource(
		func(string) ([]byte, error) { return nil, errors.New("HTTP 404: Not Found") },
		func(string) (string, error) { return "meta-v9", nil })
	defer restore()
	var out bytes.Buffer
	_, err := Prompt(script(monolithAnswers()), &out, "")
	if err == nil || !strings.Contains(err.Error(), "optivem/greeter@meta-v9:template.yaml") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(out.String(), "GitHub owner") {
		t.Errorf("prompt asked a question before the manifest loaded: %q", out.String())
	}
}

// The menus offer exactly what the manifest lists.
func TestPrompt_OffersManifestChoices(t *testing.T) {
	stubExistenceChecks(t, nil)
	restore := configtest.StubTemplateManifest("architectures:\n  monolith:\n    languages: [typescript]\ntest-languages: [java]\n")
	defer restore()
	var out bytes.Buffer
	f, err := Prompt(script([]string{"acme", "page-turner", "Page Turner", "1", "1", "1", "1", "n", "", ""}), &out, "")
	if err != nil {
		t.Fatalf("Prompt: %v\n%s", err, out.String())
	}
	if f.Arch != "monolith" || f.Lang != "typescript" || f.TestLang != "java" {
		t.Errorf("got arch=%q lang=%q test=%q", f.Arch, f.Lang, f.TestLang)
	}
	if strings.Contains(out.String(), "multitier") || strings.Contains(out.String(), "dotnet") {
		t.Errorf("menu offered a choice the manifest does not list:\n%s", out.String())
	}
}

// A manifest failure in the interactive path surfaces as itself (with the
// path as context), not as the generic "missing gh-optivem.yaml" error.
func TestEnsureExists_PromptManifestErrorSurfaces(t *testing.T) {
	restore := config.SetTemplateManifestSource(
		func(string) ([]byte, error) { return nil, errors.New("HTTP 404: Not Found") },
		func(string) (string, error) { return "meta-v9", nil })
	defer restore()
	path := filepath.Join(t.TempDir(), projectconfig.Path)
	for name, run := range map[string]func() error{
		"ensureExists": func() error { return ensureExists(path, "", true, script(monolithAnswers()), &bytes.Buffer{}) },
		"ensureExistsOrBuild": func() error {
			_, _, err := ensureExistsOrBuild(path, &config.RawFlags{}, true, script(monolithAnswers()), &bytes.Buffer{})
			return err
		},
	} {
		err := run()
		if err == nil || !strings.Contains(err.Error(), "optivem/greeter@meta-v9:template.yaml") || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "creating "+path+" interactively") {
			t.Errorf("%s: err = %v", name, err)
		}
		if err != nil && err.Error() == projectconfig.MissingFileError(path).Error() {
			t.Errorf("%s: manifest error hidden behind the missing-file error", name)
		}
	}
}

// Stdin closing before any answer still falls back to the terse
// missing-file error.
func TestEnsureExists_PromptEOFKeepsMissingFileError(t *testing.T) {
	path := filepath.Join(t.TempDir(), projectconfig.Path)
	err := ensureExists(path, "", true, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || err.Error() != projectconfig.MissingFileError(path).Error() {
		t.Fatalf("err = %v", err)
	}
}

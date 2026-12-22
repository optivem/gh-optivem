// Package configtest holds test helpers for packages that reach
// config.LoadTemplateManifest (init, `config init`, the interactive prompt):
// a fixed template.yaml so their tests never call the GitHub API.
package configtest

import (
	"fmt"

	"github.com/optivem/gh-optivem/internal/config"
)

// GreeterManifest mirrors optivem/greeter's template.yaml.
const GreeterManifest = `architectures:
  monolith:
    languages: [dotnet, java, typescript]
  multitier:
    backend: [dotnet, java, typescript]
    frontend: [react]
test-languages: [dotnet, java, typescript]
toolchains: {java: 25, dotnet: 11, node: 26}
`

// TestRef is the ref StubTemplateManifest resolves every --template-ref to.
const TestRef = "test-ref"

// StubTemplateManifest makes config.LoadTemplateManifest return manifest
// (resolved to TestRef) without the network; the returned func restores the
// real seams.
func StubTemplateManifest(manifest string) (restore func()) {
	return config.SetTemplateManifestSource(
		func(ref string) ([]byte, error) {
			if ref != TestRef {
				return nil, fmt.Errorf("configtest: unexpected ref %q", ref)
			}
			return []byte(manifest), nil
		},
		func(string) (string, error) { return TestRef, nil },
	)
}

// MustManifest parses manifest or panics: a broken fixture is a test bug.
func MustManifest(manifest string) *config.TemplateManifest {
	m, err := config.ParseTemplateManifest([]byte(manifest), "optivem/greeter@"+TestRef+":template.yaml")
	if err != nil {
		panic(err)
	}
	return m
}

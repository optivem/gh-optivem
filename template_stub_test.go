package main

import "github.com/optivem/gh-optivem/internal/config/configtest"

// init keeps `config init` / init validation off the network: the template
// manifest is greeter's, served from memory.
func init() {
	configtest.StubTemplateManifest(configtest.GreeterManifest)
}

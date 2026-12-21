package steps

import "github.com/optivem/gh-optivem/internal/config/configtest"

// init gives the content-replacement unit tests the per-language names
// ApplyTemplate would take from greeter's template.yaml (useTemplateLangs).
func init() {
	scaffoldLangs = configtest.MustManifest(configtest.GreeterManifest).AllLangs()
}

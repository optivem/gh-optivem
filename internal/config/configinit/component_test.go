package configinit

import (
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// TestBuildComponent_EmitsCurrentSchemaVersion pins that a freshly authored
// component config carries the current schema-version, like `init` does for
// a system config.
func TestBuildComponent_EmitsCurrentSchemaVersion(t *testing.T) {
	t.Parallel()
	pc, err := BuildComponent(ComponentFlags{
		Name:     "backend-clean-java",
		Path:     "system/multitier/backend-clean-java",
		Repo:     "optivem/shop",
		Lang:     projectconfig.LangJava,
		Provider: projectconfig.ProviderGitHub,
	})
	if err != nil {
		t.Fatalf("BuildComponent: %v", err)
	}
	if pc.SchemaVersion != projectconfig.CurrentSchemaVersion {
		t.Errorf("SchemaVersion: got %d, want %d", pc.SchemaVersion, projectconfig.CurrentSchemaVersion)
	}
}

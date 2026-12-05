package steps

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
)

// The README's Use Cases link points at the use case diagram inside the
// scaffolded use cases folder (use-cases-path), not a fixed docs/use-cases.md.
func TestDocsSection_UseCaseDiagramFollowsUseCasesPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		specYAML string // "" = shop has no spec.yaml
		want     string
	}{
		{"moved specDir", "specDir: docs/shared/specs/use-cases\n", "- [Use Cases](docs/shared/specs/use-cases/use-cases.md)\n"},
		{"no spec.yaml", "", "- [Use Cases](docs/use-cases/use-cases.md)\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shop := t.TempDir()
			if tc.specYAML != "" {
				writeFile(t, filepath.Join(shop, "spec.yaml"), tc.specYAML)
			}
			got := docsSection(&config.Config{ShopPath: shop})
			if !strings.Contains(got, tc.want) {
				t.Errorf("docsSection() = %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

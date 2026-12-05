package steps

import (
	"os"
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

// copyDocs moves shop's shared use case diagram (docs/use-cases.md after the
// copy) into the use cases folder the README links to.
func TestCopyDocs_MovesUseCaseDiagramIntoUseCasesPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		specYAML string
		want     string
	}{
		{"moved specDir", "specDir: docs/shared/specs/use-cases\n", "docs/shared/specs/use-cases/use-cases.md"},
		{"no spec.yaml", "", "docs/use-cases/use-cases.md"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shop, repo := t.TempDir(), t.TempDir()
			for _, d := range []string{"docs/design/monolith", "docs/design/shared"} {
				if err := os.MkdirAll(filepath.Join(shop, filepath.FromSlash(d)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, filepath.Join(shop, "docs/design/shared/use-cases.md"), "diagram")
			writeFile(t, filepath.Join(shop, "docs/design/monolith/architecture.md"), "arch")
			if tc.specYAML != "" {
				writeFile(t, filepath.Join(shop, "spec.yaml"), tc.specYAML)
			}
			copyDocs(shop, repo, "monolith")
			if got := readFile(t, filepath.Join(repo, filepath.FromSlash(tc.want))); got != "diagram" {
				t.Errorf("%s = %q, want the shop diagram", tc.want, got)
			}
			if _, err := os.Stat(filepath.Join(repo, "docs", "use-cases.md")); !os.IsNotExist(err) {
				t.Errorf("docs/use-cases.md must be moved, stat err = %v", err)
			}
			if got := readFile(t, filepath.Join(repo, "docs", "architecture.md")); got != "arch" {
				t.Errorf("other docs must be copied as before, got %q", got)
			}
		})
	}
}

// Without a shared diagram in shop, nothing is created: kickoff writes it.
func TestCopyDocs_NoUseCaseDiagram(t *testing.T) {
	t.Parallel()
	shop, repo := t.TempDir(), t.TempDir()
	for _, d := range []string{"docs/design/monolith", "docs/design/shared"} {
		if err := os.MkdirAll(filepath.Join(shop, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyDocs(shop, repo, "monolith")
	if _, err := os.Stat(filepath.Join(repo, "docs", "use-cases", "use-cases.md")); !os.IsNotExist(err) {
		t.Errorf("no diagram expected, stat err = %v", err)
	}
}

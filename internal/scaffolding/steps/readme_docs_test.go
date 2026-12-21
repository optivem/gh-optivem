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
			got := docsSection(&config.Config{TemplatePath: shop})
			if !strings.Contains(got, tc.want) {
				t.Errorf("docsSection() = %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

// copyDocs copies shop's arch and shared docs into docs/ and nothing else: the
// use case diagram comes with the use cases (copySpec), so copyDocs never
// creates a use cases folder.
func TestCopyDocs_CopiesDocsOnly(t *testing.T) {
	t.Parallel()
	shop, repo := t.TempDir(), t.TempDir()
	for _, d := range []string{"docs/design/monolith", "docs/design/shared"} {
		if err := os.MkdirAll(filepath.Join(shop, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(shop, "docs/design/shared/project-registration.md"), "shared")
	writeFile(t, filepath.Join(shop, "docs/design/monolith/architecture.md"), "arch")
	copyDocs(shop, repo, "monolith")
	for file, want := range map[string]string{"project-registration.md": "shared", "architecture.md": "arch"} {
		if got := readFile(t, filepath.Join(repo, "docs", file)); got != want {
			t.Errorf("docs/%s = %q, want %q", file, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "docs", "use-cases")); !os.IsNotExist(err) {
		t.Errorf("copyDocs must not create docs/use-cases, stat err = %v", err)
	}
}

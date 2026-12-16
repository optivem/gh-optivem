package steps

import (
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The scaffolded gh-optivem.yaml names the use cases folder copySpec copied
// (shop's spec.yaml specDir), so kickoff, characterize and the ATDD use case
// steps find the use cases the spec gate checks. When shop has no spec.yaml or
// names the default folder, the key is omitted and the default applies.
func TestWriteOptivemYAML_UseCasesPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		specYAML string // "" = shop has no spec.yaml
		wantKey  bool
		want     string
	}{
		{"moved specDir", "specDir: docs/shared/specs/use-cases\n", true, "docs/shared/specs/use-cases"},
		{"default specDir", "specDir: docs/use-cases\n", false, projectconfig.DefaultUseCasesPath},
		{"no specDir", "threshold: 90\n", false, projectconfig.DefaultUseCasesPath},
		{"no spec.yaml", "", false, projectconfig.DefaultUseCasesPath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shop, dir := t.TempDir(), t.TempDir()
			if tc.specYAML != "" {
				writeFile(t, filepath.Join(shop, "spec.yaml"), tc.specYAML)
			}
			cfg := &config.Config{
				Arch:           "monolith",
				RepoStrategy:   "monorepo",
				Owner:          "x",
				Repo:           "myrepo",
				FullRepo:       "x/myrepo",
				Lang:           "java",
				TestLang:       "java",
				ProjectURL:     "https://github.com/orgs/x/projects/1",
				SystemPath:     "system",
				SystemTestPath: "system-test",
				RepoDir:        dir,
				ShopPath:       shop,
				IncludeLegacy:  true,
			}
			WriteOptivemYAML(cfg)
			for _, name := range []string{projectconfig.Path, scaffoldedConfigFilenameLegacy} {
				pc, err := projectconfig.LoadFromPath(filepath.Join(dir, name))
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				_, hasKey := pc.SystemTest.Paths[projectconfig.UseCasesPathKey]
				if hasKey != tc.wantKey {
					t.Errorf("%s: use-cases-path present = %v, want %v", name, hasKey, tc.wantKey)
				}
				if got := pc.UseCasesPath(); got != tc.want {
					t.Errorf("%s: UseCasesPath() = %q, want %q", name, got, tc.want)
				}
			}
		})
	}
}

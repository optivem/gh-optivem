package steps

import (
	"path/filepath"
	"testing"

	"github.com/optivem/gh-optivem/internal/config"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The scaffolded gh-optivem.yaml names the use cases folder copySpec copied
// (the specDir of shop's spec: section), so kickoff, characterize and the
// ATDD use case steps find the use cases the spec gate checks. When shop has
// no spec: section or names the default folder, the key is omitted and the
// default applies. The spec: section itself is carried into both configs.
func TestWriteOptivemYAML_UseCasesPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		specYAML string // "" = shop has no spec: section
		wantKey  bool
		want     string
	}{
		{"moved specDir", "specDir: docs/shared/specs/use-cases\n", true, "docs/shared/specs/use-cases"},
		{"default specDir", "specDir: docs/use-cases\n", false, projectconfig.DefaultUseCasesPath},
		{"no specDir", "threshold: 90\n", false, projectconfig.DefaultUseCasesPath},
		{"no spec: section", "", false, projectconfig.DefaultUseCasesPath},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shop, dir := t.TempDir(), t.TempDir()
			if tc.specYAML != "" {
				writeShopSpecSection(t, shop, tc.specYAML)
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
				TemplatePath:   shop,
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
				sc, err := spec.LoadConfig(filepath.Join(dir, name))
				if err != nil || sc.Configured != (tc.specYAML != "") || sc.SpecDir != tc.want {
					t.Errorf("%s: spec: section = %+v, %v; want it carried over from shop", name, sc, err)
				}
			}
		})
	}
}

// init records the greeter ref it copied, so `kickoff remove-sample` reads
// greeter's sample manifest at the scaffold's own ref.
func TestWriteOptivemYAML_RecordsTheTemplateRef(t *testing.T) {
	t.Parallel()
	shop, dir := t.TempDir(), t.TempDir()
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
		TemplatePath:   shop,
		TemplateRef:    "meta-v1.4.0",
		IncludeLegacy:  true,
	}
	WriteOptivemYAML(cfg)
	for _, name := range []string{projectconfig.Path, scaffoldedConfigFilenameLegacy} {
		pc, err := projectconfig.LoadFromPath(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if pc.TemplateRef != "meta-v1.4.0" {
			t.Errorf("%s: template-ref = %q, want meta-v1.4.0", name, pc.TemplateRef)
		}
	}
}

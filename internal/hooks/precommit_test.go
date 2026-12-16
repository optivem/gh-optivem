package hooks

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func multitierConfig() *projectconfig.Config {
	cfg := &projectconfig.Config{}
	cfg.System.Architecture = projectconfig.ArchMultitier
	cfg.System.Backend = projectconfig.TierSpec{Path: "./backend/", Lang: projectconfig.LangJava}
	cfg.System.Frontend = projectconfig.TierSpec{Path: "frontend", Lang: projectconfig.LangTypescript}
	cfg.SystemTest = projectconfig.TierSpec{Path: "system-test\\java", Lang: projectconfig.LangJava}
	return cfg
}

func TestProjects_ListsDeclaredTiersWithCleanPaths(t *testing.T) {
	got := Projects(multitierConfig())
	want := []Project{
		{Name: "backend", Path: "backend", Lang: projectconfig.LangJava},
		{Name: "frontend", Path: "frontend", Lang: projectconfig.LangTypescript},
		{Name: "system-test", Path: "system-test/java", Lang: projectconfig.LangJava},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %+v, want %+v", got, want)
	}
}

func TestProjects_MonolithAtRootAndComponent(t *testing.T) {
	cfg := &projectconfig.Config{}
	cfg.System.Path = "."
	cfg.System.Lang = projectconfig.LangDotnet
	got := Projects(cfg)
	if len(got) != 1 || got[0].Name != "system" || got[0].Path != "" {
		t.Errorf("monolith at root: got %+v", got)
	}

	comp := &projectconfig.Config{Kind: projectconfig.KindComponent}
	comp.Component.Name = "pricing"
	comp.Component.Path = "pricing"
	comp.Component.Lang = projectconfig.LangDotnet
	got = Projects(comp)
	if len(got) != 1 || got[0].Name != "pricing" || got[0].Path != "pricing" {
		t.Errorf("component: got %+v", got)
	}
}

func TestRun_FailingProjectReturnsErrorNamingIt(t *testing.T) {
	var ran []string
	err := Run(Projects(multitierConfig()), func(p Project) error {
		ran = append(ran, p.Name)
		if p.Name == "frontend" {
			return errors.New("tsc failed")
		}
		return nil
	}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "frontend") || strings.Contains(err.Error(), "backend") {
		t.Fatalf("Run error = %v, want one naming only frontend", err)
	}
	if len(ran) != 3 {
		t.Errorf("Run should compile every project after a failure; ran %v", ran)
	}
}

func TestRun_AllPassReturnsNil(t *testing.T) {
	if err := Run(Projects(multitierConfig()), func(Project) error { return nil }, io.Discard); err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
}

func names(ps []Project) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func TestAffected_MapsStagedPathsToOwningProjects(t *testing.T) {
	projects := Projects(multitierConfig())
	cases := []struct {
		name   string
		staged []string
		want   []string
	}{
		{"one project", []string{"frontend/src/app.ts"}, []string{"frontend"}},
		{"two projects, project order", []string{"system-test/java/A.java", "backend/build.gradle"}, []string{"backend", "system-test"}},
		{"outside every project", []string{"README.md", "docs/x.md"}, nil},
		{"prefix is not a parent dir", []string{"backend-old/x.java", "frontendx"}, nil},
		{"windows separators", []string{"backend\\src\\Main.java"}, []string{"backend"}},
		{"nested project path", []string{"system-test/java/x", "system-test/README.md"}, []string{"system-test"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := names(Affected(projects, tc.staged)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Affected(%v) = %v, want %v", tc.staged, got, tc.want)
			}
		})
	}
}

func TestAffected_LongestPathWinsOverRootProject(t *testing.T) {
	cfg := &projectconfig.Config{}
	cfg.System.Path = "."
	cfg.System.Lang = projectconfig.LangDotnet
	cfg.SystemTest = projectconfig.TierSpec{Path: "system-test", Lang: projectconfig.LangJava}
	projects := Projects(cfg)

	if got := names(Affected(projects, []string{"system-test/A.java"})); !reflect.DeepEqual(got, []string{"system-test"}) {
		t.Errorf("system-test file: got %v", got)
	}
	if got := names(Affected(projects, []string{"src/Program.cs", "system-test/A.java"})); !reflect.DeepEqual(got, []string{"system", "system-test"}) {
		t.Errorf("root and system-test files: got %v", got)
	}
}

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

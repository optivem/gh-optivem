package actions

import (
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func systemStartConfig() *projectconfig.Config {
	return &projectconfig.Config{
		System: projectconfig.System{DbMigrationPath: "system/db/migrations"},
		ExternalSystems: projectconfig.ExternalSystems{
			"erp": projectconfig.ExternalSystem{Stub: projectconfig.ExternalSpec{Path: "external-systems/stubs"}},
		},
	}
}

func TestResolveSystemStart(t *testing.T) {
	cases := []struct {
		name   string
		status string
		want   bool
	}{
		{"code-only change starts plain", " M system/monolith/src/Order.java\n?? system/monolith/src/GiftWrap.java\n", false},
		{"new migration restarts", " M system/monolith/src/Order.java\n?? system/db/migrations/V20261214120000__gift_wrap.sql\n", true},
		{"stub mapping change restarts", " M external-systems/stubs/erp/mappings/product.json\n", true},
		{"a sibling with the same prefix is code", "?? system/db/migrations-old/notes.md\n", false},
		{"clean tree starts plain", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			git := newFakeRunner(t, "git")
			git.on([]string{"-C", repo, "status", "--porcelain"}, []byte(tc.status), nil)
			a := newActions(Deps{Git: git, RepoPath: repo, Config: systemStartConfig()})
			ctx := statemachine.NewContext()
			if out := a.resolveSystemStart(ctx); out.Err != nil {
				t.Fatalf("resolve-system-start: %v", out.Err)
			}
			if got := ctx.State[CtxKeySystemStartRestart]; got != tc.want {
				t.Errorf("system-start-restart = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSystemStartNeedsRestart_NoMigrationSetOrStubs(t *testing.T) {
	if systemStartNeedsRestart(&projectconfig.Config{}, []string{"system/db/migrations/V1__x.sql"}) {
		t.Error("a project with no migration set and no stubs restarted")
	}
	if systemStartNeedsRestart(nil, []string{"system/db/migrations/V1__x.sql"}) {
		t.Error("nil config restarted")
	}
}

func fixSystemStartConfig() *projectconfig.Config {
	cfg := systemStartConfig()
	cfg.System.Architecture = projectconfig.ArchMonolith
	cfg.System.Path = "system/monolith"
	return cfg
}

func TestResolveFixSystemStart(t *testing.T) {
	cases := []struct {
		name    string
		changed any
		want    string
	}{
		{"system code fix starts plain", "system/monolith/src/Order.java", "start"},
		{"migration fix restarts", "system/monolith/src/Order.java\nsystem/db/migrations/V2__x.sql", "restart"},
		{"stub mapping fix restarts", "external-systems/stubs/erp/mappings/p.json", "restart"},
		{"test-only fix re-runs without a start", "system-test/at/GiftWrapTest.java", "none"},
		{"no edits re-runs without a start", "", "none"},
		{"unknown edits start", nil, "start"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newActions(Deps{Config: fixSystemStartConfig()})
			ctx := statemachine.NewContext()
			if tc.changed != nil {
				ctx.Set("phase-changed-files", tc.changed)
			}
			if out := a.resolveFixSystemStart(ctx); out.Err != nil {
				t.Fatalf("resolve-fix-system-start: %v", out.Err)
			}
			if got := ctx.State[CtxKeyFixSystemStart]; got != tc.want {
				t.Errorf("fix-system-start = %v, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveFixSystemStart_UnknownArchitectureFails(t *testing.T) {
	cfg := systemStartConfig() // no system.architecture
	a := newActions(Deps{Config: cfg})
	ctx := statemachine.NewContext()
	ctx.Set("phase-changed-files", "system/monolith/src/Order.java")
	out := a.resolveFixSystemStart(ctx)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "architecture") {
		t.Fatalf("err = %v, want an error naming the architecture", out.Err)
	}
	if _, ok := ctx.State[CtxKeyFixSystemStart]; ok {
		t.Error("fix-system-start stamped despite the unknown architecture")
	}
}

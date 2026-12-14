package actions

import (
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

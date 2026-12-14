package actions

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// CtxKeySystemStartRestart is the bool resolveSystemStart stamps: true when
// the system change needs `gh optivem system start --restart`, false when a
// plain `gh optivem system start` picks it up. GATE_SYSTEM_RESTART routes on it.
const CtxKeySystemStartRestart = "system-start-restart"

// resolveSystemStart runs after the system agent in implement-and-verify-system
// and decides how the system is started for the verify run. A plain
// `system start` runs `up -d --build`, so Compose rebuilds and recreates just
// the services whose image changed: enough for a code-only change. It misses
// what lives outside an image: the bind-mounted stub mappings (WireMock reloads
// them only on a recreate) and a new migration (the Flyway sidecar re-runs
// only on a recreate). So a change that touches either restarts.
//
// The change is the uncommitted working tree: the system side is committed
// only after its verify (COMMIT_SYSTEM), so the dirty tree holds the agent's
// edits plus any fixer's, which a single dispatch's delta would not.
func (a actions) resolveSystemStart(ctx *statemachine.Context) statemachine.Outcome {
	if a.deps.Git == nil {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-system-start: git runner not wired")}
	}
	files, err := a.dirtyTreePaths(context.Background())
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-system-start: %w", err)}
	}
	ctx.Set(CtxKeySystemStartRestart, systemStartNeedsRestart(a.deps.Config, files))
	return statemachine.Outcome{}
}

// systemStartNeedsRestart reports whether any changed file lies under the
// project's migration set or a registered external system's stub mappings.
func systemStartNeedsRestart(cfg *projectconfig.Config, files []string) bool {
	if cfg == nil {
		return false
	}
	var roots []string
	if p := cfg.System.DbMigrationPath; p != "" {
		roots = append(roots, p)
	}
	stubs, _ := cfg.ExternalRegistryPaths(projectconfig.ExternalStubPathKey)
	roots = append(roots, stubs...)
	for _, f := range files {
		f = path.Clean(strings.ReplaceAll(f, "\\", "/"))
		for _, root := range roots {
			root = strings.TrimSuffix(path.Clean(strings.ReplaceAll(root, "\\", "/")), "/")
			if f == root || strings.HasPrefix(f, root+"/") {
				return true
			}
		}
	}
	return false
}

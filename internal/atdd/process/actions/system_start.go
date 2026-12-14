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
		for _, root := range roots {
			if underPath(f, root) {
				return true
			}
		}
	}
	return false
}

// CtxKeyFixSystemStart is the string resolveFixSystemStart stamps after a fix
// pass in verify-tests-pass: "none" (the fix touched no system or stand-in
// file, so the running system is current), "start" (a plain `system start`
// rebuilds and recreates the changed services) or "restart" (the fix touched a
// migration or stub mappings, which only a recreate picks up).
// GATE_FIX_SYSTEM_START routes on it.
const CtxKeyFixSystemStart = "fix-system-start"

// resolveFixSystemStart runs after a fix pass, before verify-tests-pass loops
// back to RUN_TESTS: without it a fix to system code would be re-tested
// against the image built before the fix. The fix pass's own edits are
// phase-changed-files (validate-outputs-and-scopes stamps them after every
// dispatch). Unset means the edits are unknown, so the system is started:
// a plain start on an unchanged stack is cheap.
func (a actions) resolveFixSystemStart(ctx *statemachine.Context) statemachine.Outcome {
	raw, ok := ctx.State["phase-changed-files"]
	if !ok {
		ctx.Set(CtxKeyFixSystemStart, "start")
		return statemachine.Outcome{}
	}
	var files []string
	for f := range strings.SplitSeq(fmt.Sprint(raw), "\n") {
		if f = strings.TrimSpace(f); f != "" {
			files = append(files, f)
		}
	}
	start, err := fixSystemStart(a.deps.Config, files)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-fix-system-start: %w", err)}
	}
	ctx.Set(CtxKeyFixSystemStart, start)
	return statemachine.Outcome{}
}

// fixSystemStart classifies a fix pass's changed files: "restart" for a
// migration or stub-mapping change, "start" for any other change under the
// system surface or a simulator, "none" otherwise. An architecture without a
// known system surface is an error: classifying against no system paths would
// call every system fix "none" and re-test the stale image.
func fixSystemStart(cfg *projectconfig.Config, files []string) (string, error) {
	if systemStartNeedsRestart(cfg, files) {
		return "restart", nil
	}
	if cfg == nil {
		// No config to tell system from test files: start, a plain start
		// on an unchanged stack is cheap.
		if len(files) > 0 {
			return "start", nil
		}
		return "none", nil
	}
	roots, ok := cfg.SystemSurfacePaths("")
	if !ok {
		return "", fmt.Errorf("no system paths for architecture %q, so a fix to system code cannot be told from a test fix; set system.architecture to monolith or multitier in gh-optivem.yaml", cfg.System.Architecture)
	}
	// ok is false only for an unknown key; an empty list means the project
	// has no simulators, which is legitimate.
	sims, _ := cfg.ExternalRegistryPaths(projectconfig.ExternalSimulatorPathKey)
	roots = append(roots, sims...)
	for _, f := range files {
		for _, root := range roots {
			if root != "" && underPath(f, root) {
				return "start", nil
			}
		}
	}
	return "none", nil
}

// underPath reports whether file is root or lies under it (slash-normalised).
func underPath(file, root string) bool {
	f := path.Clean(strings.ReplaceAll(file, "\\", "/"))
	r := strings.TrimSuffix(path.Clean(strings.ReplaceAll(root, "\\", "/")), "/")
	return f == r || strings.HasPrefix(f, r+"/")
}

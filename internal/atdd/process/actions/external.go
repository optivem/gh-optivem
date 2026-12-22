package actions

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// CtxKeyTicketHasESCC is the bool parse-ticket stamps when the ticket declares
// External System Contract Criteria; the external contract/stub room keys on it.
const CtxKeyTicketHasESCC = "ticket-has-escc"

// externalSystemNamesFromChangedPaths derives the set of external-system names
// the external-driver-PORT change touched, SOLELY from the preserved port
// changed-paths (interface methods AND DTOs) — never from the driver-adapter
// files an impl step wrote (plan 20260613-1835). The adapter files are
// legitimately empty on a DTO-only port change (#65 view-product-list); the
// port change is the cycle's trigger and is always present (the entry gate
// GATE_EXTERNAL_DRIVER_PORTS_CHANGED is port-keyed).
//
// The external-system-driver-port layer root ends at the `external` segment;
// each system's files live under `<root>/<name>/...`, so <name> is the first
// path segment of every changed path relative to the root, lowercased (a .NET
// folder `JsonPlaceholder` matches the registry key `jsonplaceholder`). Residual `shared`
// code directly under the root (no `<name>/` segment) is ignored.
//
// Shared by resolve-external-system (per-clone membership guard) and
// validate-external-systems-registered (upfront whole-set registration check),
// the two actions that replaced the retired identify-external-system.
func externalSystemNamesFromChangedPaths(changedPaths, root string) map[string]struct{} {
	names := map[string]struct{}{}
	for _, p := range strings.Split(changedPaths, "\n") {
		p = strings.TrimSpace(p)
		if !strings.HasPrefix(p, root+"/") {
			continue
		}
		rel := strings.TrimPrefix(p, root+"/")
		slash := strings.IndexByte(rel, '/')
		if slash <= 0 {
			continue
		}
		names[strings.ToLower(rel[:slash])] = struct{}{}
	}
	return names
}

// touchedExternalSystemNames derives the set of external-system names this
// ticket touched, by PRECEDENCE (plan 20260620-1850): when the ticket declares
// External System Contract Criteria (ticket-has-escc), the explicit escc-systems
// names are authoritative — the contract/stub room may have opened with NO
// external-driver PORT file changed (the #65 list-shaped story), so the
// port-change paths would be empty and must not be the source. Otherwise fall
// back to the names the port change touched (the legacy 90% path). The explicit
// declaration is authoritative when present; an undeclared port change is never
// silently merged in.
//
// ESCC names are matched case-INSENSITIVELY against the registry: tickets read
// "External System: ERP" while the registry key is the lowercase "erp", so the
// declared names are lowercased here — matching the lowercase first path segment
// externalSystemNamesFromChangedPaths returns. Both sources therefore yield the
// same lowercase registry-key space.
func touchedExternalSystemNames(ctx *statemachine.Context, root string) map[string]struct{} {
	if hasESCC, _ := ctx.State[CtxKeyTicketHasESCC].(bool); hasESCC {
		names := map[string]struct{}{}
		systems, _ := ctx.State["escc-systems"].([]string)
		for _, s := range systems {
			s = strings.ToLower(strings.TrimSpace(s))
			if s != "" {
				names[s] = struct{}{}
			}
		}
		return names
	}
	return externalSystemNamesFromChangedPaths(ctx.GetString("external-driver-port-changed-paths"), root)
}

// OnboardExternalSystemGuideURL is the documented route that takes a new
// external system from nothing to a registered one (the external-systems:
// entry, the driver, the stub in Docker Compose, the cloud stages).
const OnboardExternalSystemGuideURL = "https://github.com/optivem/gh-optivem/blob/main/docs/onboard-external-system.md"

// validateExternalSystemsRegistered is the upfront no-silent-skip guard for the
// unrolled external-system contract cycle (plan 20260615-0755 Item 3). It runs
// ONCE in shared-contract, before the per-system clones, and hard-errors if any
// external system the port change touched is absent from the external-systems
// registry (so it would have no clone and be silently skipped — the #65-class
// bug plan 20260613-1835 closed, now seeing the whole changed-set against the
// whole registry rather than one cycle at a time). The zero-names case is
// covered by the entry gate (GATE_EXTERNAL_DRIVER_PORTS_CHANGED), so a non-empty
// port change is guaranteed whenever this runs.
//
// Source is the preserved ctx.State["external-driver-port-changed-paths"] set,
// stashed by validate-outputs-and-scopes when the AT-cascade DSL phase landed
// external-driver-port-changed=true. Deterministic — no agent.
func (a actions) validateExternalSystemsRegistered(ctx *statemachine.Context) statemachine.Outcome {
	cfg := a.deps.Config
	if cfg == nil {
		return statemachine.Outcome{Err: fmt.Errorf("validate-external-systems-registered: gh-optivem.yaml not loaded — driver must inject actions.Deps.Config")}
	}
	root, err := externalDriverPortRoot(cfg)
	if err != nil {
		return statemachine.Outcome{Err: err}
	}
	source := "the external-driver-port change touches"
	if hasESCC, _ := ctx.State[CtxKeyTicketHasESCC].(bool); hasESCC {
		source = "the ticket's External System Contract Criteria name"
	}
	if err := unregisteredExternalSystemsError(cfg, touchedExternalSystemNames(ctx, root), source); err != nil {
		return statemachine.Outcome{Err: err}
	}
	return statemachine.Outcome{}
}

// CheckExternalSystemRegistered runs the validate-external-systems-registered
// check for one named external system, without a story: the external driver
// port must be configured and the system registered. The error names every
// missing piece at once.
func CheckExternalSystemRegistered(cfg *projectconfig.Config, name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return fmt.Errorf("validate-external-systems-registered: the external system name is empty")
	}
	_, rootErr := externalDriverPortRoot(cfg)
	return errors.Join(rootErr, unregisteredExternalSystemsError(cfg, map[string]struct{}{name: {}}, "you named"))
}

// externalDriverPortRoot resolves the one folder whose subfolders are the
// external systems.
func externalDriverPortRoot(cfg *projectconfig.Config) (string, error) {
	roots, err := ResolveLayerPaths([]string{"external-system-driver-port"}, cfg)
	if err != nil {
		return "", fmt.Errorf("validate-external-systems-registered: %w", err)
	}
	if len(roots) == 0 {
		// Runs only when external systems exist; no driver-port root then means
		// the config is inconsistent, so fail loud rather than index roots[0].
		return "", fmt.Errorf("validate-external-systems-registered: layer \"external-system-driver-port\" resolves to no path (system-test.paths.external-system-driver-port) - configure it or declare no external-systems:")
	}
	return roots[0], nil
}

// unregisteredExternalSystemsError returns an error listing the names absent
// from the external-systems: registry, nil when all are registered. source is
// the clause saying where the names come from.
func unregisteredExternalSystemsError(cfg *projectconfig.Config, names map[string]struct{}, source string) error {
	unregistered := map[string]struct{}{}
	for name := range names {
		if _, ok := cfg.ExternalSystems[name]; !ok {
			unregistered[name] = struct{}{}
		}
	}
	if len(unregistered) > 0 {
		return fmt.Errorf("validate-external-systems-registered: %s external system(s) %s not registered in gh-optivem.yaml external-systems: — onboard them (declaring their real-kind) before running the contract-test cycle, following %s", source, strings.Join(sortedSetKeys(unregistered), ", "), OnboardExternalSystemGuideURL)
	}
	return nil
}

// validateRedesignExternalRequiresESCC is the upfront no-silent-no-op guard for
// the redesign-external-system-structure cycle (plan 20260622-1739 Step 4c). The
// redesign path runs no AT/CT cascade, so external-driver-port-changed-paths is
// never populated; the ONLY selection source for which external system(s) the
// reshape targets is the ticket's External System Contract Criteria (escc-systems,
// stamped by parse-ticket). Without ESCC, touchedExternalSystemNames returns the
// empty set, every unrolled clone's external-system-touched is false, and the
// whole cycle silently no-ops (the #65-class bug). This guard hard-errors up front
// so a redesign-external ticket missing its ESCC section fails loud with an
// actionable message rather than completing as a no-op.
//
// parse-ticket always stamps ticket-has-escc (false when the section is absent),
// so a missing key reads as false and surfaces the same actionable error — never a
// silent default-yes. Deterministic — no agent. Mirrors
// validate-external-systems-registered (which runs immediately after and checks
// the ESCC-named systems against the registry).
func (a actions) validateRedesignExternalRequiresESCC(ctx *statemachine.Context) statemachine.Outcome {
	if hasESCC, _ := ctx.State[CtxKeyTicketHasESCC].(bool); !hasESCC {
		return statemachine.Outcome{Err: fmt.Errorf("validate-redesign-external-requires-escc: a redesign-external-system ticket must declare an `## External System Contract Criteria` section naming the external system(s) whose response contract is being reshaped — without it the redesign has no target system and would silently no-op; add the section (with `External System: <name>`) and re-run")}
	}
	return statemachine.Outcome{}
}

// resolveExternalSystem runs at the START of each unrolled external-system
// contract-cycle clone (plan 20260615-0755 Items 2 + 4). Each clone bakes its
// own external-system-name + real-kind into ctx.Params at the sub-flow
// entry; this action reads those baked params and:
//
//  1. Self-guards the clone — stamps ctx.State["external-system-touched"]
//     = (this clone's name ∈ the names-set derived from the port change). The
//     downstream GATE_EXTERNAL_SYSTEM_TOUCHED routes an untouched clone past
//     the whole cycle to its skip end-event, so a ticket runs only the cycles
//     for the external systems it actually touched.
//  2. Copies the baked real-kind param into gate-readable state — the
//     param→State shim (plan verify A): baked sub-flow params land in
//     ctx.Params, but GATE_CONTRACT_REAL_RED_KIND reads ctx.State["real-kind"],
//     and the two spaces have no automatic bridge. The gate binding itself is
//     unchanged.
//
// Replaces the retired identify-external-system action: identity is now baked
// at load time (UnrollExternalSystems), so no runtime path→name resolution,
// no >1 collapse, and no dead external-system-name stamping survive — only this
// minimal guard + shim. Deterministic — no agent.
func (a actions) resolveExternalSystem(ctx *statemachine.Context) statemachine.Outcome {
	cfg := a.deps.Config
	if cfg == nil {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-external-system: gh-optivem.yaml not loaded — driver must inject actions.Deps.Config")}
	}
	name := strings.TrimSpace(ctx.Params["external-system-name"])
	if name == "" {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-external-system: external-system-name not baked into clone params — UnrollExternalSystems must bake it (run on a project with external-systems: declared)")}
	}
	// param→State shim for GATE_CONTRACT_REAL_RED_KIND (verify A). Stamped even
	// on an untouched clone (harmless — the gate is never reached after a skip).
	ctx.Set("real-kind", ctx.Params["real-kind"])

	roots, err := ResolveLayerPaths([]string{"external-system-driver-port"}, cfg)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-external-system: %w", err)}
	}
	if len(roots) == 0 {
		return statemachine.Outcome{Err: fmt.Errorf("resolve-external-system: layer \"external-system-driver-port\" resolves to no path (system-test.paths.external-system-driver-port) - it only runs with external-systems: declared")}
	}
	names := touchedExternalSystemNames(ctx, roots[0])
	_, touched := names[name]
	// Characterize (optivem/gh-optivem#308): one stub and one contract test per
	// external system, shared by every use case that uses it. A system an
	// earlier use case already built is reused, not rebuilt.
	if touched && characterizing(ctx) {
		built, err := a.externalSystemAlreadyBuilt(ctx, roots[0], name)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("resolve-external-system: %w", err)}
		}
		if built {
			touched = false
			fmt.Fprintf(a.deps.Out.Phase, "External system %s already has its stub and contract test; reusing them.\n", name)
		}
	}
	ctx.Set("external-system-touched", touched)
	return statemachine.Outcome{}
}

// characterizing reports whether the run is `gh optivem characterize` (the
// flow presets State characterize=true).
func characterizing(ctx *statemachine.Context) bool {
	v, _ := ctx.State["characterize"].(bool)
	return v
}

// externalSystemAlreadyBuilt reports whether external system name is already
// built, judged from the committed tree of the base branch (State
// review-base, set by start-review-branch; HEAD when unset), never the
// working tree (optivem/gh-optivem#308): a half-built system an earlier run
// left behind when it halted is not counted. The base branch holds only the
// merged tests PRs of earlier use cases, whose external layer ran to the end.
// Built means all three of: a driver port file (under
// <external-system-driver-port>/<name>), a stub file (under the system's
// registry stub.path) and a contract test (under ct-test) naming the system.
// Placeholder files (.gitkeep, README) do not count. Names match exactly after
// normaliseSystemName on both sides (see pathNamesSystem).
func (a actions) externalSystemAlreadyBuilt(ctx *statemachine.Context, portRoot, name string) (bool, error) {
	cfg := a.deps.Config
	want := normaliseSystemName(name)
	stub := ""
	for key, sys := range cfg.ExternalSystems {
		if normaliseSystemName(key) == want {
			stub = sys.Stub.Path
		}
	}
	// A stub path no other system shares is this system's own: any file
	// under it is its stub. A shared stubs dir needs a file naming it.
	stubWant := ""
	for key, sys := range cfg.ExternalSystems {
		if normaliseSystemName(key) != want && path.Clean(sys.Stub.Path) == path.Clean(stub) {
			stubWant = want
		}
	}
	ctRoots, err := ResolveLayerPaths([]string{"ct-test"}, cfg)
	if err != nil {
		return false, err
	}
	if stub == "" || len(ctRoots) == 0 {
		return false, nil
	}
	ref := strings.TrimSpace(ctx.GetString(CtxKeyReviewBase))
	if ref == "" {
		ref = "HEAD"
	}
	out, err := a.gitIn(a.deps.RepoPath, "ls-tree", "-r", "--name-only", ref)
	if err != nil {
		return false, fmt.Errorf("list the committed files of %s: %w", ref, err)
	}
	files := strings.Split(strings.TrimSpace(string(out)), "\n")
	return anyCommittedFileNaming(files, []string{portRoot}, want) &&
		anyCommittedFileNaming(files, []string{stub}, stubWant) &&
		anyCommittedFileNaming(files, ctRoots, want), nil
}

// anyCommittedFileNaming reports whether a committed, non-placeholder file
// under one of roots names the system (pathNamesSystem on its path below the
// root); an empty want accepts any such file.
func anyCommittedFileNaming(files, roots []string, want string) bool {
	for _, f := range files {
		base := strings.ToLower(path.Base(f))
		if base == ".gitkeep" || base == ".keep" || strings.HasPrefix(base, "readme") {
			continue
		}
		for _, r := range roots {
			r = strings.TrimSuffix(path.Clean(filepath.ToSlash(r)), "/")
			if rel, ok := strings.CutPrefix(f, r+"/"); ok && (want == "" || pathNamesSystem(rel, want)) {
				return true
			}
		}
	}
	return false
}

// normaliseSystemName lower-cases name and drops '-', '_', '.' and spaces, so
// "Erp", "erp", "payment-gateway" and "PaymentGateway" compare equal.
func normaliseSystemName(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '-', '_', '.', ' ':
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}

// systemFileSuffixes are the role suffixes a per-system file name carries
// after the system's name (ErpContractTest, ErpStubContractIsolatedTest).
var systemFileSuffixes = []string{"stubcontractisolatedtest", "contractisolatedtest", "contracttest", "mappings", "mapping", "stubs", "stub", "driver", "test"}

// pathNamesSystem reports whether rel (a path below a layer root) names the
// system whose normalised name is want, exactly: a directory segment equal to
// it ("erp/", "Erp/"), a file stem equal to it once a role suffix is removed
// ("ErpContractTest"), or a file stem whose leading separator-delimited words
// spell it ("erp-products.json", "payment-gateway-orders.json"). "tax" never
// matches "TaxiContractTest" or "taxi-rates.json".
func pathNamesSystem(rel, want string) bool {
	if want == "" {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, d := range parts[:len(parts)-1] {
		if normaliseSystemName(d) == want {
			return true
		}
	}
	file := parts[len(parts)-1]
	stem := strings.TrimSuffix(file, path.Ext(file))
	n := normaliseSystemName(stem)
	if n == want {
		return true
	}
	for _, suf := range systemFileSuffixes {
		if strings.TrimSuffix(n, suf) == want && strings.HasSuffix(n, suf) {
			return true
		}
	}
	words := strings.FieldsFunc(stem, func(r rune) bool { return r == '-' || r == '_' || r == '.' || r == ' ' })
	joined := ""
	for _, w := range words {
		joined += strings.ToLower(w)
		if joined == want {
			return true
		}
		if len(joined) >= len(want) {
			break
		}
	}
	return false
}

// sortedSetKeys returns the keys of a string-set in deterministic order, so
// the external-system actions' error messages are stable across map-iteration
// order.
func sortedSetKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

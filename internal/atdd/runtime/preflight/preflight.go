// Package preflight validates that the consumer's gh-optivem.yaml maps
// onto a real on-disk layout and a real remote setup before any ATDD
// agent or board work runs. It is the runtime backstop for "did the
// operator's directories actually match the schema, and do the services
// the schema names actually exist?" — the answer must be yes before
// implement-ticket dispatches anything.
//
// Three classes of check:
//
//  1. Repo-level local. Every slug in cfg.Repos() must resolve (via
//     repolocator) to a path that exists, is a directory, and contains
//     a `.git` entry.
//  2. Tier-level local. Every populated tier (system or backend+frontend,
//     plus system-test, plus declared external-systems) must have its
//     `path` join cleanly with its host repo's local clone.
//  3. Remote (optional). When the corresponding Options field is non-nil,
//     also verify that every repo slug exists on GitHub, every declared
//     sonar org + project key exists on SonarCloud, and the project board
//     URL resolves. nil fields mean "skip that class" — tests inject
//     fakes; production wires real clients in the cobra layer.
//
// Failures are aggregated — preflight does not return on the first error.
// The operator gets one multi-line error block listing every missing item.
package preflight

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/testselect"
	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// Options bundles the optional inputs to Run. All four remote-check
// fields default to nil = skip; production wires them via the cobra
// layer (see runImplementTicketPreflight, runConfigPreflight). Tests
// inject fakes per scenario without dragging in real network clients.
//
// Function-typed fields beat single-method interfaces here because each
// remote check is exactly one call — wrapping it in an interface adds
// boilerplate without buying polymorphism.
type Options struct {
	// Workspace is the operator-supplied workspace root (from the
	// --workspace flag). When empty, repolocator defaults to
	// filepath.Dir(cwd).
	Workspace string

	// Cwd is the working directory used by the default branch of the
	// resolver. When empty, the process CWD is used.
	Cwd string

	// RepoExists reports whether a GitHub repo slug (owner/name) is
	// visible to the authenticated gh CLI. nil = skip the repo-existence
	// remote check.
	RepoExists func(ctx context.Context, slug string) (bool, error)

	// SonarOrgExists reports whether a SonarCloud organization with the
	// given key exists. nil = skip the org check (and per-tier project
	// checks; without an org to anchor them they have no remote contract
	// to verify).
	SonarOrgExists func(ctx context.Context, key string) (bool, error)

	// SonarProjectExists reports whether a SonarCloud project with the
	// given key exists. nil = skip the project-existence remote check.
	SonarProjectExists func(ctx context.Context, key string) (bool, error)

	// BoardURLOK verifies that cfg.Project.URL resolves and is visible
	// to the authenticated gh CLI. nil = skip the board-URL check.
	BoardURLOK func(ctx context.Context, projectURL string) error

	// Engine is the loaded ATDD state machine (process-flow.yaml). When
	// non-nil, preflight runs two engine-derived sweeps against cfg: the
	// scope-resolution sweep (every writing-agent MID's inline `read:` /
	// `write:` scope lists through actions.ResolveLayerPaths, surfacing any
	// unresolvable layer — missing Family A switch case, blank cfg path,
	// unknown Family B key) and the suite-existence sweep (every `suite:`
	// literal the flow requests, expanded to concrete per-channel ids and
	// checked against tests.yaml). Both surface at startup instead of mid-run
	// — the scope sweep inside validate-outputs-and-scopes, the suite check
	// inside runner.selectSuites after agents have already committed.
	//
	// Both `gh optivem implement` and `gh optivem config preflight` wire the
	// embedded default engine here (via defaultPreflightOptions), so the two
	// surfaces validate against one definition of "ready to implement". nil =
	// skip both sweeps — the function-level contract tests rely on this, and
	// any future caller that wants the structural-only checks can pass nil.
	Engine *statemachine.Engine

	// Entry is the process the command will run (`main` for implement and
	// `config preflight`, `characterize` for characterize). The engine sweeps
	// check only the processes reachable from it through call edges, so a repo
	// only needs the layer keys the command can actually reach (#136). Empty
	// checks every process of the engine (structural tests).
	Entry string

	// Out receives notes (a skipped check, the entry that was checked). nil =
	// os.Stderr.
	Out io.Writer

	// MissingEnvVars, when non-nil, returns the names of every required
	// credential environment variable that is currently unset. Each name
	// becomes one aggregated failure line, so a missing token folds into the
	// same error block as missing repos/tiers/suites — the operator sees
	// every gap in one pass and fixes them with a single shell restart
	// instead of fix-one-restart-discover-next. nil = skip (tests and any
	// caller with no env-var contract). Runs even on a nil cfg — credential
	// presence is independent of project layout. Production wires
	// config.MissingRequiredEnvVars via defaultPreflightOptions.
	MissingEnvVars func() []string

	// ClaudeCheck verifies the `claude` CLI is on PATH and runnable.
	// nil = skip (used by the v1 --manual-agents fallback that doesn't
	// need the CLI, and by config-flow callers that don't dispatch
	// agents). Production callers point at preflight.VerifyClaude;
	// tests inject canned-result stubs. Same nil=skip convention as
	// the remote-check fields above so a failed claude check folds
	// into the aggregated error block alongside any missing repos or
	// tier directories. Runs even on a nil cfg — claude readiness is
	// independent of project layout.
	ClaudeCheck func(ctx context.Context) error
}

// Run validates cfg's declared layout (local FS) and optionally its
// remote setup (GitHub repos, SonarCloud org + projects, project board
// URL). Returns nil when everything checks out. Otherwise returns a
// single error whose Error() lists every failure on its own line,
// prefixed with "  - ". Callers print it directly to stderr and exit
// non-zero.
//
// A nil cfg skips the structural checks (nothing to compare against)
// but still runs Options.ClaudeCheck when set, since claude readiness is
// independent of project layout.
func Run(ctx context.Context, cfg *projectconfig.Config, opts Options) error {
	failures := cfgIndependentFailures(ctx, opts)

	if cfg == nil {
		return aggregateFailures(failures)
	}
	res, err := repolocator.Resolve(cfg, opts.Workspace, opts.Cwd)
	if err != nil {
		return fmt.Errorf("preflight: resolve repos: %w", err)
	}

	// Repo-level local checks.
	slugs := cfg.Repos()
	for _, slug := range slugs {
		if msg := repoLocalFailure(slug, res.Local[slug]); msg != "" {
			failures = append(failures, msg)
		}
	}

	// Tier-level local checks. Each tier has a (field-name, repo-slug,
	// path) triple; we look up the host repo's local clone and join the
	// tier's path onto it.
	for _, tier := range collectTiers(cfg) {
		hostPath := res.Local[tier.repo]
		if hostPath == "" {
			// Already reported above as a repo-level failure; skip
			// the tier-level check to avoid double-counting.
			continue
		}
		if msg := tierLocalFailure(tier, filepath.Join(hostPath, tier.path)); msg != "" {
			failures = append(failures, msg)
		}
	}

	// Remote checks (optional; only run when the corresponding Options
	// field is non-nil).
	failures = append(failures, runRepoExistsChecks(ctx, slugs, opts.RepoExists)...)
	failures = append(failures, runSonarChecks(ctx, cfg, opts)...)
	failures = append(failures, runBoardURLCheck(ctx, cfg, opts.BoardURLOK)...)

	// Required adapter channel members (Validate does not demand them, so
	// each command checks what it needs at its own start). The scope sweep
	// below reports any missing system-test.paths.<key> its MIDs use.
	failures = append(failures, requiredAdapterMemberFailures(cfg)...)

	// Scope-resolution sweep (optional; only runs when an engine is wired).
	failures = append(failures, runScopeResolutionChecks(cfg, opts.Engine, opts.Entry)...)

	// Every layer key any MID scope in the engine uses, plus the keys non-scope
	// code reads (the characterize assertion gate), resolved up front so a
	// missing system-test.paths.<key> is named here, not after agents ran.
	failures = append(failures, runRequiredLayerChecks(cfg, opts.Engine, opts.Entry, opts.Out, failures)...)

	// Scope-block render dry-run (optional; only runs when an engine is wired).
	// Exercises the exact render path a live dispatch takes — for every
	// writing-MID, render its read:/write: scope block via the same
	// clauderun.RenderScopeBlock the dispatcher calls — so a config that would
	// leak an unresolvable scope key into a prompt (the multitier system-path
	// collapse, a Family B key with a blank cfg path) aborts here, before the
	// BPMN main process, instead of 20 minutes into a run (plan 20260619-1953).
	failures = append(failures, runScopeRenderChecks(cfg, opts.Engine, opts.Entry)...)

	// Suite-existence sweep (optional; only runs when an engine is wired).
	// Resolve the project's tests.yaml against the system-test repo's local
	// clone. An empty path — no system-test.config declared, or its repo
	// didn't resolve above (already reported as a repo-level failure) — skips
	// the check.
	failures = append(failures, runSuiteExistenceChecks(cfg, opts.Engine, testsYAMLPath(cfg, res.Local))...)

	// Effective-suite resolution sweep (optional; only runs when an engine is
	// wired). Independent of tests.yaml: it validates that every `${suite}`
	// placeholder is statically resolvable through the call graph, not that the
	// resolved ids are declared (runSuiteExistenceChecks owns that).
	failures = append(failures, runEffectiveSuiteResolutionChecks(opts.Engine)...)

	return aggregateFailures(failures)
}

// cfgIndependentFailures collects the failures that do not depend on project
// layout: missing required env vars and the claude CLI check.
func cfgIndependentFailures(ctx context.Context, opts Options) []string {
	var failures []string

	// Required env-var presence. Runs before any cfg-dependent work so it
	// surfaces even on a nil cfg, and folds into the same aggregated error
	// block as the structural failures — one restart fixes every
	// missing credential at once.
	if opts.MissingEnvVars != nil {
		for _, name := range opts.MissingEnvVars() {
			failures = append(failures, fmt.Sprintf("environment variable %s is not set (required)", name))
		}
	}

	// Local-tool check: claude CLI presence. Runs before any cfg-dependent
	// work so its failure surfaces even on a nil cfg, and folds into the
	// same aggregated error block as the structural failures.
	if opts.ClaudeCheck != nil {
		if err := opts.ClaudeCheck(ctx); err != nil {
			failures = append(failures, err.Error())
		}
	}
	return failures
}

// testsYAMLPath returns the system-test repo's tests.yaml path, or "" when no
// system-test.config is declared or its repo did not resolve.
func testsYAMLPath(cfg *projectconfig.Config, local map[string]string) string {
	if cfg.SystemTest.Config == "" {
		return ""
	}
	hostPath := local[cfg.SystemTest.Repo]
	if hostPath == "" {
		return ""
	}
	return filepath.Join(hostPath, cfg.SystemTest.Config)
}

// repoLocalFailure checks one repo's resolved local clone path and returns the
// failure line, or "" when it is a git repository directory.
func repoLocalFailure(slug, path string) string {
	if path == "" {
		return fmt.Sprintf("repo %s: no local path resolved", slug)
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Sprintf("repo %s: local clone %s does not exist", slug, path)
		}
		return fmt.Sprintf("repo %s: stat %s: %v", slug, path, err)
	}
	if !info.IsDir() {
		return fmt.Sprintf("repo %s: %s is not a directory", slug, path)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return fmt.Sprintf("repo %s: %s is not a git repository (no .git entry)", slug, path)
	}
	return ""
}

// tierLocalFailure checks one tier's full path and returns the failure line,
// or "" when it is an existing directory.
func tierLocalFailure(tier tierCheck, full string) string {
	info, err := os.Stat(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Sprintf("%s: %s does not exist", tier.field, full)
		}
		return fmt.Sprintf("%s: stat %s: %v", tier.field, full, err)
	}
	if !info.IsDir() {
		return fmt.Sprintf("%s: %s is not a directory", tier.field, full)
	}
	return ""
}

// runScopeResolutionChecks iterates every writing-agent MID in the loaded
// state machine and resolves each MID's `read:` / `write:` layer lists
// against cfg via actions.ResolveLayerPaths. Any layer that fails to
// resolve — Family A key missing a switch case, blank cfg path,
// unknown Family B key — becomes one failure line, prefixed with the MID
// name and list (`read`/`write`) so the operator can locate the drift.
//
// nil engine = skip (matches the existing nil-check convention for
// optional check classes). Templated task-names on the `fix` LOW
// (`task-name: "fix-${failure-kind}"`) are skipped because their scope is
// inherited from `originating-task-name` at runtime and they have no
// concrete MID identity of their own.
func runScopeResolutionChecks(cfg *projectconfig.Config, eng *statemachine.Engine, entry string) []string {
	if eng == nil || cfg == nil {
		return nil
	}
	var failures []string
	for processName, proc := range reachableProcesses(eng, entry) {
		node, ok := firstConcreteMID(proc)
		if !ok {
			continue
		}
		for _, list := range []struct {
			name   string
			layers []string
		}{
			{"read", node.Raw.Read},
			{"write", node.Raw.Write},
		} {
			if len(list.layers) == 0 {
				continue
			}
			if msg := scopeListFailure(processName, list.name, list.layers, cfg); msg != "" {
				failures = append(failures, msg)
			}
		}
	}
	return failures
}

// firstConcreteMID returns the first execute-agent call-activity in proc whose
// task-name is a concrete value (non-empty, no ${…} placeholder).
func firstConcreteMID(proc *statemachine.Process) (statemachine.Node, bool) {
	for _, node := range proc.Nodes {
		if node.Kind != statemachine.CallActivity || node.Raw.Process != "execute-agent" {
			continue
		}
		task := node.Raw.Params["task-name"]
		if task == "" || strings.Contains(task, "${") {
			continue
		}
		return node, true
	}
	return statemachine.Node{}, false
}

// scopeListFailure resolves one non-empty layer list and returns the failure
// line, or "" when the list resolves to at least one real path.
func scopeListFailure(processName, listName string, layers []string, cfg *projectconfig.Config) string {
	resolved, err := actions.ResolveLayerPaths(layers, cfg)
	if err != nil {
		return fmt.Sprintf("MID %s %s scope: %v", processName, listName, err)
	}
	// Channel-blind whole-system expansion through the SAME resolver
	// the runtime scope check uses (actions.AddSystemSurfaceScope with
	// channel=""): on multitier this appends the system-path layer's
	// tier surface (both tiers) so a non-empty declared list no longer
	// collapses to zero paths after ResolveLayerPaths skips the
	// monolith-only system-path key. No duplicate mapping logic.
	resolved, err = actions.AddSystemSurfaceScope(layers, resolved, "", cfg)
	if err != nil {
		return fmt.Sprintf("MID %s %s scope: %v", processName, listName, err)
	}
	// Emptiness gate: a declared, non-empty layer list that resolves
	// to no real path means the write/read scope silently collapsed —
	// the bug class this plan closes (a re-introduced monolith-only
	// skip, or a misconfigured multitier whose tier surfaces are
	// blank). ResolveLayerPaths errors on a blank Family A/B value, so
	// the only way an empty string reaches `resolved` is an
	// architecture-shaped surface collapse — count non-empty paths so
	// a [""] / ["",""] surface is flagged, not silently treated as a
	// resolved scope. Surface it statically in <1s instead of leaving
	// it to a live dispatch's scope-diff halt.
	for _, p := range resolved {
		if p != "" {
			return ""
		}
	}
	return fmt.Sprintf("MID %s %s scope: resolves to no paths on this %s config (layer collapsed)", processName, listName, cfg.System.Architecture)
}

// runScopeRenderChecks renders every writing-agent MID's read:/write: scope
// block through the same clauderun.RenderScopeBlock the live dispatcher calls
// (driver → renderPrompt → renderScopeBlock), so a scope key that would
// resolve to no real path — the multitier `system-path` collapse, a Family B
// key with a blank cfg path — fails here, at preflight, before the BPMN main
// process, rather than leaking `(unresolved)` into a live prompt and surfacing
// 20 minutes later as a build / scope-diff failure.
//
// It complements runScopeResolutionChecks: that walk resolves the layer→path
// view (actions.ResolveLayerPaths) and flags a *total* collapse to zero paths;
// this one exercises the placeholder-map render view and flags *any single*
// unresolvable key — the partial `(unresolved)` alongside a still-valid key
// the collapse gate let through. The render path is the one the agent's prompt
// is built from, so this is the highest-fidelity guard.
//
// Channel-blind (channel="") like runScopeResolutionChecks: on multitier the
// surface resolves to both tiers, proving `system-path` names a real path on
// this config. nil engine / cfg skips (the optional-check convention). The
// dispatcher only renders a scope block when both read: and write: are
// non-empty (scope: none / command-only MIDs leave ${scope-block} unfilled),
// so this mirror skips a MID whose either list is empty. Templated fix-*
// task-names are skipped — same rationale as runScopeResolutionChecks.
func runScopeRenderChecks(cfg *projectconfig.Config, eng *statemachine.Engine, entry string) []string {
	if eng == nil || cfg == nil {
		return nil
	}
	placeholders := cfg.PlaceholderMap()
	var surface []string
	if cfg.System.Architecture == projectconfig.ArchMultitier {
		if paths, ok := cfg.SystemSurfacePaths(""); ok {
			surface = paths
		}
	}
	var failures []string
	for processName, proc := range reachableProcesses(eng, entry) {
		node, ok := firstConcreteMID(proc)
		if !ok {
			continue
		}
		// Mirror the dispatcher's render gate (clauderun renderPrompt): a
		// scope block is only rendered when both read: and write: are
		// non-empty, so an empty either side cannot leak `(unresolved)`.
		if len(node.Raw.Read) == 0 || len(node.Raw.Write) == 0 {
			continue
		}
		if _, err := clauderun.RenderScopeBlock(node.Raw.Read, node.Raw.Write, placeholders, "", surface); err != nil {
			failures = append(failures, fmt.Sprintf("MID %s %v", processName, err))
		}
	}
	sort.Strings(failures)
	return failures
}

// runSuiteExistenceChecks validates that every test-suite id the ATDD
// process flow will request via `gh optivem system-test run --suite=…` actually
// exists in the project's tests.yaml — surfacing a renamed or missing suite
// at preflight time instead of deep inside the pipeline (runner.selectSuites)
// after agents have already done work and committed.
//
// The expected set is derived deterministically, never invented: the distinct
// `suite:` literals declared on the loaded engine's nodes, expanded to
// concrete per-channel ids against cfg, then filtered to the suites the
// project can actually reach (contract suites only when external systems are
// configured — they live solely on the external-driver-port-changed branch a
// no-external project never takes). nil engine / cfg, or an empty
// testsYAMLPath (no system-test.config declared, or its repo didn't resolve),
// skips the check — matching the nil-skip convention of the other optional
// check classes. A tests.yaml that fails to load is itself surfaced as one
// failure line naming the path.
func runSuiteExistenceChecks(cfg *projectconfig.Config, eng *statemachine.Engine, testsYAMLPath string) []string {
	if eng == nil || cfg == nil || testsYAMLPath == "" {
		return nil
	}
	literals := collectSuiteLiterals(eng)
	if len(literals) == 0 {
		return nil
	}
	tests, err := runner.LoadTests(testsYAMLPath)
	if err != nil {
		// LoadTests already names the path in its wrapped error, so the
		// field-name prefix alone keeps the line from repeating the path twice.
		return []string{fmt.Sprintf("system-test.config: %v", err)}
	}
	declared := make(map[string]bool, len(tests.Suites))
	for _, id := range tests.SuiteIDs() {
		declared[id] = true
	}

	hasExternal := len(cfg.ExternalSystems) > 0

	expected := make(map[string]bool)
	for _, lit := range literals {
		if strings.HasPrefix(lit, "contract") && !hasExternal {
			continue
		}
		// Channel-aware expansion through the SAME source the runtime/CLI use
		// (testselect.ExpandSuiteGroups): the `acceptance` alias unrolls to
		// acceptance-parallel-<ch> + acceptance-isolated-<ch> per cfg.Channels, every
		// other literal passes through (project-declared group aliases resolve
		// via tests.SuiteGroups). One function = preflight validates exactly
		// the ids the runtime's `--suite=` emission requests.
		for _, id := range testselect.ExpandSuiteGroups([]string{lit}, tests.SuiteGroups, cfg.Channels) {
			expected[id] = true
		}
	}

	var failures []string
	for id := range expected {
		if !declared[id] {
			failures = append(failures, fmt.Sprintf(
				"tests suite %q is required by the ATDD process flow but not declared in %s; available: %s",
				id, testsYAMLPath, strings.Join(tests.SuiteIDs(), ", ")))
		}
	}
	sort.Strings(failures)
	return failures
}

// collectSuiteLiterals returns the distinct, concrete `suite:` param values
// declared across every node in the engine, in sorted order. Mirrors the
// node-walk shape of runScopeResolutionChecks. Skips the explicit-empty
// verify-noop sentinel ("") and any value carrying a ${…} placeholder
// (runtime-resolved; its concrete value originates at the literal call site
// the sweep already sees).
func collectSuiteLiterals(eng *statemachine.Engine) []string {
	seen := map[string]bool{}
	var out []string
	for _, proc := range eng.Processes {
		for _, node := range proc.Nodes {
			suite := node.Raw.Params["suite"]
			if suite == "" || strings.Contains(suite, "${") {
				continue
			}
			if seen[suite] {
				continue
			}
			seen[suite] = true
			out = append(out, suite)
		}
	}
	sort.Strings(out)
	return out
}

// runEffectiveSuiteResolutionChecks is the placeholder-coverage half of the
// suite-existence sweep. collectSuiteLiterals validates the concrete `suite:`
// literals but deliberately skips `${…}` placeholders; this pass closes that
// gap by walking the engine's call graph from its root processes, threading
// each call-activity's resolved param environment down into the callee exactly
// as the runtime's ExpandParams params-chain does, and flagging any node whose
// `suite` param cannot be resolved to a concrete value from static call-site
// params — i.e. one that bottoms out in runtime state.
//
// That is the precise failure that let `--suite=contract` reach the runner
// (plan 20260606-1458): a `${suite}` placeholder resolved at run time from a
// value no static call site bound, the runner rejected it ("suite(s) not
// found"), and the never-ran command was mis-read as a red test that spun the
// fixer for hours. Surfacing it here turns that into a sub-second startup error.
//
// Resolvable placeholders are NOT re-validated against tests.yaml here — every
// value they can resolve to is itself a `suite:` literal bound at some call
// site, which collectSuiteLiterals already checks. nil engine = skip, matching
// the nil-skip convention of the other optional check classes.
func runEffectiveSuiteResolutionChecks(eng *statemachine.Engine) []string {
	if eng == nil {
		return nil
	}
	// Root processes = those never targeted by a call-activity. The walk
	// starts there with an empty env; concrete `suite:` values are bound at
	// intermediate call sites and propagate down through `${suite}` forwarders.
	w := &suiteWalker{
		eng:      eng,
		failures: map[string]bool{},
		visited:  map[string]bool{},
	}
	for _, name := range rootProcessNames(eng) {
		w.walk(name, map[string]string{})
	}

	out := make([]string, 0, len(w.failures))
	for f := range w.failures {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// rootProcessNames returns the processes never targeted by a call-activity,
// in sorted order for a deterministic walk.
func rootProcessNames(eng *statemachine.Engine) []string {
	called := map[string]bool{}
	for _, proc := range eng.Processes {
		for _, node := range proc.Nodes {
			if node.Raw.Process != "" {
				called[node.Raw.Process] = true
			}
		}
	}
	roots := make([]string, 0, len(eng.Processes))
	for name := range eng.Processes {
		if !called[name] {
			roots = append(roots, name)
		}
	}
	sort.Strings(roots)
	return roots
}

// suiteWalker walks the call graph threading each call-site's resolved param
// environment into the callee, collecting nodes whose `suite` param is not
// statically resolvable.
type suiteWalker struct {
	eng      *statemachine.Engine
	failures map[string]bool
	visited  map[string]bool
}

func (w *suiteWalker) walk(procName string, env map[string]string) {
	proc, ok := w.eng.Processes[procName]
	if !ok {
		return
	}
	// Memoise on (process, effective suite): the suite param is the only
	// value this sweep cares about, so two invocations that agree on it
	// explore identically. Bounds the fix-loop / shared-subprocess fan-in.
	sig := procName + "\x00" + env["suite"]
	if w.visited[sig] {
		return
	}
	w.visited[sig] = true

	for _, node := range proc.Nodes {
		if raw, ok := node.Raw.Params["suite"]; ok {
			if _, resolved := resolveParam(raw, env); !resolved {
				w.failures[fmt.Sprintf(
					"node %s in process %q requests a test suite that is not statically resolvable (%q resolves only from runtime state); every verify call site must bind a concrete suite so a bad suite cannot reach the runner",
					node.ID, procName, raw)] = true
			}
		}
		if node.Raw.Process != "" {
			w.walk(node.Raw.Process, resolvedChildEnv(node.Raw.Params, env))
		}
	}
}

// resolvedChildEnv resolves a call-site's params against env. Unresolved
// params are omitted so the callee sees the key as absent (still unresolved)
// rather than as empty-bound.
func resolvedChildEnv(params, env map[string]string) map[string]string {
	childEnv := map[string]string{}
	for k, v := range params {
		if rv, ok := resolveParam(v, env); ok {
			childEnv[k] = rv
		}
	}
	return childEnv
}

// resolveParam substitutes ${k} occurrences in a YAML param value against env,
// the same params-chain ExpandParams uses (state fallback excluded — that is
// exactly the dynamic resolution this sweep refuses to simulate). A literal
// (including the empty-string verify-noop sentinel) resolves to itself. A value
// with a ${…} whose key is absent from env is reported unresolved.
func resolveParam(raw string, env map[string]string) (string, bool) {
	if !strings.Contains(raw, "${") {
		return raw, true
	}
	out := raw
	for k, v := range env {
		out = strings.ReplaceAll(out, "${"+k+"}", v)
	}
	if strings.Contains(out, "${") {
		return "", false
	}
	return out, true
}

// aggregateFailures returns nil when failures is empty; otherwise a
// single error whose Error() lists every entry on its own bulleted line
// in sorted order. Centralised so the nil-cfg short-circuit path and
// the full structural path use one format.
func aggregateFailures(failures []string) error {
	if len(failures) == 0 {
		return nil
	}
	sort.Strings(failures)
	return fmt.Errorf("preflight failed:\n  - %s", strings.Join(failures, "\n  - "))
}

// runRepoExistsChecks calls RepoExists once per slug. A nil checker
// means the operator opted out; the call is a no-op.
func runRepoExistsChecks(ctx context.Context, slugs []string, check func(context.Context, string) (bool, error)) []string {
	if check == nil {
		return nil
	}
	var failures []string
	for _, slug := range slugs {
		ok, err := check(ctx, slug)
		if err != nil {
			failures = append(failures, fmt.Sprintf("repo %s: remote check failed: %v", slug, err))
			continue
		}
		if !ok {
			failures = append(failures, fmt.Sprintf("repo %s: does not exist on GitHub (or not visible to your gh auth)", slug))
		}
	}
	return failures
}

// runSonarChecks verifies the SonarCloud org + every declared per-tier
// project key. Org check gates the per-tier checks: if the org isn't
// there, the project keys can't exist either and the per-tier failures
// would just be noise.
func runSonarChecks(ctx context.Context, cfg *projectconfig.Config, opts Options) []string {
	if opts.SonarOrgExists == nil && opts.SonarProjectExists == nil {
		return nil
	}
	if cfg.Sonar.Organization == "" {
		// Validate already rejects empty org when arch is set, so the
		// only way to land here is a partial config where there's
		// nothing meaningful to check remotely.
		return nil
	}
	var failures []string
	orgOK := true
	if opts.SonarOrgExists != nil {
		ok, err := opts.SonarOrgExists(ctx, cfg.Sonar.Organization)
		if err != nil {
			failures = append(failures, fmt.Sprintf("sonar.organization %s: remote check failed: %v", cfg.Sonar.Organization, err))
			orgOK = false
		} else if !ok {
			failures = append(failures, fmt.Sprintf("sonar.organization %s: does not exist on SonarCloud", cfg.Sonar.Organization))
			orgOK = false
		}
	}
	if !orgOK || opts.SonarProjectExists == nil {
		return failures
	}
	for _, sp := range collectSonarProjects(cfg) {
		ok, err := opts.SonarProjectExists(ctx, sp.key)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s %s: remote check failed: %v", sp.field, sp.key, err))
			continue
		}
		if !ok {
			failures = append(failures, fmt.Sprintf("%s %s: does not exist on SonarCloud", sp.field, sp.key))
		}
	}
	return failures
}

// runBoardURLCheck verifies cfg.Project.URL resolves via the gh CLI.
// Empty project.url is accepted at validate-time (Rule 9 in
// projectconfig.Validate) — preflight respects that: with no URL set,
// there's nothing to verify here. The ATDD runtime still re-checks
// presence at board-resolution time.
func runBoardURLCheck(ctx context.Context, cfg *projectconfig.Config, check func(context.Context, string) error) []string {
	if check == nil || cfg.Project.URL == "" {
		return nil
	}
	if err := check(ctx, cfg.Project.URL); err != nil {
		return []string{fmt.Sprintf("project.url %s: %v", cfg.Project.URL, err)}
	}
	return nil
}

// tierCheck packages one populated tier for the per-tier loop. Field is
// the YAML path used in error messages (e.g. "system.backend.path");
// repo is the slug whose local clone hosts the tier; path is the
// repo-relative directory.
type tierCheck struct {
	field string
	repo  string
	path  string
}

// collectTiers returns every populated tier in cfg, in a deterministic
// order suitable for stable error output. The trailing `system-test.paths.*`
// entries are the eight canonical Family B testkit locations (system-driver-port,
// system-driver-adapter, …) consumed by the runtime scope checker
// (validate-outputs-and-scopes → resolveLayerPaths → pathInScope); checking
// them here is what surfaces a stale or wrong-leaf paths: block at
// `gh optivem config preflight` time instead of mid-`implement` agent run.
func collectTiers(cfg *projectconfig.Config) []tierCheck {
	var out []tierCheck
	// A kind: component project's single unit of code is the whole layout
	// there is to check. Its system blocks are empty by construction (Validate
	// Rule 0a rejects them), so falling through to the architecture switch
	// would check nothing at all and report a vacuous pass.
	if cfg.IsComponent() {
		return append(out, tierCheck{
			field: "component.path",
			repo:  cfg.Component.Repo,
			path:  cfg.Component.Path,
		})
	}
	out = append(out, systemTierChecks(cfg)...)
	if !cfg.SystemTest.IsEmpty() {
		out = append(out, systemTestTierChecks(cfg)...)
	}
	return append(out, externalSystemTierChecks(cfg)...)
}

// systemTierChecks returns the system.* tiers for cfg's architecture.
func systemTierChecks(cfg *projectconfig.Config) []tierCheck {
	var out []tierCheck
	switch cfg.System.Architecture {
	case projectconfig.ArchMonolith:
		if cfg.System.Path != "" || cfg.System.Repo != "" {
			out = append(out, tierCheck{
				field: "system.path",
				repo:  cfg.System.Repo,
				path:  cfg.System.Path,
			})
		}
	case projectconfig.ArchMultitier:
		if !cfg.System.Backend.IsEmpty() {
			out = append(out, tierCheck{
				field: "system.backend.path",
				repo:  cfg.System.Backend.Repo,
				path:  cfg.System.Backend.Path,
			})
		}
		if !cfg.System.Frontend.IsEmpty() {
			out = append(out, tierCheck{
				field: "system.frontend.path",
				repo:  cfg.System.Frontend.Repo,
				path:  cfg.System.Frontend.Path,
			})
		}
	}
	return out
}

// systemTestTierChecks returns the system-test tier plus its testkit paths and
// per-channel adapter members.
func systemTestTierChecks(cfg *projectconfig.Config) []tierCheck {
	var out []tierCheck
	out = append(out, tierCheck{
		field: "system-test.path",
		repo:  cfg.SystemTest.Repo,
		path:  cfg.SystemTest.Path,
	})
	// system-test.paths.* — eight repo-relative testkit locations. Iterate
	// in CanonicalPathKeys order so error output is stable and matches the
	// vocabulary doc (internal/projectconfig/path-keys.md). Skip absent
	// keys: a missing entry is reported by runRequiredLayerChecks for the
	// keys the commands need; the others are optional.
	for _, key := range projectconfig.CanonicalPathKeys() {
		val, ok := cfg.SystemTest.Paths[key]
		if !ok || val == "" {
			continue
		}
		out = append(out, tierCheck{
			field: "system-test.paths." + key,
			repo:  cfg.SystemTest.Repo,
			path:  val,
		})
	}
	// system-test.system-driver-adapter-channels.* — the per-channel adapter
	// members live OUTSIDE the flat Paths map / CanonicalPathKeys, so the
	// loop above never reaches them; stat each one explicitly. Sorted by
	// channel for stable error output. requiredAdapterMemberFailures requires a
	// member per declared channel when architecture is set, so a present
	// member is one the operator is committed to having on disk.
	channels := make([]string, 0, len(cfg.SystemTest.SystemDriverAdapterChannels))
	for ch := range cfg.SystemTest.SystemDriverAdapterChannels {
		channels = append(channels, ch)
	}
	sort.Strings(channels)
	for _, ch := range channels {
		val := cfg.SystemTest.SystemDriverAdapterChannels[ch]
		if val == "" {
			continue
		}
		out = append(out, tierCheck{
			field: "system-test.system-driver-adapter-channels." + ch,
			repo:  cfg.SystemTest.Repo,
			path:  val,
		})
	}
	return out
}

// externalSystemTierChecks returns the external-systems tiers.
func externalSystemTierChecks(cfg *projectconfig.Config) []tierCheck {
	var out []tierCheck
	// External systems — one entry per named system. The stub is always
	// present; the simulator only when real-kind: simulator (its absence is
	// the test-instance marker, so there's nothing to stat).
	for _, name := range cfg.ExternalSystemNames() {
		es := cfg.ExternalSystems[name]
		out = append(out, tierCheck{
			field: "external-systems." + name + ".stub.path",
			repo:  es.Stub.Repo,
			path:  es.Stub.Path,
		})
		if !es.Simulator.IsEmpty() {
			out = append(out, tierCheck{
				field: "external-systems." + name + ".simulator.path",
				repo:  es.Simulator.Repo,
				path:  es.Simulator.Path,
			})
		}
	}
	return out
}

// sonarProjectCheck pairs a YAML field-name with the sonar-project key
// declared at that field. Field is used purely for error messages.
type sonarProjectCheck struct {
	field string
	key   string
}

// collectSonarProjects returns every populated sonar-project entry in
// cfg, in the same deterministic order collectTiers uses for the local
// pass.
func collectSonarProjects(cfg *projectconfig.Config) []sonarProjectCheck {
	var out []sonarProjectCheck
	switch cfg.System.Architecture {
	case projectconfig.ArchMonolith:
		if cfg.System.SonarProject != "" {
			out = append(out, sonarProjectCheck{
				field: "system.sonar-project",
				key:   cfg.System.SonarProject,
			})
		}
	case projectconfig.ArchMultitier:
		if cfg.System.Backend.SonarProject != "" {
			out = append(out, sonarProjectCheck{
				field: "system.backend.sonar-project",
				key:   cfg.System.Backend.SonarProject,
			})
		}
		if cfg.System.Frontend.SonarProject != "" {
			out = append(out, sonarProjectCheck{
				field: "system.frontend.sonar-project",
				key:   cfg.System.Frontend.SonarProject,
			})
		}
	}
	if cfg.SystemTest.SonarProject != "" {
		out = append(out, sonarProjectCheck{
			field: "system-test.sonar-project",
			key:   cfg.SystemTest.SonarProject,
		})
	}
	return out
}

// requiredAdapterMemberFailures returns one failure per declared channel that
// has no system-test.system-driver-adapter-channels member. Validate stays
// permissive about the test layout (optivem/gh-optivem#136), so this is where
// a missing member is reported, at the command's start and naming the key.
// Gated on system.architecture: a partial config has no testkit to check. The
// system-test.paths.* keys the commands need are reported by the scope sweep
// (runScopeResolutionChecks), which names each missing key.
func requiredAdapterMemberFailures(cfg *projectconfig.Config) []string {
	if cfg == nil || cfg.System.Architecture == "" {
		return nil
	}
	var failures []string
	for _, ch := range cfg.Channels {
		if cfg.SystemTest.SystemDriverAdapterChannels[ch] == "" {
			failures = append(failures, "missing system-test.system-driver-adapter-channels."+ch+" in gh-optivem.yaml (each declared channel needs an explicit adapter path)")
		}
	}
	return failures
}

// reachableProcesses returns the processes reachable from entry by following
// call edges (a node's `process:`), entry included. An empty entry (or one the
// engine does not define) returns every process: the callers then check the
// whole flow rather than silently checking nothing.
func reachableProcesses(eng *statemachine.Engine, entry string) map[string]*statemachine.Process {
	if _, ok := eng.Processes[entry]; entry == "" || !ok {
		return eng.Processes
	}
	out := map[string]*statemachine.Process{}
	queue := []string{entry}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, seen := out[name]; seen {
			continue
		}
		proc, ok := eng.Processes[name]
		if !ok {
			continue
		}
		out[name] = proc
		for _, node := range proc.Nodes {
			if node.Raw.Process != "" {
				queue = append(queue, node.Raw.Process)
			}
		}
	}
	return out
}

// assertionGateAction is the service task of characterize's assertion gate,
// the one reader of layer keys outside MID scopes (actions.NonScopeLayerKeys).
const assertionGateAction = "check-no-assertion-removed"

// runRequiredLayerChecks resolves every layer key the run can need and returns
// one failure per key that does not resolve (the resolver's message names the
// missing system-test.paths.<key>). The key set is the read:/write: layers of
// every node in the processes reachable from entry, plus
// actions.NonScopeLayerKeys only when the run can reach the assertion gate. A
// repo therefore needs only the keys its command reaches (#136). Failures
// already reported (existing) are not repeated. The check is skipped, with a
// note on out, for a nil engine, a config without system.architecture or a
// component config. Keys containing "${" are skipped: a templated key has no
// static value to resolve.
func runRequiredLayerChecks(cfg *projectconfig.Config, eng *statemachine.Engine, entry string, out io.Writer, existing []string) []string {
	if out == nil {
		out = os.Stderr
	}
	if eng == nil || cfg == nil || cfg.System.Architecture == "" {
		fmt.Fprintln(out, "preflight: required-layer check skipped (no engine or no system.architecture)")
		return nil
	}
	procs := reachableProcesses(eng, entry)
	keys := map[string]struct{}{}
	for _, proc := range procs {
		for _, node := range proc.Nodes {
			if node.Raw.Action == assertionGateAction {
				for _, k := range actions.NonScopeLayerKeys() {
					keys[k] = struct{}{}
				}
			}
			for _, list := range [][]string{node.Raw.Read, node.Raw.Write} {
				for _, k := range list {
					if k != "" && !strings.Contains(k, "${") {
						keys[k] = struct{}{}
					}
				}
			}
		}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	var failures []string
	for _, k := range sorted {
		_, err := actions.ResolveLayerPaths([]string{k}, cfg)
		if err == nil {
			continue
		}
		dup := false
		for _, e := range existing {
			if strings.Contains(e, err.Error()) {
				dup = true
				break
			}
		}
		if !dup {
			failures = append(failures, "required layer: "+err.Error())
		}
	}
	return failures
}

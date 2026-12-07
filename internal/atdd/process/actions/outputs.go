package actions

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// State keys check-outputs-and-scopes stamps; read by the
// outputs-and-scopes-valid gate and the STOP_* user-task payloads.
const (
	CtxKeyOutputsAndScopesValid = "outputs-and-scopes-valid"
	CtxKeyFailureKind           = "failure-kind"
	CtxKeyFailingTaskName       = "failing-task-name"
)

// validateOutputsAndScopes is the LOW `execute-agent` primitive's
// post-RUN_AGENT validation step (workflow Phase D Item 7, Q-D6).
//
// The agent emits structured outputs by invoking `gh optivem output
// write KEY=VAL` from its Bash tool; each call appends one JSON object
// to the per-dispatch JSONL file the driver pre-computes (path stashed
// in ctx.State["output-file-path"] before RUN_AGENT, env-exported as
// GH_OPTIVEM_OUTPUT_FILE). This action:
//
//  1. Walks that JSONL file (when present) applying last-write-wins per
//     key, and flattens the resulting map into ctx.State so downstream
//     actions and gates read the values the same way they always did.
//  2. Looks up the writing-agent MID's declared OutputSpec list via
//     Engine.Outputs(phaseTaskName) and presence-checks every
//     non-Optional key against the flattened state.
//  3. Diffs the working tree against the per-phase baseline stashed at
//     ctx.State[CtxKeyPreAgentFingerprint] by snapshot-working-tree and
//     flags any modified path outside the MID's `write:` scope.
//
// The JSONL channel replaces the older prose-YAML tail (parsed by the
// deleted clauderun.ParseOutputs). The new channel works uniformly in
// both interactive and autonomous modes — interactive mode used to
// silently fail every outputs validation because RunResult.ResultText
// was empty (claude-CLI prints to TTY, not envelope).
//
// Reads:
//   - ctx.State["output-file-path"]      — absolute path to the per-dispatch
//     JSONL file. Set by the driver
//     ONLY when the MID's workflow
//     `outputs:` list is non-empty;
//     absent → no-op output read.
//   - ctx.Params["originating-task-name"] (preferred) or
//     ctx.Params["task-name"]            — the writing-agent MID name used
//     to look up scope (Engine.Scope)
//     AND outputs (Engine.Outputs).
//     The originating- prefix is set
//     by the `fix` LOW so the inner
//     execute-agent validation can
//     recover the outer MID's scope +
//     outputs after task-name is
//     shadowed to fix-${failure-kind}.
//   - ctx.State[CtxKeyPreAgentFingerprint] — WorkingTreeFingerprint
//     captured by snapshot-working-tree.
//     Required when the dispatching node
//     has a write scope; missing key is
//     a wiring bug and surfaces as
//     Outcome.Err.
//
// Writes:
//   - ctx.State["outputs-and-scopes-valid"]   — bool.
//   - ctx.State["failure-kind"]               — set on false; one of
//     missing-output | scope-diff
//     (priority: missing-output
//     wins when both fail).
//   - ctx.State["failing-task-name"]          — set on false; the OUTER
//     execute-agent's task-name
//     (e.g. "write-acceptance-tests")
//     captured from ctx.Params
//     before the inner `fix`
//     call-activity shadows it.
//     Consumed by the
//     fix-missing-output /
//     fix-scope-diff prompts.
//   - ctx.State["missing-outputs"]            — set on missing-output;
//     comma-separated list of
//     unemitted output keys.
//   - ctx.State["scope-violating-paths"]      — set on scope-diff;
//     comma-separated list of
//     working-tree paths
//     outside the declared
//     write scope.
//   - ctx.State["phase-changed-files"]        — set on every dispatch
//     (success and failure).
//     Newline-joined sorted list of
//     every path in the snapshot
//     delta (in-scope +
//     out-of-scope). Consumed by
//     fix-scope-diff (this MID's
//     own failure-kind),
//     fix-unexpected-failing-tests,
//     and fix-unexpected-passing-tests
//     to scope their reasoning to
//     "what the WRITE phase just
//     edited." Replaces the
//     previous live
//     `git status --porcelain`
//     shell-out at dispatch time,
//     which was fragile against
//     working-tree state (clean
//     tree at dispatch ≠ no
//     WRITE-phase changes).
//
// Does NOT surface as Outcome.Err — the gateway's false branch
// dispatches `fix-${failure-kind}` per Q-late-5. Hard errors
// (gh-optivem.yaml missing, git unusable, engine not wired, snapshot
// key missing) DO surface as Err since they indicate a wiring/infra
// problem, not an
// agent-output problem.
func (a actions) validateOutputsAndScopes(ctx *statemachine.Context) statemachine.Outcome {
	if a.deps.Engine == nil {
		return statemachine.Outcome{Err: fmt.Errorf("validate-outputs-and-scopes: engine not loaded — driver must inject actions.Deps.Engine")}
	}

	// 1. Read the per-dispatch JSONL outputs file (when the driver
	// stashed a path), apply last-write-wins per key, coerce values per
	// the workflow-declared types, and flatten into ctx.State. The driver
	// only stashes output-file-path when the MID declared outputs, so
	// an absent stash skips this block entirely.
	taskName := phaseTaskName(ctx)
	declared, _ := a.deps.Engine.Outputs(taskName)
	if err := flattenOutputsFile(ctx, declared); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("validate-outputs-and-scopes: %w", err)}
	}

	// CT-path System-Driver fence (plan 20260527-1147 Item 4). A
	// dsl-implementer dispatched on the contract-test path (test-category=contract)
	// stimulates the External-System Driver only — the System Driver port is
	// conceptually out of scope. If it emits system-driver-port-changed=true,
	// that flag fires a spurious adapter cycle. This is a structural invariant
	// violation, not a recoverable agent-output problem (no fix-* pass can
	// correct "wrong test path"), so it halts with a diagnostic rather than
	// routing to the soft fix loop. `test-category` reaches here via the
	// wrapCallActivity param-merge from the IMPLEMENT_AND_VERIFY_DSL call site.
	if ctx.Params["test-category"] == "contract" {
		if changed, _ := ctx.State["system-driver-port-changed"].(bool); changed {
			return statemachine.Outcome{Err: fmt.Errorf(
				"validate-outputs-and-scopes: CT-path dsl-implementer must not touch the System Driver port; contract tests stimulate the External-System Driver only (set system-driver-port-changed=false on the test-category=contract path)")}
		}
	}

	// 2. Output presence check — every non-Optional declared key must
	// be present in ctx.State after the flatten.
	if missing := missingOutputKeys(ctx, declared); len(missing) > 0 {
		ctx.Set(CtxKeyOutputsAndScopesValid, false)
		ctx.Set(CtxKeyFailureKind, "missing-output")
		ctx.Set(CtxKeyFailingTaskName, taskName)
		ctx.Set("missing-outputs", strings.Join(missing, ","))
		fmt.Fprintf(a.deps.Stderr,
			"validate-outputs-and-scopes: agent did not emit expected outputs: %s\n",
			strings.Join(missing, ", "))
		return statemachine.Outcome{}
	}

	// 3. Scope check (no-op when the dispatching node is not a
	// writing-agent MID — refine-acceptance-criteria declares
	// scope: none in prompt frontmatter and has no inline read/write,
	// so Engine.Scope returns ok=false and the scope check is skipped).
	_, write, ok := a.deps.Engine.Scope(taskName)
	if !ok {
		ctx.Set(CtxKeyOutputsAndScopesValid, true)
		return statemachine.Outcome{}
	}

	cfg := a.deps.Config
	if cfg == nil {
		return statemachine.Outcome{Err: fmt.Errorf("validate-outputs-and-scopes: gh-optivem.yaml not loaded — driver must inject actions.Deps.Config")}
	}
	allowed, err := resolveAllowedScope(write, ctx.Params["channel"], cfg)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("validate-outputs-and-scopes: %w", err)}
	}
	snapshot, ok := ctx.State[CtxKeyPreAgentFingerprint].(WorkingTreeFingerprint)
	if !ok {
		return statemachine.Outcome{Err: fmt.Errorf("validate-outputs-and-scopes: pre-agent-fingerprint not set — execute-agent must run snapshot-working-tree before RUN_AGENT")}
	}
	modified, err := a.modifiedPathsSinceFingerprint(context.Background(), snapshot)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("validate-outputs-and-scopes: %w", err)}
	}
	// Stash the full snapshot delta (in-scope + out-of-scope) on every
	// dispatch — success and failure. The fix-scope-diff prompt reads it
	// as ${changed-files} on the scope-diff failure branch, and the
	// fix-unexpected-{failing,passing}-tests prompts read it on the
	// verify-tests-fail branch downstream of a clean validate. Setting
	// it unconditionally replaces the live `git status --porcelain`
	// shell-out fixChangedFiles used to do at dispatch time, which was
	// fragile against working-tree state (a clean tree at dispatch ≠
	// no WRITE-phase changes — staged-and-committed paths drop out of
	// `git status` immediately).
	ctx.Set("phase-changed-files", strings.Join(modified, "\n"))

	// Preserve the external-driver-PORT changed-path subset for
	// IDENTIFY_EXTERNAL_SYSTEM (plan 20260613-1835). Identity is resolved
	// SOLELY from the external-driver-port change (interface methods AND its
	// DTOs) — never from the adapter files the impl step writes, which are
	// legitimately empty on a DTO-only change and crashed #65. The port
	// change happens in this (AT-cascade DSL) phase, so phase-changed-files
	// carries it now but is overwritten before IDENTIFY runs; stash the
	// under-port-root subset into a durable flat key. Guarded to write only
	// when the landed verdict is true AND the subset is non-empty, so the
	// compile-only CT DSL phase (which does not re-change the port) cannot
	// clobber the AT phase's list.
	preserveExternalDriverPortPaths(ctx, cfg, modified)

	if violating := filterOutOfScopePaths(modified, allowed); len(violating) > 0 {
		ctx.Set(CtxKeyOutputsAndScopesValid, false)
		ctx.Set(CtxKeyFailureKind, "scope-diff")
		ctx.Set(CtxKeyFailingTaskName, taskName)
		ctx.Set("scope-violating-paths", strings.Join(violating, ","))
		fmt.Fprintf(a.deps.Stderr,
			"validate-outputs-and-scopes: %d path(s) outside scope %v:\n",
			len(violating), write)
		for _, v := range violating {
			fmt.Fprintf(a.deps.Stderr, "  out-of-scope: %s\n", v)
		}
		return statemachine.Outcome{}
	}

	// Diagnostic keys owned by this action; clear on success so a later
	// success doesn't carry residue from an earlier failure into the
	// trace or into a downstream fix-* prompt via ExpandParams's
	// state-fallback. phase-changed-files is stamped unconditionally above
	// and is NOT a diagnostic key — left alone.
	ctx.Unset(CtxKeyFailureKind)
	ctx.Unset(CtxKeyFailingTaskName)
	ctx.Unset("missing-outputs")
	ctx.Unset("scope-violating-paths")
	ctx.Set(CtxKeyOutputsAndScopesValid, true)
	return statemachine.Outcome{}
}

// flattenOutputsFile reads the per-dispatch JSONL outputs file (when the
// driver stashed a path) and flattens it into ctx.State. An absent stash is a no-op.
func flattenOutputsFile(ctx *statemachine.Context, declared []statemachine.OutputSpec) error {
	outputFile, _ := ctx.State["output-file-path"].(string)
	if outputFile == "" {
		return nil
	}
	flattened, err := readOutputsJSONL(outputFile, declared)
	if err != nil {
		return err
	}
	for k, v := range flattened {
		ctx.Set(k, v)
	}
	return nil
}

// missingOutputKeys returns the declared non-optional keys absent from ctx.State.
func missingOutputKeys(ctx *statemachine.Context, declared []statemachine.OutputSpec) []string {
	var missing []string
	for _, spec := range declared {
		if spec.Optional {
			continue
		}
		if _, ok := ctx.State[spec.Key]; !ok {
			missing = append(missing, spec.Key)
		}
	}
	return missing
}

// resolveAllowedScope resolves the write layers to paths, narrowed by channel
// and extended with the system surface scope.
func resolveAllowedScope(write []string, channel string, cfg *projectconfig.Config) ([]string, error) {
	allowed, err := ResolveLayerPaths(write, cfg)
	if err != nil {
		return nil, err
	}
	allowed, err = narrowAdapterScopeByChannel(write, allowed, channel, cfg)
	if err != nil {
		return nil, err
	}
	return AddSystemSurfaceScope(write, allowed, channel, cfg)
}

// preserveExternalDriverPortPaths stashes the under-port-root subset of the
// modified paths into a durable flat key for IDENTIFY_EXTERNAL_SYSTEM.
func preserveExternalDriverPortPaths(ctx *statemachine.Context, cfg *projectconfig.Config, modified []string) {
	if portChanged, _ := ctx.State["external-driver-port-changed"].(bool); !portChanged {
		return
	}
	portRoots, perr := ResolveLayerPaths([]string{"external-system-driver-port"}, cfg)
	if perr != nil || len(portRoots) == 0 {
		return
	}
	portRoot := portRoots[0]
	var portPaths []string
	for _, m := range modified {
		if strings.HasPrefix(m, portRoot+"/") {
			portPaths = append(portPaths, m)
		}
	}
	if len(portPaths) > 0 {
		ctx.Set("external-driver-port-changed-paths", strings.Join(portPaths, "\n"))
	}
}

// phaseTaskName returns the writing-agent MID name to look up scope by.
// Prefers ctx.Params["originating-task-name"] (set by the `fix` LOW so
// fix dispatches retain the outer MID's scope identity) and falls back
// to ctx.Params["task-name"] for the normal path.
func phaseTaskName(ctx *statemachine.Context) string {
	if scope := ctx.Params["scope-task-name"]; scope != "" {
		return scope
	}
	if orig := ctx.Params["originating-task-name"]; orig != "" {
		return orig
	}
	return ctx.Params["task-name"]
}

// snapshotWorkingTree is the body of the workflow Phase D
// execute-agent.SNAPSHOT_WORKING_TREE service task. It captures a
// WorkingTreeFingerprint of every dirty path and stashes it in
// ctx.State[CtxKeyPreAgentFingerprint] for the post-RUN_AGENT
// validate-outputs-and-scopes step to diff against.
//
// Failure to enumerate the dirty set (e.g. `git` not on PATH, repo
// path invalid) is a wiring problem, not an agent-output problem, so
// it surfaces as Outcome.Err — same shape as
// validate-outputs-and-scopes' hard-error path.
func (a actions) snapshotWorkingTree(ctx *statemachine.Context) statemachine.Outcome {
	fp, err := a.captureWorkingTreeFingerprint(context.Background())
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("snapshot-working-tree: %w", err)}
	}
	ctx.State[CtxKeyPreAgentFingerprint] = fp
	return statemachine.Outcome{}
}

// readOutputsJSONL reads the per-dispatch JSONL outputs file the agent
// appended to via `gh optivem output write`, applies last-write-wins per
// key across lines, and coerces each value to the Go shape declared in
// the workflow OutputSpec list (bool → bool, string → string, string-list →
// []string). Returns an empty map when the file is missing — the
// dispatcher stashed a path but the agent emitted no writes (or the run
// terminated early). Tolerates blank/whitespace lines but treats any
// malformed JSON line as a hard error so the cycle stops with a clear
// "agent emitted malformed output line" message rather than silently
// dropping the agent's intent.
//
// Unknown keys (not in declared) are tolerated and pass through
// unchanged — the CLI side already rejects them at write-time, so a key
// reaching this reader past the allow-list is either a test fixture or
// a deliberately-permissive caller. We don't double-enforce.
func readOutputsJSONL(path string, declared []statemachine.OutputSpec) (map[string]any, error) {
	out := map[string]any{}
	typeByKey := buildOutputTypeIndex(declared)

	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return nil, fmt.Errorf("open outputs file: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := applyOutputLine(line, typeByKey, out); err != nil {
			return nil, err
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read outputs file: %w", err)
	}
	return out, nil
}

// buildOutputTypeIndex merges the MID's declared OutputSpec types with the
// universal envelope keys (plan 20260528-1150). When the MID declares no
// outputs but the dispatcher seeded the envelope channel (because
// category: system-agent), the JSONL may carry scope-exception-* lines the
// coercer must shape correctly — coerceJSONOutputValue's default branch
// returns the JSON-decoded []any as-is, but scopeExceptionRequested gate
// type-asserts []string, so an uncoerced value mis-routes the cycle to
// FIX. A MID-declared entry for the same key always wins (we only fill
// gaps).
func buildOutputTypeIndex(declared []statemachine.OutputSpec) map[string]string {
	typeByKey := make(map[string]string, len(declared)+2)
	for _, o := range declared {
		typeByKey[o.Key] = o.Type
	}
	for _, o := range statemachine.EnvelopeOutputSpecs() {
		if _, ok := typeByKey[o.Key]; !ok {
			typeByKey[o.Key] = o.Type
		}
	}
	return typeByKey
}

// applyOutputLine decodes one JSONL line into a row of key/value pairs,
// coerces each value per typeByKey, and merges the result into out
// (last-write-wins across lines, since callers invoke this once per line
// in file order).
func applyOutputLine(line []byte, typeByKey map[string]string, out map[string]any) error {
	var row map[string]any
	if err := json.Unmarshal(line, &row); err != nil {
		return fmt.Errorf("agent emitted malformed output line: %q: %w", string(line), err)
	}
	if row == nil {
		return fmt.Errorf("agent emitted malformed output line: %q (not a JSON object)", string(line))
	}
	for k, v := range row {
		coerced, err := coerceJSONOutputValue(k, v, typeByKey[k])
		if err != nil {
			return err
		}
		out[k] = coerced
	}
	return nil
}

// coerceJSONOutputValue normalises a value decoded from one JSONL line to
// the Go shape downstream consumers expect. The `output write` CLI
// already encodes values per the declared type, so the input is
// already-shaped JSON (bool / string / []string-as-JSON-array). The job
// here is to flatten the `[]any` that json.Unmarshal returns for arrays
// into a `[]string` so the existing []string-typed readers (e.g. the
// scope_exception_requested gate, the runCommand --test=… joiner) keep
// working unchanged.
//
// An undeclared key (declaredType == "") passes through untouched; the
// CLI rejects unknown keys at write time, so this branch is just
// defensive for test fixtures that hand-craft JSONL outside the CLI.
func coerceJSONOutputValue(key string, v any, declaredType string) (any, error) {
	switch declaredType {
	case statemachine.OutputTypeStringList:
		raw, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("output key %q: declared string-list but emitted %T", key, v)
		}
		out := make([]string, 0, len(raw))
		for i, e := range raw {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("output key %q: string-list element [%d] is %T, want string", key, i, e)
			}
			out = append(out, s)
		}
		return out, nil
	case statemachine.OutputTypeBool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("output key %q: declared bool but emitted %T", key, v)
		}
		return b, nil
	case statemachine.OutputTypeString:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("output key %q: declared string but emitted %T", key, v)
		}
		return s, nil
	default:
		// Undeclared key — pass through as-is.
		return v, nil
	}
}

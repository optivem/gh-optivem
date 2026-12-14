package statemachine

import (
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// Context-state keys carrying a loop node's visit accounting down to the
// dispatch inside it (read by prompt rendering to label retry attempts).
const (
	visitCountKey = "visit-count"
	visitMaxKey   = "visit-max"
)

// LoopCapKey holds the visit cap of the last capped node whose cap fired
// (routed to on-max-visits): the per-run cap from max-visits-state when set,
// else max-visits.
const LoopCapKey = "loop-cap"

// HaltAttemptNounParam is the halt-node param naming what a loop cap counts
// (e.g. "fix attempt"). A halt that sets it reports the cap in its runtime
// message ("after 1 fix attempt", "after 2 fix attempts"), so its static name
// carries no count the diagram cannot know.
const HaltAttemptNounParam = "attempt-noun"

// Bind wires NodeFn values into every Node by consulting the engine's
// registries:
//
//   - service-task → ActionFn(action)
//   - user-task    → AgentFn(agent)
//   - branch      → GateFn(binding); the bound function must Set(binding, …)
//     on the Context so downstream `when:` predicates can read
//     the result.
//   - sub-flow → built-in dispatch into the named sub-process
//   - start-event / end-event → built-in no-ops; routing is decided entirely
//     by `when:` predicates against the initial Context state.
//
// Bind must run after every registry has been populated; calling Run before
// Bind will dereference nil functions and panic.
func (e *Engine) Bind() error {
	var errs []string
	for _, process := range e.Processes {
		for id, node := range process.Nodes {
			fn, err := e.resolve(process.ID, node)
			if err != nil {
				errs = append(errs, fmt.Sprintf("process %q node %q: %v", process.ID, id, err))
				continue
			}
			node.Fn = fn
			process.Nodes[id] = node
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%d bind error(s):\n  - %s", len(errs), strings.Join(errs, "\n  - "))
	}
	return nil
}

// resolveNamedFn binds a service-task action or user-task agent by name. A
// name containing "${" is expanded at dispatch time against ctx.Params and
// ctx.State; a static name is looked up immediately and must be registered.
func resolveNamedFn(taskKind, label, ref string, lookup func(string) NodeFn) (NodeFn, error) {
	if !strings.Contains(ref, "${") {
		fn := lookup(ref)
		if fn == nil {
			return nil, fmt.Errorf("%s %s %q not registered", taskKind, label, ref)
		}
		return fn, nil
	}
	return func(ctx *Context) Outcome {
		name, err := ExpandParams(ref, ctx.Params, ctx.State)
		if err != nil {
			return Outcome{Err: fmt.Errorf("%s %s template %q: %w", taskKind, label, ref, err)}
		}
		fn := lookup(name)
		if fn == nil {
			return Outcome{Err: fmt.Errorf("%s %s %q (from template %q) not registered", taskKind, label, name, ref)}
		}
		return fn(ctx)
	}, nil
}

// resolve picks the right NodeFn for one node based on its kind and the
// engine's registries.
func (e *Engine) resolve(parentProcess string, node Node) (NodeFn, error) {
	switch node.Kind {
	case StartEvent, EndEvent, Halt:
		return func(ctx *Context) Outcome { return Outcome{} }, nil
	case ServiceTask:
		if e.ActionFn == nil {
			return nil, fmt.Errorf("ActionFn registry is nil but node is service-task")
		}
		// Templated action names (e.g. ${compile_action} in red_phase_cycle)
		// are resolved at dispatch time once Context.Params is set by the
		// calling sub-flow. Bind validates only static names.
		return resolveNamedFn("service-task", "action", node.Raw.Action, e.ActionFn)
	case UserTask:
		if e.AgentFn == nil {
			return nil, fmt.Errorf("AgentFn registry is nil but node is user-task")
		}
		// Templated agent names (e.g. ${agent} in structural_cycle) are
		// resolved at dispatch time once Context.Params is set by the calling
		// sub-flow. Bind validates only static names.
		return resolveNamedFn("user-task", "agent", node.Raw.Agent, e.AgentFn)
	case Branch:
		if e.GateFn == nil {
			return nil, fmt.Errorf("GateFn registry is nil but node is branch")
		}
		fn := e.GateFn(node.Raw.Binding)
		if fn == nil {
			return nil, fmt.Errorf("branch binding %q not registered", node.Raw.Binding)
		}
		return e.wrapBranch(node.Raw.Binding, fn), nil
	case SubFlow:
		return e.wrapSubFlow(parentProcess, node.Raw), nil
	default:
		return nil, fmt.Errorf("unhandled NodeKind %d", node.Kind)
	}
}

// wrapBranch records the bound function's Outcome under the binding name in
// the Context state map, so later `when:` clauses (and gates that depend on
// upstream gate decisions) can read it back. Gates SHOULD return an Outcome
// whose Value or Bool is meaningful; either is recorded.
func (e *Engine) wrapBranch(binding string, fn NodeFn) NodeFn {
	return func(ctx *Context) Outcome {
		out := fn(ctx)
		if out.Err != nil {
			return out
		}
		switch {
		case out.Value != "":
			ctx.Set(binding, out.Value)
		default:
			ctx.Set(binding, out.Bool)
		}
		return out
	}
}

// wrapSubFlow returns a NodeFn that runs the named sub-process to
// completion. Params from the call site are pushed onto the Context and
// popped on return, so the called process sees only its own substitutions.
//
// Call-site param values are template-expanded against the parent scope
// before being pushed, so a nested sub-flow declaring
// `params: {change_type: ${change_type}}` propagates the parent's resolved
// value rather than the literal placeholder. ExpandParams is idempotent on
// strings without ${…} placeholders, so leaf values pass through unchanged.
//
// The `process:` field itself is also template-expanded against the caller's
// scope, mirroring the pattern already used for `action:` / `agent:` (run.go
// lines above) — so a call site like `process: ${action}` resolves the
// sub-process name at dispatch time from caller-supplied params. Static names
// (the common case) pass through unchanged because ExpandParams is idempotent.
func (e *Engine) wrapSubFlow(parentProcess string, raw RawNode) NodeFn {
	return func(ctx *Context) Outcome {
		processName, err := ExpandParams(raw.Process, ctx.Params, ctx.State)
		if err != nil {
			return Outcome{Err: fmt.Errorf("sub-flow process template %q: %w", raw.Process, err)}
		}
		sub, ok := e.Processes[processName]
		if !ok {
			return Outcome{Err: subFlowUnknownProcessErr(processName, raw.Process)}
		}
		merged, err := mergeSubFlowParams(ctx.Params, raw.Params, ctx.State, processName)
		if err != nil {
			return Outcome{Err: err}
		}
		if unit := e.resumableUnit(ctx, parentProcess, raw, processName, merged); unit != "" {
			skip, err := e.trySkipUnit(ctx, unit)
			if err != nil {
				return Outcome{Err: err}
			}
			if skip {
				return Outcome{}
			}
			prevUnit := ctx.Unit
			ctx.Unit = unit
			defer func() { ctx.Unit = prevUnit }()
		}
		prev := ctx.Params
		ctx.Params = merged
		defer func() { ctx.Params = prev }()

		if err := e.runProcess(sub, ctx); err != nil {
			return Outcome{Err: err}
		}
		return Outcome{}
	}
}

func subFlowUnknownProcessErr(processName, rawProcess string) error {
	if processName != rawProcess {
		return fmt.Errorf("sub-flow references unknown process %q (from template %q)", processName, rawProcess)
	}
	return fmt.Errorf("sub-flow references unknown process %q", processName)
}

// mergeSubFlowParams builds the merged params map for a sub-flow
// dispatch: the caller's params are copied in first, then raw call-site params
// are template-expanded against the caller's scope and overlaid.
func mergeSubFlowParams(prev, rawParams map[string]string, state map[string]any, processName string) (map[string]string, error) {
	merged := make(map[string]string, len(prev)+len(rawParams))
	for k, v := range prev {
		merged[k] = v
	}
	for k, v := range rawParams {
		expanded, err := ExpandParams(v, prev, state)
		if err != nil {
			return nil, fmt.Errorf("sub-flow %q param %q: %w", processName, k, err)
		}
		merged[k] = expanded
	}
	return merged, nil
}

// maxDispatchesPerProcess caps how many node dispatches RunProcess will
// perform in a single invocation before failing fast. Loopback edges in
// process-flow.yaml (e.g. STOP_FLAG_UNSET → AT_RED_DSL, STOP_SCOPE_VIOLATION
// → WRITE) are legitimate, but a gate whose deciding state isn't reset
// between iterations turns the loop infinite. Without a cap, the test
// harness's per-dispatch event slice grows unbounded and consumes 20 GB+ of
// RAM before being killed; production agents would just hang. 10000 is
// orders of magnitude above any legitimate single-process trail (the
// longest current cycle dispatches a few dozen nodes), so a breach is
// definitively an authoring bug rather than a deep-but-valid trail.
const maxDispatchesPerProcess = 10000

// RunProcess walks one process from its start node to an end node, identified
// by its kebab-case ID (the YAML map key under `processes:`). It uses
// nextEdge to pick the outgoing edge whose predicate matches the current
// state, and stops on the first node with no outgoing edges (treating that
// as terminal — covers both end-event and any node placed as a process tail).
//
// Nodes are dispatched after expandParams substitutes ${name} occurrences in
// the raw node fields the body may want to read (agent, etc.).
// The NodeFn itself is bound at load time and does not see the substitutions
// directly — actions/gates/agents that need params read them via the live
// Context.Params map.
//
// RunProcess fails fast on suspected dispatch loops via maxDispatchesPerProcess
// — see that constant for the rationale.
//
// External callers (driver, tests) enter through this name-keyed façade.
// Internal callers (`wrapSubFlow`) already hold the resolved *Process
// and use the runProcess helper to skip the redundant map lookup that
// previously invited name/ID confusion at the call site.
func (e *Engine) RunProcess(name string, ctx *Context) error {
	process, ok := e.Processes[name]
	if !ok {
		return fmt.Errorf("unknown process %q", name)
	}
	return e.runProcess(process, ctx)
}

// maxVisits is the node's visit cap for this run: the positive integer in
// state key MaxVisitsState when set, else MaxVisits (0: uncapped).
func (n Node) maxVisits(ctx *Context) int {
	if n.Raw.MaxVisits <= 0 || n.Raw.MaxVisitsState == "" {
		return n.Raw.MaxVisits
	}
	var v int
	switch x := ctx.Get(n.Raw.MaxVisitsState).(type) {
	case int:
		v = x
	case int64:
		v = int(x)
	case float64:
		v = int(x)
	case string:
		v, _ = strconv.Atoi(strings.TrimSpace(x))
	}
	if v > 0 {
		return v
	}
	return n.Raw.MaxVisits
}

// pushVisitContext writes the visit count and cap into ctx.State and returns
// a function that restores the prior values (or unsets the keys if absent).
func pushVisitContext(ctx *Context, count, maxVisits int) func() {
	prevCount, hadCount := ctx.State[visitCountKey]
	prevMax, hadMax := ctx.State[visitMaxKey]
	ctx.Set(visitCountKey, count)
	ctx.Set(visitMaxKey, maxVisits)
	return func() {
		if hadCount {
			ctx.Set(visitCountKey, prevCount)
		} else {
			ctx.Unset(visitCountKey)
		}
		if hadMax {
			ctx.Set(visitMaxKey, prevMax)
		} else {
			ctx.Unset(visitMaxKey)
		}
	}
}

func (e *Engine) runProcess(process *Process, ctx *Context) error {
	maps.Copy(ctx.State, process.PresetState)
	cur := process.Start
	dispatches := 0
	visits := map[string]int{}
	for cur != "" {
		if dispatches >= maxDispatchesPerProcess {
			return fmt.Errorf("process %q: exceeded %d dispatches (suspected loopback with unchanging gate state; last node %q)", process.ID, maxDispatchesPerProcess, cur)
		}
		dispatches++
		node, ok := process.Nodes[cur]
		if !ok {
			return fmt.Errorf("process %q: dangling reference to node %q", process.ID, cur)
		}
		// Per-node visit cap (max-visits): on the (N+1)th arrival at a
		// capped node, route to on-max-visits WITHOUT executing the node
		// body — so the over-cap dispatch (e.g. a third opus·high fixer
		// pass) is never spent. Layered under maxDispatchesPerProcess,
		// which still catches non-progressing loops the cap doesn't govern.
		if maxVisits := node.maxVisits(ctx); maxVisits > 0 && visits[cur] >= maxVisits {
			ctx.Set(LoopCapKey, maxVisits)
			cur = node.Raw.OnMaxVisits
			continue
		}
		visits[cur]++
		if err := execNode(process, cur, node, visits[cur], ctx); err != nil {
			return err
		}
		next, err := e.routeAfterNode(process, cur, node, ctx)
		if err != nil {
			return err
		}
		if next == "" {
			return nil // terminal node with no outgoing edges
		}
		cur = next
	}
	return nil
}

// execNode runs one node body with its loop visit context exposed, returning
// the node's error (wrapped with process/node identity) if it failed.
// visit is the node's 1-based visit count for this process run.
func execNode(process *Process, cur string, node Node, visit int, ctx *Context) error {
	// Expose this loop node's visit count and cap to the node body — and,
	// because ctx.State is shared across sub-flow frames, to any
	// agent dispatched *inside* this node's subprocess. Generic engine
	// vocabulary ("visit count", not "attempt"): downstream consumers
	// (the ATDD driver) map it to whatever loop semantics they need.
	//
	// ONLY loop nodes (MaxVisits > 0) write the keys, and they save the
	// prior values and restore them when the body returns — the same
	// push/pop shape wrapSubFlow uses for Params. This is load-
	// bearing: the max-visits cap sits on an *ancestor* sub-flow
	// node (e.g. execute-agent's FIX), while the agent that should read
	// the count is dispatched in a *descendant* frame (execute-agent's
	// RUN_AGENT, max-visits 0). If every node wrote the keys, that
	// descendant would clobber the ancestor's count to 0. Writing only
	// on loop nodes + restoring on exit means the enclosing loop frame's
	// count survives down to the dispatch, and a non-looped dispatch
	// outside any loop frame sees no count (so it renders no attempt
	// label). visit is 1-based (the caller increments visits[cur] first).
	restoreVisit := func() { /* no visit context to restore: node isn't a loop node */ }
	if maxVisits := node.maxVisits(ctx); maxVisits > 0 {
		restoreVisit = pushVisitContext(ctx, visit, maxVisits)
	}
	if node.Fn == nil {
		return fmt.Errorf("process %q node %q: NodeFn not bound (call Bind first)", process.ID, cur)
	}
	out := node.Fn(ctx)
	// Restore the prior visit context inline (NOT via defer — defer would
	// fire at runProcess return, leaking this loop node's count into the
	// next iteration's non-looped dispatch). node.Fn ran the whole
	// subprocess synchronously, so the dispatch inside it has already read
	// the count; restore now so the following primary re-dispatch sees
	// none. Restore even on the error path below — it returns immediately,
	// but keeping ctx clean costs nothing.
	restoreVisit()
	if out.Err != nil {
		return fmt.Errorf("process %q node %q: %w", process.ID, cur, out.Err)
	}
	return nil
}

// routeAfterNode decides where the process goes after node cur has run:
// "" with nil error ends the process (end event or no outgoing edges), an
// error end event or edge-evaluation failure returns an error, and otherwise
// the next node ID is returned.
func (e *Engine) routeAfterNode(process *Process, cur string, node Node, ctx *Context) (string, error) {
	if node.Kind == EndEvent {
		return "", nil
	}
	if node.Kind == Halt {
		return "", fmt.Errorf("process %q reached error end event %q: %s", process.ID, cur, haltMessage(node, ctx))
	}
	next, err := e.nextEdge(process, cur, ctx)
	if err != nil {
		return "", fmt.Errorf("process %q after node %q: %w", process.ID, cur, err)
	}
	return next, nil
}

// NextEdge is the public counterpart to nextEdge: given a process name, source
// node ID, and Context, return the node ID Run would advance to next.
//
// Errors mirror nextEdge: an unknown process / node returns a descriptive
// error; a node with no outgoing edges returns "" with nil error (terminal).
func (e *Engine) NextEdge(processName, fromNode string, ctx *Context) (string, error) {
	process, ok := e.Processes[processName]
	if !ok {
		return "", fmt.Errorf("unknown process %q", processName)
	}
	if _, ok := process.Nodes[fromNode]; !ok {
		return "", fmt.Errorf("node %q not in process %q", fromNode, processName)
	}
	return e.nextEdge(process, fromNode, ctx)
}

// nextEdge picks the first outgoing edge from `from` whose predicate matches
// the current Context state. Returns "" if there are no outgoing edges
// (terminal node). Returns an error if multiple guarded edges all evaluate
// false — that's an authoring bug in the YAML (branch should be exhaustive).
func (e *Engine) nextEdge(process *Process, from string, ctx *Context) (string, error) {
	edges := process.OutgoingByNode[from]
	if len(edges) == 0 {
		return "", nil
	}
	var lastErr error
	for _, edge := range edges {
		ok, err := evalPredicate(edge.Predicate, ctx)
		if err != nil {
			lastErr = err
			continue
		}
		if ok {
			return edge.To, nil
		}
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("no outgoing edge predicate matched current state")
}

// ExpandParams substitutes ${name} occurrences in the input string by
// looking each key up in a two-level scope chain: caller params first,
// then run-scoped state for keys not present in params. The state-fallback
// path is the bridge for binding-written values (failure-kind, test-outcome,
// command-line, etc.) that downstream templates want to consume without
// requiring every caller to declare a passthrough param at each
// sub-flow site (plan 20260526-1530, decision (b) with a small
// extension). Params win on collision so call-site overrides remain
// authoritative.
//
// State values are coerced to string with the same best-effort rules as
// Context.GetString: strings pass through, bools become "true"/"false",
// every other type renders via fmt.Sprint.
//
// Strict on unresolved placeholders: if any `${name}` remains after both
// passes, returns the partially-substituted string AND an error naming
// the first unresolved placeholder. Callers in dispatch paths must surface
// that error so the operator sees `unresolved placeholder ${name}` instead
// of the literal leaking into a downstream CLI flag, prompt body, or
// process name.
//
// Used by the engine to resolve templated agent / process / param names
// at dispatch time, and by the driver to render user-facing strings
// (banners, phase docs) with the same substitutions the engine sees.
// Idempotent on already-substituted strings (no ${…} placeholders →
// identity; returns nil error).
func ExpandParams(s string, params map[string]string, state map[string]any) (string, error) {
	for k, v := range params {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
	}
	for k, v := range state {
		if _, override := params[k]; override {
			// Params win on collision — already substituted above.
			continue
		}
		s = strings.ReplaceAll(s, "${"+k+"}", coerceStateValue(v))
	}
	if idx := strings.Index(s, "${"); idx >= 0 {
		end := strings.Index(s[idx:], "}")
		if end >= 0 {
			return s, fmt.Errorf("unresolved placeholder %s", s[idx:idx+end+1])
		}
	}
	return s, nil
}

// coerceStateValue stringifies a state value with the same best-effort
// rules as Context.GetString. Lives next to ExpandParams so the
// substitution layer and the predicate-evaluation layer agree on what
// "value X under key Y" renders as.
//
// `[]string` joins on ',' so writer-agent outputs typed as string slices
// (e.g. ctx.State["test-names"]) substitute as comma-separated values
// that downstream CLI flags consuming repeatable / comma-list inputs
// (e.g. `gh optivem system-test run --test=foo,bar`) accept directly. Without
// this case, fmt.Sprint on a slice renders `[foo bar]` which no flag
// parses.
func coerceStateValue(v any) string {
	return coerceValueToString(v)
}

// coerceValueToString is the single value→string coercion shared by the
// substitution layer (coerceStateValue / ExpandParams) and the
// predicate-evaluation layer (Context.GetString). Keeping one helper means
// the two paths can never silently diverge on how a value of a given type
// renders — the exact bug behind rehearsal #72, where a `[]string` rendered
// as `[a b c]` on the GetString side but `a,b,c` on the substitution side,
// so a comma-split read collapsed the bracketed blob into one junk token.
//
// `[]string` and `[]any`-of-strings both join on ',' so writer-agent outputs
// typed as string slices (e.g. ctx.State["test-names"], a declared
// `string-list` output that lands as `[]string`) render as comma-separated
// values that downstream CLI flags consuming repeatable / comma-list inputs
// (e.g. `gh optivem system-test run --test=foo,bar`) accept directly, and so a
// state-read of the same key parses identically. The `[]any` arm covers an
// undeclared JSON array (json.Unmarshal yields `[]any`) so it does not fall
// to fmt.Sprint's `[foo bar]` rendering. Non-string `[]any` elements still
// fall back to per-element fmt.Sprint. `string`/`bool` keep their existing
// contract (predicate `==`/`in` callers depend on `"true"`/`"false"`).
func coerceValueToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case []string:
		return strings.Join(t, ",")
	case []any:
		parts := make([]string, len(t))
		for i, e := range t {
			if s, ok := e.(string); ok {
				parts[i] = s
			} else {
				parts[i] = fmt.Sprint(e)
			}
		}
		return strings.Join(parts, ",")
	default:
		return fmt.Sprint(v)
	}
}

// haltMessage is a halt node's runtime message: its name, plus the loop cap
// that fired ("after N <noun>s") when the halt names an attempt noun.
func haltMessage(node Node, ctx *Context) string {
	noun := strings.TrimSpace(node.Raw.Params[HaltAttemptNounParam])
	if noun == "" {
		return node.Raw.Name
	}
	n, ok := ctx.Get(LoopCapKey).(int)
	if !ok || n <= 0 {
		return node.Raw.Name
	}
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%s: after %d %s", node.Raw.Name, n, noun)
}

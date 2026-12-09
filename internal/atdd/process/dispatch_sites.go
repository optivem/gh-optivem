package process

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/promptio"
)

// AgentDispatchSite is one static call path that reaches an agent dispatch
// (a user task whose agent is not the human).
type AgentDispatchSite struct {
	// Agent is the user task's agent, expanded against Params. It still
	// contains a ${...} reference when the name is templated from State
	// (fix: ${failure-kind}-fixer).
	Agent string
	// Params are the sub-flow params accumulated down the call stack,
	// each value expanded against the params above it. A value still holding
	// ${x} is a pass-through read from State at dispatch.
	Params map[string]string
	// NodeParams are the user task's own params, expanded against Params
	// (the second layer the dispatcher merges over Params).
	NodeParams map[string]string
	// Path is the process@node chain from the root process to the dispatch.
	Path []string
}

// maxDispatchWalkPaths caps the static walk so a call-graph cycle the
// per-process stack bound misses fails loudly instead of hanging.
const maxDispatchWalkPaths = 200000

var dispatchPlaceholderRE = regexp.MustCompile(`\$\{([a-z0-9-]+)\}`)

// ExpandParamsOnly substitutes ${k} from params only (a static walk has no
// State); unresolved placeholders are left in place.
func ExpandParamsOnly(s string, params map[string]string) string {
	return dispatchPlaceholderRE.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := params[m[2:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

// AgentDispatchSites walks every call path of eng from each root process and
// returns every agent dispatch it reaches, plus the root process names. It
// makes no LLM call and runs no subprocess: it is the static basis for
// prompt-render dry-runs and node-param coverage checks.
//
// A root is a process no sub-flow names, statically or as a param value
// feeding a templated `process: ${...}`. Over-approximation: every node of a
// process counts as reached (branch branches are not evaluated), except a
// `${reviewer}` call in execute-agent with no reviewer param, which
// GATE_REVIEWER_CONFIGURED never takes, and a `fix` call under
// `fix-on-failure: "false"`, which GATE_FIX_ON_FAILURE never takes. Each process may appear at most twice
// on the stack (execute-agent re-enters itself for the reviewer and for the
// fix recursion).
//
// A sub-flow whose process stays unresolved after param expansion is an
// error, as is a walk exceeding maxDispatchWalkPaths.
func AgentDispatchSites(eng *statemachine.Engine) ([]AgentDispatchSite, []string, error) {
	roots := dispatchRoots(eng)

	w := &dispatchWalker{eng: eng}
	for _, r := range roots {
		w.walk(r, map[string]string{}, nil, nil)
		if w.overflow {
			return nil, roots, fmt.Errorf("agent dispatch walk exceeded %d call paths", maxDispatchWalkPaths)
		}
	}
	if len(w.errs) > 0 {
		return w.sites, roots, fmt.Errorf("agent dispatch walk:\n  %s", strings.Join(w.errs, "\n  "))
	}
	return w.sites, roots, nil
}

// dispatchRoots returns the sorted names of the processes no other process
// references as a sub-flow or as a param value.
func dispatchRoots(eng *statemachine.Engine) []string {
	referenced := map[string]bool{}
	for _, p := range eng.Processes {
		for _, n := range p.Nodes {
			if n.Kind != statemachine.SubFlow {
				continue
			}
			referenced[n.Raw.Process] = true
			for _, v := range n.Raw.Params {
				referenced[v] = true
			}
		}
	}
	var roots []string
	for name := range eng.Processes {
		if !referenced[name] {
			roots = append(roots, name)
		}
	}
	sort.Strings(roots)
	return roots
}

type dispatchWalker struct {
	eng      *statemachine.Engine
	sites    []AgentDispatchSite
	errs     []string
	paths    int
	overflow bool
}

func (w *dispatchWalker) walk(proc string, params map[string]string, path, stack []string) {
	if w.overflow {
		return
	}
	p, ok := w.eng.Processes[proc]
	if !ok {
		w.errs = append(w.errs, fmt.Sprintf("call path %v: unknown process %q", path, proc))
		return
	}
	if len(slices.DeleteFunc(slices.Clone(stack), func(s string) bool { return s != proc })) >= 2 {
		return
	}
	w.paths++
	if w.paths > maxDispatchWalkPaths {
		w.overflow = true
		return
	}
	stack = append(stack, proc)
	ids := make([]string, 0, len(p.Nodes))
	for id := range p.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		n := p.Nodes[id]
		here := append(slices.Clone(path), proc+"@"+id)
		switch n.Kind {
		case statemachine.UserTask:
			w.addSite(n, params, here)
		case statemachine.SubFlow:
			w.walkSubFlow(proc, n, params, here, stack)
		}
	}
}

// addSite records the agent dispatch of a user task; human tasks dispatch none.
func (w *dispatchWalker) addSite(n statemachine.Node, params map[string]string, here []string) {
	agent := ExpandParamsOnly(n.Raw.Agent, params)
	if agent == "human" {
		return
	}
	nodeParams := make(map[string]string, len(n.Raw.Params))
	for k, v := range n.Raw.Params {
		nodeParams[k] = ExpandParamsOnly(v, params)
	}
	w.sites = append(w.sites, AgentDispatchSite{Agent: agent, Params: params, NodeParams: nodeParams, Path: here})
}

// walkSubFlow follows a sub-flow node into its callee with the merged params.
func (w *dispatchWalker) walkSubFlow(proc string, n statemachine.Node, params map[string]string, here, stack []string) {
	callee := ExpandParamsOnly(n.Raw.Process, params)
	if callee == "" || (proc == "execute-agent" && callee == "${reviewer}") {
		return
	}
	if callee == "fix" && fixOnFailureDisabled(params) {
		// GATE_FIX_ON_FAILURE never takes FIX when the caller
		// passed fix-on-failure: "false".
		return
	}
	if strings.Contains(callee, "${") {
		w.errs = append(w.errs, fmt.Sprintf("call path %v: process %q unresolved from params", here, n.Raw.Process))
		return
	}
	merged := make(map[string]string, len(params)+len(n.Raw.Params))
	for k, v := range params {
		merged[k] = v
	}
	for k, v := range n.Raw.Params {
		merged[k] = ExpandParamsOnly(v, params)
	}
	w.walk(callee, merged, here, stack)
}

// fixOnFailureDisabled mirrors the fix-on-failure-enabled binding: an absent
// or empty param means enabled; a static no-value means disabled. A value
// still holding ${...} is decided at run time, so it counts as enabled.
func fixOnFailureDisabled(params map[string]string) bool {
	raw := strings.TrimSpace(params["fix-on-failure"])
	if raw == "" || strings.Contains(raw, "${") {
		return false
	}
	yes, ok := promptio.ParseYN(raw)
	return ok && !yes
}

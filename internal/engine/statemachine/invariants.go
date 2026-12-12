package statemachine

// Graph-level invariant helpers over a loaded *Engine.
//
// These quantify cross-process structural rules over EVERY matching node in
// the embedded snapshot, rather than enumerating known call-sites the way the
// per-site assertions in transitions_test.go do. The value is catching the
// *unenumerated* new site: wire a fifth `commit` without an upstream verify, a
// new fixer dispatch with no back-edge, or a deliberate-halt terminal left as a
// soft end-event, and CheckInvariants flags it without anyone editing a test.
//
// The helpers are deliberately plain Go over the existing graph types (no DSL,
// no fluent builder) and live in a non-test file so the
// precedence / reachability / terminal-kind vocabulary can be reused later by a
// runtime-event invariant checker over the readable-trace plan's []Event seam
// (D2/D4). They return structured Violations rather than calling t.Errorf, so
// the same rules can run against any graph source.
//
// The runtime-event form (asserting over what a real run actually dispatched)
// is deferred until that []Event seam lands; this file is graph-only.

import (
	"fmt"
	"sort"
	"strings"
)

// Violation is one breach of a graph invariant, naming the offending site and
// the rule that flagged it. Message is a human-readable diagnostic.
type Violation struct {
	Process string // process ID the offending node lives in
	Node    string // offending node ID
	Rule    string // rule name (e.g. "commit-is-verified")
	Message string // human-readable description of the breach
}

func (v Violation) String() string {
	return fmt.Sprintf("[%s] %s/%s: %s", v.Rule, v.Process, v.Node, v.Message)
}

// invariantRule checks one rule over the whole engine and returns any breaches.
type invariantRule func(*Engine) []Violation

// invariantRules is the registered rule set — three seed rules spanning
// precedence, loop-back, and terminal-kind shapes.
var invariantRules = []invariantRule{
	ruleCommitIsVerified,
	ruleFixLoopsBack,
	ruleHaltTerminalsAreErrorEnd,
}

// CheckInvariants runs every registered graph invariant over eng and returns
// the aggregated violations in a deterministic order (rule, then process, then
// node). A nil/empty result means the graph satisfies every rule.
func CheckInvariants(eng *Engine) []Violation {
	var violations []Violation
	for _, rule := range invariantRules {
		violations = append(violations, rule(eng)...)
	}
	sort.Slice(violations, func(i, j int) bool {
		a, b := violations[i], violations[j]
		if a.Rule != b.Rule {
			return a.Rule < b.Rule
		}
		if a.Process != b.Process {
			return a.Process < b.Process
		}
		return a.Node < b.Node
	})
	return violations
}

// ---------------------------------------------------------------------------
// Rule: commit-is-verified
// ---------------------------------------------------------------------------

// ruleCommitIsVerified asserts that every `commit` sub-flow is reached
// only through a verify-tests-pass / verify-tests-fail sub-flow within the
// same process. It walks back from each commit site through non-dispatching
// nodes (branches, events) to the nearest dispatching ancestors; each of those
// must be a verify-tests-* sub-flow. Grounds on COMMIT_TEST_CODE /
// COMMIT_SYSTEM / COMMIT_TESTS / COMMIT_LAYER.
//
// Exception — the compile-only commit (plan 20260606-2330). A layer reached
// through the `at-verify-expectation == none` skip edge commits without a
// suite verify on purpose: it changed the port, COMPILE_TESTS confirmed it
// builds, and the suite's red/green is deferred to a downstream PROBE rather
// than asserted here. On that route the dispatching predecessor is the
// idempotent start-system (warming the system for the downstream probe), so it
// is accepted iff COMPILE_TESTS forward-reaches the commit — COMPILE_TESTS is
// the meaningful gate that stands in for the verify. See
// isCompileOnlyVerifiedCommit.
//
// Exception — the post-green bookkeeping commits. Once every channel's
// implement-and-verify-system clone is green (each clone ends in its own
// verified COMMIT_SYSTEM), the ticket's tests leave the expected-to-fail list
// (remove-pending-tests, optivem/gh-optivem#288) and a
// story's acceptance criteria are deleted from the use cases (apply-ac-policy,
// plan 20261109-1258), each committed right away. Those commits' dispatching
// predecessors are the remove-pending-tests / apply-ac-policy service tasks,
// accepted iff the step is itself reached only from verified-green work. See
// isVerifiedPostGreenStep. Characterize (plan 20261110-1130) does the same per
// use case after its characterize-test-layers call (delete-use-case-criteria).
//
// Exception — the post-red bookkeeping commit. Once the test side is verified
// red (write-acceptance-tests-and-system-adapters with expected-test-result
// failure), list-pending-tests lists the new tests as expected to fail and the
// list is committed. See isVerifiedPostRedStep.
func ruleCommitIsVerified(eng *Engine) []Violation {
	const rule = "commit-is-verified"
	var out []Violation
	for _, proc := range eng.Processes {
		for _, node := range proc.Nodes {
			if !isCallTo(node, "commit") {
				continue
			}
			out = append(out, commitVerifiedViolations(proc, node, rule)...)
		}
	}
	return out
}

// commitVerifiedViolations checks one commit node's dispatching predecessors.
func commitVerifiedViolations(proc *Process, node Node, rule string) []Violation {
	var out []Violation
	compileOnly := isCompileOnlyVerifiedCommit(proc, node.ID)
	preds := dispatchingPredecessors(proc, node.ID)
	if len(preds) == 0 {
		return append(out, Violation{
			Process: proc.ID, Node: node.ID, Rule: rule,
			Message: "commit has no dispatching predecessor — not gated by a verify-tests-* sub-flow",
		})
	}
	for _, pred := range preds {
		pn := proc.Nodes[pred]
		if isVerifyingPredecessor(pn, compileOnly) || isVerifiedTestCheck(proc, pn, compileOnly, 0) || isVerifiedPostGreenStep(proc, pn, 0) || isVerifiedPostRedStep(proc, pn) || isSpecWriter(pn) {
			continue
		}
		out = append(out, Violation{
			Process: proc.ID, Node: node.ID, Rule: rule,
			Message: fmt.Sprintf("commit's dispatching predecessor %q (process %q) is not a verify-tests-* sub-flow", pred, pn.Raw.Process),
		})
	}
	return out
}

// isVerifyingPredecessor reports whether pn legitimately gates a commit.
// verify-inner-loop is the opt-in inner-loop gate (component tests + mutation)
// layered after verify-tests-pass; it is itself a suite verify, so a commit it
// gates is verified. On the compile-only route the idempotent system-start (or
// the compile step itself) is a legitimate predecessor when COMPILE_TESTS gates
// the commit instead of a verify.
//
// Characterize (plan 20261110-1130) commits the external layer on its own
// (COMMIT_EXTERNAL_SYSTEMS): implement-external-drivers-if-needed verifies
// its contract tests inside (each external system's contract path ends in
// verify-tests-pass) and changes nothing when the use case has no ESCC.
func isVerifyingPredecessor(pn Node, compileOnly bool) bool {
	if isCallTo(pn, "verify-tests-pass") || isCallTo(pn, "verify-tests-fail") || isCallTo(pn, "verify-inner-loop") {
		return true
	}
	if isCallTo(pn, "implement-external-drivers-if-needed") {
		return true
	}
	return compileOnly && (isCallTo(pn, "start-system") || isCallTo(pn, "start-system-restart") || isCallTo(pn, "compile-tests"))
}

// specWriterProcesses are the writing-agent MIDs that write only the spec (the
// use case diagram and the use case specs under the use cases dir), never
// code a test could verify: their commits carry no verify.
// All belong to the characterize flow (plan 20261110-1130), whose safety
// gate checks the system code after every commit instead.
var specWriterProcesses = map[string]bool{
	"write-legacy-use-case-diagram": true,
	"write-legacy-use-case-spec":    true,
}

// isSpecWriter reports whether pn calls a specWriterProcesses MID.
func isSpecWriter(pn Node) bool {
	return pn.Kind == SubFlow && specWriterProcesses[pn.Raw.Process]
}

// postGreenActions are the service-task actions of the post-green
// bookkeeping steps whose commits carry no verify of their own.
var postGreenActions = map[string]bool{
	"remove-pending-tests":     true, // optivem/gh-optivem#288
	"apply-ac-policy":          true, // plan 20261109-1258
	"delete-use-case-criteria": true, // plan 20261110-1130 (per use case)
	// Read-only spec-gate check (optivem/gh-optivem#176): runs after the
	// pending-list removal commit and before apply-ac-policy; it changes nothing,
	// so the chain through it stays verified (optivem/gh-optivem#205).
	"check-story-criteria-verified-all": true,
	// Characterize (optivem/gh-optivem#296): files the `human` tickets for
	// the behaviour a use case's spec flagged, between its green test layers
	// and the criteria deletion; it changes no file, so the chain stays
	// verified.
	"file-suspicious-behaviour": true,
}

// isVerifiedPostGreenStep accepts a post-green bookkeeping step (a
// postGreenActions service task). Each runs once every channel's
// implement-and-verify-system clone is green, so it is accepted iff every
// dispatching predecessor is an implement-and-verify-system sub-flow, a
// write-acceptance-tests-and-system-adapters call with expected-test-result
// success (cover path: the cascade verified the tests pass), or a commit whose
// own predecessor is another accepted post-green step (the steps chain:
// pending-list removal is committed, then the criteria deletion runs).
func isVerifiedPostGreenStep(proc *Process, pn Node, depth int) bool {
	if depth > 8 {
		return false
	}
	if !postGreenActions[strings.TrimSpace(pn.Raw.Action)] {
		return false
	}
	preds := dispatchingPredecessors(proc, pn.ID)
	if len(preds) == 0 {
		return false
	}
	for _, p := range preds {
		if !isVerifiedPostGreenPredecessor(proc, proc.Nodes[p], depth) {
			return false
		}
	}
	return true
}

// isVerifiedPostRedStep accepts the post-red bookkeeping step
// (list-pending-tests, optivem/gh-optivem#288): it is accepted iff every
// dispatching predecessor is a write-story-test-side or
// write-acceptance-tests-and-system-adapters call with expected-test-result
// failure, whose cascade verified the tests red.
func isVerifiedPostRedStep(proc *Process, pn Node) bool {
	if pn.Kind != ServiceTask || strings.TrimSpace(pn.Raw.Action) != "list-pending-tests" {
		return false
	}
	preds := dispatchingPredecessors(proc, pn.ID)
	if len(preds) == 0 {
		return false
	}
	for _, p := range preds {
		n := proc.Nodes[p]
		if !isRedTestSideCall(n) || strings.TrimSpace(n.Raw.Params["expected-test-result"]) != "failure" {
			return false
		}
	}
	return true
}

// isRedTestSideCall reports whether n calls a test-side cascade that verifies
// the tests red: the story's one-dispatch test side (write-story-test-side,
// optivem/gh-optivem#283) or the per-layer cascade
// write-acceptance-tests-and-system-adapters.
func isRedTestSideCall(n Node) bool {
	return isCallTo(n, "write-story-test-side") || isCallTo(n, "write-acceptance-tests-and-system-adapters")
}

// isVerifiedPostGreenPredecessor reports whether n is an acceptable dispatching
// predecessor of a post-green step (see isVerifiedPostGreenStep).
func isVerifiedPostGreenPredecessor(proc *Process, n Node, depth int) bool {
	if isCallTo(n, "implement-and-verify-system") {
		return true
	}
	// Cover path: the AT cascade itself verified the tests PASS.
	if isCallTo(n, "write-acceptance-tests-and-system-adapters") && strings.TrimSpace(n.Raw.Params["expected-test-result"]) == "success" {
		return true
	}
	// Characterize (plan 20261110-1130): a use case's test layers; every
	// layer in it ran its own verify (the tests pass against the system).
	if isCallTo(n, "characterize-test-layers") {
		return true
	}
	// Another post-green step directly before this one, with no commit
	// between (e.g. the read-only story-criteria check before
	// apply-ac-policy): accepted iff it is itself reached only from
	// verified-green work, so the later commit is still verified.
	if n.Kind == ServiceTask && postGreenActions[strings.TrimSpace(n.Raw.Action)] {
		return isVerifiedPostGreenStep(proc, n, depth+1)
	}
	if !isCallTo(n, "commit") {
		return false
	}
	cps := dispatchingPredecessors(proc, n.ID)
	if len(cps) == 0 {
		return false
	}
	for _, cp := range cps {
		if !isVerifiedPostGreenStep(proc, proc.Nodes[cp], depth+1) {
			return false
		}
	}
	return true
}

// isCompileOnlyVerifiedCommit reports whether commitID is the compile-only
// commit of plan 20260606-2330: it must be reached through the
// `at-verify-expectation == none` skip edge AND have a compile-tests
// sub-flow that forward-reaches it (so the build was checked even though
// no suite verify ran). Both conditions are required so the carve-out cannot
// excuse an ordinary commit that merely happens to sit after a start-system.
func isCompileOnlyVerifiedCommit(proc *Process, commitID string) bool {
	hasNoneSkip := false
	for _, e := range proc.Edges {
		if e.To == commitID && strings.TrimSpace(e.Predicate) == "at-verify-expectation == none" {
			hasNoneSkip = true
			break
		}
	}
	if !hasNoneSkip {
		return false
	}
	for _, n := range proc.Nodes {
		if isCallTo(n, "compile-tests") && reaches(proc, n.ID, commitID) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Rule: fix-loops-back
// ---------------------------------------------------------------------------

// ruleFixLoopsBack asserts that every fixer dispatch (a sub-flow into the
// `fix` or a `fix-*` process) has an outgoing edge that loops back to a node
// from which the fix node is reachable again — the generalization of
// TestFixDispatch_LoopsBackToOriginatingStep from a 4-row table to a quantifier
// over all fix sites. A fix node that only routes forward (e.g. straight to a
// terminal) would silently strip the re-verification cycle.
func ruleFixLoopsBack(eng *Engine) []Violation {
	const rule = "fix-loops-back"
	var out []Violation
	for _, proc := range eng.Processes {
		for _, node := range proc.Nodes {
			if !isFixDispatch(node) {
				continue
			}
			if !hasLoopBackEdge(proc, node.ID) {
				out = append(out, Violation{
					Process: proc.ID, Node: node.ID, Rule: rule,
					Message: fmt.Sprintf("fixer dispatch (process %q) has no outgoing edge that loops back to it — re-verification cycle stripped", node.Raw.Process),
				})
			}
		}
	}
	return out
}

func hasLoopBackEdge(proc *Process, nodeID string) bool {
	for _, e := range proc.OutgoingByNode[nodeID] {
		if reaches(proc, e.To, nodeID) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Rule: halt-terminals-are-error-end
// ---------------------------------------------------------------------------

// ruleHaltTerminalsAreErrorEnd asserts that every terminal node whose id marks
// a deliberate halt is an Halt, never a soft EndEvent — so the failure
// bubbles up to driver.Run as a non-zero exit instead of looking like a clean
// finish. Generalizes the per-process Halt-kind checks scattered
// across TestFixDispatch_LoopsAreBounded, TestVerifyTests_InfraOutcomeRoutesToHalt,
// and TestExecuteAgent_ScopeExceptionRoutesToStopViolation.
//
// The halt markers are the *unambiguous* ones: `*_EXHAUSTED` (loop caps),
// `*_INFRA_HALT` (runner could not start), and `STOP_*` (hard refusals).
// `*_REJECTED_END` is deliberately NOT a marker: rejection is bimodal — a PRE
// rejection (EXECUTE_AGENT_REJECTED_END / EXECUTE_COMMAND_REJECTED_END) is an
// intentional soft skip with no artifact produced, while FIX_REJECTED_END is a
// hard halt — so the suffix is not a reliable halt signal.
// FIX_REJECTED_END's error-end kind stays covered by
// TestFixDispatch_LoopsAreBounded.
func ruleHaltTerminalsAreErrorEnd(eng *Engine) []Violation {
	const rule = "halt-terminals-are-error-end"
	var out []Violation
	for _, proc := range eng.Processes {
		for _, node := range proc.Nodes {
			// Only terminal event nodes are in scope — a human-STOP
			// user-task that blocks for input is not a terminal.
			if node.Kind != EndEvent && node.Kind != Halt {
				continue
			}
			if !isHaltID(node.ID) {
				continue
			}
			if node.Kind != Halt {
				out = append(out, Violation{
					Process: proc.ID, Node: node.ID, Rule: rule,
					Message: "deliberate-halt terminal is a soft end-event; must be halt so the failure bubbles up",
				})
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Shared graph primitives
// ---------------------------------------------------------------------------

// isCallTo reports whether node is a sub-flow targeting the named process.
func isCallTo(node Node, process string) bool {
	return node.Kind == SubFlow && node.Raw.Process == process
}

// isFixDispatch reports whether node dispatches a fixer subprocess (`fix` or
// any `fix-*`, e.g. fix-unexpected-failing-tests).
func isFixDispatch(node Node) bool {
	if node.Kind != SubFlow {
		return false
	}
	return node.Raw.Process == "fix" || strings.HasPrefix(node.Raw.Process, "fix-")
}

// isDispatching reports whether a node kind dispatches work (a sub-process,
// agent, or action) as opposed to routing/terminating. The commit-precedence
// walk stops at these boundaries.
func isDispatching(kind NodeKind) bool {
	return kind == SubFlow || kind == UserTask || kind == ServiceTask
}

// isHaltID reports whether a node id marks a deliberate halt. See
// ruleHaltTerminalsAreErrorEnd for why `*_REJECTED_END` is excluded.
func isHaltID(id string) bool {
	return strings.HasSuffix(id, "_EXHAUSTED") ||
		strings.HasSuffix(id, "_INFRA_HALT") ||
		strings.HasPrefix(id, "STOP_")
}

// dispatchingPredecessors returns the ids of the nearest dispatching ancestor
// nodes of start, reached by walking backward through non-dispatching nodes
// (branches, events) only. A dispatching node terminates the walk on its branch
// — its own predecessors are not explored. The result is the set of "what
// dispatched immediately before this node" across every inbound path.
func dispatchingPredecessors(proc *Process, start string) []string {
	incoming := map[string][]string{}
	for _, e := range proc.Edges {
		incoming[e.To] = append(incoming[e.To], e.From)
	}
	var result []string
	seen := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		for _, pred := range incoming[id] {
			if seen[pred] {
				continue
			}
			seen[pred] = true
			if isDispatching(proc.Nodes[pred].Kind) {
				result = append(result, pred)
				continue // boundary — do not walk past a dispatching node
			}
			walk(pred)
		}
	}
	walk(start)
	return result
}

// reaches reports whether target is forward-reachable from `from` over the
// process's sequence flows (BFS over OutgoingByNode).
func reaches(proc *Process, from, target string) bool {
	seen := map[string]bool{}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		for _, e := range proc.OutgoingByNode[cur] {
			if e.To == target {
				return true
			}
			if !seen[e.To] {
				queue = append(queue, e.To)
			}
		}
	}
	return false
}

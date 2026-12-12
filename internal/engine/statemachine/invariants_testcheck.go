package statemachine

import "strings"

// testCheckActions are the read-only checks on tests that just verified
// green (internal/atdd/process/verify/testcheck): the weak-assertion check
// (optivem/gh-optivem#287) and the flipped-value liveness check
// (optivem/gh-optivem#310). They run between the verify and the commit and
// fail the step on a bad test, so they extend the verify.
var testCheckActions = map[string]bool{
	"check-weak-assertions": true,
	"check-tests-live":      true,
}

// isVerifiedTestCheck accepts a testCheckActions service task as a commit's
// verifying predecessor iff every dispatching predecessor of it is itself a
// verifying predecessor (a verify-tests-* sub-flow, or another check reached
// only from one): the checks extend the verify, they never replace it.
func isVerifiedTestCheck(proc *Process, pn Node, compileOnly bool, depth int) bool {
	if depth > 8 || pn.Kind != ServiceTask || !testCheckActions[strings.TrimSpace(pn.Raw.Action)] {
		return false
	}
	preds := dispatchingPredecessors(proc, pn.ID)
	if len(preds) == 0 {
		return false
	}
	for _, p := range preds {
		n := proc.Nodes[p]
		if !isVerifyingPredecessor(n, compileOnly) && !isVerifiedTestCheck(proc, n, compileOnly, depth+1) {
			return false
		}
	}
	return true
}

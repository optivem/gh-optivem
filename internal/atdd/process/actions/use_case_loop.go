package actions

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// The current use case of the characterize flow. pick-next-use-case
// (use_case_pick.go) picks one use case per call and stamps its State; the
// RESTAMP nodes (characterize-test-layers) re-derive it with
// restamp-current-use-case. Per-use-case State is re-derived from the files
// and the branch history each time (stampUseCase, use_case_state.go), so a
// use case never sees another one's values and a resumed run picks up the
// same ones.

const (
	// CtxKeyUseCaseID is the use case the current call works on.
	CtxKeyUseCaseID = "use-case-id"
	// CtxKeyUseCaseLeft is the GATE_USE_CASE_LEFT branch signal.
	CtxKeyUseCaseLeft = "use-case-left"
)

// restampUseCase is the restamp-current-use-case service task: it re-stamps
// the current use case's State (the RESTAMP nodes of
// characterize-test-layers).
func (a actions) restampUseCase(ctx *statemachine.Context) statemachine.Outcome {
	id := ctx.GetString(CtxKeyUseCaseID)
	if id == "" {
		return statemachine.Outcome{Err: fmt.Errorf("restamp-current-use-case: %s is not in State; a use case must have been selected first", CtxKeyUseCaseID)}
	}
	if err := a.stampUseCase(ctx, id); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("restamp-current-use-case: %w", err)}
	}
	ctx.Set(CtxKeyUseCaseLeft, true)
	fmt.Fprintf(a.deps.Out.Phase, "Re-stamped use case %s.\n", id)
	return statemachine.Outcome{}
}

// splitUseCaseIDs splits a comma- or space-separated list (optionally in
// brackets), dropping empties and duplicates.
func splitUseCaseIDs(raw string) []string {
	raw = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(raw), "["), "]")
	var out []string
	seen := map[string]bool{}
	for _, id := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		id = strings.Trim(id, `"'`)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

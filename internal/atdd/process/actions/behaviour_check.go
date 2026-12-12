package actions

import (
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// Behaviour guard of the structural cycles (optivem/gh-optivem#344, step 1 of
// optivem/gh-optivem#291). Behaviour is what the acceptance tests and the DSL
// interface describe, and a structural change (refactor-system-structure,
// redesign-system-structure, redesign-external-system-structure,
// refactor-test-structure) keeps both. record-behaviour-base pins the
// system-test repo HEAD at the cycle's start; check-behaviour-unchanged, at the
// cycle's end, lists every file under the resolved behaviourLayers paths that
// differs from that commit (committed or not) or is untracked, and stamps
// behaviour-unchanged for GATE_BEHAVIOUR_UNCHANGED, whose false arm halts the
// run naming the files. Deterministic, no agent; a git failure is a hard
// error, never "unchanged".

const (
	// CtxKeyBehaviourBaseCommit is the system-test repo commit the structural
	// cycle started from. Kept on resume (a halted cycle re-run diffs from its
	// own start), cleared once the check passes so the next cycle in the same
	// run records its own start.
	CtxKeyBehaviourBaseCommit = "behaviour-base-commit"
	// CtxKeyBehaviourUnchanged is the GATE_BEHAVIOUR_UNCHANGED branch signal.
	CtxKeyBehaviourUnchanged = "behaviour-unchanged"
	// CtxKeyBehaviourChangedFiles lists the offending files when a check fails.
	CtxKeyBehaviourChangedFiles = "behaviour-changed-files"
)

// The `tidy-acceptance-tests` opt-in (optivem/gh-optivem#345, step 2 of
// optivem/gh-optivem#291): a task/test-refactor ticket labelled
// TidyAcceptanceTestsLabel lets its refactor-tests run rename or tidy the
// acceptance tests and the DSL interface, on its own branch and through a
// reviewed PR. parse-ticket stamps CtxKeyTidyAcceptanceTests; only the
// implement-ticket call site of refactor-test-structure binds
// ParamTidyOptIn, so the refactor menu (ad hoc, and the opportunistic
// refactor inside change-system-behavior) never carries the opt-in.
const (
	TidyAcceptanceTestsLabel  = "tidy-acceptance-tests"
	CtxKeyTidyAcceptanceTests = "tidy-acceptance-tests"
	ParamTidyOptIn            = "tidy-opt-in"
)

// TidyAcceptanceTestsOptedIn reports the opt-in: the call site honours it and
// the ticket carries it. The gates package mirrors it (tidyAcceptanceTests).
func TidyAcceptanceTestsOptedIn(ctx *statemachine.Context) bool {
	return ctx.Params[ParamTidyOptIn] == "true" && ctx.GetString(CtxKeyTidyAcceptanceTests) == "true"
}

// behaviourLayers are the layers a structural cycle must leave unchanged: the
// acceptance tests and the DSL interface.
var behaviourLayers = []string{"at-test", "dsl-port"}

// recordBehaviourBase is RECORD_BEHAVIOUR_BASE, the first node of every
// structural cycle. Resume-safe: a base already in State is kept.
func (a actions) recordBehaviourBase(ctx *statemachine.Context) statemachine.Outcome {
	cfg := a.deps.Config
	if cfg == nil {
		return statemachine.Outcome{Err: fmt.Errorf("record-behaviour-base: no gh-optivem config wired (driver bug)")}
	}
	if base := ctx.GetString(CtxKeyBehaviourBaseCommit); base != "" {
		fmt.Fprintf(a.deps.Out.Phase, "Keeping the recorded behaviour base %s (resumed run).\n", shortSHA(base))
		return statemachine.Outcome{}
	}
	sha, err := a.headCommit(cfg, cfg.SystemTest.Repo)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("record-behaviour-base: %w", err)}
	}
	ctx.Set(CtxKeyBehaviourBaseCommit, sha)
	fmt.Fprintf(a.deps.Out.Phase, "Behaviour base %s: the acceptance tests and the DSL interface must stay unchanged in this structural cycle.\n", shortSHA(sha))
	return statemachine.Outcome{}
}

// checkBehaviourUnchanged is CHECK_BEHAVIOUR_UNCHANGED, the last check of every
// structural cycle.
func (a actions) checkBehaviourUnchanged(ctx *statemachine.Context) statemachine.Outcome {
	cfg := a.deps.Config
	if cfg == nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-behaviour-unchanged: no gh-optivem config wired (driver bug)")}
	}
	base := ctx.GetString(CtxKeyBehaviourBaseCommit)
	if base == "" {
		return statemachine.Outcome{Err: fmt.Errorf("check-behaviour-unchanged: %s not in State; record-behaviour-base must run first", CtxKeyBehaviourBaseCommit)}
	}
	if TidyAcceptanceTestsOptedIn(ctx) {
		ctx.Set(CtxKeyBehaviourUnchanged, true)
		ctx.Unset(CtxKeyBehaviourChangedFiles)
		ctx.Unset(CtxKeyBehaviourBaseCommit)
		fmt.Fprintf(a.deps.Out.Phase, "Acceptance test and DSL interface changes allowed: the ticket opted in with the %s label; a person reviews the PR.\n", TidyAcceptanceTestsLabel)
		return statemachine.Outcome{}
	}
	paths, err := ResolveLayerPaths(behaviourLayers, cfg)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-behaviour-unchanged: %w", err)}
	}
	if len(paths) == 0 {
		return statemachine.Outcome{Err: fmt.Errorf("check-behaviour-unchanged: no acceptance test or DSL interface path resolved, so there is nothing to compare")}
	}
	var changed []string
	r := systemRepoBaseline{Repo: cfg.SystemTest.Repo, Commit: base, Paths: paths}
	files, err := a.systemChangedFiles(cfg, r)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("check-behaviour-unchanged: %w", err)}
	}
	for _, f := range files {
		changed = append(changed, repoLabel(cfg, r.Repo)+f)
	}
	if len(changed) == 0 {
		ctx.Set(CtxKeyBehaviourUnchanged, true)
		ctx.Unset(CtxKeyBehaviourChangedFiles)
		ctx.Unset(CtxKeyBehaviourBaseCommit)
		fmt.Fprintln(a.deps.Out.Phase, "Acceptance tests and DSL interface unchanged since the cycle's start.")
		return statemachine.Outcome{}
	}
	ctx.Set(CtxKeyBehaviourUnchanged, false)
	ctx.Set(CtxKeyBehaviourChangedFiles, strings.Join(changed, "\n"))
	fmt.Fprintf(a.deps.Out.Phase, "HALT: a structural change must keep the acceptance tests and the DSL interface unchanged, but these files changed since %s:\n  %s\n", shortSHA(base), strings.Join(changed, "\n  "))
	return statemachine.Outcome{}
}

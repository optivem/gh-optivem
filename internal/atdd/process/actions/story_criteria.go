package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Spec gate at the ATDD verify steps (optivem/gh-optivem#176, part of #167).
//
// verify-tests-fail and verify-tests-pass are shared by every flow, so the
// check is a no-op unless the suite is the acceptance suite AND the story's
// merged-criteria is non-empty. Otherwise it builds the spec report from the
// use cases and the JUnit results spec.yaml points at, and compares the state
// of each of the story's criteria with what the step expects:
//
//   - verify-tests-fail (check-story-criteria-not-passing): In progress or
//     Failing. The tests exist and are not passing yet. Planned (no test, or
//     only skipped results) and Verified (already passing) are mismatches.
//   - verify-tests-pass (check-story-criteria-verified): Verified.
//
// A mismatch fails the step naming each criterion and its state; there is no
// loopback. Deterministic — no agent.

// acceptanceSuite is the suite id of the whole acceptance run. Per-channel
// partitions (acceptance-<ch>) are not checked: their JUnit results cover one
// channel, so a criterion tested elsewhere would read as Planned.
const acceptanceSuite = "acceptance"

func (a actions) checkStoryCriteriaNotPassing(ctx *statemachine.Context) statemachine.Outcome {
	return a.checkStoryCriteria(ctx, "check-story-criteria-not-passing", "In progress or Failing (the tests exist and are not passing yet)", false,
		spec.StateInProgress, spec.StateFailing)
}

func (a actions) checkStoryCriteriaVerified(ctx *statemachine.Context) statemachine.Outcome {
	return a.checkStoryCriteria(ctx, "check-story-criteria-verified", "Verified", false, spec.StateVerified)
}

// checkStoryCriteriaVerifiedAll is the GREEN check of a channelled system. Its
// verify clones run per channel (suite acceptance-<ch>), where the check is
// skipped (one channel's results cover only that channel), so
// change-system-behavior runs this once after the last channel is green. It
// needs no suite param: the results glob reads every channel's report, so the
// criteria are judged on the whole acceptance suite.
func (a actions) checkStoryCriteriaVerifiedAll(ctx *statemachine.Context) statemachine.Outcome {
	return a.checkStoryCriteria(ctx, "check-story-criteria-verified-all", "Verified", true, spec.StateVerified)
}

func (a actions) checkStoryCriteria(ctx *statemachine.Context, action, want string, wholeSuite bool, allowed ...spec.State) statemachine.Outcome {
	if !wholeSuite && strings.TrimSpace(ctx.Params["suite"]) != acceptanceSuite {
		return statemachine.Outcome{}
	}
	ids := mergedCriteriaIDs(ctx)
	if len(ids) == 0 {
		return statemachine.Outcome{}
	}
	rep, skip, err := a.storySpecReport()
	if skip != "" {
		fmt.Fprintf(a.deps.Out.Phase, "%s: skipped, %s.\n", action, skip)
		return statemachine.Outcome{}
	}
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", action, err)}
	}
	if bad := criteriaNotIn(rep, ids, allowed); len(bad) > 0 {
		return statemachine.Outcome{Err: fmt.Errorf("%s: the story's criteria must be %s, but %s", action, want, strings.Join(bad, "; "))}
	}
	fmt.Fprintf(a.deps.Out.Phase, "The story's criteria are %s (%s).\n", want, strings.Join(ids, ", "))
	return statemachine.Outcome{}
}

// mergedCriteriaIDs returns the merged criteria IDs from the context, trimmed,
// de-duplicated and in their original order.
func mergedCriteriaIDs(ctx *statemachine.Context) []string {
	var ids []string
	for id := range strings.SplitSeq(ctx.GetString(CtxKeyMergedCriteria), ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// criteriaNotIn describes each criterion whose state in rep is not one of
// allowed. A criterion the report does not know is Planned.
func criteriaNotIn(rep spec.Report, ids []string, allowed []spec.State) []string {
	states := map[string]spec.State{}
	for _, uc := range rep.AllUseCases() {
		for _, c := range uc.Criteria {
			states[c.ID] = c.State
		}
	}
	var bad []string
	for _, id := range ids {
		state, ok := states[id]
		if !ok {
			state = spec.StatePlanned
		}
		if slices.Contains(allowed, state) {
			continue
		}
		msg := fmt.Sprintf("%s is %s", id, state)
		if state == spec.StatePlanned {
			msg += " (no passing or failing test found)"
		}
		bad = append(bad, msg)
	}
	return bad
}

// storySpecReport builds the spec report from spec.yaml, the use cases and
// the JUnit results it points at, the same inputs as `gh optivem spec check`.
// spec.yaml is optional: when it is absent or has no results:, the check cannot
// run and skip carries the reason for the caller's notice. An unreadable or
// malformed spec.yaml, or a results glob that matches nothing, is an error.
func (a actions) storySpecReport() (rep spec.Report, skip string, err error) {
	root := a.deps.RepoPath
	if root == "" {
		root = "."
	}
	cfgFile := filepath.Join(root, specConfigFile)
	cfg, err := spec.LoadConfig(cfgFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return rep, cfgFile + " not found (the spec gate is not configured)", nil
		}
		return rep, "", err
	}
	if len(cfg.Results) == 0 {
		return rep, cfgFile + " has no results: (the spec gate is not configured)", nil
	}
	ucs, _, err := a.loadUseCases()
	if err != nil {
		return rep, "", err
	}
	files, err := spec.ExpandResultGlobs(root, cfg.Results, cfg.Exclude)
	if err != nil {
		return rep, "", err
	}
	if len(files) == 0 {
		return rep, "", fmt.Errorf("no JUnit XML files matched results %v (excluding %v) under %s; the acceptance run writes them", []string(cfg.Results), []string(cfg.Exclude), root)
	}
	tests, err := spec.ReadJUnitFiles(files)
	if err != nil {
		return rep, "", err
	}
	return spec.BuildReport(ucs, tests, cfg, spec.Options{Mode: spec.ModeLenient, Now: time.Now()}), "", nil
}

package actions

import (
	"fmt"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// One use case per call of characterize (optivem/gh-optivem#306):
// pick-next-use-case picks, by a rule in code (no agent, no prompt), the use
// case this call works on, and stamps its State (stampUseCase) for the spec
// and tests steps. The first call after the diagram's PR is merged is the
// pilot.
//
// The rule: the use cases of the confirmed priorities table by priority (1
// first; ties by the lower UC number), each after the uncovered use cases it
// depends on (the use case diagram's dependencies section, written by the
// spec agent, optivem/gh-optivem#307); the first one not covered is picked.
// Covered: at least one acceptance test on the base branch is tagged with
// one of its UC-NNN.M criteria, or its tests PR (the review unit
// CharacterizeTestsUnitPrefix+id) is merged; a merged PR not yet on the
// branch is brought in first (statemachine.ReviewProbe.Merged), and counts
// only when the use case's tagged tests are then on the branch
// (optivem/gh-optivem#339).
//
// A merged tests PR whose tests are no longer on the branch (reverted, or an
// old run's PR) leaves the use case uncovered, and characterize redoes it
// with no manual git work (optivem/gh-optivem#352): the review branch is
// fixed per unit id, so the use case is picked with a fresh redo suffix
// (CtxKeyUseCaseRedo, "redo-2", "redo-3", ...: the first one whose tests PR
// is not merged), which the driver appends to the use case's unit ids
// (resumeUnitKeyState). Its units then have new ids, so the stale merged PR
// and the reverted layer commits' trailers no longer prove them done; the
// spec unit finds the spec still on the branch and goes on to the tests
// (check-use-case-specced), and the tests unit opens a fresh tests PR on the
// new branch.
//
// A call that starts on a use case's review branch (a run that halted or
// crashed mid-way left it checked out, with that use case's tagged tests
// already committed on it) resumes that use case: the tests on a review
// branch are not on the base branch yet, so they never count as covered.
//
// State keys: writes use-case-left (false when every use case is covered:
// the call says so and goes on to the final safety gate and the stop, exit
// 0) and, with one picked, use-case-id and the rest of its stamped State.

// pickReview is the review probe the pick asks about a use case's tests PR.
func (a actions) pickReview() statemachine.ReviewProbe {
	if a.deps.Review != nil {
		return a.deps.Review
	}
	return a.reviewStep()
}

func (a actions) pickNextUseCase(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("pick-next-use-case: %w", err)}
	}
	// The diagram's gap round names only the diagram unit
	// (optivem/gh-optivem#383, cover_legacy_gap.go): the use case units'
	// ids never carry it.
	ctx.Unset(CtxKeyCoverageGapRound)
	order, covered, err := a.useCasePickOrder()
	if err != nil {
		return fail(err)
	}
	ticket := ctx.GetString("ticket-id")
	ctx.Set(CtxKeyUseCaseRedo, "")
	if id, redo, ok, err := a.reviewBranchUseCase(ticket, order); err != nil {
		return fail(err)
	} else if ok {
		if err := a.stampUseCase(ctx, id); err != nil {
			return fail(err)
		}
		ctx.Set(CtxKeyUseCaseRedo, redo)
		ctx.Set(CtxKeyUseCaseLeft, true)
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: its review branch is checked out; resuming it.\n", id)
		return statemachine.Outcome{}
	}
	// A covered use case's open ticket is Done and closed
	// (optivem/gh-optivem#312), also when its tests reached the base branch
	// without this pick seeing the merge.
	open, err := a.useCaseTickets().OpenUseCaseTickets()
	if err != nil {
		return fail(err)
	}
	for _, id := range order {
		if covered[id] {
			if open, err = a.markUseCaseDone(open, id); err != nil {
				return fail(fmt.Errorf("use case %s: %w", id, err))
			}
		}
	}
	// A use case whose ticket is labelled `human` waits for a person and
	// is skipped (optivem/gh-optivem#289) until the label is removed.
	var waiting []string
	for _, id := range order {
		if covered[id] {
			continue
		}
		if t, ok := findUseCaseTicket(open, id); ok && t.HasLabel(statemachine.HumanLabel) {
			waiting = append(waiting, id)
			fmt.Fprintf(a.deps.Out.Phase, "Use case %s waits for a person (its ticket %s is labelled %s); skipping it.\n", id, t.URL, statemachine.HumanLabel)
			continue
		}
		r, err := a.pickReview().UnitReview(ticket, CharacterizeTestsUnitPrefix+id)
		if err != nil {
			return fail(fmt.Errorf("use case %s: %w", id, err))
		}
		if r.Status == statemachine.ReviewMerged {
			if err := a.pickReview().Merged(ticket, r); err != nil {
				return fail(fmt.Errorf("use case %s: %w", id, err))
			}
			// The PR is found by its head branch alone: it counts only
			// while its tests are on the base branch (optivem/gh-optivem#339),
			// not when they were reverted or it is an old run's PR.
			names, err := a.useCaseTestNames(a.deps.Config, []string{id})
			if err != nil {
				return fail(fmt.Errorf("use case %s: %w", id, err))
			}
			if len(names) == 0 {
				redo, err := a.freshRedo(ticket, id)
				if err != nil {
					return fail(fmt.Errorf("use case %s: %w", id, err))
				}
				if err := a.stampUseCase(ctx, id); err != nil {
					return fail(err)
				}
				ctx.Set(CtxKeyUseCaseRedo, redo)
				ctx.Set(CtxKeyUseCaseLeft, true)
				fmt.Fprintf(a.deps.Out.Phase, "Use case %s: its tests PR %s is merged, but none of its tests are on the base branch (reverted, or an old run's PR); it is not covered. Characterizing it again (%s) on a new review branch.\n", id, r.URL, redo)
				return statemachine.Outcome{}
			}
			fmt.Fprintf(a.deps.Out.Phase, "Use case %s is covered: its tests PR %s is merged.\n", id, r.URL)
			if open, err = a.markUseCaseDone(open, id); err != nil {
				return fail(fmt.Errorf("use case %s: %w", id, err))
			}
			continue
		}
		if err := a.stampUseCase(ctx, id); err != nil {
			return fail(err)
		}
		ctx.Set(CtxKeyUseCaseLeft, true)
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: the highest-priority use case with no tests yet.\n", id)
		return statemachine.Outcome{}
	}
	ctx.Set(CtxKeyUseCaseLeft, false)
	if len(waiting) > 0 {
		fmt.Fprintf(a.deps.Out.Phase, "No use case left to characterize: %s wait for a person (label %s), every other one has tests.\n", strings.Join(waiting, ", "), statemachine.HumanLabel)
		return statemachine.Outcome{}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Every use case is covered (%d with tests); nothing to characterize.\n", len(order))
	return statemachine.Outcome{}
}

// CtxKeyUseCaseRedo is the picked use case's redo suffix ("redo-2", ...;
// empty on its first pass), appended to its unit ids by the driver
// (optivem/gh-optivem#352).
const CtxKeyUseCaseRedo = "use-case-redo"

// maxUseCaseRedos bounds the search for a fresh redo suffix.
const maxUseCaseRedos = 50

// UseCaseUnit is the unit id of a use case's review unit (prefix is
// CharacterizeSpecUnitPrefix or CharacterizeTestsUnitPrefix) for its redo
// suffix: the driver's unit id ("<prefix><id>@<redo>").
func UseCaseUnit(prefix, id, redo string) string {
	if redo == "" {
		return prefix + id
	}
	return prefix + id + "@" + redo
}

// freshRedo returns the first redo suffix whose tests PR is not merged: an
// open one is the redo in flight (its unit waits on it), none is a fresh
// branch. A merged one is a redo whose tests went the same way.
func (a actions) freshRedo(ticket, id string) (string, error) {
	for n := 2; n < 2+maxUseCaseRedos; n++ {
		redo := fmt.Sprintf("redo-%d", n)
		r, err := a.pickReview().UnitReview(ticket, UseCaseUnit(CharacterizeTestsUnitPrefix, id, redo))
		if err != nil {
			return "", err
		}
		if r.Status != statemachine.ReviewMerged {
			return redo, nil
		}
	}
	return "", fmt.Errorf("its tests were merged and are gone from the base branch %d times over; a person checks why", maxUseCaseRedos+1)
}

// reviewBranchUseCase reports the use case (and its redo suffix) whose spec
// or tests review branch is checked out.
func (a actions) reviewBranchUseCase(ticket string, ids []string) (string, string, bool, error) {
	current, err := a.reviewStep().Repo.CurrentBranch()
	if err != nil {
		return "", "", false, err
	}
	if !strings.HasPrefix(current, prstep.BranchPrefix) {
		return "", "", false, nil
	}
	for _, id := range ids {
		for _, prefix := range []string{CharacterizeTestsUnitPrefix, CharacterizeSpecUnitPrefix} {
			branch := prstep.BranchName(ticket, prefix+id)
			if current == branch {
				return id, "", true, nil
			}
			// A redo's branch: BranchName turns the unit's "@" into "--".
			if redo, ok := strings.CutPrefix(current, branch+"--"); ok && strings.HasPrefix(redo, "redo-") && current == prstep.BranchName(ticket, UseCaseUnit(prefix, id, redo)) {
				return id, redo, true, nil
			}
		}
	}
	return "", "", false, nil
}

// useCasePickOrder returns every use case in pick order (see
// pickNextUseCase) with the covered ones.
func (a actions) useCasePickOrder() ([]string, map[string]bool, error) {
	deps, covered, err := a.useCaseDependencies()
	if err != nil {
		return nil, nil, err
	}
	_, dir, err := a.loadUseCases()
	if err != nil {
		return nil, nil, err
	}
	ps, err := loadUseCasePriorities(dir)
	if err != nil {
		return nil, nil, err
	}
	slices.SortStableFunc(ps, func(x, y UseCasePriority) int {
		if x.Priority != y.Priority {
			return x.Priority - y.Priority
		}
		return spec.CompareUseCaseIDs(x.ID, y.ID)
	})
	rank := map[string]int{}
	for i, p := range ps {
		rank[p.ID] = i
	}
	prereq := deps.Prerequisites()
	var order []string
	placed := map[string]bool{}
	var place func(id string)
	place = func(id string) {
		if placed[id] {
			return
		}
		placed[id] = true
		var pre []string
		for d := range prereq[id] {
			if !covered[d] {
				pre = append(pre, d)
			}
		}
		slices.SortFunc(pre, func(x, y string) int {
			rx, okx := rank[x]
			ry, oky := rank[y]
			if okx && oky && rx != ry {
				return rx - ry
			}
			return spec.CompareUseCaseIDs(x, y)
		})
		for _, d := range pre {
			place(d)
		}
		order = append(order, id)
	}
	for _, p := range ps {
		if _, ok := deps.Titles[p.ID]; !ok {
			return nil, nil, fmt.Errorf("use case %s is not in the use case diagram %s", p.ID, spec.UseCaseDiagramFile)
		}
		place(p.ID)
	}
	return order, covered, nil
}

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
// (optivem/gh-optivem#339): a merged PR whose tests were reverted, or an old
// run's PR, leaves the use case uncovered and skipped, for a person.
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
	order, covered, err := a.useCasePickOrder()
	if err != nil {
		return fail(err)
	}
	ticket := ctx.GetString("ticket-id")
	if id, ok, err := a.reviewBranchUseCase(ticket, order); err != nil {
		return fail(err)
	} else if ok {
		if err := a.stampUseCase(ctx, id); err != nil {
			return fail(err)
		}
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
	var stale []string
	for _, id := range order {
		if covered[id] {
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
				stale = append(stale, id)
				fmt.Fprintf(a.deps.Out.Phase, "Use case %s: its tests PR %s is merged, but none of its tests are on the base branch (reverted, or an old run's PR); it is not covered and its ticket stays open. A person decides: restore its tests to cover it. Skipping it.\n", id, r.URL)
				continue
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
	if len(stale) > 0 {
		return fail(fmt.Errorf("no use case left to characterize, but %s %s not covered: %s tests PR is merged and none of its tests are on the base branch (reverted, or an old run's PR). A person restores the tests to the base branch", strings.Join(stale, ", "), pluralIsAre(len(stale)), pluralItsTheir(len(stale))))
	}
	ctx.Set(CtxKeyUseCaseLeft, false)
	fmt.Fprintf(a.deps.Out.Phase, "Every use case is covered (%d with tests); nothing to characterize.\n", len(order))
	return statemachine.Outcome{}
}

// reviewBranchUseCase reports the use case whose spec or tests review branch
// is checked out.
func (a actions) reviewBranchUseCase(ticket string, ids []string) (string, bool, error) {
	current, err := a.reviewStep().Repo.CurrentBranch()
	if err != nil {
		return "", false, err
	}
	if !strings.HasPrefix(current, prstep.BranchPrefix) {
		return "", false, nil
	}
	for _, id := range ids {
		for _, prefix := range []string{CharacterizeTestsUnitPrefix, CharacterizeSpecUnitPrefix} {
			if current == prstep.BranchName(ticket, prefix+id) {
				return id, true, nil
			}
		}
	}
	return "", false, nil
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

func pluralIsAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func pluralItsTheir(n int) string {
	if n == 1 {
		return "its"
	}
	return "their"
}

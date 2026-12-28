package actions

import (
	"errors"
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// One use case per call of characterize (optivem/gh-optivem#306):
// pick-next-use-case picks, by a rule in code (no agent, no prompt), the use
// case this call works on, and stamps its State (stampUseCase) for the test
// steps.
//
// The rule: the use cases of the approved use case diagram by priority (1
// first; ties, and the use cases without a priority after them, by the lower UC
// number), each after the uncovered use cases it depends on
// (use_case_priorities.go); the first one that is not covered and whose final
// narrative is approved is picked. The ones before it that are not approved are
// named with the command to run first (use_case_approved.go), and so is one whose
// review branch has tests from another narrative (use_case_branch.go); with no
// approved one left the call fails with that list (optivem/gh-optivem#690). The
// pick runs before the system starts.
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
// tests unit opens a fresh tests PR on the new branch.
//
// A call that starts on a use case's review branch (a run that halted or
// crashed mid-way left it checked out, with that use case's tagged tests
// already committed on it) resumes that use case: the tests on a review
// branch are not on the base branch yet, so they never count as covered. Its
// narrative has to be the approved one still, else the call fails.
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
	if err := a.requireApprovedDiagram(); err != nil {
		return fail(err)
	}
	order, list, covered, err := a.useCasePickOrder()
	if err != nil {
		return fail(err)
	}
	ticket := ctx.GetString("ticket-id")
	ctx.Set(CtxKeyUseCaseRedo, "")
	if id, redo, ok, err := a.reviewBranchUseCase(ticket, order); err != nil {
		return fail(err)
	} else if ok {
		if why, err := a.checkedOutBranchOutdated(id); err != nil {
			return fail(err)
		} else if why != "" {
			return fail(errors.New(why))
		}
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
	refused := a.newRefusedUseCases(list)
	refuse := func(id string) (bool, error) {
		no, err := refused.refuse(id)
		if no {
			fmt.Fprintln(a.deps.Out.Phase, refused.why[len(refused.why)-1])
		}
		return no, err
	}
	outdated := func(id, redo string, pr statemachine.ReviewStatus) (bool, error) {
		why, err := a.outdatedBranch(id, prstep.BranchName(ticket, UseCaseUnit(id, redo)), pr == statemachine.ReviewOpen)
		if err != nil || why == "" {
			return false, err
		}
		refused.refuseWhy(id, why)
		fmt.Fprintln(a.deps.Out.Phase, why)
		return true, nil
	}
	for _, id := range order {
		if covered[id] {
			continue
		}
		if t, ok := findUseCaseTicket(open, id); ok && t.HasLabel(statemachine.HumanLabel) {
			waiting = append(waiting, id)
			fmt.Fprintf(a.deps.Out.Phase, "Use case %s waits for a person (its ticket %s is labelled %s); skipping it.\n", id, t.URL, statemachine.HumanLabel)
			continue
		}
		if no, err := refuse(id); err != nil {
			return fail(err)
		} else if no {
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
				// The merge can have changed the narrative.
				if no, err := refuse(id); err != nil {
					return fail(err)
				} else if no {
					continue
				}
				redo, status, err := a.freshRedo(ticket, id)
				if err != nil {
					return fail(fmt.Errorf("use case %s: %w", id, err))
				}
				if no, err := outdated(id, redo, status); err != nil {
					return fail(err)
				} else if no {
					continue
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
		if no, err := outdated(id, "", r.Status); err != nil {
			return fail(err)
		} else if no {
			continue
		}
		if err := a.stampUseCase(ctx, id); err != nil {
			return fail(err)
		}
		ctx.Set(CtxKeyUseCaseLeft, true)
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: the first approved use case by priority with no tests yet.\n", id)
		return statemachine.Outcome{}
	}
	if len(refused.ids) > 0 {
		return fail(refused.err())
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

// UseCaseUnit is the unit id of a use case's tests for its redo suffix: the
// driver's unit id ("<prefix><id>@<redo>").
func UseCaseUnit(id, redo string) string {
	if redo == "" {
		return CharacterizeTestsUnitPrefix + id
	}
	return CharacterizeTestsUnitPrefix + id + "@" + redo
}

// freshRedo returns the first redo suffix whose tests PR is not merged: an
// open one is the redo in flight (its unit waits on it), none is a fresh
// branch. A merged one is a redo whose tests went the same way.
func (a actions) freshRedo(ticket, id string) (string, statemachine.ReviewStatus, error) {
	for n := 2; n < 2+maxUseCaseRedos; n++ {
		redo := fmt.Sprintf("redo-%d", n)
		r, err := a.pickReview().UnitReview(ticket, UseCaseUnit(id, redo))
		if err != nil {
			return "", 0, err
		}
		if r.Status != statemachine.ReviewMerged {
			return redo, r.Status, nil
		}
	}
	return "", 0, fmt.Errorf("its tests were merged and are gone from the base branch %d times over; a person checks why", maxUseCaseRedos+1)
}

// reviewBranchUseCase reports the use case (and its redo suffix) whose
// review branch is checked out.
func (a actions) reviewBranchUseCase(ticket string, ids []string) (string, string, bool, error) {
	current, err := a.reviewStep().Repo.CurrentBranch()
	if err != nil {
		return "", "", false, err
	}
	if !strings.HasPrefix(current, prstep.BranchPrefix) {
		return "", "", false, nil
	}
	for _, id := range ids {
		branch := prstep.BranchName(ticket, UseCaseUnit(id, ""))
		if current == branch {
			return id, "", true, nil
		}
		// A redo's branch: BranchName turns the unit's "@" into "--".
		if redo, ok := strings.CutPrefix(current, branch+"--"); ok && strings.HasPrefix(redo, "redo-") && current == prstep.BranchName(ticket, UseCaseUnit(id, redo)) {
			return id, redo, true, nil
		}
	}
	return "", "", false, nil
}

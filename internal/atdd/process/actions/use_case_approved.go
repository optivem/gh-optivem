package actions

import (
	"fmt"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Characterize starts from the use cases the user approved in kickoff and
// use-case (optivem/gh-optivem#690): the use case diagram and, per use case, its
// final narrative with the acceptance criteria. What counts as approved is
// kickoff's own check. A use case without an approved final narrative is
// refused, and so is one that depends on a refused one; the message names the
// command to run first.

// ActionCheckUseCasesApproved runs before the system is started, so a call with
// nothing to work on costs nothing.
const ActionCheckUseCasesApproved = "check-use-cases-approved"

// kickoffLayout is where kickoff keeps its files in this project.
func (a actions) kickoffLayout() (kickoff.Layout, error) {
	if a.deps.Config == nil {
		return kickoff.Layout{}, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	root := a.deps.RepoPath
	if root == "" {
		root = "."
	}
	return kickoff.Layout{Root: root, UseCases: a.deps.Config.UseCasesPath()}, nil
}

// requireApprovedDiagram refuses a project without an approved use case diagram.
func (a actions) requireApprovedDiagram() error {
	l, err := a.kickoffLayout()
	if err != nil {
		return err
	}
	prog, err := kickoff.LoadProgress(l)
	if err != nil {
		return err
	}
	st, err := kickoff.Detect(l, prog)
	if err != nil {
		return err
	}
	d := st.Status(kickoff.PhaseDiagram)
	if d.Done {
		return nil
	}
	// One that was approved before is approved again by a plain kickoff, which
	// keeps the answer to what it started from.
	command, why := "gh optivem kickoff --existing-system", ""
	if _, before := prog.Approvals[string(kickoff.PhaseDiagram)]; before {
		command = "gh optivem kickoff"
	}
	if d.Detail != "" {
		why = " (" + d.Detail + ")"
	}
	return fmt.Errorf("characterize starts from the use cases you approved, and the use case diagram %s is not approved yet%s; run `%s` first", l.DiagramFile(), why, command)
}

// refusedUseCases collects the use cases a call can't take, in pick order.
type refusedUseCases struct {
	a      actions
	prereq map[string]map[string]bool
	ids    []string
	why    []string // one sentence each, with the command to run first
}

func (a actions) newRefusedUseCases(l useCaseList) *refusedUseCases {
	return &refusedUseCases{a: a, prereq: l.deps.Prerequisites()}
}

// refuse reports whether the use case can't be taken, and notes why. The use
// cases it depends on come before it.
func (r *refusedUseCases) refuse(id string) (bool, error) {
	why, err := r.a.notApproved(id)
	if err != nil {
		return false, err
	}
	if why == "" {
		for _, d := range r.ids {
			if r.prereq[id][d] {
				why = fmt.Sprintf("%s is refused: it depends on %s, which comes first.", id, d)
				break
			}
		}
	}
	if why == "" {
		return false, nil
	}
	r.ids, r.why = append(r.ids, id), append(r.why, why)
	return true, nil
}

// err is the refusal of a call that has no use case left to take.
func (r *refusedUseCases) err() error {
	return fmt.Errorf("no use case to characterize:\n  - %s", strings.Join(r.why, "\n  - "))
}

// notApproved says why the use case is refused, "" when its final narrative is
// approved and has acceptance criteria to write tests from.
func (a actions) notApproved(id string) (string, error) {
	l, err := a.kickoffLayout()
	if err != nil {
		return "", err
	}
	steps, err := kickoff.UseCaseSteps(l, id)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(steps, func(s kickoff.UseCaseStep) bool { return s.Phase == kickoff.FinalStep(id) })
	if at < 0 {
		return "", fmt.Errorf("use case %s has no step for its final narrative: this is a bug", id)
	}
	final := steps[at]
	if !final.Done {
		why := "is not approved yet"
		switch {
		case final.File == "":
			why = "is not written yet"
		case final.Detail != "":
			why = "is not approved (" + final.Detail + ")"
		}
		return fmt.Sprintf("%s is refused: its final narrative %s; run `gh optivem use-case %s` first.", id, why, id), nil
	}
	file, body, err := a.useCaseFile(id)
	if err != nil {
		return "", err
	}
	if file == "" {
		return "", fmt.Errorf("the final narrative %s of %s is approved, but its front matter has no `id: %s`", final.File, id, id)
	}
	if len(spec.Parse(file, body).Criteria) == 0 {
		return fmt.Sprintf("%s is refused: its final narrative has no acceptance criterion %s.M to write a test from; run `gh optivem use-case narrative %s --feedback \"add the acceptance criteria\"` first.", id, id, id), nil
	}
	return "", nil
}

// checkUseCasesApproved is the check-use-cases-approved service task. It fails
// when the diagram is not approved, or when there are uncovered use cases and
// all of them are refused. A call on a use case's review branch resumes it: its
// criteria can be deleted there already, which changes the approved narrative.
func (a actions) checkUseCasesApproved(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckUseCasesApproved, err)}
	}
	if err := a.requireApprovedDiagram(); err != nil {
		return fail(err)
	}
	order, list, covered, err := a.useCasePickOrder()
	if err != nil {
		return fail(err)
	}
	if _, _, resumes, err := a.reviewBranchUseCase(ctx.GetString("ticket-id"), order); err != nil {
		return fail(err)
	} else if resumes {
		return statemachine.Outcome{}
	}
	refused := a.newRefusedUseCases(list)
	for _, id := range order {
		if covered[id] {
			continue
		}
		if no, err := refused.refuse(id); err != nil {
			return fail(err)
		} else if !no {
			return statemachine.Outcome{}
		}
	}
	if len(refused.ids) > 0 {
		return fail(refused.err())
	}
	return statemachine.Outcome{}
}

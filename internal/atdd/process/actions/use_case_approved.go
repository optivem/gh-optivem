package actions

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Characterize starts from the use cases the user approved in kickoff and
// use-case (optivem/gh-optivem#690): the use case diagram and, per use case, its
// final narrative with the acceptance criteria. What counts as approved is
// kickoff's own check. A use case without an approved final narrative is
// refused, and so is one that depends on a refused one; the message names the
// command to run first.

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
	r.refuseWhy(id, why)
	return true, nil
}

// err is the refusal of a call that has no use case left to take.
func (r *refusedUseCases) err() error {
	return fmt.Errorf("no use case to characterize:\n  - %s", strings.Join(r.why, "\n  - "))
}

// refuseWhy notes a reason found after refuse.
func (r *refusedUseCases) refuseWhy(id, why string) {
	r.ids, r.why = append(r.ids, id), append(r.why, why)
}

// finalNarrative is the use case's step for its final narrative, and the
// narrative's text (LF line endings), "" when there is none.
func (a actions) finalNarrative(id string) (kickoff.UseCaseStep, string, error) {
	l, err := a.kickoffLayout()
	if err != nil {
		return kickoff.UseCaseStep{}, "", err
	}
	final, err := finalStep(l, id)
	if err != nil || final.File == "" {
		return final, "", err
	}
	data, err := os.ReadFile(l.Abs(final.File))
	return final, lf(string(data)), err
}

func finalStep(l kickoff.Layout, id string) (kickoff.UseCaseStep, error) {
	steps, err := kickoff.UseCaseSteps(l, id)
	if err != nil {
		return kickoff.UseCaseStep{}, err
	}
	at := slices.IndexFunc(steps, func(s kickoff.UseCaseStep) bool { return s.Phase == kickoff.FinalStep(id) })
	if at < 0 {
		return kickoff.UseCaseStep{}, fmt.Errorf("use case %s has no step for its final narrative: this is a bug", id)
	}
	return steps[at], nil
}

func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// notApproved says why the use case can't start from the narrative in the working
// tree, "" when it can: it is approved, committed, and has what the tests are
// written from.
func (a actions) notApproved(id string) (string, error) {
	final, text, err := a.finalNarrative(id)
	if err != nil {
		return "", err
	}
	if !final.Done {
		why := unapproved(id, final)
		branch, err := a.outdatedBranchHere(id, final.File, text)
		if err != nil {
			return "", err
		}
		if branch != "" {
			why += " Its review branch " + branch + " has tests from an earlier version of the narrative."
		}
		return why, nil
	}
	if why, err := unusable(id, final.File, text); why != "" || err != nil {
		return why, err
	}
	// A review branch starts from the commit, so the narrative has to be in it.
	committed, _, err := a.textAt("HEAD", final.File)
	if err != nil {
		return "", err
	}
	if committed != text {
		return fmt.Sprintf("%s is refused: its approved narrative is not committed yet; commit %s first.", id, final.File), nil
	}
	return "", nil
}

func unapproved(id string, final kickoff.UseCaseStep) string {
	why := "is not approved yet"
	switch {
	case final.File == "":
		why = "is not written yet"
	case final.Detail != "":
		why = "is not approved (" + final.Detail + ")"
	}
	return fmt.Sprintf("%s is refused: its final narrative %s; run `gh optivem use-case %s` first.", id, why, id)
}

// unusable says what an approved narrative lacks for its tests, "" for nothing.
func unusable(id, file, text string) (string, error) {
	uc := spec.Parse(file, text)
	if uc.ID != id {
		return "", fmt.Errorf("the final narrative %s of %s is approved, but its front matter has no `id: %s`", file, id, id)
	}
	refused := func(why, feedback string) string {
		return fmt.Sprintf("%s is refused: %s; run `gh optivem use-case narrative %s --feedback \"%s\"` first.", id, why, id, feedback)
	}
	if len(uc.Criteria) == 0 {
		return refused("its final narrative has no acceptance criterion "+id+".M to write a test from", "add the acceptance criteria"), nil
	}
	if _, err := contractCriteria(text); err != nil {
		return refused("its final narrative can't be read ("+oneLine(err)+")", "correct the section "+intake.SectionExternalSystemContractCriteria), nil
	}
	if _, err := ParseSuspiciousBehaviour(text); err != nil {
		return refused("the section Suspicious behaviour of its final narrative can't be read ("+oneLine(err)+")", "correct the section Suspicious behaviour"), nil
	}
	return "", nil
}

func oneLine(err error) string { return strings.Join(strings.Fields(err.Error()), " ") }

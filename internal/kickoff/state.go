package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// PhaseStatus is the derived state of one phase.
type PhaseStatus struct {
	Phase Phase
	// Generated is true once the phase's output exists on disk (approval
	// phases only; for the description, once it is written).
	Generated bool
	// Done is true when the phase is complete: derived from the files, or for
	// approval phases, approved with a matching fingerprint.
	Done bool
	// Detail explains a not-done state, e.g. an approval invalidated by an edit.
	Detail string
	// LeftOut is true for a full prototype the user did not choose, or not yet;
	// it is Done when they left it out.
	LeftOut bool
}

// State is the derived progress of the whole flow.
type State struct {
	Statuses []PhaseStatus
	// Next is the first phase that is not Done; empty when the flow is finished.
	Next Phase
}

// Status returns the status of ph.
func (s State) Status(ph Phase) PhaseStatus {
	for _, st := range s.Statuses {
		if st.Phase == ph {
			return st
		}
	}
	return PhaseStatus{Phase: ph}
}

// Detect derives the state of the flow. Everything is read from the files
// except approvals, which come from the progress file; an approval whose
// fingerprint no longer matches (the content was edited) is treated as absent
// together with every later approval.
func Detect(l Layout, prog *Progress) (State, error) {
	var st State
	add := func(p PhaseStatus) {
		st.Statuses = append(st.Statuses, p)
		if !p.Done && st.Next == "" {
			st.Next = p.Phase
		}
	}

	descDone, descDetail, err := descriptionStatus(l)
	if err != nil {
		return State{}, err
	}
	earlierApproved := descDone && !prog.DescriptionReopened
	if descDone && !earlierApproved {
		descDetail = "opened again; it needs approval"
	}
	add(PhaseStatus{Phase: PhaseDescription, Generated: descDone, Done: earlierApproved, Detail: descDetail})

	for _, ph := range approvalPhases {
		gen, err := generated(l, prog, ph)
		if err != nil {
			return State{}, err
		}
		ps := PhaseStatus{Phase: ph, Generated: gen}
		switch {
		case ph == PhasePrototype && prog.FullPrototype == nil:
			ps.LeftOut, ps.Detail = true, "optional; kickoff asks about it after the use case diagram"
		case ph == PhasePrototype && !*prog.FullPrototype:
			ps.LeftOut, ps.Done, ps.Detail = true, earlierApproved, "left out"
		case !gen:
		case !earlierApproved:
			ps.Detail = "an earlier phase is not approved"
		default:
			ps.Done, ps.Detail, err = approvedCurrent(l, prog, ph)
			if err != nil {
				return State{}, err
			}
		}
		earlierApproved = earlierApproved && ps.Done
		add(ps)
	}

	return st, nil
}

func approvedCurrent(l Layout, prog *Progress, ph Phase) (bool, string, error) {
	a, ok := prog.Approvals[string(ph)]
	if !ok {
		return false, "", nil
	}
	if ph == PhasePrototype {
		has, err := HasPrototype(l)
		if err != nil {
			return false, "", err
		}
		if !has {
			return false, fmt.Sprintf("%s is missing or empty since approval by %s at %s; run `gh optivem kickoff --redo prototype` to make the prototype again", PrototypeDir, a.By, a.At), nil
		}
	}
	fp, err := Fingerprint(l, ph)
	if err != nil {
		return false, "", err
	}
	if fp != a.Fingerprint {
		if ph == PhasePrototype {
			if only, err := prog.onlyMockupsChanged(l); err != nil || only {
				return only, "", err
			}
		}
		return false, fmt.Sprintf("changed since approval by %s at %s; re-approval needed", a.By, a.At), nil
	}
	return true, "", nil
}

// generated reports whether the output of an approval phase exists.
func generated(l Layout, prog *Progress, ph Phase) (bool, error) {
	if ph == PhasePrototype {
		// Stored, not derived from the files: docs/prototype also holds the
		// user's own mockups. An existing approval counts as generated.
		_, approved := prog.Approvals[string(PhasePrototype)]
		return prog.PrototypeGenerated || approved, nil
	}
	if ph == PhaseDiagram && prog.UseCasesToDraft {
		return false, nil
	}
	return fileExists(l.Abs(ReviewFiles(l, ph)[0]))
}

// narrativeFiles lists the user's use case narratives: every UC-NNN-<slug>.md
// file in the use cases folder except the shop sample's. The use case diagram,
// an index such as README.md and the greeting sample's folder do not count.
func narrativeFiles(l Layout) ([]string, error) {
	all, err := filepath.Glob(filepath.Join(l.Abs(l.UseCasesRel()), "*.md"))
	if err != nil {
		return nil, err
	}
	origin, err := sampleFileOrigin(l)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range all {
		switch {
		case origin == originSample && filepath.Clean(f) == filepath.Clean(l.Abs(l.sampleUseCaseFile())),
			filepath.Clean(f) == filepath.Clean(l.Abs(l.DiagramFile())),
			!narrativeNameRe.MatchString(filepath.Base(f)):
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// narrativeNameRe matches a narrative file name: UC-NNN-<slug>.md.
var narrativeNameRe = regexp.MustCompile(`^UC-\d+-.+\.md$`)

func descriptionStatus(l Layout) (bool, string, error) {
	text, there, err := readDescription(l)
	if err != nil || !there {
		return false, "", err
	}
	if err := ValidateDescription(text); err != nil {
		return false, fmt.Sprintf("%s is invalid: %v", ProductFile, err), nil
	}
	return true, "", nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Describe renders the state as one line per phase for the operator.
func (s State) Describe() string {
	var b strings.Builder
	for _, st := range s.Statuses {
		mark := "[ ]"
		switch {
		case st.LeftOut:
			mark = "[-]"
		case st.Done:
			mark = "[x]"
		case st.Generated:
			mark = "[~]"
		}
		fmt.Fprintf(&b, "%s %s", mark, st.Phase)
		if st.Detail != "" {
			fmt.Fprintf(&b, " (%s)", st.Detail)
		}
		b.WriteString("\n")
	}
	return b.String()
}

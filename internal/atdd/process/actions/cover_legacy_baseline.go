package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The coverage baseline of characterize (optivem/gh-optivem#382, part of
// optivem/gh-optivem#368): before anything else, characterize reads what is
// already covered into one coverage model and prints it: the use cases of the
// use case diagram with their priorities, their narratives (the use case files
// of the spec directory) and the acceptance tests tagged with their UC-NNN.M
// criteria.
//
// State keys: writes coverage-baseline-tests.

// ActionReadCoverageBaseline is the baseline reader's service task.
const ActionReadCoverageBaseline = "read-coverage-baseline"

// CtxKeyCoverageBaselineTests is each covered use case's tagged tests, one
// "UC-NNN: test,test" line per use case (CoverageModel.TestsLines), for
// check-baseline-tests (optivem/gh-optivem#385).
const CtxKeyCoverageBaselineTests = "coverage-baseline-tests"

// CoveredUseCase is one use case of the coverage model.
type CoveredUseCase struct {
	ID    string
	Title string
	// Priority is the diagram's priority (1 is the most important); 0 when
	// the diagram gives it none that can be used.
	Priority int
	// InDiagram: the use case diagram names it.
	InDiagram bool
	// SpecFile is the spec-dir-relative path of its narrative, "" when it has none.
	SpecFile string
	// Criteria are the UC-NNN.M ids its narrative still lists.
	Criteria []string
	// Tests are the acceptance tests tagged with one of its criteria.
	Tests []string
}

// Covered reports whether at least one acceptance test is tagged with one of
// the use case's criteria (the rule pick-next-use-case uses).
func (u CoveredUseCase) Covered() bool { return len(u.Tests) > 0 }

// CoverageModel is what characterize finds already covered.
type CoverageModel struct {
	// Notes say what of the diagram's priorities and dependencies does not count.
	Notes []string
	// UseCases are sorted by id.
	UseCases []CoveredUseCase
}

// UseCase returns the use case with the id, and whether the model has it.
func (m CoverageModel) UseCase(id string) (CoveredUseCase, bool) {
	for _, u := range m.UseCases {
		if u.ID == id {
			return u, true
		}
	}
	return CoveredUseCase{}, false
}

// TestsLines is each covered use case's tagged tests, one
// "UC-NNN: test,test" line per use case.
func (m CoverageModel) TestsLines() string {
	var lines []string
	for _, u := range m.UseCases {
		if u.Covered() {
			lines = append(lines, u.ID+": "+strings.Join(u.Tests, ","))
		}
	}
	return strings.Join(lines, "\n")
}

// ParseCoverageBaselineTests reads TestsLines back.
func ParseCoverageBaselineTests(s string) map[string][]string {
	out := map[string][]string{}
	for line := range strings.SplitSeq(s, "\n") {
		id, names, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		for n := range strings.SplitSeq(names, ",") {
			if n = strings.TrimSpace(n); n != "" {
				out[strings.TrimSpace(id)] = append(out[strings.TrimSpace(id)], n)
			}
		}
	}
	return out
}

// Render is the model as text: one line per use case, then a count.
func (m CoverageModel) Render() string {
	if len(m.UseCases) == 0 {
		return "Coverage baseline: no use case diagram, narrative or tagged test yet."
	}
	var b strings.Builder
	covered := 0
	for _, u := range m.UseCases {
		var parts []string
		if u.InDiagram {
			p := "in the diagram"
			if u.Priority > 0 {
				p += fmt.Sprintf(" (priority %d)", u.Priority)
			}
			parts = append(parts, p)
		} else {
			parts = append(parts, "not in the diagram")
		}
		if u.SpecFile != "" {
			parts = append(parts, "narrative "+u.SpecFile)
		} else {
			parts = append(parts, "no narrative")
		}
		if u.Covered() {
			covered++
			parts = append(parts, fmt.Sprintf("%d tagged test(s)", len(u.Tests)))
		} else {
			parts = append(parts, "no tagged test")
		}
		title := ""
		if u.Title != "" {
			title = " " + u.Title
		}
		fmt.Fprintf(&b, "- %s%s: %s\n", u.ID, title, strings.Join(parts, ", "))
	}
	fmt.Fprintf(&b, "Coverage baseline: %d use case(s), %d covered by tagged tests.", len(m.UseCases), covered)
	for _, n := range m.Notes {
		b.WriteString("\n" + n)
	}
	return b.String()
}

// readCoverageBaseline is the read-coverage-baseline service task.
func (a actions) readCoverageBaseline(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionReadCoverageBaseline, err)}
	}
	m, err := a.loadCoverageModel()
	if err != nil {
		return fail(err)
	}
	setOrUnset(ctx, CtxKeyCoverageBaselineTests, m.TestsLines())
	fmt.Fprintln(a.deps.Out.Phase, m.Render())
	return statemachine.Outcome{}
}

// loadCoverageModel reads the use case diagram, the narratives and the tagged
// acceptance tests into one coverage model. A missing diagram or spec
// directory is part of the baseline (nothing there yet), not an error.
func (a actions) loadCoverageModel() (CoverageModel, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return CoverageModel{}, fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	ucs, dir, err := a.loadUseCases()
	if err != nil {
		return CoverageModel{}, err
	}
	var m CoverageModel
	byID := map[string]*CoveredUseCase{}
	get := func(id string) *CoveredUseCase {
		if u, ok := byID[id]; ok {
			return u
		}
		u := &CoveredUseCase{ID: id}
		byID[id] = u
		return u
	}

	list, err := loadUseCaseList(dir)
	switch {
	case err == nil:
		m.Notes = list.notes
		for _, id := range list.deps.UseCases {
			u := get(id)
			u.InDiagram, u.Title, u.Priority = true, list.deps.Titles[id], list.priority[id]
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return CoverageModel{}, err
	}

	for _, uc := range ucs {
		if uc.ID == "" {
			continue
		}
		u := get(uc.ID)
		u.SpecFile = uc.File
		if u.Title == "" {
			u.Title = uc.Title
		}
		for _, c := range uc.Criteria {
			u.Criteria = append(u.Criteria, c.ID)
		}
	}

	for id, u := range byID {
		names, err := a.useCaseTestNames(cfg, []string{id})
		if err != nil {
			return CoverageModel{}, fmt.Errorf("use case %s: %w", id, err)
		}
		u.Tests = names
	}

	for _, u := range byID {
		m.UseCases = append(m.UseCases, *u)
	}
	slices.SortFunc(m.UseCases, func(x, y CoveredUseCase) int { return spec.CompareUseCaseIDs(x.ID, y.ID) })
	return m, nil
}

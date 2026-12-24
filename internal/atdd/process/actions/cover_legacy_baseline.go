package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The coverage baseline of characterize (optivem/gh-optivem#382, part of
// optivem/gh-optivem#368): before characterize proposes anything, it reads
// what is already covered into one coverage model: the use cases of the use
// case diagram (its priorities table, or the UC-NNN ids a hand-written
// diagram names), their specs (the use case files of the spec directory) and
// the acceptance tests tagged with their UC-NNN.M criteria. A rerun after
// test-last development, or a first adoption with manual coverage, then
// starts from what exists instead of a blank slate.
//
// On the first run an existing manual use case diagram outside
// ${use-cases-path} (kickoff.LegacyDiagramFile) is moved there with `git mv`
// first, as kickoff does (kickoff.MigrateLegacyDiagram), with a one-line
// notice.
//
// State keys: writes coverage-baseline (the model, one line per use case, for
// the steps that propose use cases) and coverage-baseline-use-cases (the ids
// it lists, comma-joined).

// ActionReadCoverageBaseline is the baseline reader's service task.
const ActionReadCoverageBaseline = "read-coverage-baseline"

const (
	// CtxKeyCoverageBaseline is the coverage model, rendered (CoverageModel.Render).
	CtxKeyCoverageBaseline = "coverage-baseline"
	// CtxKeyCoverageBaselineUseCases is the model's use case ids, comma-joined.
	CtxKeyCoverageBaselineUseCases = "coverage-baseline-use-cases"
	// CtxKeyCoverageBaselineTests is each covered use case's tagged tests,
	// one "UC-NNN: test,test" line per use case (CoverageModel.TestsLines),
	// for check-baseline-tests (optivem/gh-optivem#385).
	CtxKeyCoverageBaselineTests = "coverage-baseline-tests"
)

// CoveredUseCase is one use case of the coverage model.
type CoveredUseCase struct {
	ID    string
	Title string
	// Priority is the diagram's priority (1 is the most important); 0 when
	// the diagram has no priorities table that parses, or does not list it.
	Priority int
	// InDiagram: the use case diagram names it.
	InDiagram bool
	// SpecFile is the spec-dir-relative path of its spec, "" when it has none.
	SpecFile string
	// Criteria are the UC-NNN.M ids its spec still lists.
	Criteria []string
	// Tests are the acceptance tests tagged with one of its criteria.
	Tests []string
}

// Covered reports whether at least one acceptance test is tagged with one of
// the use case's criteria (the rule pick-next-use-case uses).
func (u CoveredUseCase) Covered() bool { return len(u.Tests) > 0 }

// CoverageModel is what characterize finds already covered.
type CoverageModel struct {
	// DiagramFile is the use case diagram's path ("" when there is none).
	DiagramFile string
	// DiagramNote says why the diagram's priorities were not read (a
	// hand-written diagram with no priorities table), "" when they were.
	DiagramNote string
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

// IDs returns the model's use case ids, sorted.
func (m CoverageModel) IDs() []string {
	ids := make([]string, 0, len(m.UseCases))
	for _, u := range m.UseCases {
		ids = append(ids, u.ID)
	}
	return ids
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
		return "Coverage baseline: no use case diagram, spec or tagged test yet (a blank slate)."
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
			parts = append(parts, "spec "+u.SpecFile)
		} else {
			parts = append(parts, "no spec")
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
	if m.DiagramNote != "" {
		fmt.Fprintf(&b, "\n%s", m.DiagramNote)
	}
	return b.String()
}

// readCoverageBaseline is the read-coverage-baseline service task.
func (a actions) readCoverageBaseline(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionReadCoverageBaseline, err)}
	}
	if err := a.migrateLegacyUseCaseDoc(); err != nil {
		return fail(err)
	}
	m, err := a.loadCoverageModel()
	if err != nil {
		return fail(err)
	}
	ctx.Set(CtxKeyCoverageBaseline, m.Render())
	ctx.Set(CtxKeyCoverageBaselineUseCases, strings.Join(m.IDs(), ","))
	setOrUnset(ctx, CtxKeyCoverageBaselineTests, m.TestsLines())
	fmt.Fprintln(a.deps.Out.Phase, m.Render())
	return statemachine.Outcome{}
}

// migrateLegacyUseCaseDoc moves a manual use case diagram left at
// kickoff.LegacyDiagramFile into ${use-cases-path} with `git mv` (os.Rename
// when untracked), as kickoff does; nothing when it is absent or the target
// exists.
func (a actions) migrateLegacyUseCaseDoc() error {
	root := a.deps.RepoPath
	if root == "" {
		root = "."
	}
	return kickoff.MigrateLegacyDiagram(kickoff.Layout{Root: root, UseCases: a.deps.Config.UseCasesPath()}, a.deps.Out.Phase)
}

// loadCoverageModel reads the use case diagram, the specs and the tagged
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

	file := filepath.Join(dir, spec.UseCaseDiagramFile)
	data, err := os.ReadFile(file)
	switch {
	case err == nil:
		m.DiagramFile = file
		ps, perr := ParseUseCasePriorities(string(data))
		if perr == nil {
			for _, p := range ps {
				u := get(p.ID)
				u.InDiagram, u.Title, u.Priority = true, p.Title, p.Priority
			}
			break
		}
		// A hand-written diagram: every UC-NNN id it names is in it, with no
		// priority.
		m.DiagramNote = fmt.Sprintf("The use case diagram %s has no priorities table that parses (%v); its use cases are read without priorities.", file, perr)
		for _, id := range spec.ParseUseCaseDiagram(string(data)).Mentioned {
			get(id).InDiagram = true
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

package actions

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/spec"
)

// The use cases characterize works through come from the approved use case
// diagram (spec.UseCaseDiagramFile), which kickoff makes and keeps
// (optivem/gh-optivem#690): the use cases of its areas, with the priorities and
// the dependencies of the use cases that had them before kickoff.
//
// A priority is a whole number from 1, the most important. A use case with
// another priority, or with none, comes after the ones that have one, by its
// number; the notes name it.

// useCaseList is what characterize reads from the use case diagram.
type useCaseList struct {
	// deps are the use cases of the diagram, with their titles and dependencies.
	deps spec.Dependencies
	// priority holds the use cases that have a usable one.
	priority map[string]int
	// notes say what of the priorities and dependencies does not count.
	notes []string
}

var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

// loadUseCaseList reads the use case diagram in dir. A missing file is an
// fs.ErrNotExist error.
func loadUseCaseList(dir string) (useCaseList, error) {
	file := filepath.Join(dir, spec.UseCaseDiagramFile)
	data, err := os.ReadFile(file)
	if err != nil {
		return useCaseList{}, err
	}
	l, err := parseUseCaseList(string(data))
	if err != nil {
		return useCaseList{}, fmt.Errorf("%s: %w", file, err)
	}
	return l, nil
}

func parseUseCaseList(content string) (useCaseList, error) {
	existing := spec.ParseExistingUseCases(content)
	l := useCaseList{
		deps:     spec.Dependencies{UseCases: spec.ParseUseCaseDiagram(content).UseCases(), Titles: map[string]string{}},
		priority: map[string]int{},
		notes:    existing.Notes,
	}
	slices.SortFunc(l.deps.UseCases, spec.CompareUseCaseIDs)
	var none []string
	for _, id := range l.deps.UseCases {
		u := existing.UseCases[id]
		l.deps.Titles[id] = u.Title
		for _, need := range u.Needs {
			if !slices.Contains(l.deps.UseCases, need) {
				return useCaseList{}, fmt.Errorf("%s depends on %s, which is not a use case of the diagram", id, need)
			}
			l.deps.Edges = append(l.deps.Edges, spec.DependencyEdge{From: need, To: id})
		}
		n := 0
		if wholeNumber.MatchString(u.Priority) {
			var err error
			if n, err = strconv.Atoi(u.Priority); err != nil {
				return useCaseList{}, fmt.Errorf("the priority of %s: %w", id, err)
			}
		}
		switch {
		case n > 0:
			l.priority[id] = n
			continue
		case u.Priority != "":
			l.notes = append(l.notes, fmt.Sprintf("The priority %q of %s is not a whole number from 1, so it does not count.", u.Priority, id))
		}
		none = append(none, id)
	}
	if c := l.deps.Cycle(); c != nil {
		return useCaseList{}, fmt.Errorf("use case dependency cycle: %s", strings.Join(c, " --> "))
	}
	switch {
	case len(none) == 0:
	case len(l.priority) == 0:
		l.notes = append(l.notes, "No use case has a priority, so they go by number.")
	default:
		l.notes = append(l.notes, fmt.Sprintf("Without a priority, so after the others: %s.", strings.Join(none, ", ")))
	}
	return l, nil
}

// useCasePickOrder returns every use case of the diagram in the order they are
// characterized, with the covered ones: by priority, ties and use cases without
// one by number, each after the uncovered use cases it depends on.
//
// A use case is covered when at least one acceptance test on the base branch is
// tagged with one of its UC-NNN.M criteria (its tests PR merged): re-derived
// from the files, so a resumed call decides the same. On a characterize review
// branch the pick resumes that branch's use case instead (use_case_pick.go), so
// tests committed there never count.
func (a actions) useCasePickOrder() (order []string, l useCaseList, covered map[string]bool, err error) {
	fail := func(err error) ([]string, useCaseList, map[string]bool, error) {
		return nil, useCaseList{}, nil, err
	}
	cfg := a.deps.Config
	if cfg == nil {
		return fail(fmt.Errorf("no gh-optivem config wired (driver bug)"))
	}
	_, dir, err := a.loadUseCases()
	if err != nil {
		return fail(err)
	}
	if l, err = loadUseCaseList(dir); err != nil {
		return fail(err)
	}
	covered = map[string]bool{}
	for _, id := range l.deps.UseCases {
		names, err := a.useCaseTestNames(cfg, []string{id})
		if err != nil {
			return fail(fmt.Errorf("use case %s: %w", id, err))
		}
		covered[id] = len(names) > 0
	}
	return l.order(covered), l, covered, nil
}

// order is every use case, by priority and after the uncovered ones it depends
// on.
func (l useCaseList) order(covered map[string]bool) []string {
	byPriority := func(x, y string) int {
		px, okx := l.priority[x]
		py, oky := l.priority[y]
		switch {
		case okx && !oky:
			return -1
		case oky && !okx:
			return 1
		case px != py:
			return px - py
		}
		return spec.CompareUseCaseIDs(x, y)
	}
	prereq := l.deps.Prerequisites()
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
		slices.SortFunc(pre, byPriority)
		for _, d := range pre {
			place(d)
		}
		order = append(order, id)
	}
	for _, id := range slices.SortedFunc(slices.Values(l.deps.UseCases), byPriority) {
		place(id)
	}
	return order
}

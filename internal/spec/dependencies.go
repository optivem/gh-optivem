package spec

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Dependencies are the use cases with the "B needs data A creates" edges between
// them.
type Dependencies struct {
	// UseCases are the ids, sorted by UC number.
	UseCases []string
	// Titles maps an id to its title.
	Titles map[string]string
	Edges  []DependencyEdge
}

// DependencyEdge says that To needs data From creates.
type DependencyEdge struct {
	From, To string
}

// The lines of a dependencies block that ParseExistingUseCases reads: a use case
// (`UC-001["Register Product"]`) and a dependency with its reason
// (`UC-001 -->|"orders need a product"| UC-002`).
var (
	depNode = regexp.MustCompile(`^(UC-\d+)\["?(.*?)"?\]\s*;?$`)
	depEdge = regexp.MustCompile(`^(UC-\d+)\s*-->\s*\|"?(.*?)"?\|\s*(UC-\d+)\s*;?$`)
)

// CompareUseCaseIDs orders UC-NNN ids by number (UC-9 before UC-10), then as
// strings.
func CompareUseCaseIDs(a, b string) int {
	na, ea := strconv.Atoi(strings.TrimPrefix(a, "UC-"))
	nb, eb := strconv.Atoi(strings.TrimPrefix(b, "UC-"))
	if ea == nil && eb == nil && na != nb {
		return na - nb
	}
	return strings.Compare(a, b)
}

// Prerequisites returns, per use case, the use cases it transitively depends
// on (its edges' From ids and theirs). A use case on a cycle includes itself.
func (d Dependencies) Prerequisites() map[string]map[string]bool {
	direct := map[string][]string{}
	for _, e := range d.Edges {
		direct[e.To] = append(direct[e.To], e.From)
	}
	out := map[string]map[string]bool{}
	for _, id := range d.UseCases {
		seen := map[string]bool{}
		stack := slices.Clone(direct[id])
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[x] {
				continue
			}
			seen[x] = true
			stack = append(stack, direct[x]...)
		}
		out[id] = seen
	}
	return out
}

// Cycle returns one dependency cycle as ids with the first repeated at the
// end (UC-001, UC-002, UC-001), or nil when the diagram has none.
func (d Dependencies) Cycle() []string {
	next := map[string][]string{}
	for _, e := range d.Edges {
		next[e.From] = append(next[e.From], e.To)
	}
	for k := range next {
		slices.SortFunc(next[k], CompareUseCaseIDs)
	}
	w := cycleWalk{next: next, state: map[string]int{}}
	for _, id := range d.UseCases {
		if w.state[id] == cycleUnvisited {
			if c := w.visit(id); c != nil {
				return c
			}
		}
	}
	return nil
}

const (
	cycleUnvisited = iota
	cycleOnStack
	cycleFinished
)

// cycleWalk is the depth-first search state of Cycle.
type cycleWalk struct {
	next  map[string][]string
	state map[string]int
	path  []string
}

// visit walks from id and returns the first cycle found, or nil.
func (w *cycleWalk) visit(id string) []string {
	w.state[id] = cycleOnStack
	w.path = append(w.path, id)
	for _, to := range w.next[id] {
		switch w.state[to] {
		case cycleOnStack:
			i := slices.Index(w.path, to)
			return append(slices.Clone(w.path[i:]), to)
		case cycleUnvisited:
			if c := w.visit(to); c != nil {
				return c
			}
		}
	}
	w.path = w.path[:len(w.path)-1]
	w.state[id] = cycleFinished
	return nil
}

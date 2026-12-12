package actions

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// Use case priorities of the characterize flow (optivem/gh-optivem#305): the
// use case diagram writer lists every use case with a proposed priority in the
// use case diagram (spec.UseCaseDiagramFile), and the product owner confirms
// them by merging the diagram's review PR. order-use-cases-by-priority then
// orders the use cases the loop works through by that priority.
//
// Priorities format (the legacy-use-case-diagram-writer prompt documents the
// same): a `## Use case priorities` heading followed by a Markdown table whose
// rows read
//
//	| UC-001 | Place Order | 1 | <why> |
//
// (use case id, title, priority, reason; 1 is the most important; the header
// and separator rows are skipped). Every use case appears once.

// OrderModePriority orders every not-done use case by its confirmed priority.
const OrderModePriority = "priority"

// useCasePrioritiesHeading starts the priorities section of the use case diagram.
const useCasePrioritiesHeading = "## Use case priorities"

var (
	priorityRow     = regexp.MustCompile(`^\s*\|\s*(UC-\d+)\s*\|([^|]*)\|\s*(\d+)\s*\|`)
	markdownHeading = regexp.MustCompile(`^#{1,6}\s`)
)

// UseCasePriority is one row of the priorities table.
type UseCasePriority struct {
	ID       string
	Title    string
	Priority int
}

// ParseUseCasePriorities reads the priorities table from the use case diagram's
// content. A missing section, an empty table or a use case listed twice is an
// error.
func ParseUseCasePriorities(content string) ([]UseCasePriority, error) {
	var out []UseCasePriority
	seen := map[string]bool{}
	in, found := false, false
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if strings.EqualFold(strings.TrimSpace(line), useCasePrioritiesHeading) {
			in, found = true, true
			continue
		}
		if !in {
			continue
		}
		if markdownHeading.MatchString(line) {
			break
		}
		m := priorityRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		p, err := strconv.Atoi(m[3])
		if err != nil {
			return nil, fmt.Errorf("use case %s: priority %q: %w", m[1], m[3], err)
		}
		if seen[m[1]] {
			return nil, fmt.Errorf("use case %s is listed twice under %q", m[1], useCasePrioritiesHeading)
		}
		seen[m[1]] = true
		out = append(out, UseCasePriority{ID: m[1], Title: strings.TrimSpace(m[2]), Priority: p})
	}
	if !found {
		return nil, fmt.Errorf("no %q section", useCasePrioritiesHeading)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the %q table lists no use case", useCasePrioritiesHeading)
	}
	return out, nil
}

// loadUseCasePriorities reads the priorities from the use case diagram in dir.
func loadUseCasePriorities(dir string) ([]UseCasePriority, error) {
	file := filepath.Join(dir, spec.UseCaseDiagramFile)
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("use case diagram %s not found; the use case diagram writer writes it", file)
		}
		return nil, err
	}
	ps, err := ParseUseCasePriorities(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return ps, nil
}

// dependenciesFromPriorities declares the use cases of the priorities table
// with no edges: the dependency graph when there is no dependency diagram
// (the diagram writer no longer writes one, optivem/gh-optivem#305).
func dependenciesFromPriorities(ps []UseCasePriority) spec.Dependencies {
	d := spec.Dependencies{Titles: map[string]string{}}
	for _, p := range ps {
		d.UseCases = append(d.UseCases, p.ID)
		d.Titles[p.ID] = p.Title
	}
	slices.SortFunc(d.UseCases, spec.CompareUseCaseIDs)
	return d
}

func (a actions) orderUseCasesByPriority(ctx *statemachine.Context) statemachine.Outcome {
	return a.orderUseCasesIn(ctx, OrderModePriority)
}

// priority orders every not-done use case by priority (ties by the lower UC
// number), each after the not-done use cases it depends on.
func (o orderCase) priority() statemachine.Outcome {
	_, dir, err := o.a.loadUseCases()
	if err != nil {
		return o.fail(err)
	}
	ps, err := loadUseCasePriorities(dir)
	if err != nil {
		return o.fail(err)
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
	var order []string
	placed := map[string]bool{}
	var place func(id string)
	place = func(id string) {
		if placed[id] || o.done[id] {
			return
		}
		placed[id] = true
		var pre []string
		for d := range o.prereq[id] {
			pre = append(pre, d)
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
		if err := o.declared(p.ID); err != nil {
			return o.fail(err)
		}
		place(p.ID)
	}
	o.ctx.Set(CtxKeyUseCaseOrder, strings.Join(order, ", "))
	fmt.Fprintf(o.a.deps.Out.Phase, "Use cases by priority: %d to do (%s).\n", len(order), strings.Join(order, ", "))
	return statemachine.Outcome{}
}

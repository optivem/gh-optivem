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

	"github.com/optivem/gh-optivem/internal/spec"
)

// Use case priorities of the characterize flow (optivem/gh-optivem#305): the
// use case diagram writer lists every use case with a proposed priority in the
// use case diagram (spec.UseCaseDiagramFile), and the product owner confirms
// them by merging the diagram's review PR. pick-next-use-case then picks the
// use case of each call by that priority (use_case_pick.go).
//
// Priorities format (the legacy-use-case-diagram-writer prompt documents the
// same): a `## Use case priorities` heading followed by a Markdown table whose
// rows read
//
//	| UC-001 | Place Order | 1 | <why> |
//
// (use case id, title, priority, reason; 1 is the most important; the header
// and separator rows are skipped). Every use case of the diagram (the `UC-NNN`
// ids in its first mermaid block) appears exactly once, and the table names no
// other; a row that starts with a use case id but does not parse (priority
// "P1", "high", "1.5", blank) is an error, never skipped: a dropped row would
// drop its use case from the baseline.

// useCasePrioritiesHeading starts the priorities section of the use case diagram.
const useCasePrioritiesHeading = "## Use case priorities"

var (
	priorityRow     = regexp.MustCompile(`^\s*\|\s*(UC-\d+)\s*\|([^|]*)\|\s*(\d+)\s*\|`)
	useCaseRowStart = regexp.MustCompile(`^\s*\|\s*UC-`)
	markdownHeading = regexp.MustCompile(`^#{1,6}\s`)
	mermaidOpen     = regexp.MustCompile("^\\s*```+\\s*mermaid\\s*$")
	mermaidClose    = regexp.MustCompile("^\\s*```+\\s*$")
	useCaseID       = regexp.MustCompile(`\bUC-\d+\b`)
)

// UseCasePriority is one row of the priorities table.
type UseCasePriority struct {
	ID       string
	Title    string
	Priority int
}

// ParseUseCasePriorities reads the priorities table from the use case diagram's
// content. A missing section, an empty table, a use case row that does not
// parse, a use case listed twice, a diagram use case missing from the table
// and a table row whose use case is not in the diagram are errors.
func ParseUseCasePriorities(content string) ([]UseCasePriority, error) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out, err := parsePriorityTable(lines)
	if err != nil {
		return nil, err
	}
	diagram, err := diagramUseCases(lines)
	if err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, p := range out {
		listed[p.ID] = true
		if !diagram[p.ID] {
			return nil, fmt.Errorf("use case %s is in the %q table but not in the use case diagram", p.ID, useCasePrioritiesHeading)
		}
	}
	var missing []string
	for id := range diagram {
		if !listed[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		slices.SortFunc(missing, spec.CompareUseCaseIDs)
		return nil, fmt.Errorf("use case(s) %s of the use case diagram have no row in the %q table", strings.Join(missing, ", "), useCasePrioritiesHeading)
	}
	return out, nil
}

// diagramUseCases returns the UC ids in the first mermaid block.
func diagramUseCases(lines []string) (map[string]bool, error) {
	ids := map[string]bool{}
	in, seen := false, false
	for _, line := range lines {
		switch {
		case !in && !seen && mermaidOpen.MatchString(line):
			in, seen = true, true
		case in && mermaidClose.MatchString(line):
			in = false
		case in:
			for _, id := range useCaseID.FindAllString(line, -1) {
				ids[id] = true
			}
		}
	}
	if !seen {
		return nil, fmt.Errorf("no use case diagram (mermaid block)")
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("the use case diagram (mermaid block) names no use case (UC-NNN)")
	}
	return ids, nil
}

// parsePriorityTable reads the rows of the priorities section.
func parsePriorityTable(lines []string) ([]UseCasePriority, error) {
	var out []UseCasePriority
	seen := map[string]bool{}
	in, found := false, false
	for _, line := range lines {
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
		if !useCaseRowStart.MatchString(line) {
			continue
		}
		m := priorityRow.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("the %q row %q does not parse: want | UC-NNN | <title> | <priority, a whole number from 1> | <why> |", useCasePrioritiesHeading, strings.TrimSpace(line))
		}
		p, err := strconv.Atoi(m[3])
		if err != nil || p < 1 {
			return nil, fmt.Errorf("the %q row %q: priority %q is not a whole number from 1", useCasePrioritiesHeading, strings.TrimSpace(line), m[3])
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

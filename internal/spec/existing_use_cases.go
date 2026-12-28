package spec

import (
	"regexp"
	"slices"
	"strings"
)

// ExistingUseCase is a use case that was there before kickoff: what has to stay
// as it is.
type ExistingUseCase struct {
	Title    string `yaml:"title"`
	Priority string `yaml:"priority,omitempty"`
	// Needs are the use cases it depends on, by number.
	Needs []string `yaml:"needs,omitempty"`
}

// drawnUseCase is the label of a use case in a diagram, such as
// UC-001(["UC-001 Place Order"]).
var drawnUseCase = regexp.MustCompile(`[\[("](UC-\d+)[ \t:]+([^"\[\]()|]+)`)

// ParseExistingUseCases reads the use cases of UseCaseDiagramFile, whoever wrote
// it: from its use case table, else from its diagrams, with their priorities and
// dependencies.
func ParseExistingUseCases(content string) map[string]ExistingUseCase {
	out := map[string]ExistingUseCase{}
	list, kept := splitKept(strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n"))
	add := func(id, title string) {
		if u := out[id]; u.Title == "" {
			u.Title = plainName(title)
			out[id] = u
		}
	}
	for _, line := range list {
		if !tableRow.MatchString(line) {
			continue
		}
		cells := tableCells(line)
		if id := useCaseRef.FindString(cells[0]); id != "" && strings.HasPrefix(cells[0], id) {
			title := strings.TrimLeft(strings.TrimPrefix(cells[0], id), ": ")
			if title == "" && len(cells) > 1 { // the number has a column of its own
				title = cells[1]
			}
			add(id, title)
		}
	}
	for _, line := range list {
		for _, m := range drawnUseCase.FindAllStringSubmatch(line, -1) {
			add(m[1], m[2])
		}
	}
	at := -1 // the column of the priority
	for _, line := range kept {
		if m := depEdge.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			if u, ok := out[m[3]]; ok && !slices.Contains(u.Needs, m[1]) {
				u.Needs = append(u.Needs, m[1])
				slices.SortFunc(u.Needs, CompareUseCaseIDs)
				out[m[3]] = u
			}
			continue
		}
		if !tableRow.MatchString(line) {
			continue
		}
		cells := tableCells(line)
		id := useCaseRef.FindString(cells[0])
		if id == "" {
			if i := slices.IndexFunc(cells, func(c string) bool { return strings.EqualFold(c, "Priority") }); i >= 0 {
				at = i
			}
			continue
		}
		if u, ok := out[id]; ok && at >= 0 && at < len(cells) {
			u.Priority = cells[at]
			out[id] = u
		}
	}
	return out
}

// Changed says what differs in now from the use case as it was, "" when all of it
// was kept. A priority it had not, and a dependency found since, are no change.
func (u ExistingUseCase) Changed(now ExistingUseCase) string {
	var what []string
	if usableTitle(u.Title) != usableTitle(now.Title) {
		what = append(what, "its title \""+u.Title+"\" is now \""+now.Title+"\"")
	}
	if u.Priority != "" && u.Priority != now.Priority {
		if now.Priority == "" {
			what = append(what, "its priority "+u.Priority+" is gone")
		} else {
			what = append(what, "its priority "+u.Priority+" is now "+now.Priority)
		}
	}
	for _, id := range u.Needs {
		if !slices.Contains(now.Needs, id) {
			what = append(what, "its dependency on "+id+" is gone")
		}
	}
	return strings.Join(what, ", ")
}

// usableTitle is the title without the characters the list can't have.
func usableTitle(title string) string {
	return plainName(strings.Map(func(r rune) rune {
		if strings.ContainsRune(unusableInText, r) {
			return -1
		}
		return r
	}, title))
}

// splitKept takes the sections with the priorities and the dependencies out of
// the lines of UseCaseDiagramFile.
func splitKept(lines []string) (rest, kept []string) {
	fence, own := false, false
	for _, line := range lines {
		if m := sectionHeading.FindStringSubmatch(line); m != nil && !fence {
			own = isKeptHeading("## " + m[1])
		}
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fence = !fence
		}
		if own {
			kept = append(kept, line)
		} else {
			rest = append(rest, line)
		}
	}
	return rest, kept
}

func isKeptHeading(heading string) bool {
	return strings.EqualFold(heading, UseCaseDependenciesHeading) || strings.EqualFold(heading, UseCasePrioritiesHeading)
}

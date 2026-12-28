package spec

import (
	"fmt"
	"slices"
	"strings"
)

// UseCaseList is UseCaseDiagramFile as kickoff keeps it: the list of use cases,
// a table, is the only thing an agent writes, and Render draws the diagram of
// each area from it. ParseUseCaseDiagram reads the drawn file, as every other
// command does.
type UseCaseList struct {
	Rows []UseCaseRow
	// Problems say why the list can't be used, one sentence each.
	Problems []string
	// Rest is everything in the file that is not in the list, without the title.
	Rest string
	// Kept are the sections with the priorities and the dependencies of the use
	// cases, and what a file from before kickoff held besides use cases, word for
	// word; "" when the file has none.
	Kept string
}

// UseCaseRow is one use case of the list.
type UseCaseRow struct {
	ID, Title, Area string
	Who             []string // the users who start it
	Systems         []string // the external systems it needs
}

// The columns of the list, in the order Render writes them.
var useCaseColumns = []string{"Use case", "Area", "Who", "External systems"}

// ParseUseCaseList reads the content of UseCaseDiagramFile. Every file has a
// result; Problems says what is wrong with it.
func ParseUseCaseList(content string) UseCaseList {
	var l UseCaseList
	problem := func(format string, args ...any) { l.Problems = append(l.Problems, fmt.Sprintf(format, args...)) }
	lines, named, other := splitKept(readLines(content))
	l.Kept = strings.TrimSpace(joinKept(named, other))
	start := slices.IndexFunc(lines, tableRow.MatchString)
	if start < 0 {
		problem("There is no table with the use cases.")
		return l
	}
	end := start
	for end < len(lines) && tableRow.MatchString(lines[end]) {
		end++
	}
	before := strings.TrimSpace(strings.Join(lines[:start], "\n"))
	if title, _, _ := strings.Cut(before, "\n"); strings.HasPrefix(title, "# ") {
		before = strings.TrimSpace(strings.TrimPrefix(before, title))
	}
	l.Rest = strings.TrimSpace(before + "\n\n" + strings.Join(lines[end:], "\n"))

	at := make([]int, len(useCaseColumns)) // where each column is, -1 when it is missing
	header := tableCells(lines[start])
	missing := false
	for i, name := range useCaseColumns {
		at[i] = slices.IndexFunc(header, func(c string) bool { return strings.EqualFold(c, name) })
		if at[i] < 0 {
			missing = true
			problem("The table has no column `%s`.", name)
		}
	}
	for i, name := range header {
		if !slices.Contains(at, i) {
			problem("The table has a column %q that is not part of the list.", name)
		}
	}
	if missing {
		return l
	}
	areas, seen := map[string]string{}, map[string]bool{}
	for _, line := range lines[start+1 : end] {
		cells := tableCells(line)
		if strings.Trim(strings.Join(cells, ""), ":- ") == "" {
			continue // the line under the header
		}
		if len(cells) != len(header) {
			problem("The row %q has %d columns, not %d.", strings.TrimSpace(line), len(cells), len(header))
			continue
		}
		r := UseCaseRow{Area: plainName(cells[at[1]]), Who: SplitNames(cells[at[2]]), Systems: SplitNames(cells[at[3]])}
		name := plainName(cells[at[0]])
		r.ID = useCaseRef.FindString(name)
		if r.ID == "" || !strings.HasPrefix(name, r.ID) {
			problem("The row %q does not start with the number of a use case, such as `UC-001 Place Order`.", name)
			continue
		}
		r.Title = strings.TrimLeft(strings.TrimPrefix(name, r.ID), ": ")
		if seen[r.ID] {
			problem("%s is in the table more than once.", r.ID)
		}
		seen[r.ID] = true
		for _, part := range []struct {
			missing bool
			what    string
		}{{r.Title == "", "title"}, {r.Area == "", "area"}, {len(r.Who) == 0, "user who starts it"}} {
			if part.missing {
				problem("%s has no %s.", r.ID, part.what)
			}
		}
		for _, text := range []string{r.Title, r.Area} {
			if strings.ContainsAny(text, unusableInText) {
				problem("%s: %q can't be used: it has one of the characters %s.", r.ID, text, unusableInText)
			}
		}
		if keptSectionOf(r.Area) != noSection {
			problem("%s: an area can't be called %q.", r.ID, r.Area)
		}
		for _, actor := range slices.Concat(r.Who, r.Systems) {
			if strings.ContainsAny(actor, unusableInName) {
				problem("%s: the name %q can't be used: it has one of the characters %s.", r.ID, actor, unusableInName)
			}
		}
		// One area, however its letter case is.
		if first, ok := areas[nameKey(r.Area)]; ok {
			r.Area = first
		}
		areas[nameKey(r.Area)] = r.Area
		l.Rows = append(l.Rows, r)
	}
	for _, line := range rowsOutside(slices.Concat(lines[:start], []string{""}, lines[end:]), l.Areas()) {
		problem("%q is outside the table: move it to the table, with no empty line in between, or delete it.", line)
	}
	if len(l.Rows) == 0 && len(l.Problems) == 0 {
		problem("There is no use case in the table.")
	}
	return l
}

// rowsOutside are the lines that would be lost when the diagrams are drawn: table
// rows, and lines that name a use case. The drawn blocks and the headings of the
// areas have none.
func rowsOutside(lines, areas []string) []string {
	var out []string
	drawn := false
	for _, line := range lines {
		text := strings.TrimSpace(line)
		switch m := sectionHeading.FindStringSubmatch(line); {
		case drawn:
			drawn = !fenceEnd.MatchString(line)
		case strings.HasPrefix(text, "```mermaid"):
			drawn = true
		case m != nil && slices.Contains(areas, m[1]):
		case strings.HasPrefix(text, "|") && strings.Trim(text, "|:- ") != "", useCaseRef.MatchString(text):
			out = append(out, text)
		}
	}
	return out
}

// unusableInText are the characters a title or an area can't have: they end it
// in a diagram.
const unusableInText = "\"`<>|"

// Areas are the areas of the list, in the order of their first use case.
func (l UseCaseList) Areas() []string {
	var out []string
	for _, r := range l.Rows {
		if !slices.Contains(out, r.Area) {
			out = append(out, r.Area)
		}
	}
	return out
}

// Render is the whole file: the list, the diagram of each area drawn from it,
// and what is Kept. c gives the actors their names and says which are external systems.
func (l UseCaseList) Render(c SystemContext) string {
	var b strings.Builder
	b.WriteString("# Use cases\n\n| " + strings.Join(useCaseColumns, " | ") + " |\n" + strings.Repeat("|---", len(useCaseColumns)) + "|\n")
	list := func(names []string) string {
		if len(names) == 0 {
			return "None"
		}
		return strings.Join(names, ", ")
	}
	for _, r := range l.Rows {
		fmt.Fprintf(&b, "| %s %s | %s | %s | %s |\n", r.ID, r.Title, r.Area, list(r.Who), list(r.Systems))
	}
	b.WriteString("\n" + l.Diagrams(c) + "\n")
	if l.Kept != "" {
		b.WriteString("\n" + l.Kept + "\n")
	}
	return b.String()
}

// drawnFrom starts the line above the diagrams.
const drawnFrom = "The diagrams are drawn by `gh optivem kickoff`"

// Diagrams is what the file has below the list.
func (l UseCaseList) Diagrams(c SystemContext) string {
	var b strings.Builder
	b.WriteString(drawnFrom + " from this list and `" + SystemContextFile + "`: change the list, not the diagrams.")
	for _, area := range l.Areas() {
		b.WriteString("\n\n## " + area + "\n\n" + l.diagram(c, area))
	}
	return b.String()
}

// diagram draws one area: its use cases in the middle, who starts them before
// them, and the external systems they need after them. An actor that does both
// is there once.
func (l UseCaseList) diagram(c SystemContext, area string) string {
	var nodes, starts, needs []string
	ids := map[string]string{}
	actor := func(name string, external bool) string {
		key := nameKey(name)
		if ids[key] != "" {
			return ids[key]
		}
		ids[key] = fmt.Sprintf("actor%d", len(ids)+1)
		listed, external := c.actor(name, external)
		shape := "  %s([\"%s\"])"
		if external {
			shape = "  %s[\"%s\"]"
		}
		nodes = append(nodes, fmt.Sprintf(shape, ids[key], listed))
		return ids[key]
	}
	var useCases []string
	for _, r := range l.Rows {
		if r.Area != area {
			continue
		}
		useCases = append(useCases, fmt.Sprintf("    %s([\"%s %s\"])", r.ID, r.ID, r.Title))
		for _, name := range r.Who {
			starts = append(starts, "  "+actor(name, false)+" --> "+r.ID)
		}
		for _, name := range r.Systems {
			needs = append(needs, "  "+r.ID+" --> "+actor(name, true))
		}
	}
	out := slices.Concat([]string{"```mermaid", "flowchart LR"}, nodes, []string{"  subgraph area [\"" + area + "\"]"}, useCases, []string{"  end"}, starts, needs, []string{"```"})
	return strings.Join(out, "\n")
}

// actor is the name of an actor as the lists have it, and whether it is an
// external system. A name that is not in the lists stays as it is.
func (c SystemContext) actor(name string, external bool) (string, bool) {
	for _, e := range c.Users {
		if SameName(e.Name, name) {
			return e.Name, false
		}
	}
	for _, e := range c.ExternalSystems {
		if SameName(e.Name, name) {
			return e.Name, true
		}
	}
	return name, external
}

package spec

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The headings of UseCaseDiagramFile that are never an area of the product.
const (
	UseCaseDependenciesHeading = "## Use case dependencies"
	UseCasePrioritiesHeading   = "## Use case priorities"
)

// UseCaseDiagram is UseCaseDiagramFile as every command reads it, also the one
// kickoff draws from its UseCaseList. The file holds the use case table
// (`| UC-001 Place Order | Customer | Cart |`), then one `## <Area>` heading with a mermaid use case diagram per area of the
// product, and at characterize the external systems, the dependencies and the
// priorities (optivem/gh-optivem#644). Kickoff keeps the external systems in
// SystemContextFile.
type UseCaseDiagram struct {
	// Sections are the parts of the file in order: what is before the first
	// `## ` heading (no Name), then one per heading. Their Text together is the
	// whole file.
	Sections []UseCaseDiagramSection
	// Mentioned are all use cases the file names, wherever that is.
	Mentioned []string
	// HasDiagram says that there is a mermaid block besides the dependencies.
	HasDiagram bool
}

// UseCaseDiagramSection is one part of the file.
type UseCaseDiagramSection struct {
	Name string
	Text string
	// Listed are the use cases of the use case table, when it is in this section.
	Listed []string
	// Drawn are the use cases in the section's diagram.
	Drawn []string
}

// IsArea reports whether the section is an area of the product.
func (s UseCaseDiagramSection) IsArea() bool { return s.Name != "" && len(s.Drawn) > 0 }

var (
	useCaseRef     = regexp.MustCompile(`\bUC-\d+\b`)
	sectionHeading = regexp.MustCompile(`^##\s+(.*?)\s*#*\s*$`)
	fenceStart     = regexp.MustCompile("^\\s*(`{3,})\\s*(\\w*)")
	fenceEnd       = regexp.MustCompile("^\\s*`{3,}\\s*$")
	tableRow       = regexp.MustCompile(`^\s*\|([^|]*)\|`)
)

// ParseUseCaseDiagram reads the content of UseCaseDiagramFile. Every file has
// a result; Problems says what is wrong with it.
func ParseUseCaseDiagram(content string) UseCaseDiagram {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	other := false // after otherMarker
	d := UseCaseDiagram{Mentioned: sortedUseCases(useCaseRef.FindAllString(content, -1))}
	var cur UseCaseDiagramSection
	var text []string
	flush := func() {
		if other && cur.Name == "" && strings.TrimSpace(strings.Join(text, "\n")) != "" {
			cur.Name = "From before kickoff"
		}
		cur.Text = strings.Join(text, "\n")
		cur.Listed, cur.Drawn = sortedUseCases(cur.Listed), sortedUseCases(cur.Drawn)
		if cur.Name != "" || strings.TrimSpace(cur.Text) != "" {
			d.Sections = append(d.Sections, cur)
		}
	}
	fence := "" // the language of the open block, "text" when it names none
	inTable, tableSeen, own := false, false, false
	for _, line := range strings.Split(content, "\n") {
		if m := sectionHeading.FindStringSubmatch(line); m != nil && fence == "" {
			flush()
			cur, text = UseCaseDiagramSection{Name: m[1]}, nil
			heading := "## " + m[1]
			own = strings.EqualFold(heading, UseCaseDependenciesHeading) || strings.EqualFold(heading, UseCasePrioritiesHeading) || other
		}
		if fence == "" && strings.TrimSpace(line) == otherMarker {
			flush()
			cur, text, own, other = UseCaseDiagramSection{}, nil, true, true
			continue
		}
		text = append(text, line)
		row := tableRow.FindStringSubmatch(line)
		if fence != "" || row == nil {
			tableSeen = tableSeen || inTable
			inTable = false
		}
		switch {
		case fence != "" && fenceEnd.MatchString(line):
			fence = ""
		case fence == "mermaid":
			if !own && !strings.HasPrefix(strings.TrimSpace(line), "%%") {
				cur.Drawn = append(cur.Drawn, useCaseRef.FindAllString(line, -1)...)
			}
		case fence != "":
		case fenceStart.MatchString(line):
			fence = strings.ToLower(fenceStart.FindStringSubmatch(line)[2])
			if fence == "" {
				fence = "text"
			}
			d.HasDiagram = d.HasDiagram || fence == "mermaid" && !own
		case row != nil && !own && !tableSeen: // the first table is the use case table
			inTable = true
			if id := useCaseRef.FindString(row[1]); id != "" {
				cur.Listed = append(cur.Listed, id)
			}
		}
	}
	flush()
	return d
}

// tableCells are the cells of a table row, with a \| in them as |.
func tableCells(line string) []string {
	line = strings.ReplaceAll(strings.TrimSpace(line), `\|`, "\x00")
	cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|"), "|")
	for i, c := range cells {
		cells[i] = strings.TrimSpace(strings.ReplaceAll(c, "\x00", "|"))
	}
	return cells
}

// UseCases are the use cases of all diagrams, by number.
func (d UseCaseDiagram) UseCases() []string {
	var ids []string
	for _, s := range d.Sections {
		ids = append(ids, s.Drawn...)
	}
	return sortedUseCases(ids)
}

// Problems names the use cases that are in no area, or in more than one.
func (d UseCaseDiagram) Problems() []string {
	areas := map[string][]string{}
	var ids []string
	for _, s := range d.Sections {
		ids = append(ids, s.Listed...)
		ids = append(ids, s.Drawn...)
		if s.IsArea() {
			for _, id := range s.Drawn {
				areas[id] = append(areas[id], s.Name)
			}
		}
	}
	var out []string
	for _, id := range sortedUseCases(ids) {
		switch in := areas[id]; len(in) {
		case 0:
			out = append(out, fmt.Sprintf("%s is in no area: no diagram under a `## <Area>` heading has it", id))
		case 1:
		default:
			out = append(out, fmt.Sprintf("%s is in more than one area: %s", id, strings.Join(in, ", ")))
		}
	}
	return out
}

func sortedUseCases(ids []string) []string {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, CompareUseCaseIDs)
	return slices.Compact(ids)
}

package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/spec"
)

// diagramPages is a file with lists and diagrams in parts, as the page shows it:
// the system context, or the use case diagram with the lists of the users and external systems it refers to.
type diagramPages struct {
	Pages []diagramPage `json:"pages,omitempty"`
	// Existing are the use cases from before kickoff, by number.
	Existing []string `json:"existing,omitempty"`
}

// diagramPage is one section of the file.
type diagramPage struct {
	Name string `json:"name,omitempty"` // its heading; none is what the file starts with
	Text string `json:"text"`
	// UseCases are those of an area; a page without them is a list.
	UseCases []string `json:"useCases,omitempty"`
}

func diagramPagesOf(content string, c spec.SystemContext) diagramPages {
	var out diagramPages
	for i, s := range spec.ParseUseCaseDiagram(content).Sections {
		p := diagramPage{Name: s.Name, Text: s.Text}
		if s.IsArea() {
			p.UseCases = s.Drawn
		}
		if out.Pages = append(out.Pages, p); i == 0 { // the list of use cases
			rows := spec.ParseUseCaseList(content).Rows
			out.Pages = append(out.Pages, actorPage("Users (primary actors)", "User", "What they do", c.Users, rows),
				actorPage("External systems (secondary actors)", "External system", "What it is for", c.ExternalSystems, rows))
		}
	}
	return out
}

// actorPage lists the users or the external systems of the system context, each
// with the use cases that name it.
func actorPage(name, kind, what string, actors []spec.SystemContextEntry, rows []spec.UseCaseRow) diagramPage {
	if len(actors) == 0 {
		return diagramPage{Name: name, Text: "None."}
	}
	text := fmt.Sprintf("| %s | %s | Use cases |\n|---|---|---|\n", kind, what)
	for _, a := range actors {
		var in []string
		for _, r := range rows {
			if slices.ContainsFunc(slices.Concat(r.Who, r.Systems), func(n string) bool { return spec.SameName(n, a.Name) }) {
				in = append(in, r.ID+" "+r.Title)
			}
		}
		if len(in) == 0 {
			in = []string{"None"}
		}
		text += fmt.Sprintf("| %s | %s | %s |\n", a.Name, strings.ReplaceAll(a.What, "|", `\|`), strings.Join(in, ", "))
	}
	return diagramPage{Name: name, Text: text}
}

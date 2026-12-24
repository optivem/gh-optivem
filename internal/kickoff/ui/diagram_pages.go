package ui

import "github.com/optivem/gh-optivem/internal/spec"

// diagramPages is the use case diagram file as the page shows it, one part at a
// time.
type diagramPages struct {
	Pages []diagramPage `json:"pages,omitempty"`
	// Problems name the use cases in no area, or in more than one.
	Problems []string `json:"problems,omitempty"`
}

// diagramPage is one section of the file.
type diagramPage struct {
	Name string `json:"name,omitempty"` // its heading; none is what the file starts with
	Text string `json:"text"`
	// UseCases are those of an area; a page without them is a list.
	UseCases []string `json:"useCases,omitempty"`
}

func diagramPagesOf(content string) diagramPages {
	d := spec.ParseUseCaseDiagram(content)
	out := diagramPages{Problems: d.Problems()}
	for _, s := range d.Sections {
		p := diagramPage{Name: s.Name, Text: s.Text}
		if s.IsArea() {
			p.UseCases = s.Drawn
		}
		out.Pages = append(out.Pages, p)
	}
	return out
}

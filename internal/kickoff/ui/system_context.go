package ui

import (
	"github.com/optivem/gh-optivem/internal/kickoff"
	"github.com/optivem/gh-optivem/internal/spec"
)

// contextView is the part of a view about the system context: at its own step
// what is wrong in its lists, and at a later one the names that are not in them.
type contextView struct {
	Context *kickoff.ContextCheck `json:"context,omitempty"`
}

func checkedContext(l kickoff.Layout, ph kickoff.Phase) (contextView, error) {
	check, err := kickoff.CheckContext(l, ph)
	return contextView{check}, err
}

// systemContextPages is the system context as the page shows it, all below each
// other: the diagram, which gives the overview, and then the lists it is drawn
// from. Lists that can't be used are shown as they are in the file.
func systemContextPages(c spec.SystemContext, content string) diagramPages {
	if len(c.Problems) > 0 {
		return diagramPages{Pages: []diagramPage{{Name: "System context", Text: content}}}
	}
	sections := c.Sections()
	last := len(sections) - 1 // the diagram
	var out diagramPages
	for _, s := range append(sections[last:], sections[:last]...) {
		out.Pages = append(out.Pages, diagramPage{Name: s.Name, Text: s.Text})
	}
	return out
}

// drawnStep reports whether the step is a file whose parts a message can be
// about, such as a list item or a use case in a diagram.
func drawnStep(ph kickoff.Phase) bool {
	return ph == kickoff.PhaseContext || ph == kickoff.PhaseDiagram || kickoff.UseCaseOf(ph) != "" && !kickoff.ShowsPrototype(ph)
}

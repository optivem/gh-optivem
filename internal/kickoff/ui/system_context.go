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

// systemContextPages is the system context as the page shows it: the lists with
// the diagram of them. Lists that can't be used are shown as they are in the
// file.
func systemContextPages(content string) diagramPages {
	if c := spec.ParseSystemContext(content); len(c.Problems) == 0 {
		content = c.Render()
	}
	return diagramPages{Pages: []diagramPage{{Name: "System context", Text: content}}}
}

// drawnStep reports whether the step is a file with lists and diagrams, whose
// parts a message can be about.
func drawnStep(ph kickoff.Phase) bool {
	return ph == kickoff.PhaseContext || ph == kickoff.PhaseDiagram
}

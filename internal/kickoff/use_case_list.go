package kickoff

import (
	"errors"
	"io/fs"
	"os"

	"github.com/optivem/gh-optivem/internal/spec"
)

// The list of use cases is the only thing the agent of the use case diagram
// writes. Kickoff draws the diagram of each area from it and from the system
// context, in the same file.

// readUseCases reads the list of use cases. A missing file is an fs.ErrNotExist
// error.
func readUseCases(l Layout) (spec.UseCaseList, string, error) {
	data, err := os.ReadFile(l.Abs(l.DiagramFile()))
	return spec.ParseUseCaseList(string(data)), string(data), err
}

// drawUseCases writes the diagrams of the areas again from the list. replaced
// says that the file had others. A list that can't be used is left as it is: the
// approval is refused until it is right.
func drawUseCases(l Layout) (replaced bool, err error) {
	list, text, err := readUseCases(l)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil // the agent wrote none; that is reported where it is read
	}
	if err != nil {
		return false, err
	}
	if len(list.Problems) > 0 {
		return false, nil
	}
	c, err := ReadSystemContext(l)
	if err != nil {
		return false, err
	}
	if err := writeDrawn(l, l.DiagramFile(), text, list.Render(c)); err != nil {
		return false, err
	}
	return list.Rest != "" && list.Rest != list.Diagrams(c), nil
}

// useCaseNames are the users and external systems the list names.
func useCaseNames(list spec.UseCaseList) []ContextName {
	var out []ContextName
	for _, r := range list.Rows {
		where := []string{r.ID + " " + r.Title}
		for _, name := range r.Who {
			out = append(out, ContextName{kindUser, name, where})
		}
		for _, name := range r.Systems {
			out = append(out, ContextName{kindSystem, name, where})
		}
	}
	return out
}

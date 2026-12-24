package kickoff

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/optivem/gh-optivem/internal/spec"
)

// sayAreaProblems names, before the approval of the diagram, the use cases that
// are in no area of it, or in more than one.
func sayAreaProblems(o Options) error {
	data, err := os.ReadFile(o.Layout.Abs(o.Layout.DiagramFile()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the agent wrote none; there are no areas to check
	}
	if err != nil {
		return err
	}
	if problems := spec.ParseUseCaseDiagram(string(data)).Problems(); len(problems) > 0 {
		fmt.Fprintf(o.Stdout, "Every use case has to be in one area of the diagram. Ask for a change of these:\n  - %s\n", strings.Join(problems, "\n  - "))
	}
	return nil
}

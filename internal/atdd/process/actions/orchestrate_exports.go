package actions

import (
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The checks of the story workflow that the autonomous session
// (internal/atdd/orchestrate, optivem/gh-optivem#469) runs too, outside the
// workflow engine: the same rules, one implementation.

// ReadAgentOutputs reads the outputs an agent wrote with `gh optivem output
// write` to path (GH_OPTIVEM_OUTPUT_FILE), typed by declared. A missing file
// is no output.
func ReadAgentOutputs(path string, declared []statemachine.OutputSpec) (map[string]any, error) {
	return readOutputsJSONL(path, declared)
}

// ClassifyTestRun tells how a test run ended from its exit error and its
// output: passed (err nil), red (tests ran and failed for a test-level
// reason), or a broken test environment, named by broken (the runner never
// started, a browser could not launch, the system is unreachable).
func ClassifyTestRun(output string, err error) (passed, red bool, broken string) {
	class, label := classifyShellErr(output, err, false)
	switch class {
	case classOK:
		return true, false, ""
	case classInfra:
		return false, false, label
	}
	if l, ok := matchCrash(output); ok {
		return false, false, l
	}
	return false, true, ""
}

// StoryCriteriaFailing checks, from the acceptance run's results that
// spec.yaml names, that each of the criteria ids has a test that fails, and
// fails for the right reason (the behaviour is missing, not a stub, a crash or
// a compile error). skip is set when the spec gate is not configured in
// repoPath; problems name each criterion that does not hold.
func StoryCriteriaFailing(repoPath string, ids []string) (skip string, problems []string, err error) {
	a := actions{deps: Deps{RepoPath: repoPath}}
	rep, files, skip, err := a.storySpecReport()
	if skip != "" || err != nil {
		return skip, nil, err
	}
	bad, good := criteriaNotIn(rep, ids, []spec.State{spec.StateInProgress, spec.StateFailing})
	if len(bad) > 0 {
		problems = append(problems, fmt.Sprintf("each criterion must have a failing test, but %s", strings.Join(bad, "; ")))
	}
	if len(good) > 0 {
		wrong, err := criteriaWrongRed(files, good)
		if err != nil {
			return "", nil, err
		}
		if len(wrong) > 0 {
			problems = append(problems, "each criterion must fail because the behaviour is missing, but "+strings.Join(wrong, "; "))
		}
	}
	return "", problems, nil
}

package kickoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// The steps of one use case that the user approves, for the review page. A step
// is a Phase that names its use case, such as UC-003/narrative, so what is said
// about one use case is never shown at another.

const narrativeStep = "narrative"

// NarrativeStep is the step in which the narrative of the use case is approved.
func NarrativeStep(id string) Phase { return Phase(id + "/" + narrativeStep) }

// UseCaseOf is the use case that ph is a step of, "" for a step of kickoff and
// for a name that is no step.
func UseCaseOf(ph Phase) string {
	id, step, _ := strings.Cut(string(ph), "/")
	if step != narrativeStep || !useCaseIDRe.MatchString(id) {
		return ""
	}
	return id
}

// UseCaseStep is one step of a use case.
type UseCaseStep struct {
	Phase Phase
	Title string
	Agent string // the agent that writes File
	File  string // repo-relative; "" when it is not written yet
	// Approval is the last approval, nil without one. Done says that it still
	// holds; Detail says why not.
	Approval *Approval
	Done     bool
	Detail   string
}

// UseCaseSteps returns the steps of the use case in their order, as they are now.
func UseCaseSteps(l Layout, id string) ([]UseCaseStep, error) {
	prog, err := LoadProgress(l)
	if err != nil {
		return nil, err
	}
	narrative := UseCaseStep{Phase: NarrativeStep(id), Title: "Narrative", Agent: AgentUseCaseWriter}
	if narrative.File, err = useCaseFile(l, id); err != nil {
		return nil, err
	}
	if narrative.File != "" {
		if narrative.Approval, narrative.Done, err = prog.useCaseApproval(l, id, narrative.File); err != nil {
			return nil, err
		}
		switch {
		case narrative.Done:
		case narrative.Approval != nil:
			narrative.Detail = "changed since its approval"
		case slices.Contains(prog.OldPrototype, id):
			narrative.Detail = "written from an earlier prototype"
		}
	}
	return []UseCaseStep{narrative}, nil
}

// UseCaseStepUsable reports whether the file of the step is there and in its
// format. An agent that was stopped can leave half of it.
func UseCaseStepUsable(l Layout, ph Phase) (bool, error) {
	id := UseCaseOf(ph)
	file, err := useCaseFile(l, id)
	if err != nil || file == "" {
		return false, err
	}
	_, err = parseUseCase(l, id, file)
	if pathErr := (*fs.PathError)(nil); errors.As(err, &pathErr) {
		return false, err
	}
	return err == nil, nil
}

// UseCaseLeftToCommit is LeftToCommit after the steps of one use case.
func UseCaseLeftToCommit(o Options, id string) ([]string, error) {
	if o.Commits == nil {
		return nil, nil
	}
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return nil, err
	}
	files, err := useCaseFiles(o, prog, id)
	return fileLines(o.Layout, files), err
}

// UseCaseRun is one run of the steps of a use case.
type UseCaseRun struct {
	ID      string
	Command string // continues after a stop
	Stories bool   // the command writes the stories after the steps
	// Review runs the steps with o and reports whether all of them are approved.
	Review func(ctx context.Context, o Options) (bool, error)
}

// reviewUseCase runs the steps of the use case, on the review page when there is
// one. run has no Review yet, and o has its defaults.
func reviewUseCase(ctx context.Context, o Options, run UseCaseRun) (bool, error) {
	run.Review = func(ctx context.Context, o Options) (bool, error) {
		return runUseCaseSteps(ctx, o, run.ID, run.Command)
	}
	if o.UseCasePage == nil {
		return run.Review(ctx, o)
	}
	return o.UseCasePage(ctx, o, run)
}

// runUseCaseSteps runs the steps, and again each one the user goes back to once
// all are approved.
func runUseCaseSteps(ctx context.Context, o Options, id, cmd string) (bool, error) {
	o.at(NarrativeStep(id))
	closeDoneVersions(ctx, o)
	approved, err := runNarrative(ctx, o, id, cmd, false)
	for err == nil && approved && o.Finished != nil {
		o.at("")
		var reply Reply
		if reply, err = o.Finished(ctx); err != nil {
			return false, err
		}
		if reply.Answer != AnswerReopen {
			return true, nil
		}
		o.at(reply.Phase)
		o.Feedback, o.Approve = reply.Feedback, false
		approved, err = runNarrative(ctx, o, id, cmd, true)
	}
	return approved && err == nil, err
}

// unfinishedNarrative is the feedback for the agent that runs again on a
// narrative it did not finish.
func unfinishedNarrative(l Layout, id, file string) (string, error) {
	text := "Your last run on this use case did not finish. Check the file against your instructions and complete it."
	_, err := parseUseCase(l, id, file)
	if errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err != nil {
		text += "\n\n" + fmt.Sprintf("The check of the file says: %v", err)
	}
	return text, nil
}

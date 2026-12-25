package kickoff

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Going back to approved steps: one step with a change, or everything.

// AllApproved reports whether every step is approved, so that there is nothing
// left to ask.
func AllApproved(o Options) (bool, error) {
	ph, err := NotApprovedBefore(o.Layout, o.Commits, "")
	return err == nil && ph == "", err
}

// NotApprovedBefore is the first step before ph that is not approved as its
// files are now, "" when there is none. With ph "" it looks at every step.
func NotApprovedBefore(l Layout, commits Committer, ph Phase) (Phase, error) {
	prog, err := LoadProgress(l)
	if err != nil {
		return "", err
	}
	st, err := Detect(l, prog)
	if err != nil {
		return "", err
	}
	for _, step := range st.Statuses {
		if step.Phase == ph {
			break
		}
		if !step.Done {
			return step.Phase, nil
		}
		if step.Phase != PhaseDescription || commits == nil {
			continue
		}
		changed, err := commits.Dirty([]string{ProductFile})
		if err != nil {
			return "", fmt.Errorf("check %s for uncommitted changes: %w", ProductFile, err)
		}
		if len(changed) == 0 {
			continue
		}
		if ok, err := prog.descriptionApproved(l); err != nil || !ok {
			return step.Phase, err
		}
	}
	return "", nil
}

// stepFeedback is feedback that waits for an agent. With a phase it is only for
// that step's agent; without one it is for the step that waits for it.
type stepFeedback struct {
	text  string
	phase Phase
}

func (f stepFeedback) of(ph Phase) string {
	if f.phase != "" && f.phase != ph {
		return ""
	}
	return f.text
}

// askFinished asks o.Finished until the user goes back to a step or ends the
// run.
func askFinished(ctx context.Context, o Options, prog *Progress, feedback *stepFeedback, force *Phase, askMockups *bool) (stop bool, err error) {
	for {
		reply, err := o.Finished(ctx)
		if err != nil || reply.Answer == AnswerStop {
			return true, err
		}
		if done, err := goBack(o, prog, reply, feedback, force, askMockups); err != nil || done {
			return false, err
		}
		// Nothing went back, but files can have changed while it was asked.
		if changed, err := NotApprovedBefore(o.Layout, o.Commits, ""); err != nil || changed != "" {
			return false, err
		}
		o.at("")
	}
}

// goBack does what a reply says that goes back to earlier work. done is false
// when the user decided against it; nothing is changed then.
func goBack(o Options, prog *Progress, reply Reply, feedback *stepFeedback, force *Phase, askMockups *bool) (done bool, err error) {
	switch reply.Answer {
	case AnswerReopen:
		if reply.Phase == PhaseDescription {
			return true, reopenDescription(o, prog, reply.Feedback)
		}
		o.Redo = reply.Phase
		if *force, err = reopenPhase(o, prog); err != nil {
			return false, err
		}
		*feedback = stepFeedback{reply.Feedback, reply.Phase}
		return true, nil
	case AnswerStartOver:
		if done, err = startOverHere(o, prog); done {
			*askMockups = false // the user was asked about their own already
		}
		return done, err
	case AnswerRedoEverything:
		if done, err = redoEverything(o, prog); done {
			*feedback, *force, *askMockups = stepFeedback{}, "", true
		}
		return done, err
	}
	return false, fmt.Errorf("the answer %d does not go back to a step: this is a bug", reply.Answer)
}

// reopenDescription replaces the description with text. Every step needs
// approval again. The system context, the prototype and the diagram stay as they
// are until the user asks for a change.
func reopenDescription(o Options, prog *Progress, text string) error {
	o.at(PhaseDescription)
	if err := ValidateDescription(text); err != nil {
		return err
	}
	has, err := HasPrototype(o.Layout)
	if err != nil {
		return err
	}
	// Approved, so there is no agent to run first. Mockups of the user that wait
	// for the prototype's agent are not.
	_, approved := prog.Approvals[string(PhasePrototype)]
	prog.PrototypeGenerated = prog.PrototypeGenerated || approved && has
	prog.Invalidate(PhaseContext)
	prog.Description, prog.DescriptionReopened = nil, true
	if err := prog.Save(o.Layout); err != nil {
		return err
	}
	if err := ReviseDescription(o.Layout, text); err != nil {
		return err
	}
	fmt.Fprintf(o.Stdout, "Changed %s and reopened every step; the approvals need to be given again.\n", ProductFile)
	return nil
}

// redoEverything goes back to the description: it lists the files it will
// delete, asks, and deletes the system context, the prototype, the diagram and
// the chat about them.
// The description and the use cases stay.
func redoEverything(o Options, prog *Progress) (done bool, err error) {
	o.at(PhaseDescription)
	o.Yes = false // it was for the start of the run
	for {
		if err := RefuseLinkedPrototype(o.Layout); err != nil {
			return false, err
		}
		written, err := WrittenUseCases(o.Layout)
		if err != nil {
			return false, err
		}
		stays := ProductFile + ", for you to edit"
		if len(written) > 0 {
			stays += ", and the use cases that are already written (" + strings.Join(written, ", ") + ")"
		}
		fmt.Fprintf(o.Stdout, "These stay: %s.\n", stays)
		seen, ok, err := confirmDeletion(o, o.Layout.ContextFile(), o.Layout.DiagramFile())
		if err != nil && !errors.Is(err, ErrBack) {
			return false, err
		}
		if !ok || err != nil {
			fmt.Fprintln(o.Stdout, "Nothing was deleted or changed.")
			return false, nil
		}
		err = replacePrototype(o, prog, ownMockups{}, true, seen)
		if err == nil {
			break
		}
		if !errors.Is(err, errDeletionChanged) {
			return false, err
		}
		sayDeletionChanged(o)
	}
	fmt.Fprintln(o.Stdout, "Everything starts again at the description. Stories already created in the tracker are not changed.")
	if o.StartedOver != nil {
		o.StartedOver()
	}
	return true, nil
}

// prototypeWillChange notes, before the prototype's agent runs, that the diagram
// there is comes from the prototype before that.
func prototypeWillChange(l Layout, prog *Progress) error {
	was := len(prog.Outdated) + len(prog.OldPrototype)
	if err := prog.prototypeChanged(l); err != nil || len(prog.Outdated)+len(prog.OldPrototype) == was {
		return err
	}
	return prog.Save(l)
}

// numberNote tells the diagram's agent how to number, given the use cases that
// are written already.
func numberNote(l Layout, written []string) (string, error) {
	there, err := fileExists(l.Abs(l.DiagramFile()))
	if err != nil || there {
		return keepNumbers, err
	}
	return keepNumbers + " The diagram was deleted, so take the numbers from the use cases that are already written, and leave those files as they are: " + strings.Join(written, ", "), nil
}

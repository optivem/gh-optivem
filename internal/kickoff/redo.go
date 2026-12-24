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
	prog, err := LoadProgress(o.Layout)
	if err != nil {
		return false, err
	}
	st, err := Detect(o.Layout, prog)
	if err != nil || st.Next != "" || o.Commits == nil {
		return st.Next == "" && err == nil, err
	}
	changed, err := o.Commits.Dirty([]string{ProductFile})
	if err != nil {
		return false, fmt.Errorf("check %s for uncommitted changes: %w", ProductFile, err)
	}
	if len(changed) == 0 {
		return true, nil
	}
	return prog.descriptionApproved(o.Layout)
}

// askFinished asks o.Finished until the user goes back to a step or ends the
// run.
func askFinished(ctx context.Context, o Options, prog *Progress, feedback *string, force *Phase, askMockups *bool) (stop bool, err error) {
	for {
		reply, err := o.Finished(ctx)
		if err != nil || reply.Answer == AnswerStop {
			return true, err
		}
		if done, err := goBack(o, prog, reply, feedback, force, askMockups); err != nil || done {
			return false, err
		}
		o.at("")
	}
}

// goBack does what a reply says that goes back to earlier work. done is false
// when the user decided against it; nothing is changed then.
func goBack(o Options, prog *Progress, reply Reply, feedback *string, force *Phase, askMockups *bool) (done bool, err error) {
	switch reply.Answer {
	case AnswerReopen:
		if reply.Phase == PhaseDescription {
			return true, reopenDescription(o, prog, reply.Feedback)
		}
		o.Redo = reply.Phase
		if *force, err = reopenPhase(o, prog); err != nil {
			return false, err
		}
		*feedback = reply.Feedback
		return true, nil
	case AnswerStartOver:
		if done, err = startOverHere(o, prog); done {
			*askMockups = false // the user was asked about their own already
		}
		return done, err
	case AnswerRedoEverything:
		if done, err = redoEverything(o, prog); done {
			*feedback, *force, *askMockups = "", "", true
		}
		return done, err
	}
	return false, fmt.Errorf("the answer %d does not go back to a step: this is a bug", reply.Answer)
}

// reopenDescription replaces the description with text. Every step needs
// approval again. The mockups and the diagram stay as they are until the user
// asks for a change.
func reopenDescription(o Options, prog *Progress, text string) error {
	o.at(PhaseDescription)
	if err := ValidateDescription(text); err != nil {
		return err
	}
	has, err := HasMockups(o.Layout)
	if err != nil {
		return err
	}
	prog.MockupGenerated = prog.MockupGenerated || has // approved, so there is no agent to run first
	prog.Invalidate(PhaseMockup)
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
// delete, asks, and deletes the mockups, the diagram and the chat about them.
// The description and the use cases stay.
func redoEverything(o Options, prog *Progress) (done bool, err error) {
	o.at(PhaseDescription)
	if err := RefuseLinkedMockups(o.Layout); err != nil {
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
	o.Yes = false // it was for the start of the run
	ok, err := confirmDeletion(o, o.Layout.DiagramFile())
	if err != nil && !errors.Is(err, ErrBack) {
		return false, err
	}
	if !ok || err != nil {
		fmt.Fprintln(o.Stdout, "Nothing was deleted or changed.")
		return false, nil
	}
	if err := replaceMockups(o, prog, ownMockups{}, true); err != nil {
		return false, err
	}
	fmt.Fprintln(o.Stdout, "Everything starts again at the description. Stories already created in the tracker are not changed.")
	if o.StartedOver != nil {
		o.StartedOver()
	}
	return true, nil
}

// mockupsWillChange notes, before the mockups' agent runs, that the diagram
// there is comes from the mockups before that.
func mockupsWillChange(l Layout, prog *Progress) error {
	was := len(prog.Outdated) + len(prog.OldMockups)
	if err := prog.mockupsChanged(l); err != nil || len(prog.Outdated)+len(prog.OldMockups) == was {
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

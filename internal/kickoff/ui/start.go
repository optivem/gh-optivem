package ui

import (
	"context"
	"errors"
	"fmt"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// The start of kickoff: what it starts from, and for an existing system what the
// code can't tell about it.

// Answers to kickoff.StartQuestion.
const (
	answerNew      = "new"
	answerExisting = "existing"
)

// startView is the part of the view about the start.
type startView struct {
	// AskStart asks whether the system exists already.
	AskStart bool `json:"askStart,omitempty"`
	// Drafted says that the description's fields are drafted from the code, and
	// the user adds the rest.
	Drafted bool `json:"drafted,omitempty"`
}

func (s *session) askExisting(ctx context.Context) (existing, stop bool, err error) {
	v, err := s.phaseView(kickoff.PhaseDescription, statusWaiting)
	if err != nil {
		return false, false, err
	}
	v.AskStart = true
	answer, err := s.ask(ctx, v, only(answerNew, answerExisting, answerStop))
	if err != nil {
		return false, false, err
	}
	s.stopped = answer.Answer == answerStop
	return answer.Answer == answerExisting, s.stopped, nil
}

func (s *session) completeDraft(ctx context.Context, d kickoff.Description) (_ kickoff.Description, stop bool, err error) {
	v, err := s.phaseView(kickoff.PhaseDescription, statusWaiting)
	if err != nil {
		return d, false, err
	}
	v.Describe, v.Drafted, v.Fields = true, true, &d
	answer, err := s.ask(ctx, v, func(_ *view, r request) error {
		switch {
		case r.Answer == answerStop:
			return nil
		case r.Answer != answerDescribe:
			return fmt.Errorf("%q is not an answer to this step", r.Answer)
		case r.Fields == nil:
			return errors.New("the answers are missing")
		}
		return kickoff.CheckCompleted(*r.Fields)
	})
	if err != nil {
		return d, false, err
	}
	if answer.Answer == answerStop {
		s.stopped = true
		return d, true, nil
	}
	return *answer.Fields, false, nil
}

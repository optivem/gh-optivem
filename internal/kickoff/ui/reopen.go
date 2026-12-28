package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// Going back: every step can be looked at at any time, and at a review or when
// every step is approved, an approved step can be changed.

// Answers that go back.
const (
	answerReopen     = "reopen"          // a change of the approved step request.Step
	answerEverything = "redo-everything" // "Redo everything"
)

// reopening is the part of a view about going back.
type reopening struct {
	// Reopen says that the open question also takes a change of an approved
	// step.
	Reopen bool `json:"reopen,omitempty"`
	// Everything says that a question with StartOver belongs to "Redo
	// everything".
	Everything bool `json:"everything,omitempty"`
	// Closed says that the run ended with every step approved.
	Closed bool `json:"closed,omitempty"`
}

// content is what a step holds, to look at without a question.
type content struct {
	Phase     kickoff.Phase   `json:"phase"`
	Docs      []doc           `json:"docs,omitempty"`
	Short     string          `json:"short,omitempty"`
	Prototype []prototypePage `json:"prototype,omitempty"`
	Mark      string          `json:"mark"`
	Written   []string        `json:"written,omitempty"`
	descriptionView
	routesView
	diagramPages
	contextView
	agentWork // the last run at this step; only getStep fills it
}

// errNothingMade is the answer for a step without content.
var errNothingMade = errors.New("there is nothing to look at yet in this step")

// contentOf reads what a step holds now. It only reads files, so it needs no
// lock and works while an agent runs.
func (s *session) contentOf(ph kickoff.Phase) (content, error) {
	v := view{Phase: ph}
	if ph == kickoff.PhaseDescription {
		if _, err := os.Stat(s.layout.Abs(kickoff.ProductFile)); errors.Is(err, fs.ErrNotExist) {
			return content{}, errNothingMade
		}
		if err := s.fillContent(&v); err != nil {
			return content{}, err
		}
	} else if err := s.fillMade(&v); err != nil {
		return content{}, err
	}
	if v.Mark == "" {
		return content{}, errNothingMade
	}
	c := content{Phase: ph, Docs: v.Docs, Short: v.Short, Prototype: v.Prototype, Mark: v.Mark, descriptionView: v.descriptionView, routesView: v.routesView, diagramPages: v.diagramPages, contextView: v.contextView}
	var err error
	if ph == kickoff.PhaseDiagram {
		c.Written, err = kickoff.WrittenUseCases(s.layout)
	}
	return c, err
}

// getStep answers with what ?phase holds.
func (s *server) getStep(w http.ResponseWriter, r *http.Request) {
	ph, err := s.session.flow.parsePhase(r.URL.Query().Get("phase"))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	c, err := s.session.contentOf(ph)
	if errors.Is(err, errNothingMade) {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.agentWork = s.session.workAt(ph)
	s.session.readStories()
	data, err := json.Marshal(c)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}

// finished shows that every step is approved and waits until the user goes back
// to one or closes kickoff.
func (s *session) finished(ctx context.Context, o kickoff.Options) (kickoff.Reply, error) {
	s.asked, s.last, s.stopped, s.commit, s.startingOver, s.feedback = true, nil, false, false, false, ""
	if err := s.syncChat(); err != nil {
		return kickoff.Reply{}, err
	}
	v, err := s.phaseView("", statusDone)
	if err != nil {
		return kickoff.Reply{}, err
	}
	v.Commits, v.Reopen = s.commits, true
	if s.flow.UseCase == "" {
		prog, err := kickoff.LoadProgress(s.layout)
		if err != nil {
			return kickoff.Reply{}, err
		}
		next, err := kickoff.NextStep(s.layout, prog)
		if err != nil {
			return kickoff.Reply{}, err
		}
		v.Next = &next
	}
	if s.flow.UseCase != "" { // also with commits: one can have failed
		if v.Files, err = kickoff.UseCaseLeftToCommit(o); err != nil {
			return kickoff.Reply{}, err
		}
	} else if o.NoCommit {
		if v.Files, v.Notes, err = kickoff.LeftToCommit(o); err != nil {
			return kickoff.Reply{}, err
		}
	}
	answer, err := s.ask(ctx, v, func(shown *view, r request) error {
		if r.Answer == answerReopen {
			return s.checkReopen(shown, r, "")
		}
		if s.flow.UseCase != "" {
			return only(answerStop)(nil, r)
		}
		return only(answerStop, answerOver, answerEverything)(nil, r)
	})
	if err != nil {
		return kickoff.Reply{}, err
	}
	if answer.Answer == answerStop {
		s.closed = true
		return kickoff.Reply{Answer: kickoff.AnswerStop}, nil
	}
	s.show(func(v *view) { // what was said at the end holds no more
		v.Log = slices.DeleteFunc(slices.Clone(v.Log), func(e entry) bool { return e.Phase == "" })
	})
	return s.goBack(answer)
}

// goBack turns an answer that goes back into kickoff's.
func (s *session) goBack(answer request) (kickoff.Reply, error) {
	switch answer.Answer {
	case answerOver, answerEverything:
		s.startingOver, s.everything = true, answer.Answer == answerEverything
		if s.everything {
			return kickoff.Reply{Answer: kickoff.AnswerRedoEverything}, nil
		}
		return kickoff.Reply{Answer: kickoff.AnswerStartOver}, nil
	case answerReopen:
		reply := kickoff.Reply{Answer: kickoff.AnswerReopen, Phase: answer.Step, Feedback: answer.Text}
		if answer.Step == kickoff.PhaseDescription {
			return reply, nil
		}
		var err error
		reply.Feedback, err = s.takeQueued(answer.Step, nil)
		s.keepFeedback(answer.Step, reply.Feedback)
		return reply, err
	}
	return kickoff.Reply{}, fmt.Errorf("the answer %q does not go back: this is a bug", answer.Answer)
}

// reserved is feedback that only the agent of phase gets. Kickoff can come to
// another step first, when its files changed meanwhile.
type reserved struct {
	phase kickoff.Phase
	text  string
}

// keepFeedback notes what kickoff was given for the agent of ph, or for the
// next one with "".
func (s *session) keepFeedback(ph kickoff.Phase, text string) {
	s.feedback, s.reserved = text, reserved{}
	if ph != "" {
		s.feedback, s.reserved = "", reserved{ph, text}
	}
}

// takeReserved makes the feedback that waited for ph that of the run that
// starts.
func (s *session) takeReserved(ph kickoff.Phase) {
	if s.reserved.phase == ph {
		s.feedback, s.reserved = s.reserved.text, reserved{}
	}
}

// checkReopen accepts a change of an approved step before the step at, and
// keeps its message; at is "" when every step is approved. The caller holds the
// lock.
func (s *session) checkReopen(shown *view, r request, at kickoff.Phase) error {
	step, end := slices.Index(s.flow.phases, r.Step), len(s.flow.phases)
	if at != "" {
		end = slices.Index(s.flow.phases, at)
	}
	if step < 0 || step >= end {
		return fmt.Errorf("%q is not an approved step", r.Step)
	}
	// Never change content the page did not show.
	now, err := s.contentOf(r.Step)
	if err != nil {
		return err
	}
	if now.Mark != r.Mark {
		return errors.New("the files of this step changed since this page showed them: check the new version, then send your change again")
	}
	if err := s.refuseChangedBefore(r.Step); err != nil {
		return err
	}
	// They were written for the step as it is now.
	if kickoff.ShowsPrototype(at) && s.chat.refuseUnsent(at) != nil {
		what := "full prototype"
		if at != kickoff.PhasePrototype {
			what = "mockup"
		}
		return errors.New("the agent did not work on all of your messages about the " + what + ". Send them again or take them back there first")
	}
	if r.Step == kickoff.PhaseDescription {
		if sameDescription(r.Text, now.Docs[0].Text) {
			return errors.New("the description is as it was: change the text first")
		}
		return kickoff.ValidateDescription(r.Text)
	}
	if r.Message == nil {
		return errors.New("write a message first")
	}
	err = s.chat.change(func(c *chatStore) error { return c.add(r.Message.message(r.Step, messageQueued)) })
	shown.Messages = slices.Clone(s.chat.list)
	return err
}

// refuseChangedBefore refuses a change of step while an earlier one has to be
// approved first: its agent works from those, and kickoff asks about them first.
// The steps kickoff ended with were checked when the use-case command started.
func (s *session) refuseChangedBefore(step kickoff.Phase) error {
	if s.flow.UseCase != "" {
		return nil
	}
	changed, err := kickoff.NotApprovedBefore(s.layout, s.committer, step)
	if err == nil && changed != "" {
		err = fmt.Errorf("the step %q changed on this computer after you approved it, so it needs your approval first. Stop kickoff from the menu and run it again: it asks about that step. Or undo the change to its files. Then send this again", titles[changed])
	}
	return err
}

// showReopened gives next, the view until the flow shows what comes, the step
// that was reopened.
func (s *session) showReopened(next *view, ph kickoff.Phase) {
	next.Phase, next.Steps = ph, withStatus(s.steps, ph, statusRunning)
	for _, later := range s.flow.phases[slices.Index(s.flow.phases, ph)+1:] {
		next.Steps = withStatus(next.Steps, later, "todo")
	}
	if ph == kickoff.PhaseDescription {
		return
	}
	next.Chat = true
	if err := s.fillMade(next); err != nil { // the run reads them too, and reports it
		next.Prototype, next.Docs, next.Short, next.Mark = nil, nil, "", ""
		next.routesView, next.diagramPages, next.contextView = routesView{}, diagramPages{}, contextView{}
	}
}

package ui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// answerRecognize lets the agent look for the use cases in the user's own
// mockups again.
const answerRecognize = "recognize"

// recognizeView is the part of the view about looking for the use cases in the
// user's own mockups.
type recognizeView struct {
	// Recognize says that the agent can look for them, or look again.
	Recognize bool `json:"recognize,omitempty"`
	// NotRecognized is why the last search found none.
	NotRecognized string `json:"notRecognized,omitempty"`
	// Rest are the screens in no use case.
	Rest []string `json:"rest,omitempty"`
}

func recognized(l kickoff.Layout, routes *kickoff.Routes) (v recognizeView, err error) {
	if v.Recognize, err = kickoff.CanRecognize(l); err != nil {
		return v, err
	}
	if v.Recognize {
		if v.NotRecognized, err = kickoff.NotRecognized(l); err != nil {
			return v, err
		}
	}
	v.Rest, err = kickoff.ScreensInNoUseCase(l, routes)
	return v, err
}

// runQuietly shows an agent that gets no messages: the one that looks for the use
// cases, where what the user sends meanwhile waits for the prototype's agent, and
// the one that drafts the description, a step without a chat.
func (a shownAgents) runQuietly(ctx context.Context, name string, ph kickoff.Phase, chat bool, vars map[string]string) error {
	a.s.asked = true
	ctx, halt := context.WithCancelCause(ctx)
	defer halt(nil)
	err := func() error {
		v, err := a.s.phaseView(ph, statusRunning)
		if err != nil {
			return err
		}
		if err := a.s.beginRun(); err != nil {
			return err
		}
		if err := a.s.fillMade(&v); err != nil {
			return err
		}
		a.s.declined, a.s.approved = false, false
		v.Agent, v.Chat, v.Started = name, chat, time.Now().UnixMilli()
		a.s.show(func(cur *view) {
			v.Ask = cur.Ask
			*cur = keepRunData(v, *cur)
			cur.agentWork = agentWork{}
			a.s.said, a.s.halt = "", halt
		})
		return a.next.Run(kickoff.WithChatGuard(ctx, a.s.guardChat), name, vars)
	}()
	if err != nil && errors.Is(context.Cause(ctx), errHalted) {
		err = errHalted
	}
	a.s.endRun(ph, err)
	a.s.endWork(ph, err)
	if err == nil {
		a.s.record(fmt.Sprintf("The %s agent finished.", name), false)
	}
	return err
}

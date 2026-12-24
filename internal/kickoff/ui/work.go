package ui

import (
	"errors"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

// How a run of an agent ended.
const (
	workDone    = "done"
	workStopped = "stopped"
	workFailed  = "failed"
)

// agentWork is what the agent did in its last run at the step the page shows:
// only facts, so no remaining time.
type agentWork struct {
	// AgentSteps are the steps the agent named itself, nil when it named none.
	AgentSteps []clauderun.Step `json:"agentSteps,omitempty"`
	Ended      string           `json:"ended,omitempty"` // "" while it works
	Took       int64            `json:"took,omitempty"`  // in ms, when it ended
}

// Steps shows the steps the agent named, and which are done.
func (c chatInput) Steps(steps []clauderun.Step) {
	c.s.show(func(v *view) { v.AgentSteps = steps })
}

// endWork keeps what the run at ph did, for the page to show after it.
func (s *session) endWork(ph kickoff.Phase, failure error) {
	s.show(func(v *view) {
		if v.Started == 0 { // the run failed before its agent started
			v.agentWork = agentWork{}
			delete(s.works, ph)
			return
		}
		v.Took = time.Now().UnixMilli() - v.Started
		switch {
		case failure == nil:
			v.Ended = workDone
		case errors.Is(failure, errHalted):
			v.Ended = workStopped
		default:
			v.Ended = workFailed
		}
		s.works[ph] = v.agentWork
	})
}

// workAt is what the agent did in its last run at ph, also when the page shows
// another step now.
func (s *session) workAt(ph kickoff.Phase) agentWork {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.works[ph]
}

package ui

import (
	"context"
	"fmt"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// How far each use case is, from its story tickets. The tickets are read when
// the page is loaded and when a step is opened. While the page waits for news
// they are read only once: when the diagram gets its first use cases.

// Variables so tests can change them.
var (
	storiesAge     = time.Minute // tickets read less long ago are not read again; a failure is tried again
	storiesTimeout = time.Minute
)

// useCaseStates is the part of the state about how far the use cases are, the
// same at every step.
type useCaseStates struct {
	UseCases []kickoff.UseCaseProgress `json:"useCases,omitempty"`
	// Unclear says why single use cases have no state.
	Unclear []string `json:"useCasesUnclear,omitempty"`
	// Unread says why there is no state at all: the tickets can't be read.
	Unread string `json:"useCasesUnread,omitempty"`
}

// storyReader reads the story tickets. mu of the session guards it.
type storyReader struct {
	from    kickoff.StoryTickets // nil in a project without a GitHub tracker
	ctx     context.Context
	reading bool
	at      time.Time // when they were last read
	have    bool
	tickets []kickoff.StoryTicket
	// versions are the versions of the use cases.
	versions []kickoff.UseCaseVersion
	err      error
}

// readStoriesFrom sets where the tickets are, for as long as ctx lasts.
func (s *session) readStoriesFrom(ctx context.Context, p kickoff.Publisher) {
	from, ok := p.(kickoff.StoryTickets)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stories.from, s.stories.ctx = from, ctx
}

// readStories reads the tickets again when they are not fresh. It does not wait
// for them: the page gets a new state when they are there.
func (s *session) readStories() {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &s.stories
	if r.from == nil || r.reading || r.have && r.err == nil && time.Since(r.at) < storiesAge {
		return
	}
	if there, err := kickoff.NumberedUseCases(s.layout); err == nil && !there {
		return // without a use case there is no story
	}
	r.reading = true
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, storiesTimeout)
		defer cancel()
		tickets, err := r.from.Stories(ctx)
		var versions []kickoff.UseCaseVersion
		if err == nil {
			versions, err = r.from.Versions(ctx)
		}
		s.show(func(*view) {
			r.reading, r.have, r.at, r.tickets, r.versions, r.err = false, true, time.Now(), tickets, versions, err
		})
	}()
}

// useCaseStates reads the files as they are now, and starts reading the tickets
// when that never happened.
func (s *session) useCaseStates() useCaseStates {
	s.mu.Lock()
	r := s.stories
	s.mu.Unlock()
	if !r.have {
		s.readStories()
		return useCaseStates{}
	}
	if there, err := kickoff.NumberedUseCases(s.layout); err == nil && !there {
		return useCaseStates{}
	}
	if r.err != nil {
		return useCaseStates{Unread: r.err.Error()}
	}
	useCases, unclear, err := kickoff.ProgressOfUseCases(s.layout, r.tickets, r.versions)
	if err != nil {
		return useCaseStates{Unread: fmt.Sprintf("the use case diagram could not be read: %v", err)}
	}
	return useCaseStates{UseCases: useCases, Unclear: unclear}
}

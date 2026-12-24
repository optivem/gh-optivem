package ui

import (
	"fmt"
	"slices"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// Stopping the agent, and approving without the messages it did not work on.

// waitsForUser reports whether nothing happens with a message in state until the
// user sends it again.
func waitsForUser(state string) bool {
	return state == messageNew || state == messageStopped || state == messageIgnored
}

// haltLocked stops the running agent and marks what it has read. The mark is
// saved at once, so it outlives a kickoff that ends before the agent does. The
// caller holds the lock and passes the result to warnUnsaved.
func (s *session) haltLocked() (warning error) {
	if !s.stopping {
		s.stopping = true
		warning = s.note(func(c *chatStore) error {
			for i := range c.list {
				if c.list[i].State == messageSending {
					c.list[i].State = messageStopping
				}
			}
			return nil
		})
	}
	s.halt(errHalted)
	return warning
}

// note changes the list to what is already so, also when that can't be saved
// now: the end of the run saves the list again. The caller holds the lock.
func (s *session) note(f func(*chatStore) error) error {
	err := s.chat.change(f)
	if err != nil {
		if again := f(s.chat); again != nil {
			return again
		}
	}
	return err
}

func (s *session) warnUnsaved(err error) {
	if err != nil {
		fmt.Fprintf(s.out, "Warning: you stopped the agent, but that is not saved with your messages yet: %v.\n", err)
	}
}

// waiting reports whether messages wait for the agent of ph.
func (s *session) waiting(ph kickoff.Phase) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.chat.ids(ph, messageQueued)) > 0
}

// putFirst moves m before the messages of its step that wait for the agent, and
// putLast behind them: the agent gets them in the order of the list. Without
// others that wait, m stays where it is.
func (c *chatStore) putFirst(m message) {
	if at := slices.IndexFunc(c.list, m.waitsToo); at >= 0 {
		c.move(m, at)
	}
}

func (c *chatStore) putLast(m message) {
	for at := len(c.list) - 1; at >= 0 && c.list[at].ID != m.ID; at-- {
		if m.waitsToo(c.list[at]) {
			c.move(m, at)
			return
		}
	}
}

func (m message) waitsToo(other message) bool {
	return other.ID != m.ID && other.Step == m.Step && other.State == messageQueued
}

// move puts m at the place at.
func (c *chatStore) move(m message, at int) {
	c.list = slices.DeleteFunc(c.list, func(other message) bool { return other.ID == m.ID })
	c.list = slices.Insert(c.list, at, m)
}

// approveWithout accepts the approval of ph when every message it would leave
// behind is one the user ignores, and marks those. The caller holds the lock.
func (s *session) approveWithout(shown *view, ph kickoff.Phase, ignore []int) error {
	if len(ignore) == 0 {
		return s.chat.refuseUnsent(ph)
	}
	err := s.chat.change(func(c *chatStore) error {
		for i := range c.list {
			m := &c.list[i]
			// Never one the agent is working on.
			if m.Step == ph && kickoff.Unsent(m.State) && m.State != messageSending && slices.Contains(ignore, m.ID) {
				m.State, m.Note = messageIgnored, ""
			}
		}
		return c.refuseUnsent(ph)
	})
	shown.Messages = slices.Clone(s.chat.list)
	return err
}

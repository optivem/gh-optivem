package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

// errHalted ends an agent's run that the user stopped on the page.
var errHalted = errors.New("you stopped the agent")

// What the page can do with a message.
const (
	messageSend  = "send"  // a new one
	messageAgain = "again" // one the agent did not finish
	messageBack  = "back"  // take it back
	messageStop  = "stop"  // a new one, "Stop and send": it is the first the agent gets after the stop
)

// messageRequest is what the page posts to send a message or take one back.
type messageRequest struct {
	Action  string   `json:"action"`
	ID      int      `json:"id"` // for again and back
	Text    string   `json:"text"`
	Page    string   `json:"page"`
	Query   string   `json:"query"`
	Targets []target `json:"targets"`
}

func (r messageRequest) message(step kickoff.Phase, state string) message {
	return message{Step: step, Text: r.Text, Page: r.Page, Query: r.Query, Targets: r.Targets, State: state}
}

// postMessage changes the chat. It never approves anything: only postAnswer
// does.
func (s *server) postMessage(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	var req messageRequest
	if err := dec.Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "unreadable message: "+err.Error())
		return
	}
	var err error
	switch req.Action {
	case messageSend, messageAgain, messageStop:
		err = s.session.sendMessage(req)
	case messageBack:
		err = s.session.takeBack(req.ID)
	default:
		err = fmt.Errorf("%q can't be done with a message", req.Action)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// postHalt stops the agent that is running.
func (s *server) postHalt(w http.ResponseWriter, _ *http.Request) {
	if err := s.session.haltAgent(); err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sendMessage gives a message to the agent: at once when it runs and can take
// it, else with its next run, which starts now when none is running.
func (s *session) sendMessage(r messageRequest) error {
	s.mu.Lock()
	if !s.view.Chat {
		s.mu.Unlock()
		return errors.New("no agent takes messages at this point")
	}
	var sent message
	var warning error
	err := s.chat.change(func(c *chatStore) error {
		if r.Action != messageAgain {
			err := c.add(r.message(s.view.Phase, messageQueued))
			if err == nil {
				sent = c.list[len(c.list)-1]
				if r.Action == messageStop {
					c.putFirst(sent)
				}
			}
			return err
		}
		m, err := c.find(r.ID)
		if err == nil && (!waitsForUser(m.State) || m.Step != s.view.Phase) {
			err = fmt.Errorf("message %d can't be sent again now", r.ID)
		}
		if err != nil {
			return err
		}
		m.State, m.Note = messageQueued, ""
		sent = *m
		c.putLast(sent)
		return nil
	})
	if err == nil && r.Action == messageStop && s.halt != nil {
		warning = s.haltLocked()
	}
	if err == nil {
		err = s.startRound()
	}
	s.showChat() // also after an error: the file may have been changed elsewhere
	agent := s.agent
	s.mu.Unlock()
	s.warnUnsaved(warning)
	if err == nil && agent != nil {
		s.deliver(agent, sent)
	}
	return err
}

// startRound lets the flow run the agent with the queued messages, when it
// waits for the user. The caller holds the lock.
func (s *session) startRound() error {
	switch {
	case s.pending == nil || !s.view.Chat || len(s.chat.ids(s.view.Phase, messageQueued)) == 0:
		return nil
	case s.view.Status == statusFailed:
		return s.submitLocked(request{Ask: s.view.Ask, Answer: answerRetry})
	default:
		return s.submitLocked(request{Ask: s.view.Ask, Answer: answerFeedback})
	}
}

// deliver hands a queued message to a running agent. When that fails the
// message waits for the next run, so nothing is lost.
func (s *session) deliver(agent clauderun.Deliverer, m message) {
	s.delivery.Lock()
	defer s.delivery.Unlock()
	s.mu.Lock()
	now, err := s.chat.find(m.ID)
	gone := err != nil || now.State != messageQueued || s.stopping // taken back meanwhile, or for the next run
	s.mu.Unlock()
	if gone {
		return
	}
	err = agent.Deliver(strconv.Itoa(m.ID), m.duringRun(s.layout.DiagramFile()))
	if err != nil && !errors.Is(err, clauderun.ErrInputClosed) {
		fmt.Fprintf(s.out, "Message %d waits for the agent's next run: it could not be sent to the running one (%v).\n", m.ID, err)
	}
}

// takeBack removes a message the agent has not read.
func (s *session) takeBack(id int) error {
	s.delivery.Lock() // never while the same message is on its way
	defer s.delivery.Unlock()
	s.mu.Lock()
	m, err := s.chat.find(id)
	var agent clauderun.Deliverer
	if err == nil {
		if !waitsForUser(m.State) && m.State != messageQueued {
			err = fmt.Errorf("the agent already has message %d", id)
		} else if m.State == messageQueued {
			agent = s.agent
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if agent != nil { // the agent may be reading it at this moment
		taken, err := agent.TakeBack(strconv.Itoa(id))
		if errors.Is(err, clauderun.ErrInputClosed) {
			return errors.New("the agent is finishing, and may still read this message. Try again in a moment")
		}
		if err != nil {
			return fmt.Errorf("the message is still there: %w", err)
		}
		if !taken {
			return fmt.Errorf("the agent has already read message %d", id)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.showChat()
	err = s.chat.change(func(c *chatStore) error {
		m, err := c.find(id)
		if err != nil {
			return err
		}
		if !waitsForUser(m.State) && m.State != messageQueued {
			return fmt.Errorf("the agent already has message %d", id)
		}
		c.list = slices.DeleteFunc(c.list, func(m message) bool { return m.ID == id })
		return nil
	})
	if err == nil && s.view.ChatFile != "" && !slices.Contains(s.view.Unfinished, s.view.ChatFile) {
		s.view.Unfinished = append(slices.Clone(s.view.Unfinished), s.view.ChatFile)
		slices.Sort(s.view.Unfinished)
	}
	return err
}

// haltAgent stops the running agent. The messages it has read are stopped; the
// waiting ones, and what the user sends after the stop, are for the next run.
func (s *session) haltAgent() error {
	s.mu.Lock()
	if s.halt == nil {
		s.mu.Unlock()
		return errors.New("no agent is running")
	}
	warning := s.haltLocked()
	s.showChat()
	s.mu.Unlock()
	s.warnUnsaved(warning)
	return nil
}

// chatInput is the page's side of a running agent.
type chatInput struct{ s *session }

func (c chatInput) Open(agent clauderun.Deliverer) {
	s := c.s
	s.mu.Lock()
	s.agent = agent
	var waiting []message
	for _, m := range s.chat.list { // sent between the start of the run and now
		if m.State == messageQueued && m.Step == s.view.Phase {
			waiting = append(waiting, m)
		}
	}
	s.mu.Unlock()
	for _, m := range waiting {
		s.deliver(agent, m)
	}
}

// Read marks a message the agent has read during its work.
func (c chatInput) Read(id string) {
	s := c.s
	n, err := strconv.Atoi(id)
	if err != nil {
		return // not a message of the page
	}
	s.mu.Lock()
	err = s.note(func(c *chatStore) error {
		m, err := c.find(n)
		if err == nil {
			m.State = messageSending
			if s.stopping { // it read this at the moment of the stop
				m.State = messageStopping
			}
		}
		return err
	})
	s.showChat()
	s.mu.Unlock()
	if err != nil {
		fmt.Fprintf(s.out, "Warning: the agent has read message %s, but that is not saved yet: %v.\n", id, err)
	}
}

// Close changes nothing yet: the agent may still read what it got. endRun
// decides when it is known.
func (c chatInput) Close() {}

// showChat puts the messages on the page. The caller holds the lock.
func (s *session) showChat() {
	s.view.Messages = slices.Clone(s.chat.list)
	s.bump()
}

// syncChat forgets the messages kickoff removed.
func (s *session) syncChat() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.chat.refresh(); err != nil {
		return err
	}
	s.showChat()
	return nil
}

// beginRun prepares a run of any agent.
func (s *session) beginRun() error {
	if err := s.syncChat(); err != nil {
		return err
	}
	if err := kickoff.PrepareReplies(s.layout); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chat.busy = true
	return nil
}

// guardChat puts the page's own messages back when something else changed the
// file while an agent ran.
func (s *session) guardChat() (changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chat.guard()
}

func (c *chatStore) guard() (changed bool, err error) {
	return kickoff.RestoreChat(c.layout, c.saved)
}

// takeQueued gives the queued messages of ph, and again the ones in ids that
// still exist, to the agent, and returns its feedback; "" when there are none.
func (s *session) takeQueued(ph kickoff.Phase, ids []int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.chat.change(func(c *chatStore) error {
		alone := len(c.ids(ph, messageQueued)) == 0
		for i := range c.list {
			m := &c.list[i]
			// One the user stopped goes along only with "Start it again".
			again := slices.Contains(ids, m.ID) && (m.State == messageNew || m.State == messageStopped && alone)
			if m.Step == ph && (m.State == messageQueued || again) {
				m.State, m.Note = messageSending, ""
			}
		}
		return nil
	})
	s.showChat()
	if err != nil {
		return "", err
	}
	return s.chat.feedback(s.layout.DiagramFile(), ph), nil
}

// sending is the numbers of the messages the agent of ph has or gets next; of
// any agent when ph is "".
func (s *session) sending(ph kickoff.Phase) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for _, m := range s.chat.list {
		if (ph == "" || m.Step == ph) && (m.State == messageSending || m.State == messageStopping) {
			out = append(out, m.ID)
		}
	}
	return out
}

// sendingFeedback is what the agent of ph was told about those messages.
func (s *session) sendingFeedback(ph kickoff.Phase) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chat.feedback(s.layout.DiagramFile(), ph)
}

// endRun ends the run of the agent of ph, or of any agent with "", also one
// that failed before it started: the messages it had get their replies, or can
// be sent again. Its work is done or failed already, so a list that can't be
// saved is said and fails nothing.
func (s *session) endRun(ph kickoff.Phase, failure error) {
	sending := len(s.sending(ph)) > 0
	s.mu.Lock()
	s.agent, s.halt, s.stopping = nil, nil, false
	var problems []error
	c := s.chat
	if c.busy {
		changed, err := c.guard()
		if err == nil && changed {
			err = fmt.Errorf("%s was changed while the agent ran. The page put its own messages back; the other version is in %s", kickoff.ChatFile, kickoff.ChatAside)
		}
		problems = append(problems, err)
	} else {
		// No agent ran, so a changed file is the user's: it is read, and its
		// messages can be sent.
		changed, err := c.refresh()
		problems = append(problems, err)
		sending = sending && err == nil && !changed
	}
	c.busy = false
	if sending {
		if err := c.roundDone(ph, failure); err != nil {
			problems = append(problems, fmt.Errorf("%w. The page shows them, with the replies of this round, as long as this command runs", err))
		}
	}
	s.showChat()
	s.mu.Unlock()
	if err := errors.Join(problems...); err != nil {
		fmt.Fprintf(s.out, "Warning: %v.\n", err)
	}
}

// unsend makes messages sendable again that no agent got, because the run
// failed between sending them and the agent.
func (s *session) unsend(failure error) {
	if len(s.sending("")) > 0 {
		s.endRun("", failure)
	}
}

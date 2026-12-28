package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// States of a message to the agent.
const (
	messageNew        = kickoff.MessageNew     // kept, but only the user sends it on; Note says why
	messageQueued     = kickoff.MessageQueued  // sent; it can be taken back until the agent has read it
	messageSending    = kickoff.MessageSending // the agent has it
	messageAnswered   = "answered"             // the agent replied
	messageUnanswered = "unanswered"           // the agent is done, but there is no usable reply
	messageStopping   = "stopping"             // the agent has it, and the user stopped the agent, which did not end yet
	messageStopped    = "stopped"              // the user stopped the agent before it was done with it
	messageIgnored    = "ignored"              // the user approved without it
)

// Limits of what a message and a reply hold, in characters.
const (
	maxMessageText = 10000
	maxPlace       = 2000
	maxReplyText   = 2000
	maxTargets     = 50
	maxMessages    = 1000
)

// target is a part of a prototype or of the diagram that a message is about.
type target struct {
	// Element is a CSS selector in a prototype, empty for a position on an image,
	// and the page's own name of a part of the diagram. Label is the part's own
	// text. X and Y are the place inside the element or image, from 0 to 1.
	Element string  `json:"element,omitempty"`
	Label   string  `json:"label,omitempty"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
}

// message is one message of the user to the agent of a step, with its reply, as
// the page shows it and as kickoff.ChatFile keeps it. Its ID is never used
// again.
type message struct {
	ID   int           `json:"id"`
	Step kickoff.Phase `json:"step"`
	Text string        `json:"text"`
	// Page is the prototype's file, relative to the prototype folder, and Query the
	// rest of its address, e.g. "?state=empty". Both are empty at the other steps,
	// and for a message sent before there was a prototype.
	Page  string `json:"page,omitempty"`
	Query string `json:"query,omitempty"`
	// Targets are the parts it is about; none is the whole page.
	Targets []target `json:"targets,omitempty"`

	State string `json:"state"`
	Reply string `json:"reply,omitempty"`
	Note  string `json:"note,omitempty"` // why it has no reply, or was not sent on
}

// chatStore is the page's list of messages and its file. The session's lock
// guards it.
type chatStore struct {
	layout kickoff.Layout
	next   int
	list   []message
	saved  []byte // the file as it was last read or written, nil without one
	busy   bool   // an agent runs, so a change of the file can be the agent's
}

type chatFile struct {
	Next     int       `json:"next"`
	Messages []message `json:"messages"`
}

// maxID is far above any real message number, so the next one always fits.
const maxID = 1 << 30

const (
	interrupted = "The command ended before the agent was done with this message."
	stoppedNote = "You stopped the agent."
)

// loadChat reads the messages an earlier run kept. The ones the agent did not
// finish wait for the user, so opening the page never starts an agent.
func loadChat(l kickoff.Layout) (*chatStore, error) {
	c := &chatStore{layout: l, next: 1}
	data, err := kickoff.ReadChat(l)
	if err == nil && data == nil {
		return c, nil
	}
	var f chatFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	unreadable := func(err error) error {
		return fmt.Errorf("read your messages to the agent: %w (repair %s, or delete it to go on without them)", err, kickoff.ChatFile)
	}
	switch {
	case err != nil:
	case f.Messages == nil:
		err = errors.New("it holds no list of messages")
	case len(f.Messages) > maxMessages:
		err = fmt.Errorf("it holds more than %d messages", maxMessages)
	case f.Next < 0 || f.Next > maxID+1:
		err = errors.New("its next number is not usable")
	}
	if err != nil {
		return nil, unreadable(err)
	}
	c.saved = data
	for _, m := range f.Messages {
		// The file can come from a clone, so it has to hold the same as what the
		// page accepts.
		if _, twice := c.find(m.ID); twice == nil {
			err = errors.New("the number is used twice")
		} else if utf8.RuneCountInString(m.Reply) > 2*maxReplyText || utf8.RuneCountInString(m.Note) > 2*maxReplyText {
			err = errors.New("the reply is too long")
		} else if !slices.Contains([]string{messageNew, messageQueued, messageSending, messageAnswered, messageUnanswered, messageStopping, messageStopped, messageIgnored}, m.State) || m.ID < 1 || m.ID > maxID {
			err = errors.New("unknown state or number")
		} else {
			err = m.check()
		}
		if err != nil {
			return nil, unreadable(fmt.Errorf("message %d: %w", m.ID, err))
		}
		if m.State == messageSending || m.State == messageQueued {
			m.State, m.Note = messageNew, interrupted
		} else if m.State == messageStopping { // kickoff ended before the agent did
			m.State, m.Note = messageStopped, stoppedNote
		}
		c.list = append(c.list, m)
		c.next = max(c.next, m.ID+1)
	}
	c.next = max(c.next, f.Next)
	return c, nil
}

// refresh reads the list again when something else changed the file, such as a
// git pull or kickoff itself, which removes it when the step is approved or the
// prototype is started again. The file is the truth, so the page never writes
// over a version it has not read.
func (c *chatStore) refresh() (changed bool, err error) {
	data, err := kickoff.ReadChat(c.layout)
	if err != nil {
		return false, fmt.Errorf("read your messages to the agent: %w", err)
	}
	if (data == nil) == (c.saved == nil) && bytes.Equal(data, c.saved) {
		return false, nil
	}
	if c.busy {
		return false, fmt.Errorf("something other than this page changed %s while the agent works. Try again when the agent is done", kickoff.ChatFile)
	}
	now, err := loadChat(c.layout)
	if err != nil {
		return false, err
	}
	now.next = max(now.next, c.next)
	*c = *now
	return true, nil
}

// refuseChanged refuses to go on when something else changed the file. The
// list is up to date after it.
func (c *chatStore) refuseChanged() error {
	changed, err := c.refresh()
	if err == nil && changed {
		err = fmt.Errorf("%s was changed outside this page, e.g. by git pull. The page shows its messages now: check them, then do it again", kickoff.ChatFile)
	}
	return err
}

// change applies f to a copy of the list and saves it. When f or the saving
// fails, nothing changes.
func (c *chatStore) change(f func(*chatStore) error) error {
	if err := c.refuseChanged(); err != nil {
		return err
	}
	next := *c
	next.list = slices.Clone(c.list)
	if err := f(&next); err != nil {
		return err
	}
	if err := next.save(); err != nil {
		return err
	}
	*c = next
	return nil
}

// writeChat is a variable so tests can break the saving.
var writeChat = kickoff.WriteChat

func (c *chatStore) save() error {
	list := c.list
	if list == nil {
		list = []message{}
	}
	data, err := json.MarshalIndent(chatFile{c.next, list}, "", "  ")
	if err == nil {
		data = append(data, '\n')
		err = writeChat(c.layout, data)
	}
	if err != nil {
		return fmt.Errorf("save your messages to the agent: %w", err)
	}
	c.saved = data
	return nil
}

func (c *chatStore) find(id int) (*message, error) {
	for i := range c.list {
		if c.list[i].ID == id {
			return &c.list[i], nil
		}
	}
	return nil, fmt.Errorf("there is no message %d", id)
}

// ids are the messages of step ph in state.
func (c *chatStore) ids(ph kickoff.Phase, state string) []int {
	var out []int
	for _, m := range c.list {
		if m.Step == ph && m.State == state {
			out = append(out, m.ID)
		}
	}
	return out
}

func (c *chatStore) add(m message) error {
	if len(c.list) >= maxMessages {
		return fmt.Errorf("there are already %d messages", maxMessages)
	}
	if err := m.check(); err != nil {
		return err
	}
	m.ID = c.next
	c.next++
	c.list = append(c.list, m)
	return nil
}

// check refuses a message without text, and a place no page can give.
func (m *message) check() error {
	m.Text = strings.TrimSpace(m.Text)
	switch {
	case m.Step != kickoff.PhasePrototype && !drawnStep(m.Step):
		return fmt.Errorf("no agent works on the step %q", m.Step)
	case m.Text == "":
		return errors.New("write a message first")
	case utf8.RuneCountInString(m.Text) > maxMessageText:
		return fmt.Errorf("a message can be at most %d characters long", maxMessageText)
	case len(m.Targets) > maxTargets:
		return fmt.Errorf("a message can be about at most %d parts", maxTargets)
	case m.Page == "" && (m.Query != "" || m.Step == kickoff.PhasePrototype && len(m.Targets) > 0):
		return errors.New("the message names a place but no page")
	case m.Page != "" && m.Step != kickoff.PhasePrototype:
		return errors.New("only a message about the prototype has a page")
	}
	places := []string{m.Page, m.Query}
	for _, t := range m.Targets {
		places = append(places, t.Element, t.Label)
		for _, v := range []float64{t.X, t.Y} {
			if math.IsNaN(v) || v < 0 || v > 1 {
				return errors.New("the message's position is outside its element")
			}
		}
		if drawnStep(m.Step) && strings.TrimSpace(t.Label) == "" {
			return errors.New("the part has no name")
		}
	}
	for _, s := range places {
		if utf8.RuneCountInString(s) > maxPlace || strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("the message's place is too long or unreadable")
		}
	}
	if m.Page != "" && (!fs.ValidPath(m.Page) || strings.Contains(m.Page, `\`) || m.Query != "" && !strings.ContainsAny(m.Query[:1], "?#")) {
		return fmt.Errorf("%q is not a page of the prototype", m.Page+m.Query)
	}
	return nil
}

// refuseUnsent keeps an approval from leaving messages behind that the agent
// did not work on.
func (c *chatStore) refuseUnsent(ph kickoff.Phase) error {
	n := 0
	for _, m := range c.list {
		if m.Step == ph && kickoff.Unsent(m.State) {
			n++
		}
	}
	switch n {
	case 0:
		return nil
	case 1:
		return errors.New("the agent did not work on 1 of your messages. Send it again, take it back or ignore it to approve")
	default:
		return fmt.Errorf("the agent did not work on %d of your messages. Send them again, take them back or ignore them to approve", n)
	}
}

// parseReplies reads the agent's replies by message number. It returns why a
// reply can't be used in problems.
func parseReplies(data []byte) (replies, problems map[int]string, err error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, fmt.Errorf("they are not one JSON object: %w", err)
	}
	replies, problems = map[int]string{}, map[int]string{}
	for key, value := range raw {
		id, err := strconv.Atoi(key)
		if err != nil || strconv.Itoa(id) != key {
			continue // no message has that number
		}
		text, ok := value.(string)
		text = strings.TrimSpace(text)
		if !ok || text == "" {
			problems[id] = "The agent's reply to this message is empty or not text."
			continue
		}
		if r := []rune(text); len(r) > maxReplyText {
			text = string(r[:maxReplyText]) + " ... (cut off)"
		}
		replies[id] = text
	}
	return replies, problems, nil
}

// roundDone stores the outcome of an agent's run: the replies, or why it did
// not get to its end. A message it has not read stays queued, also when the user
// stopped the agent: it is for the next run.
// One to another step than ph stays as it is; "" is every step.
func (c *chatStore) roundDone(ph kickoff.Phase, failure error) error {
	replies, problem := map[int]string{}, map[int]string{}
	general := ""
	if failure == nil {
		data, err := kickoff.ReadReplies(c.layout)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			general = "The agent finished without writing any reply."
		case err != nil:
			general = fmt.Sprintf("The agent's replies can't be read: %v.", err)
		default:
			if replies, problem, err = parseReplies(data); err != nil {
				general = fmt.Sprintf("The agent's replies can't be read: %v.", err)
			}
		}
	}
	for i := range c.list {
		m := &c.list[i]
		if m.State != messageSending && m.State != messageStopping || ph != "" && m.Step != ph {
			continue
		}
		reply, ok := replies[m.ID]
		switch {
		case failure != nil && (m.State == messageStopping || errors.Is(failure, errHalted)):
			m.State, m.Note = messageStopped, stoppedNote
		case failure != nil:
			m.State, m.Note = messageNew, "The agent failed before it was done with this message."
		case ok:
			m.State, m.Reply = messageAnswered, reply
		default:
			m.State, m.Note = messageUnanswered, "The agent wrote no reply to this message."
			if general != "" {
				m.Note = general
			} else if problem[m.ID] != "" {
				m.Note = problem[m.ID]
			}
		}
	}
	// The outcome stays on the page even when it can't be saved.
	return c.save()
}

// feedback is what the agent of ph is told about the messages it works on, ""
// when there are none.
func (c *chatStore) feedback(ph kickoff.Phase) string {
	var out []string
	for _, m := range c.list {
		if m.State == messageSending && m.Step == ph {
			out = append(out, m.forAgent(c.layout))
		}
	}
	return strings.Join(out, "\n\n")
}

// forAgent is the message with its number and what it is about.
func (m message) forAgent(l kickoff.Layout) string {
	where := "on the prototype as a whole"
	switch useCase := kickoff.UseCaseOf(m.Step); {
	case useCase != "":
		where = "on the " + strings.TrimPrefix(string(m.Step), useCase+"/") + " of " + useCase
	case drawnStep(m.Step):
		where = "on " + kickoff.ReviewFiles(l, m.Step)[0]
	case m.Page != "":
		where = "on " + kickoff.PrototypeDir + "/" + m.Page + m.Query
	}
	var parts []string
	for _, t := range m.Targets {
		switch {
		case drawnStep(m.Step):
			parts = append(parts, fmt.Sprintf("the part %q", t.Label))
		case t.Element == "":
			parts = append(parts, fmt.Sprintf("at %.0f%% from the left and %.0f%% from the top of the image", t.X*100, t.Y*100))
		case t.Label == "":
			parts = append(parts, "element `"+t.Element+"`")
		default:
			parts = append(parts, fmt.Sprintf("element `%s` with the text %q", t.Element, t.Label))
		}
	}
	if len(parts) > 0 {
		where += ", " + strings.Join(parts, " and ")
	}
	return fmt.Sprintf("Message %d, %s:\n> %s", m.ID, where, strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\n> "))
}

// replyInstructions tells the agent how to answer the messages. They are in
// the feedback itself, so a continued session has them too.
const replyInstructions = "Apply every message above. Then write a short reply to each one to `" + kickoff.AgentReplies +
	"`, the only file besides your own output you may write. Create it as one JSON object with the number of each message as the key and your reply as the value, for example `{\"4\": \"The button is blue now.\"}`. " +
	"A reply is one or two sentences of plain text for the reviewer, in the language of the message: what you changed, or why you did not. " +
	"The reviewer may send more messages while you work: apply those too, and put your replies to them in the same file."

// duringRun is a message as an agent gets it that is already at work.
func (m message) duringRun(l kickoff.Layout) string {
	return "The reviewer sent this while you work. Apply it too, together with what you are doing.\n\n" + m.forAgent(l) + "\n\n" + replyInstructions
}

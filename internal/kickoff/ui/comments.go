package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// States of a comment on the mockups.
const (
	commentNew        = kickoff.CommentNew     // not sent yet; it can be edited and deleted
	commentSending    = kickoff.CommentSending // the agent is working on it
	commentAnswered   = "answered"             // the agent replied
	commentUnanswered = "unanswered"           // sent, but there is no usable reply
	commentResolved   = "resolved"             // the user is done with it
)

// Limits of what a comment and a reply hold, in characters.
const (
	maxCommentText = 10000
	maxPlace       = 2000
	maxReplyText   = 2000
	maxComments    = 1000
)

// comment is one point of feedback on the mockups, as the page shows it and as
// kickoff.MockupComments keeps it. Its ID is the number on its pin and is
// never used again.
type comment struct {
	ID   int    `json:"id"`
	Text string `json:"text"`
	// Page is the mockup's file, relative to the mockups folder, and Query the
	// rest of its address, e.g. "?state=empty". Empty for a general comment.
	Page  string `json:"page,omitempty"`
	Query string `json:"query,omitempty"`
	// Element is a CSS selector, empty for a position on an image. Label is
	// the element's own text. X and Y are the place inside the element or
	// image, from 0 to 1.
	Element string  `json:"element,omitempty"`
	Label   string  `json:"label,omitempty"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	After   int     `json:"after,omitempty"` // the earlier comment it follows

	State string `json:"state"`
	Reply string `json:"reply,omitempty"`
	Note  string `json:"note,omitempty"` // why it has no reply, or is sent again
}

// commentStore is the comment list of the page and its file. The session's
// lock guards it.
type commentStore struct {
	layout kickoff.Layout
	next   int
	list   []comment
	saved  []byte // the file as it was last read or written, nil without one
	busy   bool   // an agent runs, so a change of the file can be the agent's
}

type commentsFile struct {
	Next     int       `json:"next"`
	Comments []comment `json:"comments"`
}

// maxID is far above any real comment number, so the next one always fits.
const maxID = 1 << 30

const interrupted = "Kickoff ended before the agent was done with this comment. The next Send sends it again."

// loadComments reads the comments an earlier run kept. The ones it had sent
// without getting to the end of the round can be sent again.
func loadComments(l kickoff.Layout) (*commentStore, error) {
	c := &commentStore{layout: l, next: 1}
	data, err := kickoff.ReadMockupComments(l)
	if err == nil && data == nil {
		return c, nil
	}
	var f commentsFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	unreadable := func(err error) error {
		return fmt.Errorf("read the comments on the mockups: %w (repair %s, or delete it to go on without them)", err, kickoff.MockupComments)
	}
	switch {
	case err != nil:
	case f.Comments == nil:
		err = errors.New("it holds no list of comments")
	case len(f.Comments) > maxComments:
		err = fmt.Errorf("it holds more than %d comments", maxComments)
	case f.Next < 0 || f.Next > maxID+1:
		err = errors.New("its next number is not usable")
	}
	if err != nil {
		return nil, unreadable(err)
	}
	c.saved = data
	for _, m := range f.Comments {
		// The file can come from a clone, so it has to hold the same as what the
		// page accepts.
		if _, twice := c.find(m.ID); twice == nil {
			err = errors.New("the number is used twice")
		} else if utf8.RuneCountInString(m.Reply) > 2*maxReplyText || utf8.RuneCountInString(m.Note) > 2*maxReplyText {
			err = errors.New("the reply is too long")
		} else if !slices.Contains([]string{commentNew, commentSending, commentAnswered, commentUnanswered, commentResolved}, m.State) || m.ID < 1 || m.ID > maxID || m.After < 0 {
			err = errors.New("unknown state or number")
		} else {
			err = m.check()
		}
		if err != nil {
			return nil, unreadable(fmt.Errorf("comment %d: %w", m.ID, err))
		}
		if m.State == commentSending {
			m.State, m.Note = commentNew, interrupted
		}
		c.list = append(c.list, m)
		c.next = max(c.next, m.ID+1)
	}
	c.next = max(c.next, f.Next)
	return c, nil
}

// refresh reads the list again when something else changed the file, such as a
// git pull or kickoff itself, which removes it when the mockups are approved or
// started again. The file is the truth, so the page never writes over a
// version it has not read.
func (c *commentStore) refresh() (changed bool, err error) {
	data, err := kickoff.ReadMockupComments(c.layout)
	if err != nil {
		return false, fmt.Errorf("read the comments on the mockups: %w", err)
	}
	if (data == nil) == (c.saved == nil) && bytes.Equal(data, c.saved) {
		return false, nil
	}
	if c.busy {
		return false, fmt.Errorf("something other than this page changed %s while the agent works. Try again when the agent is done", kickoff.MockupComments)
	}
	now, err := loadComments(c.layout)
	if err != nil {
		return false, err
	}
	now.next = max(now.next, c.next)
	*c = *now
	return true, nil
}

// refuseChanged refuses to go on when something else changed the file. The
// list is up to date after it.
func (c *commentStore) refuseChanged() error {
	changed, err := c.refresh()
	if err == nil && changed {
		err = fmt.Errorf("%s was changed outside this page, e.g. by git pull. The page shows its comments now: check them, then do it again", kickoff.MockupComments)
	}
	return err
}

// change applies f to a copy of the list and saves it. When f or the saving
// fails, nothing changes.
func (c *commentStore) change(f func(*commentStore) error) error {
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

func (c *commentStore) save() error {
	list := c.list
	if list == nil {
		list = []comment{}
	}
	data, err := json.MarshalIndent(commentsFile{c.next, list}, "", "  ")
	if err == nil {
		data = append(data, '\n')
		err = kickoff.WriteMockupComments(c.layout, data)
	}
	if err != nil {
		return fmt.Errorf("save the comments on the mockups: %w", err)
	}
	c.saved = data
	return nil
}

func (c *commentStore) find(id int) (*comment, error) {
	for i := range c.list {
		if c.list[i].ID == id {
			return &c.list[i], nil
		}
	}
	return nil, fmt.Errorf("there is no comment %d", id)
}

// unsent finds a new comment, which is the only kind that can be changed.
func (c *commentStore) unsent(id int) (*comment, error) {
	m, err := c.find(id)
	if err == nil && m.State != commentNew {
		err = fmt.Errorf("comment %d was already sent: comment again instead", id)
	}
	return m, err
}

func (c *commentStore) ids(state string) []int {
	var out []int
	for _, m := range c.list {
		if m.State == state {
			out = append(out, m.ID)
		}
	}
	return out
}

func (c *commentStore) add(m comment) error {
	if len(c.list) >= maxComments {
		return fmt.Errorf("there are already %d comments", maxComments)
	}
	if err := m.check(); err != nil {
		return err
	}
	if m.After != 0 {
		if _, err := c.find(m.After); err != nil {
			return err
		}
	}
	m.ID, m.State = c.next, commentNew
	c.next++
	c.list = append(c.list, m)
	return nil
}

// check refuses a comment without text, and a place no mockup page can give.
func (m *comment) check() error {
	m.Text = strings.TrimSpace(m.Text)
	switch {
	case m.Text == "":
		return errors.New("write a comment first")
	case utf8.RuneCountInString(m.Text) > maxCommentText:
		return fmt.Errorf("a comment can be at most %d characters long", maxCommentText)
	case m.Page == "":
		if m.Query != "" || m.Element != "" || m.Label != "" || m.X != 0 || m.Y != 0 {
			return errors.New("the comment names a place but no page")
		}
		return nil
	}
	for _, s := range []string{m.Page, m.Query, m.Element, m.Label} {
		if utf8.RuneCountInString(s) > maxPlace || strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("the comment's place is too long or unreadable")
		}
	}
	if !fs.ValidPath(m.Page) || strings.Contains(m.Page, `\`) || m.Query != "" && !strings.ContainsAny(m.Query[:1], "?#") {
		return fmt.Errorf("%q is not a page of the mockups", m.Page+m.Query)
	}
	for _, v := range []float64{m.X, m.Y} {
		if math.IsNaN(v) || v < 0 || v > 1 {
			return errors.New("the comment's position is outside its element")
		}
	}
	return nil
}

// send marks every unsent comment, after adding text as a general one, as with
// the agent.
func (c *commentStore) send(text string) error {
	return c.change(func(c *commentStore) error {
		if strings.TrimSpace(text) != "" {
			if err := c.add(comment{Text: text}); err != nil {
				return err
			}
		}
		ids := c.ids(commentNew)
		if len(ids) == 0 {
			return errors.New("write a comment first")
		}
		c.mark(ids)
		return nil
	})
}

// keep saves what the user typed and did not save yet as unsent comments: the
// open comment box, if any, and the box for a general comment.
func (c *commentStore) keep(box *commentRequest, text string) error {
	if box != nil && box.Action != "add" && box.Action != "edit" {
		return fmt.Errorf("%q can't be done with an open comment", box.Action)
	}
	if box == nil && strings.TrimSpace(text) == "" {
		return nil
	}
	return c.change(func(c *commentStore) error {
		if box != nil {
			if err := c.do(*box); err != nil {
				return err
			}
		}
		if strings.TrimSpace(text) == "" {
			return nil
		}
		return c.add(comment{Text: text})
	})
}

// sendAgain marks the comments of a failed round that still exist.
func (c *commentStore) sendAgain(ids []int) error {
	return c.change(func(c *commentStore) error {
		c.mark(ids)
		return nil
	})
}

func (c *commentStore) mark(ids []int) {
	for i := range c.list {
		if m := &c.list[i]; m.State == commentNew && slices.Contains(ids, m.ID) {
			m.State, m.Note = commentSending, ""
		}
	}
}

// feedback is what the agent is told about the comments it works on, "" when
// there are none.
func (c *commentStore) feedback() string {
	var out []string
	for _, m := range c.list {
		if m.State != commentSending {
			continue
		}
		where := "on the mockups as a whole"
		if m.Page != "" {
			where = "on " + kickoff.MockupsDir + "/" + m.Page + m.Query
			if m.Element == "" {
				where += fmt.Sprintf(", at %.0f%% from the left and %.0f%% from the top of the image", m.X*100, m.Y*100)
			} else {
				where += ", element `" + m.Element + "`"
				if m.Label != "" {
					where += fmt.Sprintf(" with the text %q", m.Label)
				}
			}
		}
		text := fmt.Sprintf("Comment %d, %s:\n%s", m.ID, where, quoted(m.Text))
		if before, err := c.find(m.After); err == nil {
			text += fmt.Sprintf("\nIt follows comment %d:\n%s", before.ID, quoted(before.Text))
			if before.Reply != "" {
				text += "\nYour reply to that was:\n" + quoted(before.Reply)
			}
		}
		out = append(out, text)
	}
	return strings.Join(out, "\n\n")
}

func quoted(text string) string {
	return "> " + strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\n> ")
}

// replyInstructions tells the agent how to answer the comments. They are in
// the feedback itself, so a continued session has them too.
const replyInstructions = "Apply every comment above. Then write a short reply to each one to `" + kickoff.MockupReplies +
	"`, the only file outside `" + kickoff.MockupsDir + "/` you may write. Create it as one JSON object with the number of each comment as the key and your reply as the value, for example `{\"4\": \"The button is blue now.\"}`. " +
	"A reply is one or two sentences of plain text for the reviewer, in the language of the comment: what you changed, or why you did not."

// roundDone stores the outcome of the round: the replies, or that it failed
// and the comments can be sent again.
func (c *commentStore) roundDone(failure error) error {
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
		if m.State != commentSending {
			continue
		}
		reply, ok := replies[m.ID]
		switch {
		case failure != nil:
			m.State, m.Note = commentNew, "The agent failed before it was done with this comment. The next Send sends it again."
		case ok:
			m.State, m.Reply = commentAnswered, reply
		default:
			m.State, m.Note = commentUnanswered, "The agent wrote no reply to this comment."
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

// parseReplies reads the agent's replies by comment number. It returns why a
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
			continue // no comment has that number
		}
		text, ok := value.(string)
		text = strings.TrimSpace(text)
		if !ok || text == "" {
			problems[id] = "The agent's reply to this comment is empty or not text."
			continue
		}
		if r := []rune(text); len(r) > maxReplyText {
			text = string(r[:maxReplyText]) + " ... (cut off)"
		}
		replies[id] = text
	}
	return replies, problems, nil
}

// commentRequest is what the page posts to change the list.
type commentRequest struct {
	Action  string  `json:"action"` // add, edit, delete or resolve
	ID      int     `json:"id"`
	Text    string  `json:"text"`
	Page    string  `json:"page"`
	Query   string  `json:"query"`
	Element string  `json:"element"`
	Label   string  `json:"label"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	After   int     `json:"after"`
}

func (c *commentStore) apply(r commentRequest) error {
	return c.change(func(c *commentStore) error { return c.do(r) })
}

// do is one change of the list; change saves it.
func (c *commentStore) do(r commentRequest) error {
	switch r.Action {
	case "add":
		return c.add(comment{Text: r.Text, Page: r.Page, Query: r.Query, Element: r.Element, Label: r.Label, X: r.X, Y: r.Y, After: r.After})
	case "edit":
		m, err := c.unsent(r.ID)
		if err != nil {
			return err
		}
		m.Text = r.Text
		return m.check()
	case "delete":
		if _, err := c.unsent(r.ID); err != nil {
			return err
		}
		c.list = slices.DeleteFunc(c.list, func(m comment) bool { return m.ID == r.ID })
		return nil
	case "resolve":
		m, err := c.find(r.ID)
		if err != nil {
			return err
		}
		if m.State != commentAnswered && m.State != commentUnanswered {
			return fmt.Errorf("comment %d can't be resolved: the agent is not done with it", r.ID)
		}
		m.State = commentResolved
		return nil
	}
	return fmt.Errorf("%q can't be done with a comment", r.Action)
}

// postComment changes the comment list. It never answers the open question:
// only postAnswer does.
func (s *server) postComment(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	var req commentRequest
	if err := dec.Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "unreadable comment: "+err.Error())
		return
	}
	if err := s.session.changeComments(req); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *session) changeComments(r commentRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.view.Mockups == nil {
		return errors.New("the page does not show the mockups now, so their comments can't be changed")
	}
	err := s.comments.apply(r)
	if s.view.CommentsFile != "" && s.view.Status == statusWaiting && err == nil && !slices.Contains(s.view.Unfinished, s.view.CommentsFile) {
		s.view.Unfinished = append(slices.Clone(s.view.Unfinished), s.view.CommentsFile)
		slices.Sort(s.view.Unfinished)
	}
	s.showComments() // also after an error: the file may have been changed elsewhere
	return err
}

// showComments puts the comments on the page. The caller holds the lock.
func (s *session) showComments() {
	s.view.Comments = slices.Clone(s.comments.list)
	s.bump()
}

// syncComments forgets the comments kickoff removed.
func (s *session) syncComments() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.comments.refresh(); err != nil {
		return err
	}
	s.showComments()
	return nil
}

// refuseUnsent keeps an approval from leaving comments behind that the agent
// did not work on.
func (c *commentStore) refuseUnsent() error {
	switch n := len(c.ids(commentNew)) + len(c.ids(commentSending)); n {
	case 0:
		return nil
	case 1:
		return errors.New("1 comment was not sent. Send it, or delete it to approve")
	default:
		return fmt.Errorf("%d comments were not sent. Send them, or delete them to approve", n)
	}
}

// beginRun prepares a run of any agent.
func (s *session) beginRun() error {
	if err := s.syncComments(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.comments.busy = true
	return nil
}

// guardComments puts the page's own comments back when something else changed
// the file while an agent ran.
func (s *session) guardComments() (changed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.comments.guard()
}

func (c *commentStore) guard() (changed bool, err error) {
	return kickoff.RestoreMockupComments(c.layout, c.saved)
}

// beginRound prepares a run of the mockup agent and returns its feedback, with
// how to reply when it works on comments.
func (s *session) beginRound(feedback string, sent []int) (string, error) {
	if err := kickoff.PrepareReplies(s.layout); err != nil {
		return "", err
	}
	if len(sent) > 0 {
		feedback += "\n\n" + replyInstructions
	}
	return feedback, nil
}

// sending is the numbers of the comments the agent has or gets next.
func (s *session) sending() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.comments.ids(commentSending)
}

// resend marks the comments of a failed round as with the agent again, and
// returns its feedback; "" when the user deleted them all.
func (s *session) resend(ids []int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.comments.sendAgain(ids); err != nil {
		return "", err
	}
	s.showComments()
	return s.comments.feedback(), nil
}

// endRun ends the run of any agent, also one that failed before it started:
// the comments it had get their replies, or can be sent again. Its work is done
// or failed already, so a list that can't be saved is said and fails nothing.
func (s *session) endRun(failure error) {
	s.mu.Lock()
	var problems []error
	c, sending := s.comments, false
	if c.busy {
		changed, err := c.guard()
		if err == nil && changed {
			err = fmt.Errorf("%s was changed while the agent ran. The page put its own comments back; the other version is in %s", kickoff.MockupComments, kickoff.MockupCommentsAside)
		}
		problems = append(problems, err)
		sending = len(c.ids(commentSending)) > 0
	} else {
		// No agent ran, so a changed file is the user's: it is read, and its
		// comments can be sent.
		_, err := c.refresh()
		problems = append(problems, err)
		sending = err == nil && len(c.ids(commentSending)) > 0
	}
	c.busy = false
	if sending {
		if err := c.roundDone(failure); err != nil {
			problems = append(problems, fmt.Errorf("%w. The page shows them, with the replies of this round, as long as this command runs", err))
		}
	}
	s.showComments()
	s.mu.Unlock()
	if err := errors.Join(problems...); err != nil {
		fmt.Fprintf(s.out, "Warning: %v.\n", err)
	}
}

// unsend makes comments sendable again that no agent got, because the run
// failed between Send and the agent.
func (s *session) unsend(failure error) {
	if len(s.sending()) > 0 {
		s.endRun(failure)
	}
}

// shownMockups lists the mockups to look at while the agent works, nil when
// there are none yet.
func shownMockups(l kickoff.Layout) ([]mockup, error) {
	pages, err := mockupFiles(l)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(pages) == 0 {
		return nil, nil
	}
	return pages, err
}

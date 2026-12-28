// Package ui is the review page of `gh optivem kickoff`: a local web page
// that answers kickoff's checkpoints instead of the terminal. It depends on
// package kickoff, never the other way round: the flow, the approvals and the
// commits stay there, and this package only shows what to review and passes
// the answer on.
package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

// Statuses of a view.
const (
	statusRunning = "running" // an agent or a commit is busy
	statusWaiting = "waiting" // the user's answer is needed
	statusFailed  = "failed"  // something failed; the user can try again
	statusStopped = "stopped" // the command ended for the user to continue later
	statusDone    = "done"    // every step is approved; the user can go back to one
)

// Answers the page sends.
const (
	answerApprove  = "approve"
	answerFeedback = "feedback" // the queued messages, only through postMessage
	answerDescribe = "describe"
	answerRetry    = "retry"
	answerYes      = "yes"
	answerNo       = "no"
	answerZip      = "zip" // a picked file, only through postMockups
	answerStop     = "stop"
	answerCommit   = "commit"     // "Commit and stop"
	answerOver     = "start-over" // "Start the prototype again"
)

// step is one kickoff phase in the page's progress bar.
type step struct {
	Phase  kickoff.Phase `json:"phase"`
	Title  string        `json:"title"`
	Status string        `json:"status"` // done, waiting, running, failed or todo
	Detail string        `json:"detail,omitempty"`
	// LeftOut is true for the full prototype while the user has not chosen it.
	LeftOut bool `json:"leftOut,omitempty"`
	// Who approved it before this run, and when (RFC 3339).
	ApprovedBy string `json:"approvedBy,omitempty"`
	ApprovedAt string `json:"approvedAt,omitempty"`
}

// entry is one thing that happened in this run.
type entry struct {
	Phase kickoff.Phase `json:"phase,omitempty"` // the step it belongs to; "" is before the first or after the last
	At    int64         `json:"at"`              // Unix ms
	Text  string        `json:"text"`
	Error bool          `json:"error,omitempty"`
}

// doc is a text file to review.
type doc struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

// prototype is a page or image to try, as the page's list shows it.
type prototypePage struct {
	File  string `json:"file"`            // relative to the prototype address
	Title string `json:"title"`           // the file when the page has no title
	Group string `json:"group"`           // the kind of user it is for
	Start bool   `json:"start,omitempty"` // shown first
}

// view is everything the page shows, as one JSON object.
type view struct {
	Version int    `json:"version"` // rises with every change
	Ask     int    `json:"ask"`     // identifies the open question; an answer names it
	Status  string `json:"status"`
	Steps   []step `json:"steps"`
	flowView
	reopening

	Project string `json:"project"` // the folder's name
	Branch  string `json:"branch"`  // "" when it is not known

	Phase   kickoff.Phase `json:"phase,omitempty"`
	Agent   string        `json:"agent,omitempty"`   // the agent that is running
	Started int64         `json:"started,omitempty"` // when it started (Unix ms)
	agentWork
	Error  string `json:"error,omitempty"`
	Halted bool   `json:"halted,omitempty"` // it did not fail: the user stopped the agent
	// BadProgress says that ProgressFile could not be used: trying again helps
	// only after the file is changed, and what is approved is not known.
	BadProgress bool `json:"badProgress,omitempty"`
	// Chat says that the step's agent takes messages now, also while it works.
	Chat bool `json:"chat,omitempty"`

	Describe bool `json:"describe,omitempty"` // no description yet: ask for one
	startView
	Commits bool     `json:"commits,omitempty"` // an approval also commits
	Files   []string `json:"files,omitempty"`   // what an approval commits; when all is approved, what the user has to commit
	// Unfinished is what "Commit and stop" commits; ChatFile is added to it when
	// the user typed a message and did not send it.
	Unfinished []string `json:"unfinished,omitempty"`
	ChatFile   string   `json:"chatFile,omitempty"`
	Docs       []doc    `json:"docs,omitempty"`
	// Short is the approved short narrative, at the final one: the page
	// highlights what was added since.
	Short string `json:"short,omitempty"`
	descriptionView
	diagramPages
	contextView
	// Mark changes with the content of Prototype or Docs.
	Mark string `json:"mark,omitempty"`
	// Written are the use cases that are written already, at the diagram: kickoff
	// leaves them as they are.
	Written []string `json:"written,omitempty"`
	useCaseStates
	// Next is what to do after kickoff, when every step is approved.
	Next      *kickoff.Next   `json:"next,omitempty"`
	Prototype []prototypePage `json:"prototype"` // in the order of the list, a group's pages together; null when they are not shown
	routesView
	Question string `json:"question,omitempty"` // a yes/no question of the flow
	AskZip   bool   `json:"askZip,omitempty"`   // pick a zip with the user's own mockups
	MaxZip   int64  `json:"maxZip,omitempty"`   // how large it may be, in bytes
	// Replaces says that there is a prototype, so the terminal takes others only
	// with --redo prototype --from-scratch.
	Replaces bool `json:"replaces,omitempty"`
	// StartOver says that the question belongs to "Start the prototype again":
	// "stop" goes back to the review.
	StartOver bool   `json:"startOver,omitempty"`
	Notes     string `json:"notes,omitempty"` // what to know before answering, e.g. the files a yes deletes

	PrototypeURL string    `json:"prototypeUrl"`
	Messages     []message `json:"messages,omitempty"` // to the agent, of every step
	Log          []entry   `json:"log"`
	PrototypeSet int       `json:"prototypeSet,omitempty"` // rises when the prototype was started again
}

// request is one answer of the user, as the page posts it.
type request struct {
	Ask    int    `json:"ask"`
	Answer string `json:"answer"`
	Text   string `json:"text"`
	// Fields are the answers of the description's fields; they become Text.
	Fields *kickoff.Description `json:"fields"`
	// Message is what is typed in the chat's box, for "Commit and stop".
	Message *messageRequest `json:"message"`
	// Step is what answerReopen changes, and Mark the content the page showed.
	Step kickoff.Phase `json:"step"`
	Mark string        `json:"mark"`
	// Ignore are the messages an approval leaves behind.
	Ignore []int `json:"ignore"`

	upload string // the saved file of answerZip
}

// errStale refuses an answer to a question that is no longer open, such as a
// second click or an old browser tab.
var errStale = errors.New("this question was already answered; the page now shows the current step")

// errStopped ends a run in which the user pressed Stop where kickoff itself
// has no stop answer.
var errStopped = errors.New("stopped on the review page")

// pending is the question that waits for the user. check refuses an answer,
// and may change the view when the reviewed files changed.
type pending struct {
	check  func(v *view, r request) error
	answer chan request
}

// session connects one kickoff run to the page. The flow's goroutine calls it
// to ask; the HTTP handlers read its view and hand in the answers.
type session struct {
	layout  kickoff.Layout
	flow    flow
	commits bool // approvals of this run also commit
	// committer tells which files are not committed; nil in a run without git.
	committer kickoff.Committer
	out       io.Writer

	mu        sync.Mutex
	view      view
	changed   chan struct{} // closed on every change of view
	delivered int           // the newest version a browser received
	pending   *pending
	said      string        // the output since the last answer or agent
	at        kickoff.Phase // the step the flow works on; "" is none
	chat      *chatStore
	agent     clauderun.Deliverer     // takes messages for the running agent, nil when none runs
	halt      context.CancelCauseFunc // stops the running agent, nil when none runs
	stopping  bool                    // the user stopped the running agent, and it did not end yet
	uploads   []string                // the picked zips that are still on disk

	// delivery is locked, before mu, while a message goes to a running agent or
	// is taken back from it.
	delivery sync.Mutex

	// What the current attempt already did; only the flow's goroutine uses it.
	stopped      bool     // the user pressed Stop
	commit       bool     // it was "Commit and stop"
	declined     bool     // the last thing that happened was a "no"
	approved     bool     // the last thing that happened was an approval
	asked        bool     // a checkpoint or an agent was reached: the inputs are saved
	agentRan     bool     // --redo and --feedback were used
	feedback     string   // the feedback the next agent run gets
	reserved     reserved // feedback only for one step's agent
	startingOver bool     // the questions of "Start the prototype again" or "Redo everything" are asked
	everything   bool     // they are those of "Redo everything"
	closed       bool     // the user closed kickoff with every step approved
	last         *lastRun // an agent run whose output the user has not reviewed

	// The approvals recorded before this run, also of steps that wait for an
	// earlier one.
	earlier map[kickoff.Phase]kickoff.Approval

	steps []step // as last read from the files, whatever the page shows as running

	product string // the name the description's field is filled in with

	works map[kickoff.Phase]agentWork // the last run at each step, once it ended; under mu

	stories storyReader // under mu
}

type lastRun struct {
	phase    kickoff.Phase
	feedback string
	other    string // the part of feedback that is no message
	sent     []int  // the messages it got
}

func newSession(l kickoff.Layout, f flow, prototypeURL string) (*session, error) {
	chat, err := loadChat(l)
	if err != nil {
		return nil, err
	}
	return &session{layout: l, flow: f, out: io.Discard, changed: make(chan struct{}), chat: chat, works: map[kickoff.Phase]agentWork{},
		view: view{flowView: f.flowView, Status: statusRunning, PrototypeURL: prototypeURL, Messages: chat.list, Project: projectName(l), Branch: branchOf(l)}}, nil
}

func projectName(l kickoff.Layout) string {
	root, err := filepath.Abs(l.Root)
	if err != nil {
		root = l.Root
	}
	return filepath.Base(root)
}

// branchOf is the current git branch, "" when there is none or git can't say.
func branchOf(l kickoff.Layout) string {
	out, err := exec.Command("git", "-C", l.Root, "branch", "--show-current").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Browser is how Run gets the page in front of the user.
type Browser struct {
	Open func(url string) error
	// Required keeps the page when it did not open: Run prints its address and
	// waits. Otherwise Run then returns ErrNotOpened.
	Required bool
}

// ErrNotOpened says that the page did not open in the browser. Kickoff has not
// started then, so the caller can ask in the terminal instead.
var ErrNotOpened = errors.New("the review page did not open in the browser")

// openWait is how long the browser has to load the page; a variable for tests.
var openWait = 10 * time.Second

// Run runs kickoff with its checkpoints on a local page, which it opens in
// browser. It returns when kickoff failed or the user stopped it, or with
// ErrNotOpened.
func Run(ctx context.Context, o kickoff.Options, browser Browser) error {
	return runPage(ctx, o, browser, kickoffFlow())
}

// runPage runs f with its checkpoints on the page.
func runPage(ctx context.Context, o kickoff.Options, browser Browser, f flow) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	srv, err := startServer(o.Layout, f, cancel)
	if err != nil {
		return err
	}
	defer srv.close()
	if f.UseCase == "" {
		srv.session.readStoriesFrom(ctx, o.Publisher)
		if err := kickoff.RemoveOldMockupsUploads(o.Layout); err != nil {
			fmt.Fprintf(o.Stdout, "Warning: a zip an earlier run left behind is still there: %v.\n", err)
		}
	}
	if !browser.Required {
		fmt.Fprintln(o.Stdout, "Opening the review page in your browser ...")
		if err := srv.waitLoaded(ctx, browser.Open); err != nil {
			return err
		}
	}
	fmt.Fprintf(o.Stdout, "Review page (only on this computer): %s\nLeave this command running while you use it. If you close the page, open the address again. Ctrl+C stops %s; approved steps are kept.\n", srv.url, strings.ToLower(f.name))
	if browser.Required {
		if err := browser.Open(srv.url); err != nil {
			fmt.Fprintf(o.Stdout, "The browser did not open (%v): open the address above yourself.\n", err)
		}
	}
	return srv.session.run(ctx, o)
}

// run repeats kickoff until the user stops it: a failure is shown
// on the page, where the user can try again.
func (s *session) run(ctx context.Context, o kickoff.Options) error {
	out, agents := o.Stdout, o.Agents
	o.Stdout = io.MultiWriter(out, logWriter{s})
	s.out = o.Stdout
	o.Interactive, o.Stdin = false, nil // the terminal is asked nothing
	o.Reviewer = s
	o.Agents = shownAgents{s, agents}
	o.Description.Prompt = func() (string, error) { return s.describe(ctx) }
	o.AskExisting = func() (bool, bool, error) { return s.askExisting(ctx) }
	o.CompleteDraft = func(d kickoff.Description) (kickoff.Description, bool, error) { return s.completeDraft(ctx, d) }
	o.MockupsPath = func() (kickoff.MockupsSource, error) { return s.prototypeZip(ctx) }
	o.StartedOver = s.startedOver
	o.OnPhase = s.setPhase
	o.Finished = func(ctx context.Context) (kickoff.Reply, error) { return s.finished(ctx, o) }
	o.Confirm = func(question string) (bool, error) { return s.yesNo(ctx, question) }
	s.commits, s.committer = o.Commits != nil && !o.NoCommit, o.Commits
	s.product = o.ProductName
	s.keepFeedback(o.Redo, o.Feedback)
	s.fillSteps()
	var err error
	for {
		if err == nil {
			s.setPhase("")
			err = s.flow.run(ctx, o)
		}
		switch {
		case ctx.Err() != nil:
			return context.Cause(ctx) // stopped, or the page's server failed
		case s.stopped && (err == nil || errors.Is(err, errStopped)), s.declined && err == nil:
			if s.flow.UseCase == "" { // use-case says it itself
				fmt.Fprintln(out, "Stopped. Run `gh optivem kickoff` again to continue at the same step.")
			}
			if s.commit { // what was committed, or that nothing was
				s.finish(statusStopped, s.saidSoFar())
			} else {
				s.finish(statusStopped, "")
			}
			return nil
		case err == nil:
			if s.flow.UseCase == "" {
				fmt.Fprintln(out, "Closed. Run `gh optivem kickoff` to open it again at any time.")
			}
			s.finish(statusStopped, "")
			return nil
		}
		s.unsend(err)
		if errors.Is(err, errHalted) {
			s.record("You stopped the agent.", false)
			if refused := (kickoff.RefusedUseCases{}); errors.As(err, &refused) {
				s.record(refused.Error(), true)
			}
			made, madeErr := s.madeBefore()
			if madeErr == nil && made { // there is something to review
				s.last = nil
				o, err = s.nextAttempt(o)
				continue
			}
			err = errors.Join(err, madeErr)
		} else {
			fmt.Fprintf(out, "%s failed: %v\nTry again or stop on the review page.\n", s.flow.name, err)
			s.record(err.Error(), true)
		}
		retry, askErr := s.askRetry(ctx, err)
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if askErr != nil {
			return askErr
		}
		if !retry {
			s.finish(statusStopped, "")
			if errors.Is(err, errHalted) {
				return nil
			}
			return err
		}
		next, prepErr := s.nextAttempt(o)
		if prepErr != nil {
			if errors.Is(err, errHalted) {
				// A failure now, no stop: the page says why and waits for the user,
				// and ask doesn't start the agent for the waiting messages again.
				err = prepErr
			} else {
				err = errors.Join(err, prepErr) // shown on the page, to try again
			}
			continue
		}
		o, err = next, nil
	}
}

// madeBefore reports whether the step whose agent was stopped has output to
// review, from an earlier run of the agent.
func (s *session) madeBefore() (bool, error) {
	if s.last == nil {
		return false, nil
	}
	if s.flow.UseCase != "" {
		return kickoff.UseCaseStepUsable(s.layout, s.last.phase)
	}
	prog, err := kickoff.LoadProgress(s.layout)
	if err != nil {
		return false, err
	}
	st, err := kickoff.Detect(s.layout, prog)
	if err != nil {
		return false, err
	}
	return st.Status(s.last.phase).Generated, nil
}

// nextAttempt drops the inputs the failed attempt already used, and runs the
// agent whose output nobody reviewed again, with the same feedback.
func (s *session) nextAttempt(o kickoff.Options) (kickoff.Options, error) {
	if s.asked {
		o.Description.Text, o.Description.File, o.Mockups, o.MockupsAsIs = "", "", "", false
		if o.FromScratch { // the prototype was already started again
			o.Redo, o.FromScratch, o.Yes = "", false, false
		}
	}
	if s.agentRan {
		o.Redo, o.Feedback = "", ""
	}
	o.MockupsAsked = false
	if s.last != nil {
		o.Redo, o.Feedback = s.last.phase, s.last.feedback
		// Before them kickoff asks nothing again that the user has answered.
		o.MockupsAsked = s.waiting(s.last.phase)
		messages, err := s.takeQueued(s.last.phase, s.last.sent)
		if err != nil {
			return o, err
		}
		if len(s.last.sent) > 0 || messages != "" {
			// The text of its messages is in messages; other feedback, from the
			// command line, is not repeated by them.
			o.Feedback = strings.TrimSpace(s.last.other + "\n\n" + messages)
			if o.Feedback == "" { // all taken back meanwhile
				o.Redo = ""
			}
		}
	}
	// last stays until a review or the next agent, so a failure before the agent
	// starts loses nothing.
	s.asked, s.agentRan, s.stopped, s.startingOver = false, false, false, false
	s.keepFeedback(o.Redo, o.Feedback)
	return o, nil
}

// Review shows what ph holds and waits for the user's answer.
func (s *session) Review(ctx context.Context, r kickoff.Review) (kickoff.Reply, error) {
	// Kickoff asks about the step it just got an approval for only when the
	// files to commit changed meanwhile.
	s.mu.Lock()
	again := s.approved && s.view.Phase == r.Phase
	s.mu.Unlock()
	s.asked, s.last, s.stopped, s.commit, s.startingOver = true, nil, false, false, false // a commit that failed doesn't stop
	if r.Phase != kickoff.PhaseDescription {
		s.feedback = "" // the agent has used it
	}
	if err := s.syncChat(); err != nil {
		return kickoff.Reply{}, err
	}
	v, mark, err := s.reviewView(r)
	if err != nil {
		return kickoff.Reply{}, err
	}
	if again {
		v.Notes = "Nothing is approved yet: the files changed while you were reviewing. Check them, then answer again."
	}
	if r.Problem != "" {
		v.Notes = r.Problem
	}
	chats := r.Phase != kickoff.PhaseDescription
	answer, err := s.ask(ctx, v, func(shown *view, req request) error {
		whole := s.flow.UseCase == "" // the answers about all of kickoff
		commit := req.Answer == answerCommit && r.Commits && chats && whole
		if chats && req.Answer != answerStop {
			if err := s.chat.refuseChanged(); err != nil {
				shown.Messages = slices.Clone(s.chat.list)
				return err
			}
		}
		switch {
		case req.Answer == answerReopen:
			return s.checkReopen(shown, req, r.Phase)
		case req.Answer == answerStop && (chats || strings.TrimSpace(req.Text) == ""):
			return nil
		case req.Answer == answerRecognize && r.Recognize:
			return nil
		case req.Answer == answerOver && r.Phase == kickoff.PhasePrototype, req.Answer == answerEverything && chats && whole:
			return nil // it lists the files as they are then
		case req.Answer == answerFeedback && len(s.chat.ids(r.Phase, messageQueued)) > 0:
			return nil
		case req.Answer != answerApprove && req.Answer != answerStop && !commit:
			return fmt.Errorf("%q is not an answer to this step", req.Answer)
		}
		// Never approve, or overwrite, content the page did not show.
		now, nowMark, err := s.reviewView(r)
		if err != nil {
			return err
		}
		if nowMark != mark {
			mark, now.Mark = nowMark, nowMark
			now = keepRunData(now, *shown)
			now.Ask, now.Unfinished = shown.Ask+1, shown.Unfinished
			*shown = now
			return errors.New("the files changed since this page showed them: check the new version, then answer again")
		}
		if now.Notes != "" { // the page shows what was drawn, not the change by hand
			shown.Notes = now.Notes
			return errors.New(now.Notes)
		}
		if commit && req.Message != nil {
			err := s.chat.change(func(c *chatStore) error {
				m := req.Message.message(r.Phase, messageNew)
				m.Note = "Saved with “Commit and stop”, not sent."
				return c.add(m)
			})
			shown.Messages = slices.Clone(s.chat.list)
			return err
		}
		if req.Answer == answerApprove {
			shown.contextView = now.contextView // it can have changed on its own
			if blocks := now.Context.Blocks(); blocks != "" {
				return errors.New("this step can't be approved yet: " + blocks)
			}
		}
		if req.Answer == answerApprove && req.Message != nil {
			return errors.New("you wrote a message that was not sent. Send it, or clear it to approve")
		}
		if chats && req.Answer == answerApprove {
			return s.approveWithout(shown, r.Phase, req.Ignore)
		}
		if r.Phase != kickoff.PhaseDescription {
			return nil
		}
		if !sameDescription(req.Text, now.Docs[0].Text) {
			return kickoff.ReviseDescription(s.layout, req.Text)
		}
		if req.Answer == answerApprove { // the file can have been edited by hand
			return kickoff.ValidateDescription(now.Docs[0].Text)
		}
		return nil
	})
	if err != nil {
		return kickoff.Reply{}, err
	}
	switch answer.Answer {
	case answerApprove:
		s.approved = true
		return kickoff.Reply{Answer: kickoff.AnswerApprove}, nil
	case answerFeedback:
		if s.feedback, err = s.takeQueued(r.Phase, nil); err != nil {
			return kickoff.Reply{}, err
		}
		return kickoff.Reply{Answer: kickoff.AnswerFeedback, Feedback: s.feedback}, nil
	case answerRecognize:
		return kickoff.Reply{Answer: kickoff.AnswerRecognize}, nil
	case answerCommit:
		s.stopped, s.commit = true, true
		return kickoff.Reply{Answer: kickoff.AnswerCommitAndStop}, nil
	case answerOver, answerEverything, answerReopen:
		return s.goBack(answer)
	}
	s.stopped = true
	return kickoff.Reply{Answer: kickoff.AnswerStop}, nil
}

// reviewView is the view of a checkpoint, and a mark that changes with the
// reviewed content.
func (s *session) reviewView(r kickoff.Review) (view, string, error) {
	redrawn, err := kickoff.Redraw(s.layout, r.Phase) // the file can have been changed by hand
	if err != nil {
		return view{}, "", err
	}
	v, err := s.phaseView(r.Phase, statusWaiting)
	if err != nil {
		return view{}, "", err
	}
	v.Commits, v.Files, v.Unfinished, v.Notes = r.Commits, r.Files, r.Unfinished, redrawn
	if err := s.fillContent(&v); err != nil {
		return view{}, "", err
	}
	if r.Phase == kickoff.PhaseDiagram {
		if v.Written, err = kickoff.WrittenUseCases(s.layout); err != nil {
			return view{}, "", err
		}
	}
	if r.Phase != kickoff.PhaseDescription {
		v.Chat, v.ChatFile, v.Reopen = true, kickoff.ChatFile, true
	}
	return v, v.Mark, nil
}

// fillContent gives v what its step holds to look at.
func (s *session) fillContent(v *view) error {
	if s.flow.UseCase != "" {
		return s.fillUseCase(v)
	}
	var err error
	// The mark is taken before the content is read, so a change in between is
	// noticed at the answer.
	if v.Phase != kickoff.PhaseDescription {
		if v.Mark, err = kickoff.Fingerprint(s.layout, v.Phase); err != nil {
			return err
		}
	}
	for _, f := range kickoff.ReviewFiles(s.layout, v.Phase) {
		data, err := os.ReadFile(s.layout.Abs(f))
		if err != nil {
			return fmt.Errorf("read %s: %w", f, err)
		}
		v.Docs = append(v.Docs, doc{Path: f, Text: string(data)})
	}
	if v.contextView, err = checkedContext(s.layout, v.Phase); err != nil {
		return err
	}
	switch v.Phase {
	case kickoff.PhaseDescription:
		v.Mark, v.Fields = v.Docs[0].Text, kickoff.ParseDescription(v.Docs[0].Text)
	case kickoff.PhasePrototype:
		if v.Prototype, err = prototypePages(s.layout); err == nil {
			v.routesView, err = checkedRoutes(s.layout)
		}
	case kickoff.PhaseContext, kickoff.PhaseDiagram:
		c, err := kickoff.ReadSystemContext(s.layout)
		if err != nil {
			return err
		}
		if v.Phase == kickoff.PhaseContext {
			v.diagramPages = systemContextPages(c, v.Docs[0].Text)
		} else {
			v.diagramPages = diagramPagesOf(v.Docs[0].Text, c)
			if v.Existing, err = kickoff.ExistingUseCases(s.layout); err != nil {
				return err
			}
		}
	}
	return err
}

// fillMade is fillContent for a step whose agent runs or failed: it may have
// made nothing yet.
func (s *session) fillMade(v *view) error {
	if s.flow.UseCase != "" {
		return s.fillUseCase(v)
	}
	switch v.Phase {
	case kickoff.PhasePrototype:
		pages, err := prototypePages(s.layout)
		if errors.Is(err, fs.ErrNotExist) || err == nil && len(pages) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
	case kickoff.PhaseContext, kickoff.PhaseDiagram:
		if _, err := os.Stat(s.layout.Abs(kickoff.ReviewFiles(s.layout, v.Phase)[0])); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	default:
		return nil
	}
	return s.fillContent(v)
}

// describe asks for the product description when there is none yet.
func (s *session) describe(ctx context.Context) (string, error) {
	s.asked = true
	v, err := s.phaseView(kickoff.PhaseDescription, statusWaiting)
	if err != nil {
		return "", err
	}
	v.Describe, v.Fields = true, &kickoff.Description{Name: s.product}
	answer, err := s.ask(ctx, v, func(_ *view, r request) error {
		switch r.Answer {
		case answerStop:
			return nil
		case answerDescribe:
			return kickoff.ValidateDescription(r.Text)
		}
		return fmt.Errorf("%q is not an answer to this step", r.Answer)
	})
	if err != nil {
		return "", err
	}
	if answer.Answer == answerStop {
		s.stopped = true
		return "", errStopped
	}
	return answer.Text, nil
}

// yesNo asks a question of the flow about the user's mockups, with what the
// flow said just before it, such as the files it would delete.
func (s *session) yesNo(ctx context.Context, question string) (bool, error) {
	everything := s.startingOver && s.everything
	v, err := s.phaseView(s.phaseNow(), statusWaiting)
	if err != nil {
		return false, err
	}
	v.Question, v.Notes, v.StartOver, v.Everything = question, s.saidSoFar(), s.startingOver, everything
	answer, err := s.ask(ctx, v, only(answerYes, answerNo, answerStop))
	if err != nil {
		return false, err
	}
	if answer.Answer == answerStop && s.startingOver {
		return false, kickoff.ErrBack
	}
	if answer.Answer == answerStop {
		s.stopped = true
		// ErrBack too: a question kickoff has a way out of, as the one about the
		// user's own mockups, takes it and records the stop.
		return false, errors.Join(errStopped, kickoff.ErrBack)
	}
	s.declined = answer.Answer == answerNo
	return !s.declined, nil
}

// phaseNow is the step the flow works on.
func (s *session) phaseNow() kickoff.Phase {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at
}

func (s *session) saidSoFar() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.said)
}

// askRetry shows why the run failed, at the step that failed. The other steps
// are read again: the page may still show the one before it as running. When
// they can't be read, which may be the failure itself, they are as last read.
func (s *session) askRetry(ctx context.Context, failure error) (bool, error) {
	steps := s.steps
	if now, err := s.phaseView("", statusFailed); err == nil {
		steps = now.Steps
	}
	s.mu.Lock()
	v := view{Status: statusFailed, Phase: s.at, Agent: s.view.Agent, Error: failure.Error(), Halted: errors.Is(failure, errHalted), Steps: withStatus(steps, s.at, statusFailed)}
	s.mu.Unlock()
	v.Chat = s.last != nil && s.last.phase == v.Phase // its agent failed
	if err := s.fillMade(&v); err != nil {
		v.Prototype, v.Docs = nil, nil
		if !strings.Contains(v.Error, err.Error()) {
			v.Error += "\n" + err.Error()
		}
		failure = errors.Join(failure, err)
	}
	v.BadProgress = errors.As(failure, new(kickoff.ProgressFileError))
	answer, err := s.ask(ctx, v, only(answerRetry, answerStop))
	return answer.Answer == answerRetry, err
}

func only(answers ...string) func(*view, request) error {
	return func(_ *view, r request) error {
		for _, a := range answers {
			if r.Answer == a {
				return nil
			}
		}
		return fmt.Errorf("%q is not an answer to this step", r.Answer)
	}
}

// ask shows v and waits for an answer that check accepts.
func (s *session) ask(ctx context.Context, v view, check func(*view, request) error) (request, error) {
	s.declined, s.approved = false, false
	p := &pending{check: check, answer: make(chan request, 1)}
	var queuedErr error
	s.show(func(cur *view) {
		v.Ask = cur.Ask + 1
		*cur = keepRunData(v, *cur)
		cur.agentWork = s.works[v.Phase] // also after an answer that led back here
		s.pending = p
		if cur.Status == statusWaiting || cur.Halted { // what waited for the end of the last run
			queuedErr = s.startRound()
		}
	})
	if queuedErr != nil { // the messages stay, and the user can send them again
		fmt.Fprintf(s.out, "Warning: the waiting messages were not sent: %v.\n", queuedErr)
	}
	select {
	case r := <-p.answer:
		return r, nil
	case <-ctx.Done():
		return request{}, ctx.Err()
	}
}

// submit hands in an answer from the page.
func (s *session) submit(r request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Answer == answerFeedback {
		return fmt.Errorf("%q is not an answer to this step", r.Answer)
	}
	return s.submitLocked(r)
}

func (s *session) submitLocked(r request) error {
	if s.pending == nil || r.Ask != s.view.Ask {
		return errStale
	}
	if err := s.pending.check(&s.view, r); err != nil {
		s.bump()
		return err
	}
	s.pending.answer <- r
	s.pending, s.said = nil, ""
	// The question is gone until the flow shows what comes next. The content
	// stays while the agent works on it.
	next := view{Ask: s.view.Ask, Status: statusRunning, Phase: s.view.Phase, Steps: withStatus(s.view.Steps, s.view.Phase, statusRunning)}
	if r.Answer == answerFeedback || r.Answer == answerRecognize || r.Answer == answerRetry && s.view.Chat {
		next.Prototype, next.Docs, next.Short, next.Mark, next.Chat = s.view.Prototype, s.view.Docs, s.view.Short, s.view.Mark, true
		next.routesView, next.diagramPages = s.view.routesView, s.view.diagramPages
	}
	if r.Answer == answerReopen {
		s.showReopened(&next, r.Step)
	}
	s.view = keepRunData(next, s.view)
	s.bump()
	return nil
}

// finish shows the end of the run, with notes on it, and gives an open page a
// moment to get it.
func (s *session) finish(status, notes string) {
	s.fillSteps()
	var version int
	s.show(func(v *view) {
		*v = keepRunData(view{Ask: v.Ask, Status: status, Phase: v.Phase, Steps: v.Steps, Commits: s.commits, Notes: notes, reopening: reopening{Closed: s.closed}}, *v)
		v.Steps = withStatus(v.Steps, v.Phase, statusWaiting)
		version = v.Version + 1
	})
	deadline := time.After(3 * time.Second)
	for {
		s.mu.Lock()
		got, changed := s.delivered, s.changed
		s.mu.Unlock()
		if got >= version {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			return
		}
	}
}

// show changes the view and wakes every waiting page.
func (s *session) show(f func(v *view)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.view)
	s.bump()
}

func (s *session) bump() {
	s.view.Version++
	s.wake()
}

func (s *session) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// keepRunData copies what belongs to the whole run from cur to v.
func keepRunData(v, cur view) view {
	v.Version, v.Log, v.PrototypeURL, v.Messages = cur.Version, cur.Log, cur.PrototypeURL, cur.Messages
	v.Project, v.flowView = cur.Project, cur.flowView
	if v.Branch == "" {
		v.Branch = cur.Branch
	}
	v.PrototypeSet = cur.PrototypeSet
	if v.Phase == cur.Phase && v.Status != statusRunning { // a new run begins without the earlier steps
		v.agentWork = cur.agentWork
	}
	return v
}

// fillSteps gives a view that has no steps yet the detected ones. A failure to
// detect them is not lost: kickoff reads the same files and reports it.
func (s *session) fillSteps() {
	s.mu.Lock()
	have := len(s.view.Steps) > 0
	s.mu.Unlock()
	if have {
		return
	}
	if v, err := s.phaseView("", statusRunning); err == nil {
		s.show(func(cur *view) { cur.Steps = v.Steps })
	}
}

// phaseView is a view with the progress read from the files; ph gets status.
func (s *session) phaseView(ph kickoff.Phase, status string) (view, error) {
	if s.flow.UseCase != "" {
		return s.useCaseView(ph, status)
	}
	prog, err := kickoff.LoadProgress(s.layout)
	if err != nil {
		return view{}, err
	}
	st, err := kickoff.Detect(s.layout, prog)
	if err != nil {
		return view{}, err
	}
	v := view{Status: status, Phase: ph, Branch: branchOf(s.layout)}
	if s.earlier == nil { // the first look, before anything can be approved
		s.earlier = map[kickoff.Phase]kickoff.Approval{}
		for p, a := range prog.Approvals {
			s.earlier[kickoff.Phase(p)] = a
		}
		if prog.Description != nil {
			s.earlier[kickoff.PhaseDescription] = *prog.Description
		}
	}
	for _, p := range st.Statuses {
		if p.LeftOut && p.Phase != ph { // the page has only the steps there are
			continue
		}
		next := step{Phase: p.Phase, Title: titles[p.Phase], Status: "todo", Detail: p.Detail, LeftOut: p.LeftOut}
		if p.Done {
			next.Status = "done"
			a, err := prog.Approved(s.layout, p.Phase)
			if err != nil {
				return view{}, err
			}
			if a != nil && s.earlier[p.Phase] == *a {
				next.ApprovedBy, next.ApprovedAt = a.By, a.At
			}
		}
		v.Steps = append(v.Steps, next)
	}
	s.steps = v.Steps
	v.Steps = withStatus(v.Steps, ph, status)
	return v, nil
}

var titles = map[kickoff.Phase]string{
	kickoff.PhaseDescription: "Description",
	kickoff.PhaseContext:     "System context",
	kickoff.PhaseDiagram:     "Use case diagram",
	kickoff.PhasePrototype:   "Full prototype",
}

// withStatus returns a copy of steps in which ph has status.
func withStatus(steps []step, ph kickoff.Phase, status string) []step {
	out := append([]step(nil), steps...)
	for i := range out {
		if out[i].Phase == ph {
			out[i].Status = status
			if status == "done" {
				out[i].Detail = ""
			}
		}
	}
	return out
}

// shownAgents shows on the page which agent is running.
type shownAgents struct {
	s    *session
	next kickoff.AgentDispatcher
}

var agentPhases = map[string]kickoff.Phase{
	kickoff.AgentContextWriter: kickoff.PhaseContext,
	kickoff.AgentPrototyper:    kickoff.PhasePrototype,
	kickoff.AgentDiagramWriter: kickoff.PhaseDiagram,
}

func (a shownAgents) Run(ctx context.Context, name string, vars map[string]string) error {
	if name == kickoff.AgentRecognizer {
		return a.runQuietly(ctx, name, kickoff.PhasePrototype, true, vars)
	}
	if name == kickoff.AgentDescriber {
		return a.runQuietly(ctx, name, kickoff.PhaseDescription, false, vars)
	}
	ph, ok := a.s.flow.agents[name]
	if !ok {
		return fmt.Errorf("the review page does not know the agent %q: this is a bug", name)
	}
	// Set first, so "Try again" sends the same messages whatever fails below.
	a.s.takeReserved(ph)
	last := &lastRun{phase: ph, feedback: a.s.feedback, sent: a.s.sending(ph)}
	last.other = strings.TrimSpace(strings.TrimSuffix(last.feedback, a.s.sendingFeedback(ph)))
	a.s.asked, a.s.agentRan, a.s.last = true, true, last
	ctx, halt := context.WithCancelCause(ctx)
	defer halt(nil)
	err := a.run(ctx, name, ph, vars, halt)
	if err != nil && errors.Is(context.Cause(ctx), errHalted) {
		err = errHalted
	}
	last.sent = a.s.sending(ph) // with the ones it read during its work
	a.s.endRun(ph, err)
	a.s.endWork(ph, err)
	return err
}

func (a shownAgents) run(ctx context.Context, name string, ph kickoff.Phase, vars map[string]string, halt context.CancelCauseFunc) error {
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
	if len(a.s.last.sent) > 0 {
		vars = maps.Clone(vars)
		vars["feedback"] += "\n\n" + replyInstructions
	}
	a.s.declined, a.s.approved = false, false
	v.Agent, v.Chat, v.Started = name, true, time.Now().UnixMilli()
	a.s.show(func(cur *view) {
		v.Ask = cur.Ask
		*cur = keepRunData(v, *cur)
		cur.agentWork = agentWork{}
		a.s.said, a.s.halt = "", halt
	})
	ctx = kickoff.WithInput(kickoff.WithChatGuard(ctx, a.s.guardChat), chatInput{a.s})
	if err := a.next.Run(ctx, name, vars); err != nil {
		return err
	}
	a.s.record(fmt.Sprintf("The %s agent finished.", name), false)
	return nil
}

// setPhase says which step what happens from now on belongs to.
func (s *session) setPhase(ph kickoff.Phase) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = ph
}

// record puts what the terminal doesn't say, or says in other words, in the
// history of the current step. An error outside the steps is only shown as the
// page's error.
func (s *session) record(text string, isError bool) {
	s.show(func(v *view) {
		if s.at != "" {
			v.Log = append(v.Log, entry{Phase: s.at, At: time.Now().UnixMilli(), Text: text, Error: isError})
		}
	})
}

// logWriter copies the run's output to the history of the step it belongs to.
type logWriter struct{ s *session }

func (w logWriter) Write(p []byte) (int, error) {
	w.s.show(func(v *view) {
		w.s.said += string(p)
		if text := strings.Trim(string(p), "\n"); strings.TrimSpace(text) != "" {
			v.Log = append(v.Log, entry{Phase: w.s.at, At: time.Now().UnixMilli(), Text: text})
		}
	})
	return len(p), nil
}

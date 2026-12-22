// Package humansession is the human session of the story flow
// (optivem/gh-optivem#456, #470), `gh optivem session developer`: a program,
// not an agent, hands a person the ticket closest to Done, holds it in its In
// Review (or Fix In Progress) status, opens one interactive Claude session
// with the review skill for that status and, when the person exits, asks
// "approve, or not finished?". Approve runs the step's checks and sets the
// next status; not finished returns the ticket to the queue it came from, with
// the person's comment. Only a check before a review sends a ticket back to an
// agent (optivem/gh-optivem#586), never a person's answer, and AI never sets a
// status: the review skills cannot run a command that does.
//
// Every review is a Review of the one Session loop, a row of #456's "Human
// session" table.
package humansession

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/orchestrate"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// The reviews of the Developer Session.
const (
	BlockedCodeFix         = "blocked code fix"
	DesignReview           = "design review"
	AcceptanceTestsReview  = "acceptance tests review"
	BlockedTestsFix        = "blocked tests fix"
	DeveloperSession       = "Developer Session"
	CheckChangedFiles      = orchestrate.CheckChangedFiles
	CheckDisabledWithIssue = "disabled-with-ticket-number"
	CheckDesignNote        = "design-note-complete"
)

// Review is one review of the human session: one column of #456's "Human
// session" table.
type Review struct {
	// Name is the review's name (BlockedCodeFix, ...).
	Name string
	// Skill is the review skill's asset (runtime/agents/session/<Skill>.md).
	Skill string
	// TakesFrom is the queue the review takes its tickets from, and where
	// "not finished" returns them.
	TakesFrom string
	// Held holds the ticket while the person works on it, so nobody else
	// takes it.
	Held string
	// EntryChecks are the autonomous session's checks run before the ticket
	// is taken into Held. A failed one sends it to SendBack with the
	// failure; any other error stops the session with the ticket unmoved. A
	// ticket already in Held does not run them again.
	EntryChecks []string
	// SendBack is the queue of the agent that fixes a failed entry check.
	SendBack string
	// Success is the status an approved ticket moves to.
	Success string
	// Agent is the autonomous session's agent whose paths, checks and
	// commit the review reuses (orchestrate.CodeWriter, ...).
	Agent string
	// Checks are the autonomous session's checks run on approve, in order.
	Checks []string
	// SuccessAction are the autonomous session's actions run once the
	// checks passed (only when the person changed a file, for a review).
	SuccessAction []string
}

// Reviews is the Developer Session's table, in the order of the session
// (#456 "Order in the session"): the blocked code fix, the design review
// (optivem/gh-optivem#557, only for a story that changes a boundary), the
// acceptance tests review, the blocked tests fix.
func Reviews() []Review {
	testChecks := []string{orchestrate.CheckTestsCompile, orchestrate.CheckTestsFailForRightReason, orchestrate.CheckTestsCheckOutcome, orchestrate.CheckEveryCriterionHasFailing}
	testActions := []string{orchestrate.ActionCommit, orchestrate.ActionPush, orchestrate.ActionRecordTests}
	return []Review{
		{
			Name:          BlockedCodeFix,
			Skill:         "fix-blocked-code",
			TakesFrom:     tracker.StatusCodeBlocked,
			Held:          tracker.StatusCodeFixInProgress,
			Success:       tracker.StatusDevelopmentDone,
			Agent:         orchestrate.CodeWriter,
			Checks:        []string{orchestrate.CheckStoryTestsPass, orchestrate.CheckInnerLoop, orchestrate.CheckApprovedTestsUnchanged},
			SuccessAction: []string{orchestrate.ActionCommit, orchestrate.ActionPush, orchestrate.ActionCommitStageGreen},
		},
		{
			Name:          DesignReview,
			Skill:         "review-design",
			TakesFrom:     tracker.StatusDesignDrafted,
			Held:          tracker.StatusDesignInReview,
			Success:       tracker.StatusDesignApproved,
			Agent:         orchestrate.DesignReview,
			Checks:        []string{CheckDesignNote},
			SuccessAction: []string{orchestrate.ActionCommit, orchestrate.ActionPush},
		},
		{
			Name:          AcceptanceTestsReview,
			Skill:         "review-acceptance-tests",
			TakesFrom:     tracker.StatusAcceptanceTestsDrafted,
			Held:          tracker.StatusAcceptanceTestsInReview,
			EntryChecks:   []string{orchestrate.CheckSwitchedOnTests},
			SendBack:      tracker.StatusAcceptanceCriteriaApproved,
			Success:       tracker.StatusAcceptanceTestsApproved,
			Agent:         orchestrate.AcceptanceTestsWriter,
			Checks:        testChecks,
			SuccessAction: testActions,
		},
		{
			Name:          BlockedTestsFix,
			Skill:         "fix-blocked-acceptance-tests",
			TakesFrom:     tracker.StatusAcceptanceTestsBlocked,
			Held:          tracker.StatusAcceptanceTestsFixInProgress,
			Success:       tracker.StatusAcceptanceTestsDrafted,
			Agent:         orchestrate.AcceptanceTestsWriter,
			Checks:        testChecks,
			SuccessAction: testActions,
		},
	}
}

// Tracker is what the session needs of the ticket tracker.
type Tracker interface {
	// Queue returns the tickets at status, oldest first.
	Queue(ctx context.Context, status string) ([]orchestrate.Ticket, error)
	// Claim moves t from from to to only if it stands at from (an error
	// wrapping tracker.ErrClaimLost otherwise), and writes the person's
	// pick-up on it (PickUp).
	Claim(ctx context.Context, t orchestrate.Ticket, from, to string) error
	// PickedUp returns who the newest pick-up comment on t names (the text
	// after tracker.PickedUpByPrefix), "" when there is none.
	PickedUp(ctx context.Context, t orchestrate.Ticket) (string, error)
	SetStatus(ctx context.Context, t orchestrate.Ticket, status string) error
	// SendBack writes body on t and moves it from from to to, only if it
	// stands at from (an error wrapping tracker.ErrClaimLost otherwise).
	SendBack(ctx context.Context, t orchestrate.Ticket, from, to, body string) error
	Comment(ctx context.Context, t orchestrate.Ticket, body string) error
	// RouteToDesign moves a ticket at Acceptance Tests Approved whose design
	// still needs an approval to Design Drafted, and reports whether it did.
	RouteToDesign(ctx context.Context, t orchestrate.Ticket) (bool, error)
}

// Work is the checkout the person works in, and the checks and actions of
// each review.
type Work interface {
	// Ready fails when the checkout cannot take a new ticket (uncommitted
	// changes).
	Ready(ctx context.Context) error
	// Enter runs the review's entry checks on t. A *orchestrate.Failure is
	// a failed check, sent back to the agent.
	Enter(ctx context.Context, r Review, t orchestrate.Ticket) error
	// Prepare builds the ticket's job: the paths it may change, its tests,
	// the commit the approved tests are compared to.
	Prepare(ctx context.Context, r Review, t orchestrate.Ticket) (*orchestrate.Job, error)
	// Approve runs the review's checks and success actions. A
	// *orchestrate.Failure is a failed check, told to the person.
	Approve(ctx context.Context, r Review, job *orchestrate.Job) error
	// Keep keeps the unfinished work of a ticket that is not finished
	// (pushed to its blocked/<number> branch) and returns where it is, ""
	// when nothing changed.
	Keep(ctx context.Context, r Review, job *orchestrate.Job) (string, error)
}

// Launcher opens the interactive Claude session of one ticket and returns
// when the person exits it.
type Launcher interface {
	Open(ctx context.Context, r Review, job *orchestrate.Job) error
}

// The ends of the session's questions, so a Prompter that is not a person
// (the AI reviewer) can tell them apart.
const (
	QuestionTake    = "Take it? [y/n]"
	QuestionApprove = "approve, or not finished? [a]pprove / [n]ot finished / [r]eopen the Claude session"
	QuestionComment = "a comment for the ticket, what is left (Enter for none)"
)

// Prompter asks the person a question on the terminal and returns the
// answer, trimmed.
type Prompter interface {
	Ask(question string) (string, error)
}

// Deps are the session's collaborators.
type Deps struct {
	Tracker  Tracker
	Work     Work
	Launcher Launcher
	Prompter Prompter
	// Person is who works the session: their GitHub login (or git user),
	// written in each pick-up.
	Person string
	Out    io.Writer
}

// Options are the session's settings.
type Options struct {
	// Reviews are the session's reviews, in its order (Reviews() when nil).
	Reviews []Review
	// MaxTickets ends the session after that many tickets; 0 runs until no
	// ticket waits or the person stops.
	MaxTickets int
}

// The outcomes of a ticket.
const (
	OutcomeApproved    = "approved"
	OutcomeNotFinished = "not finished"
	OutcomeLost        = "claim lost"
	OutcomeSentBack    = "sent back"
)

// TicketResult is what the session did with one ticket.
type TicketResult struct {
	Ticket  string `json:"ticket"`
	Review  string `json:"review"`
	From    string `json:"from"`
	To      string `json:"to"`
	Outcome string `json:"outcome"`
	// LeftOver is set for a ticket a previous session of the person left in
	// its held status.
	LeftOver bool `json:"leftOver,omitempty"`
}

// Result is the session's result.
type Result struct {
	Tickets []TicketResult `json:"tickets"`
	Stopped string         `json:"stopped"`
}

// Session is the human session.
type Session struct {
	deps Deps
	opts Options
}

// New returns the session.
func New(deps Deps, opts Options) *Session {
	if deps.Out == nil {
		deps.Out = io.Discard
	}
	if opts.Reviews == nil {
		opts.Reviews = Reviews()
	}
	return &Session{deps: deps, opts: opts}
}

// PickUp is the text of the person's pick-up comment, after
// tracker.PickedUpByPrefix: it names the person, so a ticket the session left
// held is offered to them first next time.
func PickUp(person string) string {
	return person + " in the " + DeveloperSession
}

// pickedUpBy tells whether the pick-up text names person.
func pickedUpBy(pickUp, person string) bool {
	return person != "" && strings.HasPrefix(strings.TrimSpace(pickUp), person+" in the ")
}

// Run hands the person one ticket at a time, closest to Done first, until no
// ticket waits, MaxTickets were worked, the person stops, or an error stops
// it. A ticket left held when the session stops is offered first next time.
func (s *Session) Run(ctx context.Context) (Result, error) {
	var res Result
	lost := map[string]bool{}
	for {
		if s.opts.MaxTickets > 0 && len(res.Tickets) >= s.opts.MaxTickets {
			res.Stopped = fmt.Sprintf("worked %d ticket(s), the most asked for", len(res.Tickets))
			return res, nil
		}
		if err := ctx.Err(); err != nil {
			res.Stopped = "interrupted"
			return res, err
		}
		r, t, leftOver, ok, err := s.next(ctx, lost)
		if err != nil {
			res.Stopped = "error: " + err.Error()
			return res, err
		}
		if !ok {
			res.Stopped = "no ticket waits"
			return res, nil
		}
		if len(res.Tickets) > 0 {
			ans, err := s.deps.Prompter.Ask(fmt.Sprintf("Next ticket: %s (%s). %s", t.Ref(), r.Name, QuestionTake))
			if err != nil {
				res.Stopped = "error: " + err.Error()
				return res, err
			}
			if !yes(ans) {
				res.Stopped = "the person stopped"
				return res, nil
			}
		}
		tr, err := s.work(ctx, r, t, leftOver)
		if tr.Outcome == OutcomeLost || tr.Outcome == OutcomeNotFinished {
			// Taken by someone else, or left by the person: not offered
			// again in this session.
			lost[t.ID] = true
		}
		if tr.Outcome != "" {
			res.Tickets = append(res.Tickets, tr)
		}
		if err != nil {
			res.Stopped = "error: " + err.Error()
			return res, err
		}
	}
}

// next is the ticket closest to Done: one the person left held first, then a
// P0 of any queue, then the first queue with a ticket in the session's order;
// oldest first within each.
func (s *Session) next(ctx context.Context, lost map[string]bool) (Review, orchestrate.Ticket, bool, bool, error) {
	type cand struct {
		r Review
		t orchestrate.Ticket
	}
	pick := func(cs []cand) (cand, bool) {
		for _, c := range cs {
			if c.t.P0 {
				return c, true
			}
		}
		if len(cs) > 0 {
			return cs[0], true
		}
		return cand{}, false
	}
	var held []cand
	for _, r := range s.opts.Reviews {
		ts, err := s.deps.Tracker.Queue(ctx, r.Held)
		if err != nil {
			return Review{}, orchestrate.Ticket{}, false, false, err
		}
		for _, t := range ts {
			who, err := s.deps.Tracker.PickedUp(ctx, t)
			if err != nil {
				return Review{}, orchestrate.Ticket{}, false, false, err
			}
			if pickedUpBy(who, s.deps.Person) {
				held = append(held, cand{r, t})
			}
		}
	}
	if c, ok := pick(held); ok {
		return c.r, c.t, true, true, nil
	}
	var waiting []cand
	for _, r := range s.opts.Reviews {
		ts, err := s.deps.Tracker.Queue(ctx, r.TakesFrom)
		if err != nil {
			return Review{}, orchestrate.Ticket{}, false, false, err
		}
		for _, t := range ts {
			if !lost[t.ID] {
				waiting = append(waiting, cand{r, t})
			}
		}
	}
	if c, ok := pick(waiting); ok {
		return c.r, c.t, false, true, nil
	}
	return Review{}, orchestrate.Ticket{}, false, false, nil
}

// work holds the ticket, opens its Claude session and asks for the approval
// until the person approves (and the checks pass) or says not finished.
func (s *Session) work(ctx context.Context, r Review, t orchestrate.Ticket, leftOver bool) (TicketResult, error) {
	tr := TicketResult{Ticket: t.Ref(), Review: r.Name, From: r.TakesFrom, To: r.Held, LeftOver: leftOver}
	out := s.deps.Out
	if leftOver {
		fmt.Fprintf(out, "%s: your last session left it in %s, so it comes first.\n", t.Ref(), r.Held)
	} else {
		if err := s.deps.Work.Ready(ctx); err != nil {
			return TicketResult{}, err
		}
		if len(r.EntryChecks) > 0 {
			if err := s.deps.Work.Enter(ctx, r, t); err != nil {
				f, red := orchestrate.IsRed(err)
				if !red {
					return TicketResult{}, fmt.Errorf("%s stays in %s, the check before its review has no result: %w", t.Ref(), r.TakesFrom, err)
				}
				return s.sendBack(ctx, r, t, f, tr)
			}
		}
		if err := s.deps.Tracker.Claim(ctx, t, r.TakesFrom, r.Held); err != nil {
			if errors.Is(err, tracker.ErrClaimLost) {
				fmt.Fprintf(out, "%s: someone else took it first.\n", t.Ref())
				tr.Outcome, tr.To = OutcomeLost, ""
				return tr, nil
			}
			return TicketResult{}, err
		}
		fmt.Fprintf(out, "%s: %s, now %s.\n", t.Ref(), r.Name, r.Held)
	}
	job, err := s.deps.Work.Prepare(ctx, r, t)
	if err != nil {
		return tr, err
	}
	open := true
	for {
		if open {
			if err := s.deps.Launcher.Open(ctx, r, job); err != nil {
				return tr, fmt.Errorf("open the Claude session of %s (it stays in %s and is offered to you first next time): %w", t.Ref(), r.Held, err)
			}
		}
		ans, err := s.deps.Prompter.Ask(fmt.Sprintf("%s: %s", t.Ref(), QuestionApprove))
		if err != nil {
			return tr, err
		}
		switch answer(ans) {
		case "approve":
			err := s.deps.Work.Approve(ctx, r, job)
			if err == nil {
				if err := s.deps.Tracker.SetStatus(ctx, t, r.Success); err != nil {
					return tr, err
				}
				if err := s.deps.Tracker.Comment(ctx, t, fmt.Sprintf("Approved by %s in the %s (%s): %s.", s.deps.Person, DeveloperSession, r.Name, r.Success)); err != nil {
					return tr, err
				}
				fmt.Fprintf(out, "%s: approved, now %s.\n", t.Ref(), r.Success)
				tr.Outcome, tr.To = OutcomeApproved, r.Success
				if r.Success == tracker.StatusAcceptanceTestsApproved {
					routed, err := s.deps.Tracker.RouteToDesign(ctx, t)
					if err != nil {
						return tr, err
					}
					if routed {
						fmt.Fprintf(out, "%s: it changes a boundary, so its design is reviewed next: now %s.\n", t.Ref(), tracker.StatusDesignDrafted)
						tr.To = tracker.StatusDesignDrafted
					}
				}
				return tr, nil
			}
			if ctx.Err() != nil {
				return tr, err
			}
			why := "the approve failed"
			var f *orchestrate.Failure
			if errors.As(err, &f) {
				why = "a check failed"
			}
			fmt.Fprintf(out, "%s: not approved, %s, so it stays in %s:\n%v\n", t.Ref(), why, r.Held, err)
			job.Failure = err.Error()
			open = false
		case "not finished":
			return s.notFinished(ctx, r, t, job, tr)
		case "reopen":
			open = true
		default:
			fmt.Fprintf(out, "Answer a (approve), n (not finished) or r (reopen).\n")
			open = false
		}
	}
}

// sendBack returns a ticket whose entry check failed to the agent's queue,
// with the failure for its next draft.
func (s *Session) sendBack(ctx context.Context, r Review, t orchestrate.Ticket, f *orchestrate.Failure, tr TicketResult) (TicketResult, error) {
	err := s.deps.Tracker.SendBack(ctx, t, r.TakesFrom, r.SendBack, orchestrate.SentBack(f))
	if errors.Is(err, tracker.ErrClaimLost) {
		fmt.Fprintf(s.deps.Out, "%s: someone else moved it during the check.\n", t.Ref())
		tr.Outcome, tr.To = OutcomeLost, ""
		return tr, nil
	}
	if err != nil {
		return TicketResult{}, err
	}
	fmt.Fprintf(s.deps.Out, "%s: not ready for its review, back to %s: %v\n", t.Ref(), r.SendBack, f)
	tr.Outcome, tr.To = OutcomeSentBack, r.SendBack
	return tr, nil
}

// notFinished keeps the unfinished work, writes the person's comment and
// returns the ticket to the queue it came from.
func (s *Session) notFinished(ctx context.Context, r Review, t orchestrate.Ticket, job *orchestrate.Job, tr TicketResult) (TicketResult, error) {
	note, err := s.deps.Prompter.Ask(fmt.Sprintf("%s: %s", t.Ref(), QuestionComment))
	if err != nil {
		return tr, err
	}
	kept, err := s.deps.Work.Keep(ctx, r, job)
	if err != nil {
		return tr, err
	}
	body := fmt.Sprintf("Not finished: %s left the %s in the %s; back to %s.", s.deps.Person, r.Name, DeveloperSession, r.TakesFrom)
	if note = strings.TrimSpace(note); note != "" {
		body += "\n\n" + note
	}
	if kept != "" {
		body += "\n\nThe unfinished work is " + kept + "."
	}
	if job.Failure != "" {
		body += "\n\nThe last check that failed:\n\n```\n" + job.Failure + "\n```"
	}
	if err := s.deps.Tracker.Comment(ctx, t, body); err != nil {
		return tr, err
	}
	if err := s.deps.Tracker.SetStatus(ctx, t, r.TakesFrom); err != nil {
		return tr, err
	}
	fmt.Fprintf(s.deps.Out, "%s: not finished, back to %s.\n", t.Ref(), r.TakesFrom)
	tr.Outcome, tr.To = OutcomeNotFinished, r.TakesFrom
	return tr, nil
}

func answer(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "a", "approve", "approved", "y", "yes":
		return "approve"
	case "n", "not finished", "not-finished", "no":
		return "not finished"
	case "r", "reopen":
		return "reopen"
	}
	return ""
}

func yes(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "y", "yes":
		return true
	}
	return false
}

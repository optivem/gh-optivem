package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// Ticket is a ticket in a queue.
type Ticket struct {
	ID     string
	Title  string
	Handle string
	// Kind is the ticket type, lowercase: "story", "bug", "task", or what the
	// tracker reads.
	Kind string
	// P0 is set for a ticket labelled P0: it is taken before any other.
	P0 bool
	// UseCase is the use case the ticket changes (UC-NNN), read when
	// tickets run in parallel: tickets on one use case run one after the
	// other.
	UseCase string
}

// lane is what runs one ticket at a time: its use case, or the ticket itself
// when it names none.
func (t Ticket) lane() string {
	if t.UseCase != "" {
		return t.UseCase
	}
	return "#" + t.ID
}

// Ref is the ticket as it is written in messages: "#12 Title".
func (t Ticket) Ref() string {
	if t.Title == "" {
		return "#" + t.ID
	}
	return "#" + t.ID + " " + t.Title
}

// Tracker is what the loop needs of the ticket tracker.
type Tracker interface {
	// Queue returns the tickets at status, oldest first.
	Queue(ctx context.Context, status string) ([]Ticket, error)
	// Count returns the number of tickets at any of statuses.
	Count(ctx context.Context, statuses []string) (int, error)
	// Claim moves t from from to to only if it stands at from; a ticket at
	// another status fails with an error wrapping tracker.ErrClaimLost.
	Claim(ctx context.Context, t Ticket, from, to string) error
	// Orphans returns the tickets at status (an In Progress status) that no
	// live run holds: the run that claimed them crashed or stopped.
	Orphans(ctx context.Context, status string) ([]Ticket, error)
	// Reclaim takes over an orphan at status for this run; another run that
	// took it first fails it with an error wrapping tracker.ErrClaimLost.
	Reclaim(ctx context.Context, t Ticket, status string) error
	SetStatus(ctx context.Context, t Ticket, status string) error
	Comment(ctx context.Context, t Ticket, body string) error
}

// Refresher is a Tracker whose pick-ups go stale: a run working a ticket
// refreshes its pick-up every RefreshEvery, so another run never takes a
// ticket that is still being worked for an orphan. A refresh that finds
// another run took the ticket over (this one stalled longer than the stale
// limit) returns an error wrapping tracker.ErrClaimLost.
type Refresher interface {
	RefreshEvery() time.Duration
	Refresh(ctx context.Context, t Ticket) error
}

// keepPickUp refreshes the pick-up on t until the returned stop is called. A
// failed refresh is reported: the ticket may then look like an orphan to
// another run. A refresh that finds the claim lost calls lost with it and
// refreshes no more.
func (l *Loop) keepPickUp(ctx context.Context, rf Refresher, t Ticket, lost func(error)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(rf.RefreshEvery())
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				err := rf.Refresh(ctx, t)
				switch {
				case err == nil || ctx.Err() != nil:
				case errors.Is(err, tracker.ErrClaimLost):
					fmt.Fprintf(l.deps.Out, "%s: %v; this run stops working it.\n", t.Ref(), err)
					lost(err)
					return
				default:
					fmt.Fprintf(l.deps.Out, "%s: WARNING: %v; another run may take it for an orphan.\n", t.Ref(), err)
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

// Pipeline tells whether the pipeline is red: no new ticket is claimed then.
type Pipeline interface {
	Red(ctx context.Context) (red bool, why string, err error)
}

// Job is one agent run on one ticket: what the launcher, the checks and the
// actions get.
type Job struct {
	Setting Setting
	Ticket  Ticket
	// Attempt is this run's number, from 1; Attempts is the most there are.
	Attempt, Attempts int
	// Failure is the previous attempt's failure, given to the fixer; empty on
	// the first attempt.
	Failure string
	// MayChange is the paths the agent may change, resolved from the
	// setting's path lists.
	MayChange []string
	// Outputs are what the agent reported (e.g. "test-names").
	Outputs map[string][]string
	// Values is shared by the actions of one ticket (e.g. the pushed commit).
	Values map[string]string
	// Params are added to the prompt of a step's own agent (an external
	// system's name and contract criteria for the contract cycle).
	Params map[string]string
	// StepUsage is the tokens and cost of the agents the steps launched
	// themselves (the contract cycle's, the tidy-up's): counted in the
	// ticket's usage with the step's own agent.
	StepUsage Usage
}

// The Values the loop reads: an action that commits sets ValueCommitted to
// the commit, one that pushes sets ValuePushed to the pushed commit, and a
// failure action that keeps the unfinished work somewhere sets ValueParked to
// where (it goes into the failure comment).
const (
	ValueCommitted = "committed"
	ValuePushed    = "pushed"
	ValueParked    = "parked"
)

// cleanupTimeout bounds the cleanup of a ticket after the run was
// interrupted: the failure action and the status move run on a context of
// their own, never the cancelled one.
const cleanupTimeout = 2 * time.Minute

// Usage is the tokens and cost of one agent run.
type Usage struct {
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	CostUSD      float64 `json:"costUsd"`
}

func (u *Usage) add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CostUSD += o.CostUSD
}

// Report is what an agent run returns. The agent can report failure, never
// success: Failed with its Reason sends the attempt to the next fix or to the
// failure status.
type Report struct {
	Failed  bool
	Reason  string
	Outputs map[string][]string
	Usage   Usage
}

// Launcher launches a fresh agent for one job.
type Launcher interface {
	Launch(ctx context.Context, job Job) (Report, error)
}

// Snapshot is the checkout's state before an agent run: each changed file
// with a fingerprint of its content.
type Snapshot map[string]string

// Workspace is the checkout the agents work in.
type Workspace interface {
	// Ready fails when the checkout cannot take a new ticket (uncommitted
	// changes left by someone else).
	Ready(ctx context.Context) error
	// Paths resolves path lists (PathsTests, ...) to repo-relative paths.
	Paths(lists []string) ([]string, error)
	Snapshot(ctx context.Context) (Snapshot, error)
	// Changed returns the files changed since the snapshot.
	Changed(ctx context.Context, since Snapshot) ([]string, error)
}

// Step is a check or an action. It returns nil when it passed, a *Failure
// when the attempt failed (a fix may follow), an error wrapping
// ErrBrokenEnvironment when the test environment is broken (the run stops,
// never sent to a fixer), and any other error when the run cannot go on.
type Step func(ctx context.Context, job *Job) error

// Failure is a failed check: the attempt failed for Reason.
type Failure struct {
	Check  string
	Reason string
}

func (f *Failure) Error() string { return f.Check + ": " + f.Reason }

// Fail returns the failure of check for reason.
func Fail(check, reason string) error { return &Failure{Check: check, Reason: reason} }

// ErrBrokenEnvironment marks a broken test environment (the system does not
// start, a browser cannot launch): it stops the run and is never sent to a
// fixer.
var ErrBrokenEnvironment = errors.New("broken test environment")

// Broken returns a broken-environment error for reason.
func Broken(reason string) error { return fmt.Errorf("%w: %s", ErrBrokenEnvironment, reason) }

// Deps are the loop's collaborators; Checks and Actions map the names of a
// Setting to their steps.
type Deps struct {
	Tracker   Tracker
	Pipeline  Pipeline
	Launcher  Launcher
	Workspace Workspace
	Checks    map[string]Step
	Actions   map[string]Step
	Out       io.Writer
	Now       func() time.Time
	// ForTicket, when set, gives each ticket its own checkout (#456
	// Controls 5, 6: each parallel ticket has its own checkout, containers
	// and ports): the launcher, workspace, checks and actions that work in
	// it. Nil: every ticket uses the ones above.
	ForTicket func(ctx context.Context, t Ticket) (TicketDeps, error)
}

// TicketDeps are the collaborators bound to one ticket's checkout.
type TicketDeps struct {
	Launcher  Launcher
	Workspace Workspace
	Checks    map[string]Step
	Actions   map[string]Step
}

// Options are the session's settings.
type Options struct {
	// Settings are the agents, closest to Done first (Settings() when nil).
	Settings []Setting
	// WIPLimit is the most tickets that may wait in a setting's WIPStatuses;
	// 0 is no limit.
	WIPLimit int
	// MaxTickets ends the run after that many tickets were worked on; 0 runs
	// until no ticket waits.
	MaxTickets int
	// Retries, when set, replaces every setting's Retries.
	Retries *int
	// Parallel is the most tickets worked at once (each in its own
	// checkout, Deps.ForTicket); tickets on one use case still run one
	// after the other. 0 or 1: one at a time.
	Parallel int
}

// The outcomes of a ticket.
const (
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
	OutcomeLost    = "claim lost"
	OutcomeSkipped = "skipped"
	OutcomeStopped = "stopped"
)

// TicketResult is what the run did with one ticket.
type TicketResult struct {
	Ticket   string        `json:"ticket"`
	Agent    string        `json:"agent,omitempty"`
	From     string        `json:"from,omitempty"`
	To       string        `json:"to,omitempty"`
	Outcome  string        `json:"outcome"`
	Attempts int           `json:"attempts,omitempty"`
	Failure  string        `json:"failure,omitempty"`
	Duration time.Duration `json:"durationNs,omitempty"`
	Usage    Usage         `json:"usage"`
}

// Result is the run's result.
type Result struct {
	Tickets []TicketResult `json:"tickets"`
	// Stopped is why the run ended.
	Stopped string `json:"stopped"`
}

// Loop is the autonomous session.
type Loop struct {
	deps Deps
	opts Options
}

// New returns the loop.
func New(deps Deps, opts Options) *Loop {
	if deps.Out == nil {
		deps.Out = io.Discard
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if opts.Settings == nil {
		opts.Settings = Settings()
	}
	return &Loop{deps: deps, opts: opts}
}

// Run works tickets until none waits, MaxTickets were started, the pipeline
// is red, ctx ends or a step stops the run. Each claim looks the next ticket
// up again, never working through a list read once. Up to Options.Parallel
// tickets run at once, never two on one use case; one ticket's failure never
// stops the others, and a ticket that stops the run lets the running ones
// end. The error is the one that stopped the run; the tickets worked on
// before it are in the result.
func (l *Loop) Run(ctx context.Context) (Result, error) {
	par := l.opts.Parallel
	if par < 1 {
		par = 1
	}
	if par > 1 {
		l.deps.Out = &syncWriter{w: l.deps.Out}
	}
	type ended struct {
		s   Setting
		t   Ticket
		tr  TicketResult
		err error
	}
	var res Result
	skipped := map[string]bool{}
	busy := &inFlight{handles: map[string]bool{}, lanes: map[string]bool{}, agents: map[string]int{}}
	ch := make(chan ended)
	inflight, started := 0, 0
	stopped := ""
	var stopErr error
	for {
		if stopped == "" && inflight < par {
			why, err := l.mayClaim(ctx, started)
			switch {
			case err != nil:
				stopped, stopErr = "could not read the pipeline", fmt.Errorf("read the pipeline: %w", err)
			case why != "":
				stopped = why
			default:
				s, t, resume, ok, err := l.next(ctx, skipped, busy, &res)
				switch {
				case err != nil:
					stopped, stopErr = "could not read the queues", err
				case ok:
					busy.add(s, t)
					inflight++
					started++
					go func() {
						tr, err := l.runTicket(ctx, s, t, resume)
						ch <- ended{s, t, tr, err}
					}()
					continue
				case inflight == 0:
					stopped = "no ticket waits"
					fmt.Fprintln(l.deps.Out, "No ticket waits for the autonomous session.")
				}
			}
		}
		if inflight == 0 {
			res.Stopped = stopped
			return res, stopErr
		}
		e := <-ch
		inflight--
		busy.remove(e.s, e.t)
		res.Tickets = append(res.Tickets, e.tr)
		if e.tr.Outcome == OutcomeLost {
			skipped[e.t.Handle] = true
			started--
			continue
		}
		if e.err != nil {
			if stopped == "" {
				stopped, stopErr = e.err.Error(), e.err
			} else {
				stopErr = errors.Join(stopErr, e.err)
			}
		}
	}
}

// mayClaim tells why no new ticket may be claimed now ("" : one may).
func (l *Loop) mayClaim(ctx context.Context, started int) (string, error) {
	if l.opts.MaxTickets > 0 && started >= l.opts.MaxTickets {
		return fmt.Sprintf("worked on %d ticket(s), the most this run takes", started), nil
	}
	if ctx.Err() != nil {
		return "interrupted", nil
	}
	red, why, err := l.deps.Pipeline.Red(ctx)
	if err != nil {
		return "", err
	}
	if red {
		why = "the pipeline is red, so no new ticket is claimed: " + why
		fmt.Fprintln(l.deps.Out, why)
		return why, nil
	}
	return "", nil
}

// runTicket works one ticket with its own collaborators (Deps.ForTicket),
// a panic turned into the error that stops the run.
func (l *Loop) runTicket(ctx context.Context, s Setting, t Ticket, resume bool) (tr TicketResult, err error) {
	defer func() {
		if p := recover(); p != nil {
			tr = TicketResult{Ticket: t.Ref(), Agent: s.Agent, Outcome: OutcomeStopped, Failure: fmt.Sprint(p)}
			err = fmt.Errorf("%s: panic: %v", t.Ref(), p)
		}
	}()
	tl := l
	if l.deps.ForTicket != nil {
		td, err := l.deps.ForTicket(ctx, t)
		if err != nil {
			return TicketResult{Ticket: t.Ref(), Agent: s.Agent, From: s.TakesFrom, Outcome: OutcomeStopped, Failure: err.Error()},
				fmt.Errorf("prepare the checkout of %s: %w", t.Ref(), err)
		}
		d := l.deps
		d.Launcher, d.Workspace, d.Checks, d.Actions = td.Launcher, td.Workspace, td.Checks, td.Actions
		tl = &Loop{deps: d, opts: l.opts}
	}
	return tl.work(ctx, s, t, resume)
}

// inFlight is what the running tickets hold: their handles, their use cases
// and, per agent, how many run (each will add a ticket to its WIP statuses).
type inFlight struct {
	handles map[string]bool
	lanes   map[string]bool
	agents  map[string]int
}

func (f *inFlight) add(s Setting, t Ticket) {
	f.handles[t.Handle], f.lanes[t.lane()] = true, true
	f.agents[s.Agent]++
}

func (f *inFlight) remove(s Setting, t Ticket) {
	delete(f.handles, t.Handle)
	delete(f.lanes, t.lane())
	f.agents[s.Agent]--
}

// free tells whether t may start now: it is not running and no running
// ticket shares its use case.
func (f *inFlight) free(t Ticket) bool { return !f.handles[t.Handle] && !f.lanes[t.lane()] }

// syncWriter serializes the output of the tickets that run at once.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// next looks up the ticket to take: a P0 in any setting's queue first, then
// the oldest ticket of the first setting (closest to Done) that has one. A
// setting whose WIP statuses hold WIPLimit tickets takes none. A ticket that
// is neither a story nor a bug is skipped: tasks still run through `gh
// optivem implement`, and an unknown type is refused.
func (l *Loop) next(ctx context.Context, skipped map[string]bool, busy *inFlight, res *Result) (Setting, Ticket, bool, bool, error) {
	// A ticket a crashed run left in its In Progress status is resumed
	// first: it is the closest to done and nobody else takes it.
	for _, s := range l.opts.Settings {
		orphans, err := l.deps.Tracker.Orphans(ctx, s.InProgress)
		if err != nil {
			return Setting{}, Ticket{}, false, false, fmt.Errorf("read the tickets left in %s: %w", s.InProgress, err)
		}
		for _, t := range orphans {
			if !skipped[t.Handle] && busy.free(t) && kindRefusal(t.Kind) == "" {
				return s, t, true, true, nil
			}
		}
	}
	var first *Setting
	var firstT Ticket
	for _, s := range byQueue(l.opts.Settings) {
		if l.opts.WIPLimit > 0 && len(s.WIPStatuses) > 0 {
			n, err := l.deps.Tracker.Count(ctx, s.WIPStatuses)
			if err != nil {
				return Setting{}, Ticket{}, false, false, fmt.Errorf("count the tickets in %s: %w", strings.Join(s.WIPStatuses, ", "), err)
			}
			if n += busy.agents[s.Agent]; n >= l.opts.WIPLimit {
				fmt.Fprintf(l.deps.Out, "The %s takes no ticket: %d wait in %s or are being written (WIP limit %d).\n", s.Agent, n, strings.Join(s.WIPStatuses, ", "), l.opts.WIPLimit)
				continue
			}
		}
		queue, err := l.deps.Tracker.Queue(ctx, s.TakesFrom)
		if err != nil {
			return Setting{}, Ticket{}, false, false, fmt.Errorf("read the tickets in %s: %w", s.TakesFrom, err)
		}
		for _, t := range queue {
			if skipped[t.Handle] || !busy.free(t) {
				continue
			}
			if why := kindRefusal(t.Kind); why != "" {
				skipped[t.Handle] = true
				res.Tickets = append(res.Tickets, TicketResult{Ticket: t.Ref(), Agent: s.Agent, From: s.TakesFrom, Outcome: OutcomeSkipped, Failure: why})
				fmt.Fprintf(l.deps.Out, "Skipping %s: %s.\n", t.Ref(), why)
				continue
			}
			if t.P0 {
				return s, t, false, true, nil
			}
			if first == nil {
				s := s
				first, firstT = &s, t
			}
		}
	}
	if first == nil {
		return Setting{}, Ticket{}, false, false, nil
	}
	return *first, firstT, false, true, nil
}

// byQueue is settings with one entry per queue: a setting with a second queue
// (TakesFromFirst) comes twice, that queue first.
func byQueue(settings []Setting) []Setting {
	var out []Setting
	for _, s := range settings {
		if s.TakesFromFirst != "" {
			first := s
			first.TakesFrom = s.TakesFromFirst
			out = append(out, first)
		}
		out = append(out, s)
	}
	return out
}

func kindRefusal(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "story", "bug":
		return ""
	case "task":
		return "a task, which `gh optivem implement` runs"
	case "":
		return "its ticket type is not set"
	}
	return fmt.Sprintf("unknown ticket type %q", kind)
}

func (l *Loop) retries(s Setting) int {
	if l.opts.Retries != nil {
		return *l.opts.Retries
	}
	return s.Retries
}

// work runs setting s on ticket t: claim, prepare, then up to 1+retries agent
// runs, each followed by the checks; the success action and the success
// status when they pass, else the failure status with the failure on the
// ticket. An error stops the run: the ticket goes back to its queue.
func (l *Loop) work(ctx context.Context, s Setting, t Ticket, resume bool) (TicketResult, error) {
	start := l.deps.Now()
	tr := TicketResult{Ticket: t.Ref(), Agent: s.Agent, From: s.TakesFrom}
	var job *Job
	done := func(outcome, to string, err error) (TicketResult, error) {
		tr.Outcome, tr.To, tr.Duration = outcome, to, l.deps.Now().Sub(start)
		if job != nil {
			tr.Usage.add(job.StepUsage)
		}
		return tr, err
	}
	if err := l.deps.Workspace.Ready(ctx); err != nil {
		return done(OutcomeStopped, "", err)
	}
	paths, err := l.deps.Workspace.Paths(s.MayChange)
	if err != nil {
		return done(OutcomeStopped, "", fmt.Errorf("resolve the paths the %s may change: %w", s.Agent, err))
	}
	claim := func() error { return l.deps.Tracker.Claim(ctx, t, s.TakesFrom, s.InProgress) }
	if resume {
		tr.From = s.InProgress
		claim = func() error { return l.deps.Tracker.Reclaim(ctx, t, s.InProgress) }
	}
	if err := claim(); err != nil {
		if errors.Is(err, tracker.ErrClaimLost) {
			fmt.Fprintf(l.deps.Out, "%s: %v\n", t.Ref(), err)
			return done(OutcomeLost, "", nil)
		}
		return done(OutcomeStopped, "", fmt.Errorf("claim %s: %w", t.Ref(), err))
	}
	// The ticket's work runs on a context the pick-up refresh cancels when
	// another run took the ticket over; that run owns it then, so this one
	// keeps its work (the failure action) and leaves the ticket alone.
	ctx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	lost := func() bool { return errors.Is(context.Cause(ctx), tracker.ErrClaimLost) }
	if rf, ok := l.deps.Tracker.(Refresher); ok && rf.RefreshEvery() > 0 {
		defer l.keepPickUp(ctx, rf, t, lose)()
	}
	if resume {
		fmt.Fprintf(l.deps.Out, "%s: resumed in %s (%s), its run stopped before it ended.\n", t.Ref(), s.InProgress, s.Agent)
	} else {
		fmt.Fprintf(l.deps.Out, "%s: %s -> %s (%s).\n", t.Ref(), s.TakesFrom, s.InProgress, s.Agent)
	}
	job = &Job{Setting: s, Ticket: t, Attempts: 1 + l.retries(s), MayChange: paths, Values: map[string]string{}}
	// stop ends the run on cause. The cleanup runs on a fresh context, so an
	// interrupt (Ctrl-C) still parks the work and moves the ticket. Work that
	// was pushed is on trunk: the ticket is never set back to its queue then
	// (it would be taken and written again), it stays held in its In
	// Progress status for the restart to finish. A local commit that was not
	// pushed is undone by the failure action, so the work goes back to the
	// queue with the ticket.
	giveUp := func() (TicketResult, error) {
		tr.Failure = context.Cause(ctx).Error()
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if err := l.runActions(cctx, s.FailureAction, job); err != nil {
			fmt.Fprintf(l.deps.Out, "%s: %v\n", t.Ref(), err)
		}
		return done(OutcomeLost, "", nil)
	}
	stop := func(cause error) (TicketResult, error) {
		if lost() {
			return giveUp()
		}
		tr.Failure = cause.Error()
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if err := l.runActions(cctx, s.FailureAction, job); err != nil {
			cause = errors.Join(cause, err)
		}
		if pushed := job.Values[ValuePushed]; pushed != "" {
			cause = fmt.Errorf("%w (its work is pushed as %s, so %s stays in %s: the next run's restart finishes it)", cause, pushed, t.Ref(), s.InProgress)
			fmt.Fprintf(l.deps.Out, "%s: stays in %s, the run stops: %v\n", t.Ref(), s.InProgress, cause)
			return done(OutcomeStopped, s.InProgress, cause)
		}
		if err := l.deps.Tracker.SetStatus(cctx, t, s.TakesFrom); err != nil {
			cause = errors.Join(cause, fmt.Errorf("set %s back to %s: %w", t.Ref(), s.TakesFrom, err))
		}
		fmt.Fprintf(l.deps.Out, "%s: back to %s, the run stops: %v\n", t.Ref(), s.TakesFrom, cause)
		return done(OutcomeStopped, s.TakesFrom, cause)
	}
	if resume && s.Resume != "" {
		if err := l.runActions(ctx, []string{s.Resume}, job); err != nil {
			return stop(err)
		}
		if after := job.Values[ValueResumedAfter]; after != "" {
			return l.finish(ctx, s, t, job, &tr, after, stop, done)
		}
	}
	if err := l.runActions(ctx, s.Prepare, job); err != nil {
		return stop(err)
	}
	var failure *Failure
	prev := ""
	// One snapshot before the first attempt: a fix is checked against the
	// checkout as it was before the agent, so an out-of-scope edit of an
	// earlier attempt is still reported. Only a commit moves it.
	snap, err := l.deps.Workspace.Snapshot(ctx)
	if err != nil {
		return stop(err)
	}
	for job.Attempt = 1; job.Attempt <= job.Attempts; job.Attempt++ {
		tr.Attempts = job.Attempt
		committed := job.Values[ValueCommitted]
		cause := l.before(ctx, job)
		if cause == nil {
			rep, err := l.deps.Launcher.Launch(ctx, *job)
			tr.Usage.add(rep.Usage)
			if err != nil {
				return stop(fmt.Errorf("launch the %s: %w", s.Agent, err))
			}
			job.Outputs = rep.Outputs
			if rep.Failed {
				cause = Fail("agent", strings.TrimSpace(rep.Reason))
			} else {
				cause = l.verify(ctx, job, snap)
			}
		}
		if lost() {
			return giveUp()
		}
		if cause == nil {
			if err := l.deps.Tracker.SetStatus(ctx, t, s.Success); err != nil {
				return done(OutcomeStopped, "", fmt.Errorf("the checks passed and the success action ran, but %s could not be set to %s: %w", t.Ref(), s.Success, err))
			}
			fmt.Fprintf(l.deps.Out, "%s: %s -> %s.\n", t.Ref(), s.InProgress, s.Success)
			return done(OutcomeSuccess, s.Success, nil)
		}
		if !errors.As(cause, &failure) {
			return stop(cause)
		}
		fmt.Fprintf(l.deps.Out, "%s: attempt %d of %d failed: %v\n", t.Ref(), job.Attempt, job.Attempts, failure)
		sig := signature(failure.Error())
		if job.Attempt > 1 && sig == prev {
			fmt.Fprintf(l.deps.Out, "%s: the fix changed nothing about the failure, so no further attempt.\n", t.Ref())
			break
		}
		prev = sig
		job.Failure = failure.Error()
		if job.Values[ValueCommitted] != committed {
			if snap, err = l.deps.Workspace.Snapshot(ctx); err != nil {
				return stop(err)
			}
		}
	}
	if lost() {
		return giveUp()
	}
	tr.Failure = failure.Error()
	if err := l.runActions(ctx, s.FailureAction, job); err != nil {
		return stop(err)
	}
	if err := l.deps.Tracker.Comment(ctx, t, failureComment(s, tr.Attempts, failure, job.Values[ValueParked])); err != nil {
		return done(OutcomeStopped, "", fmt.Errorf("write the failure on %s: %w", t.Ref(), err))
	}
	if err := l.deps.Tracker.SetStatus(ctx, t, s.Failure); err != nil {
		return done(OutcomeStopped, "", fmt.Errorf("set %s to %s: %w", t.Ref(), s.Failure, err))
	}
	fmt.Fprintf(l.deps.Out, "%s: %s -> %s.\n", t.Ref(), s.InProgress, s.Failure)
	return done(OutcomeFailure, s.Failure, nil)
}

// finish ends a resumed ticket whose crashed run finished its steps up to
// the success action after: the success actions after it run, then the
// success status is set. The checks passed before that run committed, so
// they are not run again; a failed success action (a red commit stage) sends
// the ticket to its failure status with the failure, without a fixer, as the
// agent's work is already on trunk.
func (l *Loop) finish(ctx context.Context, s Setting, t Ticket, job *Job, tr *TicketResult, after string,
	stop func(error) (TicketResult, error), done func(string, string, error) (TicketResult, error)) (TicketResult, error) {
	i := slices.Index(s.SuccessAction, after)
	if i < 0 {
		return stop(fmt.Errorf("the resume of %s names the step %q, not one of the success actions %v", t.Ref(), after, s.SuccessAction))
	}
	fmt.Fprintf(l.deps.Out, "%s: its run finished %s, so the steps up to it are skipped.\n", t.Ref(), strings.Join(s.SuccessAction[:i+1], ", "))
	job.Attempt = 1
	tr.Attempts = 0
	err := l.runActions(ctx, s.SuccessAction[i+1:], job)
	var failure *Failure
	if err != nil && !errors.As(err, &failure) {
		return stop(err)
	}
	if failure != nil {
		tr.Failure = failure.Error()
		if err := l.deps.Tracker.Comment(ctx, t, failureComment(s, 1, failure, job.Values[ValueParked])); err != nil {
			return done(OutcomeStopped, "", fmt.Errorf("write the failure on %s: %w", t.Ref(), err))
		}
		if err := l.deps.Tracker.SetStatus(ctx, t, s.Failure); err != nil {
			return done(OutcomeStopped, "", fmt.Errorf("set %s to %s: %w", t.Ref(), s.Failure, err))
		}
		fmt.Fprintf(l.deps.Out, "%s: %s -> %s.\n", t.Ref(), s.InProgress, s.Failure)
		return done(OutcomeFailure, s.Failure, nil)
	}
	if err := l.deps.Tracker.SetStatus(ctx, t, s.Success); err != nil {
		return done(OutcomeStopped, "", fmt.Errorf("set %s to %s: %w", t.Ref(), s.Success, err))
	}
	fmt.Fprintf(l.deps.Out, "%s: %s -> %s.\n", t.Ref(), s.InProgress, s.Success)
	return done(OutcomeSuccess, s.Success, nil)
}

// valueBeforeDone marks a Before step that passed on this ticket: a later
// attempt (the fix of the agent's own work) does not run it again.
func valueBeforeDone(name string) string { return "before-done:" + name }

// before runs the setting's Before steps that have not passed yet on this
// ticket. A failed step is the attempt's failure, as a failed check is.
func (l *Loop) before(ctx context.Context, job *Job) error {
	for _, name := range job.Setting.Before {
		if job.Values[valueBeforeDone(name)] != "" {
			continue
		}
		step, ok := l.deps.Actions[name]
		if !ok {
			return fmt.Errorf("no action named %q", name)
		}
		if err := step(ctx, job); err != nil {
			return asFailure(name, err)
		}
		job.Values[valueBeforeDone(name)] = "yes"
	}
	return nil
}

// verify runs the built-in changed-files check, the setting's checks and its
// success action.
func (l *Loop) verify(ctx context.Context, job *Job, snap Snapshot) error {
	changed, err := l.deps.Workspace.Changed(ctx, snap)
	if err != nil {
		return err
	}
	if out := outside(changed, job.MayChange); len(out) > 0 {
		return Fail(CheckChangedFiles, fmt.Sprintf("the %s changed files outside the paths of its step (%s): %s", job.Setting.Agent, strings.Join(job.MayChange, ", "), strings.Join(out, ", ")))
	}
	for _, name := range job.Setting.Checks {
		step, ok := l.deps.Checks[name]
		if !ok {
			return fmt.Errorf("no check named %q", name)
		}
		if err := step(ctx, job); err != nil {
			return asFailure(name, err)
		}
	}
	return l.runActions(ctx, job.Setting.SuccessAction, job)
}

func (l *Loop) runActions(ctx context.Context, names []string, job *Job) error {
	for _, name := range names {
		step, ok := l.deps.Actions[name]
		if !ok {
			return fmt.Errorf("no action named %q", name)
		}
		if err := step(ctx, job); err != nil {
			var f *Failure
			if errors.As(err, &f) {
				return err
			}
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func asFailure(check string, err error) error {
	var f *Failure
	if errors.As(err, &f) && f.Check == "" {
		f.Check = check
	}
	return err
}

// outside returns the changed files under none of the allowed paths: a path
// is in scope when it is an allowed path or under one.
func outside(changed, allowed []string) []string {
	var out []string
	for _, c := range changed {
		in := false
		for _, p := range allowed {
			p = strings.TrimSuffix(p, "/")
			if c == p || strings.HasPrefix(c, p+"/") {
				in = true
				break
			}
		}
		if !in {
			out = append(out, c)
		}
	}
	return out
}

var (
	sigNumbers = regexp.MustCompile(`[0-9a-f]{7,40}|\d+(\.\d+)?`)
	sigSpace   = regexp.MustCompile(`\s+`)
)

// signature is the failure without what changes from run to run (numbers,
// durations, commit SHAs, spacing): two attempts with the same signature
// failed the same way.
func signature(s string) string {
	return sigSpace.ReplaceAllString(sigNumbers.ReplaceAllString(strings.ToLower(s), "#"), " ")
}

func failureComment(s Setting, attempts int, f *Failure, parked string) string {
	c := fmt.Sprintf("**%s**: moved to %s after %d attempt(s): the check `%s` failed.\n\n```\n%s\n```\n",
		s.Agent, s.Failure, attempts, f.Check, strings.TrimSpace(f.Reason))
	if parked != "" {
		c += "\nThe unfinished work is " + parked + ".\n"
	}
	return c
}

// Package batch advances several ready stories in one `implement` run
// (optivem/gh-optivem#320). Stories that change different use cases run in
// parallel; stories that change the same use case run one after the other,
// in queue order, so two stories never change one use case's tests and DSL at
// the same time. No new story starts while the PRs waiting for review, plus
// the stories still running (each will open one), are at or above the limit,
// so AI work never piles up more PRs than the reviewers can take.
//
// The package is pure scheduling: the caller injects the story runner and the
// waiting-PR counter, so it is tested with fakes and knows nothing of GitHub,
// git or Docker. Each story keeps its own branch and state through its runner
// (a checkout per story); one story's failure is recorded and never stops the
// other stories.
package batch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Story is one ready story of the queue.
type Story struct {
	// ID is the story's ticket id (the issue number on GitHub).
	ID    string
	Title string
	// UseCase is the use case the story changes (UC-NNN), "" when it has
	// none: such a story shares a lane with no other story.
	UseCase string
}

// Ref is the story's ref as the run output prints it.
func (s Story) Ref() string { return "#" + s.ID }

// laneKey is the serialization key: the use case, or the story itself when
// it has none.
func (s Story) laneKey() string {
	if s.UseCase != "" {
		return s.UseCase
	}
	return s.Ref()
}

// Lane is the stories that run one after the other: the stories of one use
// case, in queue order.
type Lane struct {
	Key     string
	Stories []Story
}

// Plan groups stories into lanes by use case, lanes in the order of their
// first story in the queue.
func Plan(stories []Story) []Lane {
	var lanes []Lane
	idx := map[string]int{}
	for _, s := range stories {
		k := s.laneKey()
		i, ok := idx[k]
		if !ok {
			i = len(lanes)
			idx[k] = i
			lanes = append(lanes, Lane{Key: k})
		}
		lanes[i].Stories = append(lanes[i].Stories, s)
	}
	return lanes
}

// Result is what happened to one story of the run.
type Result struct {
	Story Story
	// Started is false when the story did not start (Reason says why).
	Started bool
	// Outcome is the story run's result ("waiting-for-review", "done",
	// "needs-approval", "handed-to-human", "failed") when it started.
	Outcome string
	// Err is the story run's error, or the error that kept it from starting.
	Err    error
	Reason string
}

// Failed reports whether the story failed, or could not start on an error.
func (r Result) Failed() bool { return r.Err != nil || r.Outcome == OutcomeFailed }

// DeferredError is what RunStory returns for a story it did not start
// because it must wait (e.g. for the merge of the PR of the story before it
// on the same use case): the story is recorded as not started with Reason,
// never as failed.
type DeferredError struct{ Reason string }

func (e *DeferredError) Error() string { return "deferred: " + e.Reason }

// Deferred returns a DeferredError with the reason.
func Deferred(reason string) error { return &DeferredError{Reason: reason} }

// OutcomeFailed is the outcome of a story run that failed.
const OutcomeFailed = "failed"

// OutcomeInterrupted is the outcome of a story run cut short by the batch
// being cancelled (Ctrl-C).
const OutcomeInterrupted = "interrupted"

// Options configures Run.
type Options struct {
	Stories []Story
	// Limit is the number of PRs waiting for review at which no new story
	// starts; LimitWhy explains it in the run output (the settings it
	// comes from).
	Limit    int
	LimitWhy string
	// Waiting counts the PRs waiting for review now.
	Waiting func(context.Context) (int, error)
	// RunStory advances one story to its next PR or end state and returns
	// its outcome. It is called from several goroutines at once, one per
	// lane.
	RunStory func(context.Context, Story) (outcome string, err error)
	// Out receives the run output: the plan, each start, each end and
	// each story that did not start, with why.
	Out io.Writer
}

// Run advances opts.Stories, one goroutine per lane, and returns one Result
// per story in queue order.
func Run(ctx context.Context, opts Options) []Result {
	out := &syncWriter{w: opts.Out}
	if opts.Out == nil {
		out.w = io.Discard
	}
	lanes := Plan(opts.Stories)
	printPlan(out, lanes)

	g := &gate{limit: opts.Limit, why: opts.LimitWhy, waiting: opts.Waiting}
	g.cond = sync.NewCond(&g.mu)
	results := make(map[string]Result, len(opts.Stories))
	var mu sync.Mutex
	record := func(r Result) {
		mu.Lock()
		results[r.Story.ID] = r
		mu.Unlock()
	}

	var wg sync.WaitGroup
	for _, lane := range lanes {
		wg.Add(1)
		go func(lane Lane) {
			defer wg.Done()
			for _, s := range lane.Stories {
				if err := ctx.Err(); err != nil {
					record(Result{Story: s, Err: err, Reason: "the run was cancelled"})
					continue
				}
				ok, waiting, reason, err := g.acquire(ctx)
				if err != nil {
					out.printf("Not starting %s: counting the PRs waiting for review failed: %v\n", s.Ref(), err)
					record(Result{Story: s, Err: err, Reason: "counting the PRs waiting for review failed"})
					continue
				}
				if !ok {
					out.printf("Not starting %s: %s.\n", s.Ref(), reason)
					record(Result{Story: s, Reason: reason})
					continue
				}
				var once sync.Once
				announce := func() {
					once.Do(func() {
						out.printf("Starting %s%s: %d PR(s) waiting for review, limit %d.\n", s.Ref(), useCaseSuffix(s), waiting, opts.Limit)
					})
				}
				outcome, err := runStory(context.WithValue(ctx, announceKey{}, announce), opts.RunStory, s)
				g.release()
				if err != nil {
					var deferred *DeferredError
					if errors.As(err, &deferred) {
						out.printf("Not starting %s: %s.\n", s.Ref(), deferred.Reason)
						record(Result{Story: s, Reason: deferred.Reason})
						continue
					}
					announce()
					// An error after the batch context was cancelled (Ctrl-C during
					// the checks before the child starts) is the interruption, not
					// the story's failure.
					if ctx.Err() != nil {
						out.printf("%s: %s (the run was cancelled).\n", s.Ref(), OutcomeInterrupted)
						record(Result{Story: s, Started: true, Outcome: OutcomeInterrupted})
						continue
					}
					out.printf("%s failed: %v (the other stories go on).\n", s.Ref(), err)
					record(Result{Story: s, Started: true, Outcome: OutcomeFailed, Err: err})
					continue
				}
				announce()
				out.printf("%s: %s.\n", s.Ref(), outcome)
				record(Result{Story: s, Started: true, Outcome: outcome})
			}
		}(lane)
	}
	wg.Wait()

	ordered := make([]Result, 0, len(opts.Stories))
	for _, s := range opts.Stories {
		ordered = append(ordered, results[s.ID])
	}
	return ordered
}

type announceKey struct{}

// Announce tells the batch that the story passed its start checks (it is not
// deferred) and is about to do work: the batch then logs "Starting <story>".
// A RunStory that never calls it gets the line when it returns without
// deferring, so a deferred story logs only "Not starting".
func Announce(ctx context.Context) {
	if f, ok := ctx.Value(announceKey{}).(func()); ok {
		f()
	}
}

// runStory runs one story, turning a panic into its failure so one story
// never takes the others down.
func runStory(ctx context.Context, run func(context.Context, Story) (string, error), s Story) (outcome string, err error) {
	defer func() {
		if p := recover(); p != nil {
			outcome, err = "", fmt.Errorf("panic: %v", p)
		}
	}()
	return run(ctx, s)
}

// printPlan says which stories run in parallel and which one after the
// other, and why.
func printPlan(out *syncWriter, lanes []Lane) {
	if len(lanes) == 0 {
		out.printf("No ready stories.\n")
		return
	}
	var keys []string
	for _, l := range lanes {
		keys = append(keys, l.Key)
		if len(l.Stories) > 1 {
			var refs []string
			for _, s := range l.Stories {
				refs = append(refs, s.Ref())
			}
			out.printf("%s one after the other: they change the same use case %s.\n", strings.Join(refs, ", "), l.Key)
		} else if l.Stories[0].UseCase == "" {
			out.printf("%s has no use case: it runs on its own.\n", l.Key)
		}
	}
	if len(lanes) > 1 {
		out.printf("In parallel: %s (different use cases).\n", strings.Join(keys, ", "))
	}
}

func useCaseSuffix(s Story) string {
	if s.UseCase == "" {
		return ""
	}
	return " (" + s.UseCase + ")"
}

// gate admits a story while the PRs waiting for review plus the stories
// running stay below the limit. A running story counts as the PR it will
// open, so stories started at the same moment never overshoot the limit
// together. When the limit is reached and stories are running, a lane waits
// for one to end (it may fail and open no PR); when nothing runs, the limit
// stays reached for the rest of the run.
type gate struct {
	mu       sync.Mutex
	cond     *sync.Cond
	limit    int
	why      string
	waiting  func(context.Context) (int, error)
	running  int
	full     bool
	fullWhy  string
	lastSeen int
}

func (g *gate) acquire(ctx context.Context) (ok bool, waiting int, reason string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for {
		if g.full {
			return false, g.lastSeen, g.fullWhy, nil
		}
		n, err := g.waiting(ctx)
		if err != nil {
			return false, 0, "", err
		}
		g.lastSeen = n
		if n+g.running < g.limit {
			g.running++
			return true, n, "", nil
		}
		if g.running == 0 {
			g.full = true
			g.fullWhy = fmt.Sprintf("%d PR(s) wait for review, at or above the limit of %d", n, g.limit)
			if g.why != "" {
				g.fullWhy += " (" + g.why + ")"
			}
			return false, n, g.fullWhy, nil
		}
		g.cond.Wait()
	}
}

func (g *gate) release() {
	g.mu.Lock()
	g.running--
	g.cond.Broadcast()
	g.mu.Unlock()
}

// syncWriter serializes the lanes' output lines.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) printf(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, format, args...)
}

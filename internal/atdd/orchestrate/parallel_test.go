package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// slowLauncher records when each ticket's agent starts and ends and how many
// run at once.
type slowLauncher struct {
	mu      sync.Mutex
	now     int
	most    int
	events  []string
	workdir map[string]string
}

func (l *slowLauncher) Launch(_ context.Context, job Job) (Report, error) {
	l.mu.Lock()
	l.now++
	if l.now > l.most {
		l.most = l.now
	}
	l.events = append(l.events, "start "+job.Ticket.ID)
	l.mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	l.mu.Lock()
	l.now--
	l.events = append(l.events, "end "+job.Ticket.ID)
	l.mu.Unlock()
	return Report{}, nil
}

func onUseCase(id, uc string) struct {
	t      Ticket
	status string
} {
	x := at(id, tracker.StatusAcceptanceTestsApproved)
	x.t.UseCase = uc
	return x
}

func parallelRig(tr *fakeTracker, l Launcher) (*rig, *Loop, *[]string) {
	r := newRig(tr)
	lp := r.loop(Options{Parallel: 3})
	var mu sync.Mutex
	var checkouts []string
	lp.deps.ForTicket = func(_ context.Context, t Ticket) (TicketDeps, error) {
		mu.Lock()
		checkouts = append(checkouts, t.ID)
		mu.Unlock()
		return TicketDeps{Launcher: l, Workspace: &fakeWorkspace{}, Checks: lp.deps.Checks, Actions: lp.deps.Actions}, nil
	}
	return r, lp, &checkouts
}

func TestRun_TicketsOnOneUseCaseRunOneAfterTheOtherOthersInParallel(t *testing.T) {
	tr := newTracker(onUseCase("1", "UC-1"), onUseCase("2", "UC-1"), onUseCase("3", "UC-2"))
	sl := &slowLauncher{}
	_, lp, checkouts := parallelRig(tr, sl)
	res, err := lp.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sl.most != 2 {
		t.Errorf("most at once = %d, want 2 (UC-1 and UC-2): %v", sl.most, sl.events)
	}
	end1, start2 := -1, -1
	for i, e := range sl.events {
		switch e {
		case "end 1":
			end1 = i
		case "start 2":
			start2 = i
		}
	}
	if start2 < end1 {
		t.Errorf("#2 shares UC-1 with #1, so it starts after #1 ends: %v", sl.events)
	}
	if len(*checkouts) != 3 || len(res.Tickets) != 3 {
		t.Errorf("each ticket gets its own checkout: %v, results %d", *checkouts, len(res.Tickets))
	}
	for _, id := range []string{"h1", "h2", "h3"} {
		if tr.status[id] != tracker.StatusDevelopmentDone {
			t.Errorf("%s = %q", id, tr.status[id])
		}
	}
}

func TestRun_OneFailureNeverStopsTheOthers(t *testing.T) {
	tr := newTracker(onUseCase("1", "UC-1"), onUseCase("2", "UC-2"))
	r, lp, _ := parallelRig(tr, &slowLauncher{})
	r.fail[CheckStoryTestsPass] = func(job *Job) error {
		if job.Ticket.ID == "1" {
			return Fail("", "still red")
		}
		return nil
	}
	if _, err := lp.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tr.status["h1"] != tracker.StatusCodeBlocked || tr.status["h2"] != tracker.StatusDevelopmentDone {
		t.Errorf("statuses = %v", tr.status)
	}
}

func TestRun_ATicketThatStopsTheRunLetsTheRunningOnesEnd(t *testing.T) {
	tr := newTracker(onUseCase("1", "UC-1"), onUseCase("2", "UC-2"), onUseCase("3", "UC-3"))
	_, lp, _ := parallelRig(tr, &slowLauncher{})
	inner := lp.deps.ForTicket
	lp.deps.ForTicket = func(ctx context.Context, t Ticket) (TicketDeps, error) {
		if t.ID == "2" {
			return TicketDeps{}, errors.New("no room for its worktree")
		}
		return inner(ctx, t)
	}
	lp.opts.Parallel = 2
	res, err := lp.Run(context.Background())
	if err == nil {
		t.Fatal("the checkout error stops the run")
	}
	if tr.status["h1"] != tracker.StatusDevelopmentDone {
		t.Errorf("the running #1 ends: %q", tr.status["h1"])
	}
	if tr.status["h3"] != tracker.StatusAcceptanceTestsApproved {
		t.Errorf("no new ticket after the stop: #3 = %q (%s)", tr.status["h3"], fmt.Sprint(res.Stopped))
	}
}

func TestRun_TheWIPLimitCountsTheTestsBeingWritten(t *testing.T) {
	tr := newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved), at("2", tracker.StatusAcceptanceCriteriaApproved))
	sl := &slowLauncher{}
	_, lp, _ := parallelRig(tr, sl)
	lp.opts.WIPLimit = 1
	if _, err := lp.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sl.most != 1 || tr.status["h2"] != tracker.StatusAcceptanceCriteriaApproved {
		t.Errorf("one ticket in writing already fills a WIP limit of 1: most %d, #2 %q", sl.most, tr.status["h2"])
	}
}

func TestIn_EveryCommandOfTheTicketRunsInItsCheckoutWithItsEnv(t *testing.T) {
	r := gitRepo(t)
	other := gitRepo(t)
	td, err := (&Real{Dir: r.Dir, Tracker: &boardStub{}}).In(other.Dir, []string{"GIT_AUTHOR_NAME=ticket-checkout"})
	if err != nil {
		t.Fatal(err)
	}
	rw := td.Workspace.(*Real)
	if rw.Dir != other.Dir {
		t.Errorf("dir = %s", rw.Dir)
	}
	out, err := rw.git(context.Background(), "var", "GIT_AUTHOR_IDENT")
	if err != nil || !strings.Contains(out, "ticket-checkout") {
		t.Errorf("env not passed: %q %v", out, err)
	}
}

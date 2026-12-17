package orchestrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// Parking pushes only the ticket's paths to its blocked branch; a file
// outside them is put aside in a local stash, never on the branch.
func TestPark_OnlyTheTicketsPathsGoOnItsBranch(t *testing.T) {
	r := gitRepo(t)
	bare := withOrigin(t, r)
	ctx := context.Background()
	write(t, r.Dir, "tests/AT.java", "wip")
	write(t, r.Dir, "stray.txt", "not the ticket's")
	job := &Job{Ticket: Ticket{ID: "5", Title: "Pay"}, Setting: Setting{Agent: AcceptanceTestsWriter}, Attempt: 1, MayChange: []string{"tests"}, Values: map[string]string{}}
	if err := r.park(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := r.Ready(ctx); err != nil {
		t.Errorf("parking leaves a clean checkout: %v", err)
	}
	if out, err := exec.Command("git", "-C", bare, "show", "blocked/5:tests/AT.java").CombinedOutput(); err != nil || string(out) != "wip" {
		t.Errorf("the branch holds the ticket's work: %s %v", out, err)
	}
	if out, err := exec.Command("git", "-C", bare, "show", "blocked/5:stray.txt").CombinedOutput(); err == nil {
		t.Errorf("a file outside the ticket's paths is on its branch: %s", out)
	}
	if list, _ := r.git(ctx, "stash", "list"); !strings.Contains(list, "outside the paths of") {
		t.Errorf("stash list = %q", list)
	}
	if !strings.Contains(job.Values[ValueParked], "stray.txt") {
		t.Errorf("parked = %q", job.Values[ValueParked])
	}
}

// The tidy-up is checked like the code writer's work: after it, the
// component tests and the mutation gate run again (Control 31).
func TestTidyUp_TheComponentTestsAndMutationRunAgainAfterIt(t *testing.T) {
	cfg := &projectconfig.Config{}
	cfg.System.Architecture = projectconfig.ArchMonolith
	cfg.System.InnerLoop.Mode = projectconfig.InnerLoopTestAfter
	s := &selfRecorder{fail: map[string]string{"mutation": "3 mutants survived"}}
	launched := 0
	r := &Real{Cfg: cfg, Exec: s.exec, Self: "self", Out: io.Discard,
		refactorSignal: func(*projectconfig.Config, string, io.Writer) (bool, string, error) {
			return true, "- long method", nil
		},
		launchAgent: func(context.Context, Job) (Report, error) { launched++; return Report{}, nil },
	}
	err := r.tidyUp(context.Background(), &Job{Values: map[string]string{OutputTestNames: "shouldPay"}})
	var f *Failure
	if !errors.As(err, &f) || f.Check != ActionTidyUp || !strings.Contains(f.Reason, "mutants survived") {
		t.Fatalf("err = %v", err)
	}
	if launched != 1 || !slices.Contains(s.calls, "component-test run --component monolith --suite component") {
		t.Errorf("launched %d, calls = %v", launched, s.calls)
	}
}

// The acceptance tests writer's checkout holds no system code: it is told
// not to run its tests and may not; no Claude settings file widens any
// agent's allowlist.
func TestAgentOptions_TheTestsWriterRunsNoTestAndNoSettingsLoad(t *testing.T) {
	r := &Real{Cfg: shopConfig(t), Dir: t.TempDir(), LogDir: t.TempDir(), Tracker: &boardStub{body: "## Acceptance Criteria\n- UC-001.4 ..."}}
	for _, s := range Settings() {
		opts, err := r.agentOptions(context.Background(), Job{Setting: s, Ticket: Ticket{ID: "72"}, Attempt: 1, Attempts: 2, Values: map[string]string{}})
		if err != nil {
			t.Fatal(err)
		}
		if opts.SettingSources != clauderun.SettingSourcesNone {
			t.Errorf("%s: setting sources = %q", s.Agent, opts.SettingSources)
		}
		runs := slices.Contains(opts.AllowedTools, "Bash(gh optivem system-test run *)")
		told := strings.Contains(opts.OverrideText, "Do not run your tests")
		if s.Agent == AcceptanceTestsWriter && (runs || !told || !slices.Contains(opts.AllowedTools, "Bash(gh optivem system-test compile*)")) {
			t.Errorf("tests writer: tools %v, told not to run: %v", opts.AllowedTools, told)
		}
		if s.Agent == CodeWriter && (!runs || told) {
			t.Errorf("code writer: tools %v, told not to run: %v", opts.AllowedTools, told)
		}
	}
}

// A run that stalled longer than the stale limit finds, at its next
// refresh, that another run took the ticket over.
func TestRealTracker_ARefreshFindsTheTicketTakenOver(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	b := &boardStub{at: now}
	got, err := NewTracker(b)
	if err != nil {
		t.Fatal(err)
	}
	rt := got.(*realTracker)
	rt.now = func() time.Time { return now }
	rt.staleAfter = time.Hour
	tk := Ticket{ID: "1", Handle: "h1"}
	b.timed = []tracker.Comment{{ID: "c1", Body: tracker.PickedUpBy(rt.run), Created: now.Add(-20 * time.Minute)}}
	if err := rt.Refresh(context.Background(), tk); err != nil {
		t.Errorf("its own live pick-up: %v", err)
	}
	b.timed = []tracker.Comment{
		{ID: "c1", Body: tracker.PickedUpBy(rt.run), Created: now.Add(-3 * time.Hour)},
		{ID: "c2", Body: tracker.PickedUpBy("other run") + pickUpResumed, Created: now.Add(-time.Minute)},
	}
	if err := rt.Refresh(context.Background(), tk); !errors.Is(err, tracker.ErrClaimLost) || !strings.Contains(err.Error(), "other run") {
		t.Errorf("taken over: %v", err)
	}
}

type takenOverTracker struct{ *fakeTracker }

func (takenOverTracker) RefreshEvery() time.Duration { return time.Millisecond }
func (takenOverTracker) Refresh(context.Context, Ticket) error {
	return fmt.Errorf("%w: taken over", tracker.ErrClaimLost)
}

type waitingLauncher struct{}

func (waitingLauncher) Launch(ctx context.Context, _ Job) (Report, error) {
	<-ctx.Done()
	return Report{}, ctx.Err()
}

// A run whose claim was taken over stops working the ticket: its work is
// kept (the failure action), the ticket is left to the run that owns it, and
// the run goes on.
func TestRun_ATicketTakenOverIsLeftToTheOtherRun(t *testing.T) {
	r := newRig(newTracker(at("1", tracker.StatusAcceptanceCriteriaApproved)))
	l := r.loop(Options{})
	l.deps.Tracker = takenOverTracker{r.tr}
	l.deps.Launcher = waitingLauncher{}
	res, err := l.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tickets) != 1 || res.Tickets[0].Outcome != OutcomeLost {
		t.Fatalf("result = %+v", res)
	}
	if r.tr.status["h1"] != tracker.StatusAcceptanceTestsInProgress || len(r.tr.comments["1"]) != 0 {
		t.Errorf("status %q, comments %v: the ticket is left to the other run", r.tr.status["h1"], r.tr.comments["1"])
	}
	if !slices.Contains(r.steps, "park#1@1") {
		t.Errorf("steps = %v: the work is kept", r.steps)
	}
}

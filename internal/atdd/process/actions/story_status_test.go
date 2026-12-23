package actions

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// statusTracker records every SetStatus call (optivem/gh-optivem#346) and
// every Claim, as "claim <handle> <from> -> <to>" (optivem/gh-optivem#390);
// claimErr makes every Claim fail. kind is what Classify returns.
type statusTracker struct {
	fakeTracker
	statuses []string
	claimErr error
	kind     string
	// regressions are the open regression bugs; regErr fails the read.
	regressions []tracker.Issue
	regErr      error
}

func (s *statusTracker) OpenRegressions(context.Context) ([]tracker.Issue, error) {
	return s.regressions, s.regErr
}

func (s *statusTracker) SetStatus(_ context.Context, handle, status string) error {
	s.statuses = append(s.statuses, handle+" "+status)
	return nil
}

func (s *statusTracker) Claim(_ context.Context, handle, from, to string) error {
	if s.claimErr != nil {
		return s.claimErr
	}
	s.statuses = append(s.statuses, "claim "+handle+" "+from+" -> "+to)
	return nil
}

func (s *statusTracker) Classify(context.Context, tracker.Issue) (string, bool, error) {
	return s.kind, s.kind != "", nil
}

func newStatusActions() (actions, *statusTracker) {
	tk := &statusTracker{}
	a := newActions(Deps{Tracker: tk, Stdout: &bytes.Buffer{}})
	return a, tk
}

// Marking a ticket in progress claims it where the side is known
// (optivem/gh-optivem#390): implement-ticket's MARK_IN_PROGRESS (no story-stage
// yet) claims a bug or a task Ready -> Tests In Progress and leaves a story
// alone; after story-stage the tests side claims Ready -> Tests In Progress,
// the code side Tests Approved -> Code In Progress (a sent-back tests fix run
// is picked up by a comment: TestClaimSentBack_*). The code side has no fix
// run or CI fix of its own (optivem/gh-optivem#397): such a stage is an error,
// with nothing moved.
func TestMoveToInProgress_ClaimsWhereTheSideIsKnown(t *testing.T) {
	for _, tc := range []struct {
		name, kind, stage string
		fix               bool
		want              []string
	}{
		{"bug before story-stage", "bug", "", false, []string{"claim o/r#1 Acceptance Criteria Approved -> Acceptance Tests In Progress"}},
		{"task, story-stage none", "task", "none", false, []string{"claim o/r#1 Acceptance Criteria Approved -> Acceptance Tests In Progress"}},
		{"story before story-stage", "story", "", false, nil},
		{"feature before story-stage", "Feature", "", false, nil},
		{"story tests side", "story", "tests", false, []string{"claim o/r#1 Acceptance Criteria Approved -> Acceptance Tests In Progress"}},
		{"story code side", "story", "code", false, []string{"claim o/r#1 Acceptance Tests Approved -> Code In Progress"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tk := newStatusActions()
			tk.kind = tc.kind
			ctx := statemachine.NewContext()
			ctx.Set(CtxKeyIssueHandle, "o/r#1")
			ctx.Set("issue-url", "https://github.com/o/r/issues/1")
			if tc.stage != "" {
				ctx.Set(CtxKeyStoryStage, tc.stage)
				ctx.Set(CtxKeyStoryFixRun, tc.fix)
			}
			if out := a.moveToInProgress(ctx); out.Err != nil {
				t.Fatal(out.Err)
			}
			if !reflect.DeepEqual(tk.statuses, tc.want) {
				t.Errorf("moves = %q, want %q", tk.statuses, tc.want)
			}
		})
	}
}

// A ticket with no type cannot be told a story or not, so MARK_IN_PROGRESS
// fails without moving it.
func TestMoveToInProgress_UntypedTicketFails(t *testing.T) {
	a, tk := newStatusActions()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	ctx.Set("issue-url", "https://github.com/o/r/issues/1")
	if out := a.moveToInProgress(ctx); out.Err == nil || !strings.Contains(out.Err.Error(), "no ticket type") {
		t.Fatalf("err = %v, want a no-ticket-type error", out.Err)
	}
	if len(tk.statuses) != 0 {
		t.Errorf("moves = %q, want none", tk.statuses)
	}
}

// A lost claim stops the step with the tracker's error, naming the ticket and
// both statuses, and moves nothing.
func TestClaims_LostClaimStopsTheRun(t *testing.T) {
	lost := tracker.ClaimLostError("o/r#1", tracker.StatusTestsInProgress, tracker.StatusReady)
	for name, move := range map[string]func(actions, *statemachine.Context) statemachine.Outcome{
		"refinement":  actions.moveToInRefinement,
		"in progress": actions.moveToInProgress,
	} {
		t.Run(name, func(t *testing.T) {
			a, tk := newStatusActions()
			tk.kind = "bug"
			tk.claimErr = lost
			ctx := statemachine.NewContext()
			ctx.Set(CtxKeyIssueHandle, "o/r#1")
			ctx.Set("issue-url", "https://github.com/o/r/issues/1")
			out := move(a, ctx)
			if !errors.Is(out.Err, tracker.ErrClaimLost) || !strings.Contains(out.Err.Error(), "o/r#1 is Acceptance Tests In Progress, expected Acceptance Criteria Approved") {
				t.Fatalf("err = %v, want the lost claim", out.Err)
			}
			if len(tk.statuses) != 0 {
				t.Errorf("moves = %q, want none", tk.statuses)
			}
		})
	}
}

// Refinement claims the ticket Selected -> Business Needs In Preparation; the Ready and
// acceptance moves are plain SetStatus moves on the canonical statuses.
func TestMoveToRefinementReadyAcceptance_CanonicalStatuses(t *testing.T) {
	a, tk := newStatusActions()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	for _, move := range []func(*statemachine.Context) statemachine.Outcome{a.moveToInRefinement, a.moveToReady, a.moveToInAcceptance} {
		if out := move(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	want := []string{"claim o/r#1 " + tracker.StatusSelected + " -> " + tracker.StatusBusinessNeedsInPreparation, "o/r#1 " + tracker.StatusReady, "o/r#1 " + tracker.StatusInAcceptance}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
}

// While a regression bug is open no new story work starts
// (optivem/gh-optivem#395): a claim from Selected or Ready is refused, naming
// the regression, with nothing moved. The regression bug itself, a story
// already approved (Tests Approved -> Code In Progress) are still claimed.
func TestClaims_OpenRegressionBlocksNewWork(t *testing.T) {
	reg := []tracker.Issue{{ID: "9", Title: "Regression: shouldB", Handle: "o/r#9"}}
	for _, tc := range []struct {
		name, handle string
		move         func(actions, *statemachine.Context) statemachine.Outcome
		stage        string
		blocked      bool
	}{
		{"refinement from Selected", "o/r#1", actions.moveToInRefinement, "", true},
		{"story tests side from Ready", "o/r#1", actions.moveToInProgress, "tests", true},
		{"bug from Ready", "o/r#1", actions.moveToInProgress, "", true},
		{"the regression bug itself", "o/r#9", actions.moveToInProgress, "", false},
		{"story code side", "o/r#1", actions.moveToInProgress, "code", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tk := newStatusActions()
			tk.kind = "bug"
			tk.regressions = reg
			ctx := statemachine.NewContext()
			ctx.Set(CtxKeyIssueHandle, tc.handle)
			ctx.Set("issue-url", "https://github.com/o/r/issues/1")
			if tc.stage != "" {
				ctx.Set(CtxKeyStoryStage, tc.stage)
				ctx.Set(CtxKeyStoryFixRun, false)
			}
			out := tc.move(a, ctx)
			if tc.blocked {
				if out.Err == nil || !strings.Contains(out.Err.Error(), "regression bug is open") || !strings.Contains(out.Err.Error(), "#9") {
					t.Fatalf("err = %v, want a refusal naming #9", out.Err)
				}
				if len(tk.statuses) != 0 {
					t.Errorf("moves = %q, want none", tk.statuses)
				}
				return
			}
			if out.Err != nil || len(tk.statuses) != 1 {
				t.Errorf("err = %v, moves = %q, want one claim", out.Err, tk.statuses)
			}
		})
	}
}

// A failed read of the regressions, or a tracker that cannot list them, stops
// the claim: never read as "none open".
func TestClaims_RegressionReadFailureStopsTheClaim(t *testing.T) {
	a, tk := newStatusActions()
	tk.regErr = errors.New("HTTP 403")
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	if out := a.moveToInRefinement(ctx); out.Err == nil || !strings.Contains(out.Err.Error(), "HTTP 403") || len(tk.statuses) != 0 {
		t.Errorf("err = %v, moves = %q, want the read error and no move", out.Err, tk.statuses)
	}
	a = newActions(Deps{Tracker: &fakeTracker{}, Stdout: &bytes.Buffer{}})
	if out := a.moveToInRefinement(ctx); out.Err == nil || !strings.Contains(out.Err.Error(), "cannot list open regression bugs") {
		t.Errorf("err = %v, want an unsupported-tracker error", out.Err)
	}
}

// With no regression open, new work is claimed as before.
func TestClaims_NoRegressionClaims(t *testing.T) {
	a, tk := newStatusActions()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	if out := a.moveToInRefinement(ctx); out.Err != nil || len(tk.statuses) != 1 {
		t.Errorf("err = %v, moves = %q, want one claim", out.Err, tk.statuses)
	}
}

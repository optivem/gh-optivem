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

// Opening a story PR sets the status of its side in one SetStatus call: Tests
// In Review for the tests PR, Development Done for the code PR
// (optivem/gh-optivem#389).
func TestSetStoryInReview_SetsTheSideOfThePR(t *testing.T) {
	a, tk := newStatusActions()
	for _, side := range []string{"tests", "code"} {
		ctx := statemachine.NewContext()
		ctx.Set(CtxKeyIssueHandle, "o/r#1")
		if err := a.setStoryInReview(ctx, side); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"o/r#1 " + tracker.StatusTestsInReview, "o/r#1 " + tracker.StatusDevelopmentDone}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	if err := a.setStoryInReview(ctx, "spec"); err == nil {
		t.Error("a side that is not a story side: want an error")
	}
}

// A run that finds the story's PR still waiting puts the ticket back In
// review for that PR's side (the run began by marking it In progress).
func TestRestoreInReview_FollowsTheWaitingBranch(t *testing.T) {
	a, tk := newStatusActions()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	for _, branch := range []string{"story/1-tests", "story/1-code"} {
		if err := a.restoreInReview(ctx, branch); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"o/r#1 " + tracker.StatusTestsInReview, "o/r#1 " + tracker.StatusDevelopmentDone}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
}

// The code PR merged: the ticket takes StatusAfterMerge(trunk CI): Done on
// green, Ready on red; without the CI reading it fails, never guesses.
func TestMoveAfterMerge_FollowsTrunkCI(t *testing.T) {
	a, tk := newStatusActions()
	for _, green := range []bool{true, false} {
		ctx := statemachine.NewContext()
		ctx.Set(CtxKeyIssueHandle, "o/r#1")
		ctx.Set(CtxKeyTrunkCIGreen, green)
		if out := a.moveAfterMerge(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	want := []string{"o/r#1 " + tracker.StatusDone, "o/r#1 " + tracker.StatusReady}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	if out := a.moveAfterMerge(ctx); out.Err == nil {
		t.Error("no trunk CI reading: want an error")
	}
}

// Marking a ticket in progress claims it where the side is known
// (optivem/gh-optivem#390): implement-ticket's MARK_IN_PROGRESS (no story-stage
// yet) claims a bug or a task Ready -> Tests In Progress and leaves a story
// alone; after story-stage the tests side claims Ready -> Tests In Progress,
// the code side Tests Approved -> Code In Progress, and a fix run or the CI fix
// sets the side's status with SetStatus, no claim.
func TestMoveToInProgress_ClaimsWhereTheSideIsKnown(t *testing.T) {
	for _, tc := range []struct {
		name, kind, stage string
		fix               bool
		want              []string
	}{
		{"bug before story-stage", "bug", "", false, []string{"claim o/r#1 Ready -> Tests In Progress"}},
		{"task, story-stage none", "task", "none", false, []string{"claim o/r#1 Ready -> Tests In Progress"}},
		{"story before story-stage", "story", "", false, nil},
		{"feature before story-stage", "Feature", "", false, nil},
		{"story tests side", "story", "tests", false, []string{"claim o/r#1 Ready -> Tests In Progress"}},
		{"story code side", "story", "code", false, []string{"claim o/r#1 Tests Approved -> Code In Progress"}},
		{"story tests fix run", "story", "tests", true, []string{"o/r#1 Tests In Progress"}},
		{"story code fix run", "story", "code", true, []string{"o/r#1 Code In Progress"}},
		{"story CI fix", "story", "ci-fix", false, []string{"o/r#1 Code In Progress"}},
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
			if !errors.Is(out.Err, tracker.ErrClaimLost) || !strings.Contains(out.Err.Error(), "o/r#1 is Tests In Progress, expected Ready") {
				t.Fatalf("err = %v, want the lost claim", out.Err)
			}
			if len(tk.statuses) != 0 {
				t.Errorf("moves = %q, want none", tk.statuses)
			}
		})
	}
}

// Refinement claims the ticket Backlog -> In Refinement; the Ready and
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
	want := []string{"claim o/r#1 " + tracker.StatusBacklog + " -> " + tracker.StatusInRefinement, "o/r#1 " + tracker.StatusReady, "o/r#1 " + tracker.StatusInAcceptance}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
}

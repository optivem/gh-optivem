package actions

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// statusTracker records every SetStatus call (optivem/gh-optivem#346).
type statusTracker struct {
	fakeTracker
	statuses []string
}

func (s *statusTracker) SetStatus(_ context.Context, handle, status string) error {
	s.statuses = append(s.statuses, handle+" "+status)
	return nil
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

// Marking a ticket in progress picks the side's status (optivem/gh-optivem#389):
// Code In Progress once story-stage put the story on its code side, Tests In
// Progress otherwise (no stage yet, the tests side, or not a story).
func TestMoveToInProgress_FollowsTheSide(t *testing.T) {
	a, tk := newStatusActions()
	for _, stage := range []string{"", "none", "tests", "code", "ci-fix"} {
		ctx := statemachine.NewContext()
		ctx.Set(CtxKeyIssueHandle, "o/r#1")
		if stage != "" {
			ctx.Set(CtxKeyStoryStage, stage)
		}
		if out := a.moveToInProgress(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	tests, code := "o/r#1 "+tracker.StatusTestsInProgress, "o/r#1 "+tracker.StatusCodeInProgress
	if want := []string{tests, tests, tests, code, code}; !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
}

// The refinement and acceptance moves use the canonical statuses.
func TestMoveToRefinementReadyAcceptance_CanonicalStatuses(t *testing.T) {
	a, tk := newStatusActions()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	for _, move := range []func(*statemachine.Context) statemachine.Outcome{a.moveToInRefinement, a.moveToReady, a.moveToInAcceptance} {
		if out := move(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	want := []string{"o/r#1 " + tracker.StatusInRefinement, "o/r#1 " + tracker.StatusReady, "o/r#1 " + tracker.StatusInAcceptance}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
}

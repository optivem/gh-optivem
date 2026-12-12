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

// Opening a story PR sets In review for its side: native In review plus the
// `tests` / `code` label, in one SetStatus call.
func TestMoveToInReview_SetsTheSideOfThePR(t *testing.T) {
	a, tk := newStatusActions()
	for _, side := range []string{"tests", "code"} {
		ctx := statemachine.NewContext()
		ctx.Set(CtxKeyIssueHandle, "o/r#1")
		ctx.Params[ParamPRLabel] = side
		if out := a.moveToInReview(ctx); out.Err != nil {
			t.Fatal(out.Err)
		}
	}
	want := []string{"o/r#1 " + tracker.StatusInReviewTests, "o/r#1 " + tracker.StatusInReviewCode}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	ctx.Params[ParamPRLabel] = "spec"
	if out := a.moveToInReview(ctx); out.Err == nil {
		t.Error("a pr-label that is not a story side: want an error")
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
	want := []string{"o/r#1 " + tracker.StatusInReviewTests, "o/r#1 " + tracker.StatusInReviewCode}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
}

// The code PR merged: the ticket takes StatusAfterMerge(trunk CI): Done on
// green, Todo on red; without the CI reading it fails, never guesses.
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
	want := []string{"o/r#1 " + tracker.StatusDone, "o/r#1 " + tracker.StatusTodo}
	if !reflect.DeepEqual(tk.statuses, want) {
		t.Errorf("statuses = %q, want %q", tk.statuses, want)
	}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyIssueHandle, "o/r#1")
	if out := a.moveAfterMerge(ctx); out.Err == nil {
		t.Error("no trunk CI reading: want an error")
	}
}

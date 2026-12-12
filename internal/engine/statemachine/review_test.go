package statemachine_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// fakeReview is a ReviewProbe whose PR states are canned per unit.
type fakeReview struct {
	reviews  map[string]statemachine.Review
	merged   []string
	labelled []string
}

func (f *fakeReview) UnitReview(_, unit string) (statemachine.Review, error) {
	return f.reviews[unit], nil
}

func (f *fakeReview) Merged(_ string, r statemachine.Review) error {
	f.merged = append(f.merged, r.URL)
	return nil
}

func (f *fakeReview) ClosedUnmerged(ticket string, r statemachine.Review) error {
	f.labelled = append(f.labelled, ticket)
	return nil
}

func newReviewRig(t *testing.T, reviews map[string]statemachine.Review) (*resumeRig, *fakeReview) {
	t.Helper()
	rig := newResumeRig(t, true)
	fr := &fakeReview{reviews: reviews}
	rig.eng.Resume.Review = fr
	return rig, fr
}

func TestReview_OpenPRWaitsWithoutRerunningTheUnit(t *testing.T) {
	rig, fr := newReviewRig(t, map[string]statemachine.Review{
		"root@FIRST": {Status: statemachine.ReviewOpen, URL: "https://github.com/o/r/pull/7"},
	})
	err := rig.eng.RunProcess("root", newResumeCtx())
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", err)
	}
	if waiting.PR != "https://github.com/o/r/pull/7" || waiting.Unit != "root@FIRST" {
		t.Errorf("waiting = %+v", waiting)
	}
	if len(rig.worked) != 0 {
		t.Errorf("worked = %q, want nothing (the unit's work is on its PR branch)", rig.worked)
	}
	if len(fr.merged)+len(fr.labelled) != 0 {
		t.Errorf("merged %q labelled %q, want neither", fr.merged, fr.labelled)
	}
}

func TestReview_MergedPRIsBroughtInAndTheUnitSkipped(t *testing.T) {
	commit := commitFor(t, "abc123")
	rig, fr := newReviewRig(t, map[string]statemachine.Review{
		"root@FIRST": {Status: statemachine.ReviewMerged, URL: "https://github.com/o/r/pull/7"},
	})
	rig.probe.commits["65|root@FIRST"] = commit
	if err := rig.eng.RunProcess("root", newResumeCtx()); err != nil {
		t.Fatalf("RunProcess: %v", err)
	}
	if want := []string{"https://github.com/o/r/pull/7"}; !reflect.DeepEqual(fr.merged, want) {
		t.Errorf("merged = %q, want %q", fr.merged, want)
	}
	if want := []string{"root@SECOND", ""}; !reflect.DeepEqual(rig.worked, want) {
		t.Errorf("worked = %q, want %q (FIRST resumed after its merge)", rig.worked, want)
	}
}

func TestReview_ClosedUnmergedPRLabelsTheTicketHuman(t *testing.T) {
	rig, fr := newReviewRig(t, map[string]statemachine.Review{
		"root@FIRST": {Status: statemachine.ReviewClosed, URL: "https://github.com/o/r/pull/7"},
	})
	err := rig.eng.RunProcess("root", newResumeCtx())
	var closed *statemachine.ReviewClosedError
	if !errors.As(err, &closed) {
		t.Fatalf("err = %v, want ReviewClosedError", err)
	}
	if want := []string{"65"}; !reflect.DeepEqual(fr.labelled, want) {
		t.Errorf("labelled = %q, want %q", fr.labelled, want)
	}
	if len(rig.worked) != 0 {
		t.Errorf("worked = %q, want nothing", rig.worked)
	}
}

func TestReview_NoPRRunsAsBefore(t *testing.T) {
	rig, _ := newReviewRig(t, map[string]statemachine.Review{})
	if err := rig.eng.RunProcess("root", newResumeCtx()); err != nil {
		t.Fatalf("RunProcess: %v", err)
	}
	if want := []string{"root@FIRST", "root@SECOND", ""}; !reflect.DeepEqual(rig.worked, want) {
		t.Errorf("worked = %q, want %q", rig.worked, want)
	}
}

// A merged review PR proves the unit done even when no commit carries its
// trailers (a squash merge, or work committed step by step on the review
// branch): the unit is skipped, not run again.
func TestReview_MergedPRWithoutTrailersSkipsTheUnit(t *testing.T) {
	rig, fr := newReviewRig(t, map[string]statemachine.Review{
		"root@FIRST": {Status: statemachine.ReviewMerged, URL: "https://github.com/o/r/pull/7"},
	})
	if err := rig.eng.RunProcess("root", newResumeCtx()); err != nil {
		t.Fatalf("RunProcess: %v", err)
	}
	if len(fr.merged) != 1 {
		t.Errorf("merged = %q, want the PR brought in once", fr.merged)
	}
	if want := []string{"root@SECOND", ""}; !reflect.DeepEqual(rig.worked, want) {
		t.Errorf("worked = %q, want %q (FIRST skipped on its merged PR alone)", rig.worked, want)
	}
}

package driver

import (
	"errors"
	"fmt"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

func TestBuildRunReport_WaitingForReview_NamesThePR(t *testing.T) {
	err := asReviewYield(fmt.Errorf("walk: %w", &statemachine.WaitingForReviewError{Unit: "characterize@SPEC", PR: "https://github.com/o/r/pull/9"}))
	if !errors.Is(err, ErrPendingHuman) {
		t.Fatalf("a review wait must be a pending-human yield, got %v", err)
	}
	r := buildRunReport(7, reportRunState(), nil, err)
	if r.Result != ResultWaitingForReview || r.ExitCode() != ExitCodePendingHuman {
		t.Fatalf("result/exit: %+v exit=%d", r, r.ExitCode())
	}
	if r.PR != "https://github.com/o/r/pull/9" || r.FailedStep != "" {
		t.Errorf("report: %+v", r)
	}
}

func TestBuildRunReport_ReviewClosed_NeedsHuman(t *testing.T) {
	err := asReviewYield(&statemachine.ReviewClosedError{Unit: "characterize@SPEC", PR: "https://github.com/o/r/pull/9"})
	r := buildRunReport(7, reportRunState(), nil, err)
	if r.Result != ResultNeedsApproval || r.Gate != "characterize@SPEC" || r.PR != "https://github.com/o/r/pull/9" {
		t.Errorf("report: %+v", r)
	}
}

func TestAsReviewYield_LeavesOtherErrorsAlone(t *testing.T) {
	plain := errors.New("boom")
	if got := asReviewYield(plain); got != plain {
		t.Errorf("asReviewYield(plain) = %v", got)
	}
	if asReviewYield(nil) != nil {
		t.Errorf("asReviewYield(nil) != nil")
	}
}

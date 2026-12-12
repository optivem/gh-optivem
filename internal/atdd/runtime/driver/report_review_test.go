package driver

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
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

// optivem/gh-optivem#289: a gate that failed its retry handed the ticket to a
// person. The run exits 0 but the report says handed-to-human, never done,
// and names the ticket, the gate and the parked branch; the digest names the
// hand-off instead of "succeeded".
func TestBuildRunReport_HandedToHuman_IsNotDone(t *testing.T) {
	handed := &statemachine.HandedToHumanError{Ticket: "https://github.com/o/r/issues/5", Gate: "Verify tests pass", Branch: "atdd/characterize/human@UC-001"}
	r := buildRunReport(0, reportRunState(), nil, reportErr(nil, handed))
	if r.Result != ResultHandedToHuman || r.ExitCode() != ExitCodeDone {
		t.Fatalf("result/exit: %+v exit=%d, want handed-to-human with exit 0", r, r.ExitCode())
	}
	if r.Ticket != handed.Ticket || r.Gate != handed.Gate || r.Branch != handed.Branch || r.FailedStep != "" {
		t.Errorf("report: %+v", r)
	}
	var buf bytes.Buffer
	if err := r.Write(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"result":"handed-to-human"`, `"ticket":"https://github.com/o/r/issues/5"`, `"branch":"atdd/characterize/human@UC-001"`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("JSON %s misses %s", buf.String(), want)
		}
	}
	if got := reportErr(errors.New("boom"), handed); got.Error() != "boom" {
		t.Errorf("reportErr keeps a real failure, got %v", got)
	}
	if reportErr(nil, nil) != nil {
		t.Error("reportErr(nil, nil) != nil")
	}

	buf.Reset()
	renderRunDigest(&buf, runDigest{issueNum: "1", title: "x", result: digestResult(handed), handedToHuman: handed})
	if out := buf.String(); !strings.Contains(out, "handed to a person") || strings.Contains(out, "succeeded") || strings.Contains(out, "failed:") {
		t.Errorf("digest result line:\n%s", out)
	}
}

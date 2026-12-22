package statemachine

import "fmt"

// ReviewStatus is the state of the pull request a unit of work opened for
// human review (the PR step: an open PR is the request for review, its merge
// the approval).
type ReviewStatus int

const (
	// ReviewNone: the unit has no review PR yet.
	ReviewNone ReviewStatus = iota
	// ReviewOpen: the PR is open; the unit waits for its review.
	ReviewOpen
	// ReviewMerged: the PR was merged; the unit is approved.
	ReviewMerged
	// ReviewClosed: the PR was closed without a merge; the unit is handed to a human.
	ReviewClosed
)

func (s ReviewStatus) String() string {
	switch s {
	case ReviewOpen:
		return "open"
	case ReviewMerged:
		return "merged"
	case ReviewClosed:
		return "closed"
	default:
		return "none"
	}
}

// Review is a unit's review pull request.
type Review struct {
	Status ReviewStatus
	Number int
	URL    string
	Branch string // the PR's head branch
	Base   string // the PR's base branch
	// Issue is the issue a closed-unmerged review hands to a person (labels
	// `human`), when it is not the ticket itself: characterize runs under
	// the ticket id "characterize" and hands each use case's PRs to that use
	// case's ticket (optivem/gh-optivem#312). Empty: the ticket.
	Issue string
}

// ReviewProbe looks up a unit's review PR from the issue / PR state alone
// (no local run state), so any machine can resume the unit. Merges are
// checked at the start of each run, not by webhook (optivem/gh-optivem#301).
type ReviewProbe interface {
	// UnitReview returns the review PR the unit opened; Status is ReviewNone
	// when there is none.
	UnitReview(ticket, unit string) (Review, error)
	// Merged brings the merged PR's work into the current branch, so the
	// unit's commit (and its resume trailers) are on the branch history.
	Merged(ticket string, r Review) error
	// ClosedUnmerged hands the ticket to a human (label `human`).
	ClosedUnmerged(ticket string, r Review) error
}

// HumanLabel is the label a ticket gets when its review PR is closed unmerged.
const HumanLabel = "human"

// UnitDesign is the unit of a story waiting for its design review
// (optivem/gh-optivem#557).
const UnitDesign = "design"

// WaitingForReviewError ends a run whose unit of work is waiting for its PR
// to be reviewed. It is a clean pause, not a failure: a later run resumes the
// unit once the PR is merged.
type WaitingForReviewError struct {
	Unit string
	PR   string // the PR's URL
	// Opened reports that this run opened the PR (it did not exist before),
	// so a caller can act on the PR existing, e.g. set its ticket In review
	// only after the PR is open (optivem/gh-optivem#351).
	Opened bool
	// Status, when set, is the ticket status the run waits on instead of a
	// PR (optivem/gh-optivem#392: a story's tests pushed to trunk wait in
	// Tests In Review for the person's test review); PR then holds the
	// ticket's URL or number.
	Status string
}

func (e *WaitingForReviewError) Error() string {
	if e.Status != "" {
		what := "test"
		if e.Unit == UnitDesign {
			what = "design"
		}
		return fmt.Sprintf("waiting for %s review: ticket %s is %s", what, e.PR, e.Status)
	}
	if e.Opened {
		return fmt.Sprintf("waiting for review: unit %s: opened pull request %s", e.Unit, e.PR)
	}
	return fmt.Sprintf("waiting for review: unit %s: pull request %s is open", e.Unit, e.PR)
}

// HandedToHumanError ends a run whose gate failed its retry: the ticket was
// labelled HumanLabel with a comment saying what a person must decide
// (optivem/gh-optivem#289). It is a clean stop, not a failure: the caller
// moves on (characterize's next call takes the next use case).
type HandedToHumanError struct {
	Ticket string // the ticket's URL or number
	Gate   string // the gate that failed its retry
	// Branch holds the run's unfinished work, when it was parked there.
	Branch string
}

func (e *HandedToHumanError) Error() string {
	msg := fmt.Sprintf("handed to a human: %s failed its retry; ticket %s labelled %q", e.Gate, e.Ticket, HumanLabel)
	if e.Branch != "" {
		msg += fmt.Sprintf("; the unfinished work is on branch %s", e.Branch)
	}
	return msg
}

// ReviewClosedError ends a run whose unit's PR was closed without a merge; the
// ticket was labelled HumanLabel.
type ReviewClosedError struct {
	Unit string
	PR   string
	// Branch is the PR's head branch; deleting it lets the unit run again.
	Branch string
}

func (e *ReviewClosedError) Error() string {
	msg := fmt.Sprintf("review closed: unit %s: pull request %s was closed without a merge and handed to a human (label %q)", e.Unit, e.PR, HumanLabel)
	if e.Branch != "" {
		msg += fmt.Sprintf("; to run the unit again (e.g. redo the work), delete its review branch: git push origin --delete %s", e.Branch)
	}
	return msg
}

// checkReview consults the review probe for a unit about to run. An open PR
// returns a WaitingForReviewError (the unit's work is already on its branch,
// so it is not run again); a closed-unmerged PR labels the ticket and returns
// a ReviewClosedError; a merged PR is brought into the current branch so the
// normal trailer lookup can restore the unit's state. merged reports a merged
// PR: it proves the unit done even when no commit carries the unit's trailers
// (a squash merge may drop them, and a unit whose work was committed on its
// review branch step by step carries only its inner units' trailers).
func (e *Engine) checkReview(ctx *Context, ticket, unit string) (merged bool, err error) {
	cfg := e.Resume
	if cfg == nil || cfg.Review == nil {
		return false, nil
	}
	r, err := cfg.Review.UnitReview(ticket, unit)
	if err != nil {
		return false, fmt.Errorf("resume: unit %q: look up review PR: %w", unit, err)
	}
	switch r.Status {
	case ReviewOpen:
		e.logResume("resume: %s waits for review: pull request %s is open", unit, r.URL)
		return false, &WaitingForReviewError{Unit: unit, PR: r.URL}
	case ReviewClosed:
		if cfg.ReviewIssueKey != "" && r.Issue == "" {
			r.Issue = ctx.GetString(cfg.ReviewIssueKey)
		}
		if err := cfg.Review.ClosedUnmerged(ticket, r); err != nil {
			return false, fmt.Errorf("resume: unit %q: hand closed PR %s to a human: %w", unit, r.URL, err)
		}
		e.logResume("resume: %s: pull request %s was closed unmerged; handed to a human (label %s)", unit, r.URL, HumanLabel)
		return false, &ReviewClosedError{Unit: unit, PR: r.URL, Branch: r.Branch}
	case ReviewMerged:
		if err := cfg.Review.Merged(ticket, r); err != nil {
			return false, fmt.Errorf("resume: unit %q: bring in merged PR %s: %w", unit, r.URL, err)
		}
		e.logResume("resume: %s: pull request %s is merged", unit, r.URL)
		return true, nil
	}
	return false, nil
}

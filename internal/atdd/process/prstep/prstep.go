// Package prstep is the engine's PR step: a unit of work is committed on a
// short-lived branch, pushed, and offered for human review as a pull request;
// the open PR is the request for review and its merge the approval
// (optivem/gh-optivem#299, the end design of optivem/gh-optivem#301).
//
// The step never prompts. Its state lives only in git and on GitHub: the
// branch name is derived from the ticket and the unit id, and the PR is found
// by that head branch, so any machine can resume the unit. Merges are checked
// at the start of each run (no webhook): a run that reaches the step, or the
// engine's resume check (statemachine.ReviewProbe, implemented by Step),
// finds the PR and
//
//   - opens it when there is none (commit, push, `gh pr create`), then waits;
//   - keeps waiting while it is open (statemachine.WaitingForReviewError);
//   - brings the merge into the current branch and goes on when it is merged;
//   - labels the ticket `human` and stops when it was closed unmerged
//     (statemachine.ReviewClosedError).
//
// The git and GitHub calls sit behind the Repo and Host interfaces, so tests
// use fakes; GitRepo and GhHost are the real implementations.
package prstep

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// BranchPrefix starts every review branch the step derives from a unit id.
const BranchPrefix = "atdd/"

// StoryBranchPrefix starts the branches of a story's two PRs
// (optivem/gh-optivem#317): story/<issue>-tests and story/<issue>-code.
const StoryBranchPrefix = "story/"

// Story PR sides: the PR label and the branch suffix of each of a story's PRs.
const (
	StoryTests = "tests"
	StoryCode  = "code"
)

// StoryBranch is the branch of one side (StoryTests or StoryCode) of a
// story's PRs: story/<issue>-<side>.
func StoryBranch(ticket, side string) string {
	return StoryBranchPrefix + strings.Trim(unsafeRef.ReplaceAllString(strings.TrimPrefix(ticket, "#"), "-"), "-.") + "-" + side
}

// PR is a pull request as the Host reports it.
type PR struct {
	Number int
	URL    string
	State  string // OPEN, MERGED or CLOSED (gh's pr state names)
	Head   string
	Base   string
	Labels []string
}

// OpenRequest is a PR to open.
type OpenRequest struct {
	Head, Base         string
	Title, Body, Label string
}

// Host is the GitHub side of the step.
type Host interface {
	// FindPR returns the newest PR (any state) whose head is branch.
	FindPR(branch string) (pr PR, found bool, err error)
	// OpenPR opens a PR and returns it.
	OpenPR(req OpenRequest) (PR, error)
	// LabelIssue adds label to the issue (the ticket).
	LabelIssue(issue, label string) error
	// LabelPR adds label to the pull request.
	LabelPR(number int, label string) error
	// CommentPR adds a comment to the pull request.
	CommentPR(number int, body string) error
}

// Repo is the git side of the step.
type Repo interface {
	// CurrentBranch names the checked-out branch.
	CurrentBranch() (string, error)
	// HasChanges reports uncommitted changes (tracked or untracked).
	HasChanges() (bool, error)
	// RemoteBranchExists reports whether origin has branch.
	RemoteBranchExists(branch string) (bool, error)
	// LocalBranchAhead reports whether the local branch exists and has
	// commits that base does not (work a failed push left behind).
	LocalBranchAhead(branch, base string) (bool, error)
	// DefaultBranch names origin's default branch (origin/HEAD).
	DefaultBranch() (string, error)
	// CommitOnBranch commits every change in the working tree on branch
	// (created from the current HEAD when missing), pushes it to origin and
	// switches back to base, leaving base unchanged and the tree clean. On a
	// failure it switches back to base where it can and returns the error.
	CommitOnBranch(branch, base, message string) error
	// PushBranch pushes the local branch to origin and switches back to
	// base where it can.
	PushBranch(branch, base string) error
	// SyncBase fast-forwards the current branch to origin's base.
	SyncBase(base string) error
	// CheckoutBranch switches to branch. With no local branch of that name
	// it checks out origin's branch when there is one (a run resumed on
	// another machine), else creates it from the current HEAD.
	CheckoutBranch(branch string) error
}

// Request is one PR step: the unit of work to offer for review.
type Request struct {
	Ticket string // the ticket (issue) number
	Unit   string // the engine's unit id, the stable key of the step
	// Branch, when set, is the review branch (e.g. StoryBranch); else it is
	// derived from Ticket and Unit (BranchName). With Branch set, Unit may
	// be empty: the branch is then the step's key.
	Branch string
	// Issue is the issue a closed-unmerged PR hands to a person, when it is
	// not the ticket (characterize's use case ticket, optivem/gh-optivem#312).
	Issue string
	Base  string // the PR's base; empty means the current branch
	Title string
	Body  string
	Label string // optional label on the PR
	// Message is the commit message (Title when empty); Trailers are appended
	// as its trailer block (the engine's resume trailers).
	Message  string
	Trailers []string
}

// Step runs the PR step and answers the engine's review probe.
type Step struct {
	Repo Repo
	Host Host
	// Logf receives one line per decision; nil discards them.
	Logf func(format string, args ...any)
}

// Result is the outcome of a step that lets the run go on.
type Result struct {
	// PR is the merged PR; empty when there was nothing to review.
	PR string
}

var unsafeRef = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// BranchName is the review branch of a ticket's unit: deterministic, so a run
// on any machine finds the same branch and PR. The unit's "@" separators
// become "--" (a "/" would make "p@N" and "p@N@x" clash as a ref and a ref
// directory).
func BranchName(ticket, unit string) string {
	u := strings.ReplaceAll(unit, "@", "--")
	u = strings.Trim(unsafeRef.ReplaceAllString(u, "-"), "-.")
	return BranchPrefix + strings.Trim(unsafeRef.ReplaceAllString(ticket, "-"), "-.") + "/" + u
}

// Run performs the step. A nil error means the unit is approved (its PR is
// merged and brought in) or there was nothing to review; an open PR returns a
// *statemachine.WaitingForReviewError and a closed-unmerged one a
// *statemachine.ReviewClosedError.
func (s Step) Run(req Request) (Result, error) {
	if req.Unit == "" {
		req.Unit = req.Branch
	}
	if req.Ticket == "" || req.Unit == "" {
		return Result{}, fmt.Errorf("pr step: ticket and unit (or branch) are required (ticket %q, unit %q)", req.Ticket, req.Unit)
	}
	if strings.TrimSpace(req.Title) == "" {
		return Result{}, fmt.Errorf("pr step: unit %s: a PR title is required", req.Unit)
	}
	branch := req.Branch
	if branch == "" {
		branch = BranchName(req.Ticket, req.Unit)
	}
	r, err := s.ReviewOn(branch)
	if err != nil {
		return Result{}, err
	}
	switch r.Status {
	case statemachine.ReviewOpen:
		// A fix run (optivem/gh-optivem#318) committed on the review branch:
		// push it to the open PR, then keep waiting.
		if r.Base != "" {
			ahead, err := s.Repo.LocalBranchAhead(branch, r.Base)
			if err != nil {
				return Result{}, fmt.Errorf("pr step: %w", err)
			}
			if ahead {
				if err := s.Repo.PushBranch(branch, r.Base); err != nil {
					return Result{}, fmt.Errorf("pr step: push fix of unit %s on %s: %w", req.Unit, branch, err)
				}
				s.logf("pr step: %s: pushed the fix to %s", req.Unit, r.URL)
			}
		}
		s.logf("pr step: %s waits for review: %s", req.Unit, r.URL)
		return Result{}, &statemachine.WaitingForReviewError{Unit: req.Unit, PR: r.URL}
	case statemachine.ReviewClosed:
		r.Issue = req.Issue
		if err := s.ClosedUnmerged(req.Ticket, r); err != nil {
			return Result{}, err
		}
		return Result{}, &statemachine.ReviewClosedError{Unit: req.Unit, PR: r.URL, Branch: r.Branch}
	case statemachine.ReviewMerged:
		if err := s.Merged(req.Ticket, r); err != nil {
			return Result{}, err
		}
		return Result{PR: r.URL}, nil
	}

	current, err := s.Repo.CurrentBranch()
	if err != nil {
		return Result{}, fmt.Errorf("pr step: %w", err)
	}
	base := req.Base
	if base == "" {
		base = current
		if current == branch {
			// A retry after a failed commit or push can find the review
			// branch still checked out: it is never its own base.
			if base, err = s.Repo.DefaultBranch(); err != nil {
				return Result{}, fmt.Errorf("pr step: unit %s: the review branch %s is checked out and its base branch is unknown (set pr-base, or switch back to the base branch and run again): %w", req.Unit, branch, err)
			}
		}
	}
	if base == branch {
		return Result{}, fmt.Errorf("pr step: unit %s: the review branch %s cannot be its own base (set pr-base, or switch back to the base branch and run again)", req.Unit, branch)
	}
	changed, err := s.Repo.HasChanges()
	if err != nil {
		return Result{}, fmt.Errorf("pr step: %w", err)
	}
	if changed {
		if err := s.Repo.CommitOnBranch(branch, base, commitMessage(req)); err != nil {
			return Result{}, fmt.Errorf("pr step: commit unit %s on %s: %w", req.Unit, branch, err)
		}
	} else {
		// A run that committed on the review branch but failed to push, or
		// pushed but failed to open the PR, left its work on the local
		// branch or on origin: push it and open the PR, never skip review.
		ahead, err := s.Repo.LocalBranchAhead(branch, base)
		if err != nil {
			return Result{}, fmt.Errorf("pr step: %w", err)
		}
		if ahead {
			if err := s.Repo.PushBranch(branch, base); err != nil {
				return Result{}, fmt.Errorf("pr step: push unit %s on %s: %w", req.Unit, branch, err)
			}
		} else {
			pushed, err := s.Repo.RemoteBranchExists(branch)
			if err != nil {
				return Result{}, fmt.Errorf("pr step: %w", err)
			}
			if !pushed {
				s.logf("pr step: %s: no changes to review, going on", req.Unit)
				return Result{}, nil
			}
		}
	}
	pr, err := s.Host.OpenPR(OpenRequest{Head: branch, Base: base, Title: req.Title, Body: req.Body, Label: req.Label})
	if err != nil {
		return Result{}, fmt.Errorf("pr step: open PR for %s: %w", branch, err)
	}
	s.logf("pr step: %s: opened %s, waiting for review", req.Unit, pr.URL)
	return Result{}, &statemachine.WaitingForReviewError{Unit: req.Unit, PR: pr.URL, Opened: true}
}

// StartBranch checks out the review branch of a unit whose work is committed
// step by step on that branch (created from the current HEAD when missing)
// instead of in one commit by Run. It returns the branch and its base: the
// branch checked out before, or origin's default branch when the review branch
// already was (a run resumed after a crash). Run then pushes the branch and
// opens the PR against base (pass base as Request.Base).
func (s Step) StartBranch(ticket, unit string) (branch, base string, err error) {
	if ticket == "" || unit == "" {
		return "", "", fmt.Errorf("pr step: ticket and unit are required (ticket %q, unit %q)", ticket, unit)
	}
	return s.StartNamedBranch(BranchName(ticket, unit), unit)
}

// StartNamedBranch is StartBranch for an explicit review branch (e.g.
// StoryBranch); unit only labels the log and errors.
func (s Step) StartNamedBranch(branch, unit string) (_, base string, err error) {
	if branch == "" {
		return "", "", fmt.Errorf("pr step: unit %s: a review branch is required", unit)
	}
	base, err = s.Repo.CurrentBranch()
	if err != nil {
		return "", "", fmt.Errorf("pr step: %w", err)
	}
	if base == branch {
		if base, err = s.Repo.DefaultBranch(); err != nil {
			return "", "", fmt.Errorf("pr step: unit %s: the review branch %s is checked out and its base branch is unknown (switch back to the base branch and run again): %w", unit, branch, err)
		}
		s.logf("pr step: %s: working on %s (base %s)", unit, branch, base)
		return branch, base, nil
	}
	if err := s.Repo.CheckoutBranch(branch); err != nil {
		return "", "", fmt.Errorf("pr step: unit %s: check out %s: %w", unit, branch, err)
	}
	s.logf("pr step: %s: working on %s (base %s)", unit, branch, base)
	return branch, base, nil
}

// UnitReview implements statemachine.ReviewProbe from the PR state alone.
func (s Step) UnitReview(ticket, unit string) (statemachine.Review, error) {
	return s.ReviewOn(BranchName(ticket, unit))
}

// ReviewOn returns the review PR whose head is branch.
func (s Step) ReviewOn(branch string) (statemachine.Review, error) {
	pr, found, err := s.Host.FindPR(branch)
	if err != nil {
		return statemachine.Review{}, fmt.Errorf("pr step: find PR for %s: %w", branch, err)
	}
	if !found {
		return statemachine.Review{Branch: branch}, nil
	}
	r := statemachine.Review{Number: pr.Number, URL: pr.URL, Branch: branch, Base: pr.Base}
	switch strings.ToUpper(pr.State) {
	case "OPEN":
		r.Status = statemachine.ReviewOpen
	case "MERGED":
		r.Status = statemachine.ReviewMerged
	case "CLOSED":
		// A closed PR whose review branch was deleted is given up: the
		// unit runs again and opens a new PR (the way to redo it).
		exists, err := s.Repo.RemoteBranchExists(branch)
		if err != nil {
			return statemachine.Review{}, fmt.Errorf("pr step: %w", err)
		}
		if !exists {
			s.logf("pr step: %s was closed unmerged and its branch %s deleted; the unit runs again", pr.URL, branch)
			return statemachine.Review{Branch: branch}, nil
		}
		r.Status = statemachine.ReviewClosed
	default:
		return statemachine.Review{}, fmt.Errorf("pr step: PR %s has unknown state %q", pr.URL, pr.State)
	}
	return r, nil
}

// Merged implements statemachine.ReviewProbe: fast-forward the current branch
// to the PR's base on origin, which now carries the merged work.
func (s Step) Merged(_ string, r statemachine.Review) error {
	base := r.Base
	if base == "" {
		var err error
		if base, err = s.Repo.CurrentBranch(); err != nil {
			return fmt.Errorf("pr step: %w", err)
		}
	}
	if err := s.Repo.SyncBase(base); err != nil {
		return fmt.Errorf("pr step: bring in merged %s: %w", r.URL, err)
	}
	s.logf("pr step: %s is merged; brought in origin/%s", r.URL, base)
	return nil
}

// issueRef matches a ticket that names a GitHub issue: a number ("42",
// "#42") or an issue URL.
var issueRef = regexp.MustCompile(`^(#?\d+|https?://\S+/issues/\d+)$`)

// ClosedUnmerged implements statemachine.ReviewProbe: hand the unit to a
// human. The review's Issue (characterize's use case ticket,
// optivem/gh-optivem#312), else a ticket that names an issue, gets the
// `human` label. A run without an issue (characterize's use case diagram,
// under the ticket-id "characterize") labels the closed PR itself and
// comments on it what a person must decide, once: a PR already labelled is
// left alone, so every later call just reports it.
func (s Step) ClosedUnmerged(ticket string, r statemachine.Review) error {
	if issue := strings.TrimSpace(r.Issue); issue != "" {
		ticket = issue
	}
	if issueRef.MatchString(strings.TrimSpace(ticket)) {
		if err := s.Host.LabelIssue(ticket, statemachine.HumanLabel); err != nil {
			return fmt.Errorf("pr step: label ticket %s %q after %s was closed unmerged: %w", ticket, statemachine.HumanLabel, r.URL, err)
		}
		s.logf("pr step: %s was closed unmerged; ticket %s labelled %s", r.URL, ticket, statemachine.HumanLabel)
		return nil
	}
	if r.Number == 0 {
		return fmt.Errorf("pr step: %s was closed unmerged and run %q has no issue to label; the PR number is unknown", r.URL, ticket)
	}
	if pr, found, err := s.Host.FindPR(r.Branch); err != nil {
		return fmt.Errorf("pr step: find PR for %s: %w", r.Branch, err)
	} else if found && slices.Contains(pr.Labels, statemachine.HumanLabel) {
		s.logf("pr step: %s was closed unmerged and is already handed to a human", r.URL)
		return nil
	}
	if err := s.Host.LabelPR(r.Number, statemachine.HumanLabel); err != nil {
		return fmt.Errorf("pr step: label %s %q after it was closed unmerged: %w", r.URL, statemachine.HumanLabel, err)
	}
	if err := s.Host.CommentPR(r.Number, closedComment(r.Branch)); err != nil {
		return fmt.Errorf("pr step: comment on %s after it was closed unmerged: %w", r.URL, err)
	}
	s.logf("pr step: %s was closed unmerged; labelled %s", r.URL, statemachine.HumanLabel)
	return nil
}

// closedComment tells a person what to decide about a review PR closed
// without a merge.
func closedComment(branch string) string {
	return "This review PR was closed without a merge, so the run stopped and is handed to a person (label `" + statemachine.HumanLabel + "`).\n\n" +
		"Decide how to go on:\n\n" +
		"- To have the work done again, delete the review branch (`git push origin --delete " + branch + "`) and run the command again: it redoes this step and opens a new PR.\n" +
		"- To keep the work after all, reopen this PR and merge it, then run the command again.\n"
}

func (s Step) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}

func commitMessage(req Request) string {
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		msg = strings.TrimSpace(req.Title)
	}
	if len(req.Trailers) > 0 {
		msg += "\n\n" + strings.Join(req.Trailers, "\n")
	}
	return msg
}

// Compile-time check: a Step is the engine's review probe.
var _ statemachine.ReviewProbe = Step{}

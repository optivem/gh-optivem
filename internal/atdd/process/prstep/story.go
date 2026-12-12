package prstep

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// A story's two PRs (optivem/gh-optivem#317, #318): the tests PR on
// story/<issue>-tests, then the code PR on story/<issue>-code. Each run of the
// story asks where the story stands (StoryStage) from the PR state alone, so
// any machine resumes it.

// Story stages, as StoryStage reports them.
const (
	// StageTests: the test side is to be written (no tests PR yet), or
	// fixed (its PR is open and has review comments to address).
	StageTests = "tests"
	// StageCode: the tests PR is merged; the system side is to be written
	// (no code PR yet), or fixed (its PR is open with review comments).
	StageCode = "code"
	// StageDone: the code PR is merged.
	StageDone = "done"
)

// StoryStatus is where a story stands.
type StoryStatus struct {
	Stage string
	// Feedback holds the review comments of the open PR a fix run addresses
	// (empty on a first run of a stage).
	Feedback []string
	// Branch is the branch the stage works on.
	Branch string
}

// CommentSource is the optional Host side of a fix run: the review comments
// of a PR made after its newest commit (comments the branch has not answered
// yet). GhHost implements it.
type CommentSource interface {
	ReviewComments(number int) ([]string, error)
}

// StoryStage reports where the story of ticket stands. An open PR with no new
// review comment returns a *statemachine.WaitingForReviewError and a PR closed
// unmerged a *statemachine.ReviewClosedError (the ticket labelled `human`); a
// merged PR is brought into the current branch before the next stage.
func (s Step) StoryStage(ticket string) (StoryStatus, error) {
	if strings.TrimSpace(ticket) == "" {
		return StoryStatus{}, fmt.Errorf("pr step: story stage: the ticket is required")
	}
	for _, side := range []string{StoryTests, StoryCode} {
		branch := StoryBranch(ticket, side)
		r, err := s.ReviewOn(branch)
		if err != nil {
			return StoryStatus{}, err
		}
		switch r.Status {
		case statemachine.ReviewNone:
			return StoryStatus{Stage: side, Branch: branch}, nil
		case statemachine.ReviewOpen:
			comments, err := s.reviewComments(r.Number)
			if err != nil {
				return StoryStatus{}, fmt.Errorf("pr step: read review comments of %s: %w", r.URL, err)
			}
			if len(comments) == 0 {
				s.logf("pr step: %s waits for review: %s", branch, r.URL)
				return StoryStatus{}, &statemachine.WaitingForReviewError{Unit: branch, PR: r.URL}
			}
			s.logf("pr step: %s has %d new review comment(s); fix run on %s", r.URL, len(comments), branch)
			return StoryStatus{Stage: side, Branch: branch, Feedback: comments}, nil
		case statemachine.ReviewClosed:
			if err := s.ClosedUnmerged(ticket, r); err != nil {
				return StoryStatus{}, err
			}
			return StoryStatus{}, &statemachine.ReviewClosedError{Unit: branch, PR: r.URL, Branch: branch}
		case statemachine.ReviewMerged:
			if err := s.Merged(ticket, r); err != nil {
				return StoryStatus{}, err
			}
		}
	}
	return StoryStatus{Stage: StageDone}, nil
}

func (s Step) reviewComments(number int) ([]string, error) {
	src, ok := s.Host.(CommentSource)
	if !ok || number == 0 {
		return nil, nil
	}
	return src.ReviewComments(number)
}

// ReviewComments implements CommentSource: the PR's conversation comments and
// review bodies made after its newest commit.
func (h GhHost) ReviewComments(number int) ([]string, error) {
	out, err := h.run("pr", "view", strconv.Itoa(number), "--json", "comments,reviews,commits")
	if err != nil {
		return nil, err
	}
	return newReviewComments(out)
}

type ghReviewView struct {
	Comments []struct {
		Body      string    `json:"body"`
		CreatedAt time.Time `json:"createdAt"`
	} `json:"comments"`
	Reviews []struct {
		Body        string    `json:"body"`
		SubmittedAt time.Time `json:"submittedAt"`
	} `json:"reviews"`
	Commits []struct {
		CommittedDate time.Time `json:"committedDate"`
	} `json:"commits"`
}

// newReviewComments parses `gh pr view --json comments,reviews,commits` and
// returns the non-empty comment and review bodies newer than the newest
// commit.
func newReviewComments(data []byte) ([]string, error) {
	var v ghReviewView
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("parse gh pr view: %w", err)
	}
	var last time.Time
	for _, c := range v.Commits {
		if c.CommittedDate.After(last) {
			last = c.CommittedDate
		}
	}
	var out []string
	add := func(body string, at time.Time) {
		if b := strings.TrimSpace(body); b != "" && at.After(last) {
			out = append(out, b)
		}
	}
	for _, c := range v.Comments {
		add(c.Body, c.CreatedAt)
	}
	for _, r := range v.Reviews {
		add(r.Body, r.SubmittedAt)
	}
	return out, nil
}

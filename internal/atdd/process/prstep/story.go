package prstep

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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
	// ReviewComments returns the new comments kept as feedback and how
	// many new ones were left out (not the repo's own people, or bots).
	ReviewComments(number int) (kept []string, ignored int, err error)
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
	kept, ignored, err := src.ReviewComments(number)
	if err != nil {
		return nil, err
	}
	if ignored > 0 {
		s.logf("pr step: left out %d new comment(s) on PR %d from outside the repo's people or from bots", ignored, number)
	}
	return kept, nil
}

// ReviewComments implements CommentSource: the PR's conversation comments,
// review bodies and inline (line) review comments made after its newest
// commit by the repo's own people (author association OWNER, MEMBER or
// COLLABORATOR, not a bot). Others are left out (and counted in the log), so
// an outside commenter cannot write into an agent's prompt and a bot comment
// never starts a fix run. A failed read is an error, never "no comments".
func (h GhHost) ReviewComments(number int) ([]string, int, error) {
	view, err := h.run("pr", "view", strconv.Itoa(number), "--json", "comments,reviews,commits")
	if err != nil {
		return nil, 0, fmt.Errorf("read PR %d comments: %w", number, err)
	}
	// --paginate: the list is oldest first, so one page would drop the newest
	// comments, the only ones that count. gh prints one JSON array per page.
	inline, err := h.run("api", "--paginate", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/comments?per_page=100", number))
	if err != nil {
		return nil, 0, fmt.Errorf("read PR %d inline comments: %w", number, err)
	}
	got, err := newReviewComments(view, inline)
	if err != nil {
		return nil, 0, err
	}
	return got.Kept, got.Ignored, nil
}

// reviewFeedback is the outcome of newReviewComments: the comments kept as
// feedback and how many new ones were left out (outsiders, bots).
type reviewFeedback struct {
	Kept    []string
	Ignored int
}

type ghAuthor struct {
	Login string `json:"login"`
	IsBot bool   `json:"is_bot"`
}

type ghReviewView struct {
	Comments []struct {
		Body              string    `json:"body"`
		CreatedAt         time.Time `json:"createdAt"`
		Author            ghAuthor  `json:"author"`
		AuthorAssociation string    `json:"authorAssociation"`
	} `json:"comments"`
	Reviews []struct {
		Body              string    `json:"body"`
		SubmittedAt       time.Time `json:"submittedAt"`
		Author            ghAuthor  `json:"author"`
		AuthorAssociation string    `json:"authorAssociation"`
	} `json:"reviews"`
	Commits []struct {
		CommittedDate time.Time `json:"committedDate"`
	} `json:"commits"`
}

type ghInlineComment struct {
	Body              string    `json:"body"`
	Path              string    `json:"path"`
	Line              int       `json:"line"`
	OriginalLine      int       `json:"original_line"`
	CreatedAt         time.Time `json:"created_at"`
	AuthorAssociation string    `json:"author_association"`
	User              struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

// trustedAssociations are the author associations whose comments count.
var trustedAssociations = map[string]bool{"OWNER": true, "MEMBER": true, "COLLABORATOR": true}

func isBot(login string, flagged bool) bool {
	return flagged || strings.HasSuffix(login, "[bot]") || strings.HasPrefix(login, "app/")
}

// newReviewComments parses `gh pr view --json comments,reviews,commits` and
// the REST list of the PR's inline review comments, and keeps the non-empty
// bodies newer than the newest commit written by the repo's own people.
// Inline comments carry their file:line.
func newReviewComments(view, inline []byte) (reviewFeedback, error) {
	var v ghReviewView
	if err := json.Unmarshal(view, &v); err != nil {
		return reviewFeedback{}, fmt.Errorf("parse gh pr view: %w", err)
	}
	// inline is the paginated REST list: one JSON array per page, back to back.
	var lines []ghInlineComment
	dec := json.NewDecoder(bytes.NewReader(inline))
	for {
		var page []ghInlineComment
		err := dec.Decode(&page)
		if err == io.EOF {
			break
		}
		if err != nil {
			return reviewFeedback{}, fmt.Errorf("parse PR inline comments: %w", err)
		}
		lines = append(lines, page...)
	}
	var last time.Time
	for _, c := range v.Commits {
		if c.CommittedDate.After(last) {
			last = c.CommittedDate
		}
	}
	var out reviewFeedback
	add := func(body string, at time.Time, assoc string, bot bool) {
		b := strings.TrimSpace(body)
		if b == "" || !at.After(last) {
			return
		}
		if bot || !trustedAssociations[strings.ToUpper(assoc)] {
			out.Ignored++
			return
		}
		out.Kept = append(out.Kept, b)
	}
	for _, c := range v.Comments {
		add(c.Body, c.CreatedAt, c.AuthorAssociation, isBot(c.Author.Login, c.Author.IsBot))
	}
	for _, r := range v.Reviews {
		add(r.Body, r.SubmittedAt, r.AuthorAssociation, isBot(r.Author.Login, r.Author.IsBot))
	}
	for _, c := range lines {
		line := c.Line
		if line == 0 {
			line = c.OriginalLine
		}
		body := c.Body
		if c.Path != "" {
			body = fmt.Sprintf("%s:%d: %s", c.Path, line, strings.TrimSpace(c.Body))
		}
		add(body, c.CreatedAt, c.AuthorAssociation, isBot(c.User.Login, strings.EqualFold(c.User.Type, "Bot")))
	}
	return out, nil
}

package codereview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// storyType is the native GitHub issue type of a story (kickoff files
// stories with it).
const storyType = "Story"

// apiVersionHeader selects the REST API version that carries the native
// issue `status` field (as the github tracker adapter does).
const apiVersionHeader = "X-GitHub-Api-Version: 2026-03-10"

// GitHub is the Tracker of a GitHub repository, read and written through the
// `gh` CLI runner of the github tracker adapter.
type GitHub struct {
	Gh   ghtracker.GhRunner
	Repo string // owner/name
}

type ghIssue struct {
	Number      int             `json:"number"`
	HTMLURL     string          `json:"html_url"`
	State       string          `json:"state"`
	Body        string          `json:"body"`
	ClosedAt    *time.Time      `json:"closed_at"`
	PullRequest json.RawMessage `json:"pull_request"`
	Type        *struct {
		Name string `json:"name"`
	} `json:"type"`
	Status *struct {
		Name string `json:"name"`
	} `json:"status"`
}

func (i ghIssue) isPR() bool {
	return len(i.PullRequest) > 0 && string(i.PullRequest) != "null"
}

func (i ghIssue) ticket() Ticket {
	return Ticket{Number: i.Number, URL: i.HTMLURL, Open: i.State == "open", Body: i.Body}
}

// StoriesDoneSince counts the closed issues of type Story whose status is
// Done and that were closed at or after t (`tickets acceptance pass` sets a
// story to Done and closes it). A failed or unparseable listing is an error.
func (g GitHub) StoriesDoneSince(ctx context.Context, t time.Time) (int, error) {
	path := "repos/" + g.Repo + "/issues?state=closed&per_page=100&since=" + url.QueryEscape(t.UTC().Format(time.RFC3339))
	issues, err := g.list(ctx, path, true)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, i := range issues {
		if i.isPR() || i.ClosedAt == nil || i.ClosedAt.Before(t) {
			continue
		}
		if i.Type == nil || !strings.EqualFold(i.Type.Name, storyType) {
			continue
		}
		if i.Status == nil || !strings.EqualFold(i.Status.Name, tracker.StatusDone) {
			continue
		}
		n++
	}
	return n, nil
}

// OpenReview returns the oldest open issue labelled code-review.
func (g GitHub) OpenReview(ctx context.Context) (Ticket, bool, error) {
	issues, err := g.list(ctx, "repos/"+g.Repo+"/issues?state=open&labels="+Label+"&sort=created&direction=asc&per_page=100", false)
	if err != nil {
		return Ticket{}, false, err
	}
	return first(issues)
}

// LatestClosedReview returns the most recently created closed issue labelled
// code-review.
func (g GitHub) LatestClosedReview(ctx context.Context) (Ticket, bool, error) {
	issues, err := g.list(ctx, "repos/"+g.Repo+"/issues?state=closed&labels="+Label+"&sort=created&direction=desc&per_page=100", false)
	if err != nil {
		return Ticket{}, false, err
	}
	return first(issues)
}

func first(issues []ghIssue) (Ticket, bool, error) {
	for _, i := range issues {
		if !i.isPR() {
			return i.ticket(), true, nil
		}
	}
	return Ticket{}, false, nil
}

// CreateReview files the review ticket with the code-review label.
func (g GitHub) CreateReview(ctx context.Context, title, body string) (Ticket, error) {
	out, err := g.Gh.Run(ctx, "api", "-X", "POST", "repos/"+g.Repo+"/issues",
		"-f", "title="+title, "-f", "body="+body, "-f", "labels[]="+Label)
	if err != nil {
		return Ticket{}, fmt.Errorf("github: file %q in %s: %w", title, g.Repo, err)
	}
	var i ghIssue
	if err := json.Unmarshal(out, &i); err != nil {
		return Ticket{}, fmt.Errorf("github: parse the filed issue %q: %w", title, err)
	}
	if i.Number == 0 {
		return Ticket{}, fmt.Errorf("github: filing %q in %s returned no issue number", title, g.Repo)
	}
	return i.ticket(), nil
}

// list reads every issue of a REST listing (one JSON object per line).
func (g GitHub) list(ctx context.Context, path string, paginate bool) ([]ghIssue, error) {
	args := []string{"api", "-H", apiVersionHeader}
	if paginate {
		args = append(args, "--paginate")
	}
	args = append(args, path, "--jq", ".[]")
	out, err := g.Gh.Run(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("github: list %s: %w", path, err)
	}
	var issues []ghIssue
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var i ghIssue
		if err := json.Unmarshal([]byte(line), &i); err != nil {
			return nil, fmt.Errorf("github: parse %s: %w", path, err)
		}
		issues = append(issues, i)
	}
	return issues, nil
}

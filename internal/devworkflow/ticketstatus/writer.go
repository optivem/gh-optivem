package ticketstatus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// The tracker statuses `tickets acceptance` writes: the canonical ones of
// internal/atdd/runtime/tracker, set through the GitHub adapter's mapping
// (ghtracker.SetIssueStatus: native status plus one `status:` label,
// optivem/gh-optivem#389).
const (
	StatusReady           = tracker.StatusReady
	StatusCodeInProgress  = tracker.StatusCodeInProgress
	StatusDevelopmentDone = tracker.StatusDevelopmentDone
	StatusInAcceptance    = tracker.StatusInAcceptance
	StatusDone            = tracker.StatusDone
)

// apiVersion is the REST API version that reads and writes the native status,
// the same header the optivem plugin's board.sh sends.
const apiVersion = "X-GitHub-Api-Version: 2026-03-10"

// ErrIssueNotFound is returned (wrapped) when GitHub says the referenced issue
// does not exist, e.g. a stray `#123456` in a commit message. Callers decide
// per ref whether to skip it; auth and 5xx failures are never this error.
var ErrIssueNotFound = errors.New("ticketstatus: issue not found")

func isHTTP404(err error) bool { return strings.Contains(err.Error(), "HTTP 404") }

// notFoundOr maps a 404 failure to ErrIssueNotFound; any other error is
// wrapped with format, which must contain one %w.
func notFoundOr(err error, ref Ref, format string) error {
	if isHTTP404(err) {
		return fmt.Errorf("%w: %s", ErrIssueNotFound, ref)
	}
	return fmt.Errorf(format, err)
}

// Issue is what the acceptance pipeline needs to know about a ref.
type Issue struct {
	PullRequest bool   // the number is a pull request, not an issue
	Closed      bool   // state is "closed"
	Status      string // native status name, "" when none is set
	Labels      []string
}

// GetIssue reads the ref over REST. A missing issue is ErrIssueNotFound; any
// other failure (auth, 5xx, a malformed answer) is returned as is.
func GetIssue(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (Issue, error) {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	out, err := gh.Run(ctx, "api", "-H", apiVersion, issueAPIPath(ref))
	if err != nil {
		return Issue{}, notFoundOr(err, ref, fmt.Sprintf("ticketstatus: read %s: %%w", ref))
	}
	var resp struct {
		State       string          `json:"state"`
		PullRequest json.RawMessage `json:"pull_request"`
		Status      *struct {
			Name string `json:"name"`
		} `json:"status"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return Issue{}, fmt.Errorf("ticketstatus: parse %s: %w", ref, err)
	}
	if resp.State != "open" && resp.State != "closed" {
		return Issue{}, fmt.Errorf("ticketstatus: %s has an unexpected state %q", ref, resp.State)
	}
	iss := Issue{
		PullRequest: len(resp.PullRequest) > 0 && string(resp.PullRequest) != "null",
		Closed:      resp.State == "closed",
	}
	if resp.Status != nil {
		iss.Status = resp.Status.Name
	}
	for _, l := range resp.Labels {
		iss.Labels = append(iss.Labels, l.Name)
	}
	return iss, nil
}

// SetStatus sets the issue to a canonical tracker status with the tracker's
// own GitHub mapping (ghtracker.SetIssueStatus). A name that is not a
// canonical status is tracker.ErrUnknownStatus.
func SetStatus(ctx context.Context, gh ghtracker.GhRunner, ref Ref, name string) error {
	if err := ghtracker.SetIssueStatus(ctx, gh, ref.Owner+"/"+ref.Repo, ref.Number, name); err != nil {
		if errors.Is(err, tracker.ErrUnknownStatus) {
			return err
		}
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: set %s to %q: %%w", ref, name))
	}
	return nil
}

// Comment posts a comment on the issue.
func Comment(ctx context.Context, gh ghtracker.GhRunner, ref Ref, body string) error {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	_, err := gh.Run(ctx, "api", "-X", "POST", issueAPIPath(ref)+"/comments", "-f", "body="+body)
	if err != nil {
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: comment on %s: %%w", ref))
	}
	return nil
}

// Close closes the issue as completed.
func Close(ctx context.Context, gh ghtracker.GhRunner, ref Ref) error {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	_, err := gh.Run(ctx, "api", "-X", "PATCH", issueAPIPath(ref), "-f", "state=closed", "-f", "state_reason=completed")
	if err != nil {
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: close %s: %%w", ref))
	}
	return nil
}

// Reopen reopens a closed issue.
func Reopen(ctx context.Context, gh ghtracker.GhRunner, ref Ref) error {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	_, err := gh.Run(ctx, "api", "-X", "PATCH", issueAPIPath(ref), "-f", "state=open")
	if err != nil {
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: reopen %s: %%w", ref))
	}
	return nil
}

// repoAPIPath is the REST path of the ref's repository.
func repoAPIPath(ref Ref) string { return "repos/" + ref.Owner + "/" + ref.Repo }

// issueAPIPath is the REST path of the ref's issue.
func issueAPIPath(ref Ref) string { return repoAPIPath(ref) + "/issues/" + strconv.Itoa(ref.Number) }

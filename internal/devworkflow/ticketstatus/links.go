package ticketstatus

// The issue links of `gh optivem tickets link|unlink|links`
// (optivem/gh-optivem#547): native blocked-by and sub-issue links, over REST,
// also across repositories. Every change reads the links first, so adding one
// that exists or removing one that does not changes nothing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// NotAttachedError is GitHub refusing a repository that is not attached to the
// cloud session.
type NotAttachedError struct {
	Repo string
	err  error
}

func (e *NotAttachedError) Error() string {
	return fmt.Sprintf("%s isn't attached to this session; attach it to the session (add_repo) and retry", e.Repo)
}

func (e *NotAttachedError) Unwrap() error { return e.err }

const unattachedAnswer = "access to this repository is not enabled for this session"

var repoInPath = regexp.MustCompile(`^/?repos/([^/]+/[^/?]+)`)

// attachedRunner turns the session's refusal of a repository into a
// NotAttachedError.
type attachedRunner struct{ gh ghtracker.GhRunner }

func (r attachedRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	out, err := r.gh.Run(ctx, args...)
	if err == nil || !strings.Contains(err.Error(), unattachedAnswer) {
		return out, err
	}
	repo := "the repository"
	for _, a := range args {
		if m := repoInPath.FindStringSubmatch(a); m != nil {
			repo = m[1]
			break
		}
	}
	return out, &NotAttachedError{Repo: repo, err: err}
}

func linkRunner(gh ghtracker.GhRunner) ghtracker.GhRunner {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	return attachedRunner{gh}
}

// Linked is one end of a link.
type Linked struct {
	Ref         string  `json:"ref"`
	State       string  `json:"state"` // open or closed
	StateReason *string `json:"state_reason"`
	Title       string  `json:"title"`
}

// Links are the links of one issue, one row of `tickets links --json`.
type Links struct {
	Ref       string   `json:"ref"`
	BlockedBy []Linked `json:"blocked_by"`
	Parent    *Linked  `json:"parent"`
	SubIssues []Linked `json:"sub_issues"`
}

func linkedOf(i boardIssue) (Linked, error) {
	repo, ok := repoOfIssue(i.RepositoryURL)
	if !ok || i.Number <= 0 {
		return Linked{}, fmt.Errorf("an answer has no repository or number")
	}
	return Linked{Ref: refOf(repo, i.Number), State: i.State, StateReason: i.StateReason, Title: i.Title}, nil
}

// readIssue reads one issue; a missing one is ErrIssueNotFound.
func readIssue(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (boardIssue, error) {
	var i boardIssue
	out, err := gh.Run(ctx, "api", "-H", apiVersion, issueAPIPath(ref))
	if err != nil {
		return i, notFoundOr(err, ref, fmt.Sprintf("ticketstatus: read %s: %%w", ref))
	}
	if err := json.Unmarshal(out, &i); err != nil {
		return i, fmt.Errorf("ticketstatus: parse %s: %w", ref, err)
	}
	if i.isPullRequest() {
		return i, fmt.Errorf("ticketstatus: %s is a pull request, not an issue", ref)
	}
	return i, nil
}

func issueID(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (int64, error) {
	i, err := readIssue(ctx, gh, ref)
	if err != nil {
		return 0, err
	}
	if i.ID <= 0 {
		return 0, fmt.Errorf("ticketstatus: read %s: the answer has no issue id", ref)
	}
	return i.ID, nil
}

func linkedIssues(ctx context.Context, gh ghtracker.GhRunner, ref Ref, path, what string) ([]Linked, error) {
	issues, err := readIssues(ctx, gh, issueAPIPath(ref)+path+"?per_page=100")
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: read the %s of %s: %w", what, ref, err)
	}
	linked := []Linked{}
	for _, i := range issues {
		l, err := linkedOf(i)
		if err != nil {
			return nil, fmt.Errorf("ticketstatus: read the %s of %s: %w", what, ref, err)
		}
		linked = append(linked, l)
	}
	return linked, nil
}

func blockersOf(ctx context.Context, gh ghtracker.GhRunner, ref Ref) ([]Linked, error) {
	return linkedIssues(ctx, gh, ref, "/dependencies/blocked_by", "blockers")
}

// linkedParent is the parent of an issue that exists, or nil.
func linkedParent(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (*Linked, error) {
	_, iss, found, err := parentOf(ctx, gh, ref)
	if err != nil || !found {
		return nil, err
	}
	l, err := linkedOf(iss)
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: read the parent of %s: %w", ref, err)
	}
	return &l, nil
}

// ReadLinks returns the blockers, parent and sub-issues of an issue. No parent
// is nil; any other failure is an error naming the issue.
func ReadLinks(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (Links, error) {
	gh = linkRunner(gh)
	links := Links{Ref: ref.String()}
	// A missing issue also answers "no parent" with 404, so read it first.
	_, err := readIssue(ctx, gh, ref)
	if err != nil {
		return links, err
	}
	if links.BlockedBy, err = blockersOf(ctx, gh, ref); err != nil {
		return links, err
	}
	if links.Parent, err = linkedParent(ctx, gh, ref); err != nil {
		return links, err
	}
	links.SubIssues, err = linkedIssues(ctx, gh, ref, "/sub_issues", "sub-issues")
	return links, err
}

func hasRef(linked []Linked, ref Ref) bool {
	for _, l := range linked {
		if strings.EqualFold(l.Ref, ref.String()) {
			return true
		}
	}
	return false
}

// SetBlockedBy adds (or, with remove, removes) "issue is blocked by blocker".
// changed is false when the link already was, or already was not, there.
func SetBlockedBy(ctx context.Context, gh ghtracker.GhRunner, issue, blocker Ref, remove bool) (changed bool, err error) {
	gh = linkRunner(gh)
	if _, err := readIssue(ctx, gh, issue); err != nil {
		return false, err
	}
	blockers, err := blockersOf(ctx, gh, issue)
	if err != nil {
		return false, err
	}
	if hasRef(blockers, blocker) != remove {
		return false, nil
	}
	id, err := issueID(ctx, gh, blocker)
	if err != nil {
		return false, err
	}
	path := issueAPIPath(issue) + "/dependencies/blocked_by"
	args := []string{"api", "-X", "POST", path, "-F", "issue_id=" + strconv.FormatInt(id, 10)}
	if remove {
		args = []string{"api", "-X", "DELETE", path + "/" + strconv.FormatInt(id, 10)}
	}
	if _, err := gh.Run(ctx, args...); err != nil {
		return false, fmt.Errorf("ticketstatus: change the blocked-by link of %s to %s: %w", issue, blocker, err)
	}
	return true, nil
}

// SetParent adds (or, with remove, removes) "child is a sub-issue of parent".
// changed is false when the link already was, or already was not, there. A
// child that has another parent is not moved: that is an error.
func SetParent(ctx context.Context, gh ghtracker.GhRunner, child, parent Ref, remove bool) (changed bool, err error) {
	gh = linkRunner(gh)
	id, err := issueID(ctx, gh, child)
	if err != nil {
		return false, err
	}
	current, err := linkedParent(ctx, gh, child)
	if err != nil {
		return false, err
	}
	is := current != nil && strings.EqualFold(current.Ref, parent.String())
	if is != remove {
		return false, nil
	}
	if !remove && current != nil {
		return false, errors.New("ticketstatus: " + child.String() + " already has the parent " + current.Ref + ": unlink it first")
	}
	args := []string{"api", "-X", "POST", issueAPIPath(parent) + "/sub_issues", "-F", "sub_issue_id=" + strconv.FormatInt(id, 10)}
	if remove {
		args = []string{"api", "-X", "DELETE", issueAPIPath(parent) + "/sub_issue", "-F", "sub_issue_id=" + strconv.FormatInt(id, 10)}
	}
	if _, err := gh.Run(ctx, args...); err != nil {
		return false, notFoundOr(err, parent, fmt.Sprintf("ticketstatus: change the sub-issue link of %s to %s: %%w", child, parent))
	}
	return true, nil
}

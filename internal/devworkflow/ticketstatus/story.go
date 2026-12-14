package ticketstatus

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// The story side of `tickets acceptance` (optivem/gh-optivem#394): a story
// carries its canonical status as one `status:` label, its recorded tests in
// its Story tests comment (tracker.FormatStoryTests), and the acceptance stage
// moves it Development Done -> In Acceptance -> Done, or back to Code In
// Progress when one of its tests failed.

// AcceptanceFailedPrefix starts every comment a failed acceptance run posts
// on a ticket; a story's send-backs are counted from them.
const AcceptanceFailedPrefix = "Acceptance failed"

// StoryStatus returns the canonical status a ticket's labels carry: the one
// `status:` label, mapped back with the tracker's GitHub mapping. "" means the
// ticket has no story status (no `status:` label): `tickets acceptance`
// handles it as a plain ticket. Two `status:` labels or an unknown one is an
// error: the status cannot be told, so nothing guesses.
func StoryStatus(labels []string) (string, error) {
	var found []string
	for _, l := range labels {
		if strings.HasPrefix(l, ghtracker.StatusLabelPrefix) {
			found = append(found, l)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		for _, s := range tracker.Statuses {
			if _, label, err := ghtracker.StatusMapping(s); err == nil && label == found[0] {
				return s, nil
			}
		}
		return "", fmt.Errorf("ticketstatus: unknown status label %q", found[0])
	}
	return "", fmt.Errorf("ticketstatus: %d status labels (%s), want one", len(found), strings.Join(found, ", "))
}

// newTracker is the GitHub tracker adapter of repo ("owner/name").
func newTracker(gh ghtracker.GhRunner, repo string) (*ghtracker.Tracker, error) {
	return ghtracker.New("https://github.com/"+repo, gh)
}

// ListOpenInStatus returns the open issues of repo ("owner/name") in the
// canonical status, oldest first. A failed or unparseable listing is an
// error, never an empty list.
func ListOpenInStatus(ctx context.Context, gh ghtracker.GhRunner, repo, status string) ([]Ref, error) {
	owner, name, ok := splitRepo(repo)
	if !ok {
		return nil, fmt.Errorf("ticketstatus: list %s issues: repo must be owner/repo, got %q", status, repo)
	}
	t, err := newTracker(gh, repo)
	if err != nil {
		return nil, err
	}
	issues, err := t.ListByStatus(ctx, status)
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: list the open %s issues of %s: %w", status, repo, err)
	}
	refs := make([]Ref, 0, len(issues))
	for _, i := range issues {
		n, err := strconv.Atoi(i.ID)
		if err != nil {
			return nil, fmt.Errorf("ticketstatus: list the open %s issues of %s: bad issue number %q", status, repo, i.ID)
		}
		refs = append(refs, Ref{Owner: owner, Repo: name, Number: n})
	}
	return refs, nil
}

// Comments returns the issue's comments, oldest first. A failed or
// unparseable listing is an error, never an empty list.
func Comments(ctx context.Context, gh ghtracker.GhRunner, ref Ref) ([]tracker.Comment, error) {
	t, err := newTracker(gh, ref.Owner+"/"+ref.Repo)
	if err != nil {
		return nil, err
	}
	cs, err := t.Comments(ctx, ref.Owner+"/"+ref.Repo+"#"+strconv.Itoa(ref.Number))
	if err != nil {
		return nil, notFoundOr(err, ref, fmt.Sprintf("ticketstatus: read the comments of %s: %%w", ref))
	}
	return cs, nil
}

// RecordedTests returns the test names of the story's Story tests comment;
// ok is false when it has none.
func RecordedTests(comments []tracker.Comment) (names []string, ok bool) {
	c, ok := tracker.FindStoryTests(comments)
	if !ok {
		return nil, false
	}
	return tracker.ParseStoryTests(c.Body)
}

// CountAcceptanceFailed counts the comments a failed acceptance run posted.
func CountAcceptanceFailed(comments []tracker.Comment) int {
	n := 0
	for _, c := range comments {
		if strings.HasPrefix(strings.TrimSpace(c.Body), AcceptanceFailedPrefix) {
			n++
		}
	}
	return n
}

// AddLabel adds a label to the issue.
func AddLabel(ctx context.Context, gh ghtracker.GhRunner, ref Ref, label string) error {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	if _, err := gh.Run(ctx, "api", "-X", "POST", issueAPIPath(ref)+"/labels", "-f", "labels[]="+label); err != nil {
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: add label %q to %s: %%w", label, ref))
	}
	return nil
}

// EnsureLabel creates the label in repo ("owner/name") unless it exists. Only
// a 404 means it is missing; any other failure is returned.
func EnsureLabel(ctx context.Context, gh ghtracker.GhRunner, repo, name, color, description string) error {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	path := "repos/" + repo + "/labels"
	_, err := gh.Run(ctx, "api", path+"/"+url.PathEscape(name))
	if err == nil {
		return nil
	}
	if !isHTTP404(err) {
		return fmt.Errorf("ticketstatus: read label %q of %s: %w", name, repo, err)
	}
	if _, err := gh.Run(ctx, "api", "-X", "POST", path, "-f", "name="+name, "-f", "color="+color, "-f", "description="+description); err != nil {
		return fmt.Errorf("ticketstatus: create label %q in %s: %w", name, repo, err)
	}
	return nil
}

// NewIssue is an issue CreateIssue files.
type NewIssue struct {
	Title  string
	Body   string
	Type   string // native issue type, e.g. "Bug"; "" for none
	Labels []string
}

// CreateIssue files n in repo ("owner/name") with one REST POST and returns
// its ref. A failure, or an answer with no issue number, is an error.
func CreateIssue(ctx context.Context, gh ghtracker.GhRunner, repo string, n NewIssue) (Ref, error) {
	owner, name, ok := splitRepo(repo)
	if !ok {
		return Ref{}, fmt.Errorf("ticketstatus: file %q: repo must be owner/repo, got %q", n.Title, repo)
	}
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	args := []string{"api", "-X", "POST", "repos/" + repo + "/issues", "-f", "title=" + n.Title, "-f", "body=" + n.Body}
	if n.Type != "" {
		args = append(args, "-f", "type="+n.Type)
	}
	for _, l := range n.Labels {
		args = append(args, "-f", "labels[]="+l)
	}
	out, err := gh.Run(ctx, args...)
	if err != nil {
		return Ref{}, fmt.Errorf("ticketstatus: file %q in %s: %w", n.Title, repo, err)
	}
	var resp struct {
		Number int `json:"number"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return Ref{}, fmt.Errorf("ticketstatus: parse the filed issue %q: %w", n.Title, err)
	}
	if resp.Number <= 0 {
		return Ref{}, fmt.Errorf("ticketstatus: filing %q in %s returned no issue number", n.Title, repo)
	}
	return Ref{Owner: owner, Repo: name, Number: resp.Number}, nil
}

package ticketstatus

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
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

// AcceptancePassedPrefix starts every comment a passed acceptance run posts
// on a ticket.
const AcceptancePassedPrefix = "Acceptance passed"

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

// TicketTests is a ticket and the lines of its Story tests comment.
type TicketTests struct {
	Ref   Ref
	Tests []string
}

// Records reports whether the ticket's Story tests comment names the failing
// test, and whether a line that does also carries the test's class or file
// (qualified): a bare name may be another class's test.
func (t TicketTests) Records(test FailedTest) (matches, qualified bool) {
	for _, line := range t.Tests {
		// One failing test spans one class, so MatchRecorded has no ambiguity to report.
		if m, err := MatchRecorded([]FailedTest{test}, line); err != nil || len(m) == 0 {
			continue
		}
		matches = true
		if tracker.ParseStoryTest(line).Class != "" {
			return true, true
		}
	}
	return matches, false
}

// AllRecordedTests returns every ticket of repo ("owner/name"), open or
// closed, that has a Story tests comment, by ticket number: whose test is it
// (optivem/gh-optivem#559). A failed or unparseable listing is an error,
// never an empty list.
func AllRecordedTests(ctx context.Context, gh ghtracker.GhRunner, repo string) ([]TicketTests, error) {
	owner, name, ok := splitRepo(repo)
	if !ok {
		return nil, fmt.Errorf("ticketstatus: list the recorded tests: repo must be owner/repo, got %q", repo)
	}
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	out, err := gh.Run(ctx, "api", "--paginate", "repos/"+repo+"/issues/comments?sort=created&direction=asc&per_page=100",
		"--jq", `.[] | select((.body // "") | contains("`+tracker.StoryTestsHeading+`")) | {issue_url, body}`)
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: list the recorded tests of %s: %w", repo, err)
	}
	byTicket := map[int]TicketTests{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var c struct {
			IssueURL string `json:"issue_url"`
			Body     string `json:"body"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("ticketstatus: parse the comments of %s: %w", repo, err)
		}
		tests, ok := tracker.ParseStoryTests(c.Body)
		if !ok {
			continue
		}
		n, err := strconv.Atoi(c.IssueURL[strings.LastIndex(c.IssueURL, "/")+1:])
		if err != nil {
			return nil, fmt.Errorf("ticketstatus: list the recorded tests of %s: bad issue URL %q", repo, c.IssueURL)
		}
		// The first one is the ticket's (tracker.FindStoryTests).
		if _, seen := byTicket[n]; !seen {
			byTicket[n] = TicketTests{Ref: Ref{Owner: owner, Repo: name, Number: n}, Tests: tests}
		}
	}
	all := make([]TicketTests, 0, len(byTicket))
	for _, n := range slices.Sorted(maps.Keys(byTicket)) {
		all = append(all, byTicket[n])
	}
	return all, nil
}

// CountAcceptanceFailed counts the failed acceptance runs that sent the story
// back: the distinct run URLs of its "Acceptance failed: <run-url>" comments
// (optivem/gh-optivem#400), so a re-run of the same workflow run, which keeps
// its run URL, never counts twice.
func CountAcceptanceFailed(comments []tracker.Comment) int {
	return len(AcceptanceFailedRuns(comments))
}

// AcceptanceFailedRuns returns the distinct run URLs (NormalizeRunURL) of the
// story's "Acceptance failed" comments, oldest first; a comment with no URL
// counts as the run "".
func AcceptanceFailedRuns(comments []tracker.Comment) []string {
	var runs []string
	for _, c := range comments {
		run, ok := acceptanceFailedRun(c.Body)
		if ok && !slices.Contains(runs, run) {
			runs = append(runs, run)
		}
	}
	return runs
}

// AcceptanceVerdicts reports whether the comments carry an "Acceptance
// passed" comment (a successful run verified the ticket) and which verdict
// came last: AcceptancePassedPrefix, AcceptanceFailedPrefix or "" for none
// (optivem/gh-optivem#377).
func AcceptanceVerdicts(comments []tracker.Comment) (passed bool, last string) {
	for _, c := range comments {
		body := strings.TrimSpace(c.Body)
		switch {
		case strings.HasPrefix(body, AcceptancePassedPrefix):
			passed, last = true, AcceptancePassedPrefix
		case strings.HasPrefix(body, AcceptanceFailedPrefix):
			last = AcceptanceFailedPrefix
		}
	}
	return passed, last
}

// AcceptanceFailedFor reports whether the comments already record a failure
// of runURL (optivem/gh-optivem#400): a re-run of that workflow run changes
// nothing more on the story.
func AcceptanceFailedFor(comments []tracker.Comment, runURL string) bool {
	return slices.Contains(AcceptanceFailedRuns(comments), NormalizeRunURL(runURL))
}

// acceptanceFailedRun reads the run URL of an "Acceptance failed: <run-url>"
// comment; ok is false for any other comment.
func acceptanceFailedRun(body string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(body), AcceptanceFailedPrefix)
	if !ok {
		return "", false
	}
	line, _, _ := strings.Cut(rest, "\n")
	line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), ":"))
	if f := strings.Fields(line); len(f) > 0 {
		return NormalizeRunURL(f[0]), true
	}
	return "", true
}

// NormalizeRunURL is the run URL a failure is recorded under: a re-run
// attempt (`.../actions/runs/<id>/attempts/<n>`) and a trailing slash are the
// same run.
func NormalizeRunURL(u string) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if i := strings.LastIndex(u, "/attempts/"); i > 0 {
		if _, err := strconv.Atoi(u[i+len("/attempts/"):]); err == nil {
			u = u[:i]
		}
	}
	return u
}

// RegressionRunPrefix starts the body of a regression Bug that `tickets
// acceptance fail` files; the run URL follows it.
const RegressionRunPrefix = "The acceptance run "

// labelName is one label of a listed issue.
type labelName struct {
	Name string `json:"name"`
}

// OpenRegressionForRun finds the open regression Bug of repo ("owner/name")
// already filed for runURL (optivem/gh-optivem#400): its body starts with
// RegressionRunPrefix and that run's URL. found is false when there is none; a
// failed or unparseable listing is an error, never "none".
func OpenRegressionForRun(ctx context.Context, gh ghtracker.GhRunner, repo, runURL string) (ref Ref, found bool, err error) {
	owner, name, ok := splitRepo(repo)
	if !ok {
		return Ref{}, false, fmt.Errorf("ticketstatus: list the regression bugs: repo must be owner/repo, got %q", repo)
	}
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	out, err := gh.Run(ctx, "api", "--paginate", "repos/"+repo+"/issues?state=open&labels="+tracker.RegressionLabel+"&per_page=100", "--jq", ".[]")
	if err != nil {
		return Ref{}, false, fmt.Errorf("ticketstatus: list the open regression bugs of %s: %w", repo, err)
	}
	want := NormalizeRunURL(runURL)
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var iss struct {
			Number      int             `json:"number"`
			Body        string          `json:"body"`
			PullRequest json.RawMessage `json:"pull_request"`
			Labels      []labelName     `json:"labels"`
		}
		if err := json.Unmarshal([]byte(line), &iss); err != nil {
			return Ref{}, false, fmt.Errorf("ticketstatus: parse the open regression bugs of %s: %w", repo, err)
		}
		if len(iss.PullRequest) > 0 && string(iss.PullRequest) != "null" {
			continue
		}
		if !slices.Contains(iss.Labels, labelName{Name: tracker.RegressionLabel}) {
			continue
		}
		rest, ok := strings.CutPrefix(strings.TrimSpace(iss.Body), RegressionRunPrefix)
		if f := strings.Fields(rest); ok && len(f) > 0 && NormalizeRunURL(f[0]) == want {
			return Ref{Owner: owner, Repo: name, Number: iss.Number}, true, nil
		}
	}
	return Ref{}, false, nil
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

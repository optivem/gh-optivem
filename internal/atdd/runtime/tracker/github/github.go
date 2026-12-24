// Package github implements tracker.Tracker against GitHub issues.
//
// Workflow (FindIssue / SetStatus / Verify) uses GitHub's native issue
// statuses over REST (optivem/gh-optivem#290): Backlog, Todo, In progress,
// In review, Done, read from `.status.name` and written with `status` on
// PATCH, both with the header X-GitHub-Api-Version: 2026-03-10 (the same
// calls the optivem plugin's board.sh makes). The canonical tracker
// statuses (tracker.Statuses) map onto a native status plus one `status:`
// label (optivem/gh-optivem#389, see StatusMapping); the label is the truth
// ListByStatus reads. No GitHub Project (v2) is read or written, so no
// project-scoped token is needed.
//
// Inspection (Classify / Subtypes / ReadBody) and WriteBody read and write
// the issue itself. ReadBody returns the raw issue body; section extraction
// + validation then lives in the intake package, not the adapter.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// `gh api graphql` -f/-F variable prefixes used by Classify.
const (
	ghVarNumber = "number="
	ghVarQuery  = "query="
)

// apiVersionHeader is the REST API version that reads and writes the
// native issue status.
const apiVersionHeader = "X-GitHub-Api-Version: 2026-03-10"

// warnOut receives the one-line warning printed when a legacy Projects v2
// URL makes the tracker resolve its repository from the current directory.
// Tests swap it.
var warnOut io.Writer = os.Stderr

// StatusLabelPrefix starts every status label (`status:tests-in-review`): an
// issue carries exactly one, set by SetIssueStatus.
const StatusLabelPrefix = "status:"

// ---------------------------------------------------------------------------
// Public types
// ---------------------------------------------------------------------------

// Tracker is the GitHub adapter's implementation of tracker.Tracker.
// Constructed via New from the tracker URL plus an optional GhRunner
// (nil falls back to shelling out to the real `gh` CLI).
type Tracker struct {
	repo   string // "owner/name"; "" until resolved for a legacy project URL
	legacy bool   // project.url is a legacy Projects v2 URL: resolve repo from the current directory
	gh     GhRunner
}

// GhRunner runs the `gh` CLI. The default implementation is execGh.
// Tests inject fakes to avoid network and to assert argv.
type GhRunner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

// ErrUnknownStatus is returned (wrapped) when SetStatus or ListByStatus gets
// a status name that is not a canonical tracker status; it is
// tracker.ErrUnknownStatus.
var ErrUnknownStatus = tracker.ErrUnknownStatus

// ---------------------------------------------------------------------------
// Constructor
// ---------------------------------------------------------------------------

// New constructs a github.Tracker from the configured tracker URL.
//
// url is the repository whose issues are tracked,
// `https://github.com/<owner>/<repo>`. A legacy GitHub Projects v2 URL
// (`https://github.com/orgs/<org>/projects/<n>` or
// `https://github.com/users/<user>/projects/<n>`) is still accepted so
// existing configs keep working, but the project itself is never read:
// the repository is then resolved once from the current directory, with a
// warning (see resolveRepo).
// gh==nil falls back to the real `gh` CLI via execGh.
func New(url string, gh GhRunner) (*Tracker, error) {
	repo, err := parseTrackerURL(url)
	if err != nil {
		return nil, err
	}
	if gh == nil {
		gh = execGh{}
	}
	return &Tracker{repo: repo, legacy: repo == "", gh: gh}, nil
}

// resolveRepo returns the "owner/name" repository whose issues are
// tracked. With a repository URL that is the configured repo. With a
// legacy Projects v2 URL it is resolved once, explicitly, from the current
// directory (`gh repo view --json nameWithOwner`), with a one-line warning
// naming it; when that fails the error names the setting to fix.
func (t *Tracker) resolveRepo(ctx context.Context) (string, error) {
	if t.repo != "" {
		return t.repo, nil
	}
	out, err := t.gh.Run(ctx, "repo", "view", "--json", "nameWithOwner")
	var resp struct {
		NameWithOwner string `json:"nameWithOwner"`
	}
	if err == nil {
		err = json.Unmarshal(out, &resp)
	}
	if err == nil && !strings.Contains(resp.NameWithOwner, "/") {
		err = fmt.Errorf("gh repo view returned no repository")
	}
	if err != nil {
		return "", fmt.Errorf("github: project.url is a legacy Projects v2 URL and the repository of the current directory could not be resolved (%v); set project.url to the repository URL, https://github.com/<owner>/<repo>", err)
	}
	t.repo = resp.NameWithOwner
	fmt.Fprintf(warnOut, "warning: project.url is a legacy Projects v2 URL (the project is not used); tracking issues of %s, the current directory's repository — set project.url to https://github.com/%s\n", t.repo, t.repo)
	return t.repo, nil
}

// ---------------------------------------------------------------------------
// Tracker interface — workflow
// ---------------------------------------------------------------------------

// restIssue is the part of the REST issue payload the workflow methods read.
type restIssue struct {
	Number      int             `json:"number"`
	State       string          `json:"state"`
	Title       string          `json:"title"`
	HTMLURL     string          `json:"html_url"`
	PullRequest json.RawMessage `json:"pull_request"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

// FindIssue resolves an issue by its numeric ID (e.g. "42", in the
// configured repository) or by its canonical issue URL (e.g.
// "https://github.com/optivem/shop/issues/42"), with one REST read.
// Returns an error wrapping the input when GitHub has no such issue or
// the number is a pull request.
func (t *Tracker) FindIssue(ctx context.Context, idOrURL string) (tracker.Issue, error) {
	repo, num, err := t.issueRef(ctx, idOrURL)
	if err != nil {
		return tracker.Issue{}, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, issuePath(repo, num))
	if err != nil {
		return tracker.Issue{}, fmt.Errorf("github: issue #%d not found in %s: %w", num, repo, err)
	}
	var resp restIssue
	if err := json.Unmarshal(out, &resp); err != nil {
		return tracker.Issue{}, fmt.Errorf("github: parse issue #%d: %w", num, err)
	}
	if len(resp.PullRequest) > 0 && string(resp.PullRequest) != "null" {
		return tracker.Issue{}, fmt.Errorf("github: #%d in %s is a pull request, not an issue", num, repo)
	}
	owner, name, n, err := parseIssueURL(resp.HTMLURL)
	if err != nil {
		return tracker.Issue{}, fmt.Errorf("github: issue #%d: %w", num, err)
	}
	return tracker.Issue{
		ID:     strconv.Itoa(n),
		Title:  resp.Title,
		URL:    resp.HTMLURL,
		Handle: encodeHandle(owner+"/"+name, n),
	}, nil
}

// SetStatus moves the issue to a canonical tracker status (tracker.Statuses,
// matched case-insensitively): handle must be the opaque string returned by
// FindIssue ("owner/repo#N"). The native status and the `status:` label
// change in one call; see SetIssueStatus. Anything else, the retired names
// (Todo, In progress, In review (tests), In review (code)) included, is
// ErrUnknownStatus.
func (t *Tracker) SetStatus(ctx context.Context, handle, status string) error {
	repo, num, err := decodeHandle(handle)
	if err != nil {
		return err
	}
	return SetIssueStatus(ctx, t.gh, repo, num, status)
}

// SetIssueStatus sets issue num of repo ("owner/name") to a canonical tracker
// status: it PATCHes the native status (StatusMapping), adds the status's
// `status:` label when the issue lacks it and removes every other `status:`
// label, so the issue carries exactly one (none for Backlog and Done). It is
// the one writer of a ticket's status on GitHub: the tracker adapter and
// `tickets acceptance` (internal/devworkflow/ticketstatus) both call it.
func SetIssueStatus(ctx context.Context, gh GhRunner, repo string, num int, status string) error {
	native, label, err := StatusMapping(status)
	if err != nil {
		return err
	}
	if gh == nil {
		gh = DefaultRunner()
	}
	path := issuePath(repo, num)
	out, err := gh.Run(ctx, "api", "-H", apiVersionHeader, "-X", "PATCH", path, "-f", "status="+native)
	if err != nil {
		return fmt.Errorf("github: set status of %s#%d to %q: %w", repo, num, native, err)
	}
	var resp restIssue
	if err := json.Unmarshal(out, &resp); err != nil {
		return fmt.Errorf("github: parse issue %s#%d after setting its status: %w", repo, num, err)
	}
	if label != "" && !resp.hasLabel(label) {
		if _, err := gh.Run(ctx, "api", "-X", "POST", path+"/labels", "-f", "labels[]="+label); err != nil {
			return fmt.Errorf("github: add label %q to %s#%d: %w", label, repo, num, err)
		}
	}
	for _, l := range resp.Labels {
		if l.Name == label || !strings.HasPrefix(l.Name, StatusLabelPrefix) {
			continue
		}
		if _, err := gh.Run(ctx, "api", "-X", "DELETE", path+"/labels/"+l.Name); err != nil {
			return fmt.Errorf("github: remove label %q from %s#%d: %w", l.Name, repo, num, err)
		}
	}
	return nil
}

// Claim moves the issue from status from to status to only if it stands at
// from (optivem/gh-optivem#390): it reads the issue's `status:` label (the
// native status for Backlog and Done, which carry none), checks it against
// from, sets status and label in one SetIssueStatus call, then reads the issue
// again and fails if it is not at to. GitHub has no atomic "change only if":
// the re-read narrows the race but does not close it, so a lost race fails
// loudly instead of silently doubling work. A ticket not at from is left
// untouched; the error is tracker.ClaimLostError.
func (t *Tracker) Claim(ctx context.Context, handle, from, to string) error {
	repo, num, err := decodeHandle(handle)
	if err != nil {
		return err
	}
	from, err = tracker.Canonical(from)
	if err != nil {
		return fmt.Errorf("github: claim from: %w", err)
	}
	to, err = tracker.Canonical(to)
	if err != nil {
		return fmt.Errorf("github: claim to: %w", err)
	}
	ticket := encodeHandle(repo, num)
	found, err := t.issueStatus(ctx, repo, num)
	if err != nil {
		return err
	}
	if found != from {
		return tracker.ClaimLostError(ticket, found, from)
	}
	if err := SetIssueStatus(ctx, t.gh, repo, num, to); err != nil {
		return err
	}
	after, err := t.issueStatus(ctx, repo, num)
	if err != nil {
		return fmt.Errorf("github: re-read %s after claiming it: %w", ticket, err)
	}
	if after != to {
		return tracker.ClaimLostError(ticket, after, to)
	}
	return nil
}

// issueStatus reads the canonical status of issue num in repo: its one
// `status:` label, or, with none, Backlog or Done from the native status (an
// issue with no native status yet is Backlog). Two `status:` labels, an
// unknown one, or a native status that needs a label but has none, is an
// error: the status cannot be told, so a claim never guesses.
func (t *Tracker) issueStatus(ctx context.Context, repo string, num int) (string, error) {
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, issuePath(repo, num))
	if err != nil {
		return "", fmt.Errorf("github: read issue %s#%d: %w", repo, num, err)
	}
	var li listedIssue
	if err := json.Unmarshal(out, &li); err != nil {
		return "", fmt.Errorf("github: parse issue %s#%d: %w", repo, num, err)
	}
	var labels []string
	for _, l := range li.Labels {
		if strings.HasPrefix(l.Name, StatusLabelPrefix) {
			labels = append(labels, l.Name)
		}
	}
	switch len(labels) {
	case 1:
		if status, ok := StatusOfLabel(labels[0]); ok {
			return status, nil
		}
		if _, ok := renamedLabel(labels[0]); ok {
			return "", fmt.Errorf("github: issue %s#%d has the status label %q of a renamed status: run `gh optivem migrate statuses`", repo, num, labels[0])
		}
		return "", fmt.Errorf("github: issue %s#%d has the unknown status label %q", repo, num, labels[0])
	case 0:
		native := ""
		if li.Status != nil {
			native = li.Status.Name
		}
		switch {
		case native == "" || strings.EqualFold(native, statusMap[tracker.StatusBacklog].native):
			return tracker.StatusBacklog, nil
		case strings.EqualFold(native, statusMap[tracker.StatusDone].native):
			return tracker.StatusDone, nil
		}
		return "", fmt.Errorf("github: issue %s#%d has the native status %q but no %s label, so its status cannot be told", repo, num, native, StatusLabelPrefix)
	}
	return "", fmt.Errorf("github: issue %s#%d has %d status labels (%s), want one", repo, num, len(labels), strings.Join(labels, ", "))
}

// Verify checks that the tracked repository (configured, or resolved from
// the current directory for a legacy project URL) is reachable by the
// authenticated `gh` CLI with one REST read.
func (t *Tracker) Verify(ctx context.Context) error {
	repo, err := t.resolveRepo(ctx)
	if err != nil {
		return err
	}
	if _, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "repos/"+repo); err != nil {
		return fmt.Errorf("github: repository %s not accessible: %w", repo, err)
	}
	return nil
}

// statusMap is the GitHub mapping of each canonical status (optivem/gh-optivem#389,
// #468): the native status is the best fit for who has the next move (Todo:
// waiting for an agent; In progress: an agent or the pipeline is on it; In
// review: only when a person must act), and the `status:` label (the status's
// tracker.Slug) is the truth gh-optivem reads. Backlog and Done carry no label.
var statusMap = func() map[string]struct{ native, label string } {
	native := map[string]string{
		tracker.StatusBacklog:                      "Backlog",
		tracker.StatusSelectionInReview:            "In review",
		tracker.StatusSelected:                     "Todo",
		tracker.StatusBusinessNeedsInPreparation:   "In progress",
		tracker.StatusBusinessNeedsPrepared:        "In review",
		tracker.StatusBusinessNeedsInDiscovery:     "In review",
		tracker.StatusBusinessNeedsDiscovered:      "Todo",
		tracker.StatusAcceptanceCriteriaInProgress: "In progress",
		tracker.StatusAcceptanceCriteriaDrafted:    "In review",
		tracker.StatusAcceptanceCriteriaInReview:   "In review",
		tracker.StatusAcceptanceCriteriaApproved:   "Todo",
		tracker.StatusAcceptanceTestsInProgress:    "In progress",
		tracker.StatusAcceptanceTestsDrafted:       "In review",
		tracker.StatusAcceptanceTestsInReview:      "In review",
		tracker.StatusAcceptanceTestsBlocked:       "Todo",
		tracker.StatusAcceptanceTestsFixInProgress: "In progress",
		tracker.StatusAcceptanceTestsApproved:      "Todo",
		tracker.StatusDesignDrafted:                "In review",
		tracker.StatusDesignInReview:               "In review",
		tracker.StatusDesignApproved:               "Todo",
		tracker.StatusCodeInProgress:               "In progress",
		tracker.StatusCodeBlocked:                  "Todo",
		tracker.StatusCodeFixInProgress:            "In progress",
		tracker.StatusDevelopmentDone:              "In progress",
		tracker.StatusInAcceptanceStage:            "In progress",
		tracker.StatusAcceptanceStagePassed:        "In progress",
		tracker.StatusInQAStage:                    "In progress",
		tracker.StatusQAStagePassed:                "In progress",
		tracker.StatusInProductionStage:            "In progress",
		tracker.StatusDone:                         "Done",
	}
	m := make(map[string]struct{ native, label string }, len(native))
	for _, s := range tracker.Statuses {
		label := StatusLabelPrefix + tracker.Slug(s)
		if s == tracker.StatusBacklog || s == tracker.StatusDone {
			label = ""
		}
		m[s] = struct{ native, label string }{native[s], label}
	}
	return m
}()

// StatusOfLabel is the canonical status whose `status:` label this is.
func StatusOfLabel(label string) (string, bool) {
	for status, m := range statusMap {
		if label != "" && m.label == label {
			return status, true
		}
	}
	return "", false
}

// renamedLabel is the `status:` label of a status renamed by
// tracker.RenamedStatuses ("status:ready"), mapped to the new status.
func renamedLabel(label string) (string, bool) {
	for _, r := range tracker.RenamedStatuses {
		if label == StatusLabelPrefix+tracker.Slug(r.Old) {
			return r.New, true
		}
	}
	return "", false
}

// MigrateStatuses moves every open issue of the tracked repository that
// carries the `status:` label of a renamed status (tracker.RenamedStatuses,
// e.g. `status:ready`) to the new status (`status:acceptance-criteria-approved`)
// with SetIssueStatus, which also drops the old label. Each move is announced
// on out; the count of moved issues is returned. A second run moves none.
func (t *Tracker) MigrateStatuses(ctx context.Context, out io.Writer) (int, error) {
	repo, err := t.resolveRepo(ctx)
	if err != nil {
		return 0, err
	}
	raw, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "--paginate",
		"repos/"+repo+"/issues?state=open&sort=created&direction=asc&per_page=100", "--jq", ".[]")
	if err != nil {
		return 0, fmt.Errorf("github: list the open issues of %s: %w", repo, err)
	}
	moved := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var li listedIssue
		if err := json.Unmarshal([]byte(line), &li); err != nil {
			return moved, fmt.Errorf("github: parse the open issues of %s: %w", repo, err)
		}
		if len(li.PullRequest) > 0 && string(li.PullRequest) != "null" {
			continue
		}
		for _, l := range li.Labels {
			to, ok := renamedLabel(l.Name)
			if !ok {
				continue
			}
			if err := SetIssueStatus(ctx, t.gh, repo, li.Number, to); err != nil {
				return moved, err
			}
			fmt.Fprintf(out, "%s#%d: %s -> %s\n", repo, li.Number, l.Name, to)
			moved++
			break
		}
	}
	return moved, nil
}

// StatusMapping maps a canonical tracker status to GitHub's native status
// name and its `status:` label ("" for Backlog and Done). Anything that is not
// a canonical status is ErrUnknownStatus, naming the canonical ones.
func StatusMapping(status string) (native, label string, err error) {
	c, err := tracker.Canonical(status)
	if err != nil {
		return "", "", fmt.Errorf("github: %w", err)
	}
	m := statusMap[c]
	return m.native, m.label, nil
}

// listedIssue is one issue of the open-issue listing ListByStatus reads.
type listedIssue struct {
	restIssue
	Status *struct {
		Name string `json:"name"`
	} `json:"status"`
}

// ListByStatus returns the open issues (never pull requests) of the tracked
// repository in status, by priority label (P0 first; an issue with none counts
// as P2), then oldest first. A status with a `status:` label is read
// from the label; Backlog and Done, which carry none, from the native status.
// An unknown status is ErrUnknownStatus; a failed or unparseable listing is an
// error, never an empty queue.
func (t *Tracker) ListByStatus(ctx context.Context, status string) ([]tracker.Issue, error) {
	native, label, err := StatusMapping(status)
	if err != nil {
		return nil, err
	}
	repo, err := t.resolveRepo(ctx)
	if err != nil {
		return nil, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "--paginate",
		"repos/"+repo+"/issues?state=open&sort=created&direction=asc&per_page=100", "--jq", ".[]")
	if err != nil {
		return nil, fmt.Errorf("github: list the open issues of %s: %w", repo, err)
	}
	type ranked struct {
		issue tracker.Issue
		rank  int
	}
	var found []ranked
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var li listedIssue
		if err := json.Unmarshal([]byte(line), &li); err != nil {
			return nil, fmt.Errorf("github: parse the open issues of %s: %w", repo, err)
		}
		if len(li.PullRequest) > 0 && string(li.PullRequest) != "null" {
			continue
		}
		if label != "" && !li.hasLabel(label) {
			continue
		}
		if label == "" && (li.Status == nil || !strings.EqualFold(li.Status.Name, native)) {
			continue
		}
		found = append(found, ranked{rank: li.priorityRank(), issue: tracker.Issue{
			ID:     strconv.Itoa(li.Number),
			Title:  li.Title,
			URL:    li.HTMLURL,
			Handle: encodeHandle(repo, li.Number),
		}})
	}
	// The listing is oldest first; a stable sort keeps that within a priority.
	sort.SliceStable(found, func(i, j int) bool { return found[i].rank < found[j].rank })
	var issues []tracker.Issue
	for _, f := range found {
		issues = append(issues, f.issue)
	}
	return issues, nil
}

// defaultPriority is the rank of an issue with no priority label: P2.
const defaultPriority = 2

// priorityRank is the issue's priority label as a number (P0 is 0, the most
// urgent); an issue with no P0 to P3 label ranks as P2, the default.
func (r restIssue) priorityRank() int {
	best := -1
	for _, l := range r.Labels {
		if len(l.Name) == 2 && l.Name[0] == 'P' && l.Name[1] >= '0' && l.Name[1] <= '3' {
			if n := int(l.Name[1] - '0'); best < 0 || n < best {
				best = n
			}
		}
	}
	if best < 0 {
		return defaultPriority
	}
	return best
}

// OpenRegressions returns the open issues (never pull requests) carrying the
// tracker.RegressionLabel, oldest first (optivem/gh-optivem#395). A failed or
// unparseable listing is an error, never "none open".
func (t *Tracker) OpenRegressions(ctx context.Context) ([]tracker.Issue, error) {
	repo, err := t.resolveRepo(ctx)
	if err != nil {
		return nil, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "--paginate",
		"repos/"+repo+"/issues?state=open&labels="+tracker.RegressionLabel+"&sort=created&direction=asc&per_page=100", "--jq", ".[]")
	if err != nil {
		return nil, fmt.Errorf("github: list the open regression bugs of %s: %w", repo, err)
	}
	var issues []tracker.Issue
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var li listedIssue
		if err := json.Unmarshal([]byte(line), &li); err != nil {
			return nil, fmt.Errorf("github: parse the open regression bugs of %s: %w", repo, err)
		}
		if len(li.PullRequest) > 0 && string(li.PullRequest) != "null" {
			continue
		}
		if !li.hasLabel(tracker.RegressionLabel) {
			continue
		}
		issues = append(issues, tracker.Issue{
			ID:     strconv.Itoa(li.Number),
			Title:  li.Title,
			URL:    li.HTMLURL,
			Handle: encodeHandle(repo, li.Number),
		})
	}
	return issues, nil
}

// hasLabel reports whether the issue carries the label name.
func (r restIssue) hasLabel(name string) bool {
	for _, l := range r.Labels {
		if l.Name == name {
			return true
		}
	}
	return false
}

// issuePath is the REST path of issue num in repo ("owner/name").
func issuePath(repo string, num int) string {
	return "repos/" + repo + "/issues/" + strconv.Itoa(num)
}

// ---------------------------------------------------------------------------
// Tracker interface — inspection / mutation
// ---------------------------------------------------------------------------

// issueTypeResponse mirrors the `gh api graphql` repository.issue.issueType
// payload Classify reads.
type issueTypeResponse struct {
	Data issueTypeResponseData `json:"data"`
}

type issueTypeResponseData struct {
	Repository issueTypeResponseRepository `json:"repository"`
}

type issueTypeResponseRepository struct {
	Issue issueTypeResponseIssue `json:"issue"`
}

type issueTypeResponseIssue struct {
	IssueType *issueTypeNode `json:"issueType"`
}

type issueTypeNode struct {
	Name string `json:"name"`
}

// Classify resolves the issue's native GitHub issue type
// (repository.issue.issueType.name) and returns the lowercased value.
// confident is true when the native type is set; false when the issue
// has no type (a state the operator must fix in the GitHub UI before
// the orchestrator can proceed).
//
// Uses `gh api graphql` against repository.issue.issueType.name rather
// than `gh issue view --json issueType` because that JSON field is not
// exposed by any released gh CLI as of 2026-05; the GraphQL schema has
// carried `issueType` for some time and is the only portable way to
// read it from the CLI today.
func (t *Tracker) Classify(ctx context.Context, i tracker.Issue) (string, bool, error) {
	owner, repo, num, err := issueAddress(i)
	if err != nil {
		return "", false, err
	}
	out, err := t.gh.Run(ctx, "api", "graphql",
		"-f", "owner="+owner,
		"-f", "name="+repo,
		"-F", ghVarNumber+strconv.Itoa(num),
		"-f", ghVarQuery+issueTypeQuery,
	)
	if err != nil {
		return "", false, fmt.Errorf("github: gh api graphql issueType: %w", err)
	}
	var resp issueTypeResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", false, fmt.Errorf("github: parse issueType response: %w", err)
	}
	it := resp.Data.Repository.Issue.IssueType
	if it == nil || it.Name == "" {
		return "", false, nil
	}
	return strings.ToLower(it.Name), true, nil
}

const flagRepo = "--repo"

// Subtypes returns every `subtype:<value>` label declared on the
// issue, in the order GitHub returns them, with the `subtype:` prefix
// stripped. Reads via Labels. The runtime's intake gate treats count==1 as
// "unambiguous", 0 as "operator must declare", and 2+ as "operator
// must reconcile".
func (t *Tracker) Subtypes(ctx context.Context, i tracker.Issue) ([]string, error) {
	labels, err := t.Labels(ctx, i)
	if err != nil {
		return nil, err
	}
	var subs []string
	for _, l := range labels {
		if strings.HasPrefix(l, "subtype:") {
			subs = append(subs, strings.TrimPrefix(l, "subtype:"))
		}
	}
	return subs, nil
}

// Labels returns every label name on the issue, in the order GitHub returns
// them (tracker.LabelReader). Reads via `gh issue view <num> --json labels
// --repo <owner>/<repo>`.
func (t *Tracker) Labels(ctx context.Context, i tracker.Issue) ([]string, error) {
	owner, repo, num, err := issueAddress(i)
	if err != nil {
		return nil, err
	}
	out, err := t.gh.Run(ctx, "issue", "view", strconv.Itoa(num),
		"--json", "labels",
		flagRepo, owner+"/"+repo,
	)
	if err != nil {
		return nil, fmt.Errorf("github: gh issue view labels: %w", err)
	}
	var resp struct {
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("github: parse labels response: %w", err)
	}
	names := make([]string, 0, len(resp.Labels))
	for _, l := range resp.Labels {
		names = append(names, l.Name)
	}
	return names, nil
}

// ReadBody fetches and returns the issue's raw body markdown verbatim — the
// source intake.Parse needs to enforce the closed-section whitelist. A GitHub
// issue body carries no H1 title (the title is separate metadata), so the body
// is the section content directly.
func (t *Tracker) ReadBody(ctx context.Context, i tracker.Issue) (string, error) {
	owner, repo, num, err := issueAddress(i)
	if err != nil {
		return "", err
	}
	return t.fetchIssueBody(ctx, owner, repo, num)
}

// WriteBody replaces the issue body via `gh issue edit <num> --body-file
// <tmp> --repo <owner>/<repo>`. The body goes through a temp file rather than
// --body so a long body never hits the OS argv limit and no shell quoting is
// involved.
func (t *Tracker) WriteBody(ctx context.Context, i tracker.Issue, body string) error {
	owner, repo, num, err := issueAddress(i)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "gh-optivem-issue-body-*.md")
	if err != nil {
		return fmt.Errorf("github: write issue body: create temp file: %w", err)
	}
	path := f.Name()
	defer os.Remove(path)
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		return fmt.Errorf("github: write issue body: write temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("github: write issue body: close temp file: %w", err)
	}
	if _, err := t.gh.Run(ctx, "issue", "edit", strconv.Itoa(num),
		"--body-file", path,
		flagRepo, owner+"/"+repo,
	); err != nil {
		return fmt.Errorf("github: gh issue edit %s/%s#%d: %w", owner, repo, num, err)
	}
	return nil
}

// createdIssue is the part of a REST issue CreateIssue and LinkBlocker read.
type createdIssue struct {
	ID          int64           `json:"id"`
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	HTMLURL     string          `json:"html_url"`
	PullRequest json.RawMessage `json:"pull_request"`
}

func (c createdIssue) issue(repo string) tracker.Issue {
	return tracker.Issue{ID: strconv.Itoa(c.Number), Title: c.Title, URL: c.HTMLURL, Handle: encodeHandle(repo, c.Number)}
}

// CreateIssue files n in the repository of the issue near (the tracked
// repository when near is empty) with one REST POST: title, body, native
// issue type n.Kind and a `subtype:<n.Subtype>` label. With n.Key set it
// first lists the repository's open issues carrying that subtype label and
// returns the first (not a pull request) whose title or body names the key.
func (t *Tracker) CreateIssue(ctx context.Context, near string, n tracker.NewIssue) (tracker.Issue, bool, error) {
	repo, err := t.repoNear(ctx, near)
	if err != nil {
		return tracker.Issue{}, false, err
	}
	if n.Key != "" {
		path := "repos/" + repo + "/issues?state=open&per_page=100"
		if n.Subtype != "" {
			path += "&labels=subtype:" + n.Subtype
		}
		out, err := t.gh.Run(ctx, "api", path)
		if err != nil {
			return tracker.Issue{}, false, fmt.Errorf("github: list the open issues of %s: %w", repo, err)
		}
		var open []createdIssue
		if err := json.Unmarshal(out, &open); err != nil {
			return tracker.Issue{}, false, fmt.Errorf("github: parse the open issues of %s: %w", repo, err)
		}
		mentions := tracker.MentionRE(n.Key)
		for _, o := range open {
			if len(o.PullRequest) == 0 && (mentions.MatchString(o.Title) || mentions.MatchString(o.Body)) {
				return o.issue(repo), false, nil
			}
		}
	}
	args := []string{"api", "-X", "POST", "repos/" + repo + "/issues", "-f", "title=" + n.Title, "-f", "body=" + n.Body}
	if n.Kind != "" {
		args = append(args, "-f", "type="+n.Kind)
	}
	if n.Subtype != "" {
		args = append(args, "-f", "labels[]=subtype:"+n.Subtype)
	}
	out, err := t.gh.Run(ctx, args...)
	if err != nil {
		return tracker.Issue{}, false, fmt.Errorf("github: file %q in %s: %w", n.Title, repo, err)
	}
	var c createdIssue
	if err := json.Unmarshal(out, &c); err != nil {
		return tracker.Issue{}, false, fmt.Errorf("github: parse the filed issue %q: %w", n.Title, err)
	}
	return c.issue(repo), true, nil
}

// LinkBlocker adds blocker to blocked's "blocked by" issue dependencies over
// REST, unless it is already listed there.
func (t *Tracker) LinkBlocker(ctx context.Context, blocked, blocker string) error {
	repo, num, err := decodeHandle(blocked)
	if err != nil {
		return err
	}
	bRepo, bNum, err := decodeHandle(blocker)
	if err != nil {
		return err
	}
	deps := issuePath(repo, num) + "/dependencies/blocked_by"
	out, err := t.gh.Run(ctx, "api", deps)
	if err != nil {
		return fmt.Errorf("github: read what blocks %s#%d: %w", repo, num, err)
	}
	var blockers []createdIssue
	if err := json.Unmarshal(out, &blockers); err != nil {
		return fmt.Errorf("github: parse what blocks %s#%d: %w", repo, num, err)
	}
	for _, b := range blockers {
		if b.Number != bNum {
			continue
		}
		o, r, _, err := parseIssueURL(b.HTMLURL)
		if err != nil {
			return fmt.Errorf("github: read what blocks %s#%d: blocker #%d has an unreadable URL %q: %w", repo, num, b.Number, b.HTMLURL, err)
		}
		if o+"/"+r == bRepo {
			return nil
		}
	}
	out, err = t.gh.Run(ctx, "api", issuePath(bRepo, bNum))
	if err != nil {
		return fmt.Errorf("github: read %s#%d: %w", bRepo, bNum, err)
	}
	var b createdIssue
	if err := json.Unmarshal(out, &b); err != nil {
		return fmt.Errorf("github: parse %s#%d: %w", bRepo, bNum, err)
	}
	if _, err := t.gh.Run(ctx, "api", "-X", "POST", deps, "-F", fmt.Sprintf("issue_id=%d", b.ID)); err != nil {
		return fmt.Errorf("github: link %s#%d as blocking %s#%d: %w", bRepo, bNum, repo, num, err)
	}
	return nil
}

// repoNear is the repository of the issue whose handle is near, or the
// tracked repository when near is empty.
func (t *Tracker) repoNear(ctx context.Context, near string) (string, error) {
	if near == "" {
		return t.resolveRepo(ctx)
	}
	repo, _, err := decodeHandle(near)
	return repo, err
}

// fetchIssueBody runs `gh issue view <num> --json body --repo <owner>/<repo>`
// and returns the decoded body string. Argv order matches the pre-Tracker
// call sites in actions/bindings.go and gates/bindings.go so their tests'
// canned-response fakes match without churn.
func (t *Tracker) fetchIssueBody(ctx context.Context, owner, repo string, num int) (string, error) {
	out, err := t.gh.Run(ctx, "issue", "view", strconv.Itoa(num),
		"--json", "body",
		flagRepo, owner+"/"+repo,
	)
	if err != nil {
		return "", fmt.Errorf("github: gh issue view: %w", err)
	}
	var resp struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("github: parse issue body: %w", err)
	}
	return resp.Body, nil
}

// issueTypeQuery fetches the native issue type — set by the Issue Form's
// `type:` field at filing time and authoritative because it cannot drift
// from a label-based heuristic. The classify package this replaced used
// a Project v2 Type field + label tokens; native issueType is a simpler
// single source.
//
// Whitespace matches the verbatim string the pre-Tracker actions package
// shipped — argv-keyed test fakes hash on the exact `query=` payload, so
// preserving the formatting keeps existing tests passing across the
// migration.
const issueTypeQuery = `query($owner: String!, $name: String!, $number: Int!) { repository(owner: $owner, name: $name) { issue(number: $number) { issueType { name } } } }`

// ---------------------------------------------------------------------------
// Issue URL parsing
// ---------------------------------------------------------------------------

// issueAddress addresses an issue by its URL, or by its handle
// ("owner/name#N") when the caller has no URL: the autonomous and Developer
// sessions carry only the handle the tracker gave them. Neither set is an
// error naming both.
func issueAddress(i tracker.Issue) (owner, repo string, num int, err error) {
	if i.URL != "" {
		return parseIssueURL(i.URL)
	}
	if i.Handle == "" {
		return "", "", 0, fmt.Errorf("github: tracker.Issue.URL or Handle is required for body operations")
	}
	full, n, err := decodeHandle(i.Handle)
	if err != nil {
		return "", "", 0, err
	}
	owner, repo, _ = strings.Cut(full, "/")
	return owner, repo, n, nil
}

// parseIssueURL splits a canonical github issue URL into (owner, repo,
// number). Used by Classify / ReadBody to address the issue
// without carrying repo on tracker.Issue. Returns a clear error on an
// empty URL so callers see "tracker.Issue.URL is required" rather than
// a downstream gh failure.
func parseIssueURL(s string) (owner, repo string, num int, err error) {
	if s == "" {
		return "", "", 0, fmt.Errorf("github: tracker.Issue.URL is required for body operations")
	}
	m := issueURLPattern.FindStringSubmatch(s)
	if m == nil {
		return "", "", 0, fmt.Errorf("github: %q is not a github issue URL", s)
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return "", "", 0, fmt.Errorf("github: invalid issue number in %q: %w", s, err)
	}
	return m[1], m[2], n, nil
}

// ---------------------------------------------------------------------------
// Handle encoding
// ---------------------------------------------------------------------------

// encodeHandle packs the issue's repository ("owner/name") and number into
// the opaque string Issue.Handle the runtime threads around:
// "owner/name#N".
func encodeHandle(repo string, num int) string {
	return repo + "#" + strconv.Itoa(num)
}

// decodeHandle reverses encodeHandle. Returns a clear error when the
// string is malformed so callers see "tracker handle is not a github
// handle" rather than a downstream gh failure.
func decodeHandle(h string) (repo string, num int, err error) {
	if h == "" {
		return "", 0, fmt.Errorf("github: handle is required")
	}
	i := strings.LastIndex(h, "#")
	if i <= 0 {
		return "", 0, fmt.Errorf("github: handle %q is not in owner/repo#N form", h)
	}
	repo = h[:i]
	parts := strings.Split(repo, "/")
	n, convErr := strconv.Atoi(h[i+1:])
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || convErr != nil || n <= 0 {
		return "", 0, fmt.Errorf("github: handle %q is not in owner/repo#N form", h)
	}
	return repo, n, nil
}

// ---------------------------------------------------------------------------
// URL / ID parsing
// ---------------------------------------------------------------------------

// projectURLPattern matches the legacy org and user Projects v2 URL forms,
// still accepted by New (the project itself is never read).
var projectURLPattern = regexp.MustCompile(`^https://github\.com/(orgs|users)/[A-Za-z0-9][A-Za-z0-9-]*/projects/\d+/?$`)

// repoURLPattern matches a repository URL. Capture 1: owner; capture 2:
// repository name (without a trailing ".git").
var repoURLPattern = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`)

// parseTrackerURL returns the "owner/name" repository a tracker URL names,
// or "" for a legacy Projects v2 URL (issues then resolve against the
// current directory's repository).
func parseTrackerURL(url string) (string, error) {
	if projectURLPattern.MatchString(url) {
		return "", nil
	}
	m := repoURLPattern.FindStringSubmatch(url)
	if m == nil || m[1] == "orgs" || m[1] == "users" {
		return "", fmt.Errorf("github: invalid tracker URL %q (want the repository URL https://github.com/<owner>/<repo>)", url)
	}
	return m[1] + "/" + m[2], nil
}

// issueURLPattern matches a canonical issue URL. The first three
// captures (owner / repo / number) carry the parts FindIssue needs.
// Anchored on `/issues/` so PR URLs (which use `/pull/`) don't slip
// through and silently mismatch.
var issueURLPattern = regexp.MustCompile(`https://github\.com/([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+)/issues/(\d+)`)

// issueRef accepts either a stringified positive integer ("42", an issue
// of the configured repository) or a full issue URL and returns the
// issue's repository path and number.
func (t *Tracker) issueRef(ctx context.Context, s string) (repo string, num int, err error) {
	if s == "" {
		return "", 0, fmt.Errorf("github: FindIssue requires an issue ID or URL")
	}
	if n, err := strconv.Atoi(s); err == nil {
		if n <= 0 {
			return "", 0, fmt.Errorf("github: issue ID %q must be positive", s)
		}
		repo, err := t.resolveRepo(ctx)
		if err != nil {
			return "", 0, err
		}
		return repo, n, nil
	}
	if !issueURLPattern.MatchString(s) {
		return "", 0, fmt.Errorf("github: %q is neither an issue ID nor a github issue URL", s)
	}
	owner, name, n, err := parseIssueURL(s)
	if err != nil {
		return "", 0, err
	}
	return owner + "/" + name, n, nil
}

// ---------------------------------------------------------------------------
// Default runner
// ---------------------------------------------------------------------------

// DefaultRunner returns the GhRunner that shells out to the real `gh` CLI
// (with the one-shot 401 retry), for callers outside this package that need
// the same runner New falls back to.
func DefaultRunner() GhRunner { return execGh{} }

type execGh struct{}

func (execGh) Run(ctx context.Context, args ...string) ([]byte, error) {
	return ghWithRetry(args, func() {
		// 1-2.5s jittered backoff so concurrent retriers don't re-collide,
		// mirroring the one-shot 401-retry in internal/config/token_auth.go.
		time.Sleep(time.Second + time.Duration(rand.IntN(1501))*time.Millisecond)
	}, func() ([]byte, string, error) {
		return runGhOnce(ctx, args...)
	})
}

// runGhOnce shells out to `gh` once, returning stdout, the trimmed stderr
// (empty unless the process exited non-zero), and the error.
func runGhOnce(ctx context.Context, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	out, err := cmd.Output()
	if err == nil {
		return out, "", nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return nil, strings.TrimSpace(string(ee.Stderr)), err
	}
	return nil, "", err
}

// is401 reports whether a gh CLI failure looks like an HTTP 401 (the token
// read was rejected). gh writes "Requires authentication (HTTP 401)" to
// stderr for this case.
func is401(stderr string) bool {
	return strings.Contains(stderr, "HTTP 401") ||
		strings.Contains(stderr, "Requires authentication")
}

// ghCmdSummary renders the leading non-flag verbs of a gh argv (e.g.
// "api graphql", "issue view 123") and stops at the first flag. It exists so
// the persistent-401 message can name the failing command without dumping the
// `-f query=<...>` GraphQL payload — the raw-argv dump is exactly the wall of
// text that made the original MARK_IN_PROGRESS crash unreadable.
func ghCmdSummary(args []string) string {
	var verbs []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		verbs = append(verbs, a)
	}
	if len(verbs) == 0 {
		return "gh"
	}
	return strings.Join(verbs, " ")
}

// ghWithRetry runs do() and, when it fails with a transient-looking 401,
// retries it exactly once after sleep(). A 401 from gh is usually a flaky
// token read (keyring momentarily unavailable, or per-token throttling under
// concurrent matrix jobs) rather than a genuinely missing/expired token — the
// token is valid but the read missed. One retry makes that vanishingly rare.
// A 401 that survives the retry is reported with an actionable message
// instead of the raw GraphQL argv, so the operator sees how to fix it rather
// than a wall of query text. sleep is injected so tests don't actually wait.
func ghWithRetry(args []string, sleep func(), do func() ([]byte, string, error)) ([]byte, error) {
	out, stderr, err := do()
	if err == nil {
		return out, nil
	}
	if is401(stderr) {
		sleep()
		out, stderr, err = do()
		if err == nil {
			return out, nil
		}
		if is401(stderr) {
			return nil, fmt.Errorf("gh %s: GitHub auth unavailable (HTTP 401) after one retry — "+
				"the gh token read keeps failing. The token may be expired/revoked, or the OS "+
				"keyring is transiently unavailable.\n    "+
				"Fix: gh auth status   (verify), then if needed: gh auth refresh -h github.com   (or gh auth login)",
				ghCmdSummary(args))
		}
	}
	if stderr != "" {
		return nil, fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, stderr)
	}
	return nil, fmt.Errorf("gh %s: %w", strings.Join(args, " "), err)
}

// Status reads the canonical status of the issue identified by handle
// (tracker.StatusReader, optivem/gh-optivem#392): its one `status:` label, or
// Backlog / Done from the native status, as Claim reads it.
func (t *Tracker) Status(ctx context.Context, handle string) (string, error) {
	repo, num, err := decodeHandle(handle)
	if err != nil {
		return "", err
	}
	return t.issueStatus(ctx, repo, num)
}

// Closed reports whether the issue identified by handle is closed
// (tracker.ClosedReader).
func (t *Tracker) Closed(ctx context.Context, handle string) (bool, error) {
	repo, num, err := decodeHandle(handle)
	if err != nil {
		return false, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, issuePath(repo, num))
	if err != nil {
		return false, fmt.Errorf("github: read issue %s#%d: %w", repo, num, err)
	}
	var ri restIssue
	if err := json.Unmarshal(out, &ri); err != nil {
		return false, fmt.Errorf("github: parse issue %s#%d: %w", repo, num, err)
	}
	return ri.State == "closed", nil
}

// restComment is a REST issue comment.
type restComment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (c restComment) comment() tracker.Comment {
	return tracker.Comment{ID: strconv.FormatInt(c.ID, 10), Body: c.Body, Created: c.CreatedAt, Updated: c.UpdatedAt}
}

// Comments returns the issue's comments, oldest first (tracker.Commenter,
// optivem/gh-optivem#392). A failed or unparseable listing is an error, never
// an empty list.
func (t *Tracker) Comments(ctx context.Context, handle string) ([]tracker.Comment, error) {
	repo, num, err := decodeHandle(handle)
	if err != nil {
		return nil, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "--paginate",
		issuePath(repo, num)+"/comments?per_page=100", "--jq", ".[]")
	if err != nil {
		return nil, fmt.Errorf("github: list the comments of %s#%d: %w", repo, num, err)
	}
	var comments []tracker.Comment
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var c restComment
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("github: parse the comments of %s#%d: %w", repo, num, err)
		}
		comments = append(comments, c.comment())
	}
	return comments, nil
}

// AddComment posts body on the issue and returns the new comment.
func (t *Tracker) AddComment(ctx context.Context, handle, body string) (tracker.Comment, error) {
	repo, num, err := decodeHandle(handle)
	if err != nil {
		return tracker.Comment{}, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "-X", "POST", issuePath(repo, num)+"/comments", "-f", "body="+body)
	if err != nil {
		return tracker.Comment{}, fmt.Errorf("github: comment on %s#%d: %w", repo, num, err)
	}
	var c restComment
	if err := json.Unmarshal(out, &c); err != nil {
		return tracker.Comment{}, fmt.Errorf("github: parse the new comment on %s#%d: %w", repo, num, err)
	}
	return c.comment(), nil
}

// EditComment replaces the body of the issue's comment id.
func (t *Tracker) EditComment(ctx context.Context, handle, id, body string) (tracker.Comment, error) {
	repo, _, err := decodeHandle(handle)
	if err != nil {
		return tracker.Comment{}, err
	}
	out, err := t.gh.Run(ctx, "api", "-H", apiVersionHeader, "-X", "PATCH", "repos/"+repo+"/issues/comments/"+id, "-f", "body="+body)
	if err != nil {
		return tracker.Comment{}, fmt.Errorf("github: edit comment %s on %s: %w", id, repo, err)
	}
	var c restComment
	if err := json.Unmarshal(out, &c); err != nil {
		return tracker.Comment{}, fmt.Errorf("github: parse the edited comment %s on %s: %w", id, repo, err)
	}
	return c.comment(), nil
}

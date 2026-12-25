package ticketstatus

// The hand-use side of `gh optivem tickets` (optivem/gh-optivem#546): list the
// tickets of a status, read and move one ticket's status, list the epics. It
// works on GitHub's native issue status over REST only, so it also runs where
// GraphQL is blocked. It never adds or removes a `status:` label: a story's
// status is moved by the pipeline, so Move refuses a story.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// The native issue statuses of the fixed flow.
const (
	NativeBacklog    = "Backlog"
	NativeTodo       = "Todo"
	NativeInProgress = "In progress"
	NativeInReview   = "In review"
	NativeDone       = "Done"
)

// NativeStatus maps a role key or a native status name, in any case, to the
// native name: backlog, ready (= Todo), inProgress, inReview, done.
func NativeStatus(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "backlog":
		return NativeBacklog, nil
	case "ready", "todo":
		return NativeTodo, nil
	case "inprogress", "in progress", "in-progress":
		return NativeInProgress, nil
	case "inreview", "in review", "in-review":
		return NativeInReview, nil
	case "done":
		return NativeDone, nil
	}
	return "", fmt.Errorf("%q is not a status: use a role (backlog, ready, inProgress, inReview, done) or a native status (Backlog, Todo, In progress, In review, Done)", s)
}

var (
	issueURLRef   = regexp.MustCompile(`^https://github\.com/([^/\s]+/[^/\s]+)/issues/(\d+)(?:[/?#].*)?$`)
	issueShortRef = regexp.MustCompile(`^(?:([^/\s#]+/[^/\s#]+)#|#)?(\d+)$`)
)

// ParseIssueRef reads an issue given as owner/repo#N, #N, N or an issue URL;
// #N and N mean defaultRepo ("owner/name").
func ParseIssueRef(s, defaultRepo string) (Ref, error) {
	s = strings.TrimSpace(s)
	repo, num := "", ""
	if m := issueURLRef.FindStringSubmatch(s); m != nil {
		repo, num = m[1], m[2]
	} else if m := issueShortRef.FindStringSubmatch(s); m != nil {
		repo, num = m[1], m[2]
		if repo == "" {
			repo = defaultRepo
		}
	}
	n, err := strconv.Atoi(num)
	owner, name, ok := splitRepo(repo)
	if err != nil || n <= 0 || !ok {
		if num != "" && repo == "" {
			return Ref{}, fmt.Errorf("could not resolve the current repo for %q: write it as owner/repo#N", s)
		}
		return Ref{}, fmt.Errorf("%q is not an issue (owner/repo#N, #N, N or an issue URL)", s)
	}
	return Ref{Owner: owner, Repo: name, Number: n}, nil
}

// boardIssue is one issue as the REST issue and listing endpoints return it.
type boardIssue struct {
	ID            int64           `json:"id"`
	StateReason   *string         `json:"state_reason"`
	Number        int             `json:"number"`
	Title         string          `json:"title"`
	Body          string          `json:"body"`
	State         string          `json:"state"`
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
	RepositoryURL string          `json:"repository_url"`
	PullRequest   json.RawMessage `json:"pull_request"`
	Labels        []labelName     `json:"labels"`
	Status        *struct {
		Name string `json:"name"`
	} `json:"status"`
	AuthorAssociation *string `json:"author_association"`
	User              *struct {
		Login string `json:"login"`
	} `json:"user"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	SubIssues struct {
		Total     int `json:"total"`
		Completed int `json:"completed"`
	} `json:"sub_issues_summary"`
	Dependencies struct {
		BlockedBy int `json:"blocked_by"`
	} `json:"issue_dependencies_summary"`
}

func (i boardIssue) isPullRequest() bool {
	return len(i.PullRequest) > 0 && string(i.PullRequest) != "null"
}

func (i boardIssue) statusName() string {
	if i.Status == nil {
		return ""
	}
	return i.Status.Name
}

func (i boardIssue) openSubIssues() int { return i.SubIssues.Total - i.SubIssues.Completed }

func (i boardIssue) labelNames() []string {
	names := make([]string, 0, len(i.Labels))
	for _, l := range i.Labels {
		names = append(names, l.Name)
	}
	return names
}

func (i boardIssue) hasAnyLabel(names ...string) bool {
	for _, l := range i.Labels {
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, l.Name) }) {
			return true
		}
	}
	return false
}

// waitsForReporter reports whether the issue is fixed and only waits for the
// person who reported it, so it is not started work even while In review.
func (i boardIssue) waitsForReporter() bool { return i.hasAnyLabel("pending-verification") }

// priority is the issue's lowest P0..P3 label; an issue with none is P2.
func (i boardIssue) priority() string {
	best := ""
	for _, l := range i.Labels {
		p := strings.ToUpper(l.Name)
		if len(p) == 2 && p[0] == 'P' && p[1] >= '0' && p[1] <= '3' && (best == "" || p < best) {
			best = p
		}
	}
	if best == "" {
		return "P2"
	}
	return best
}

// readIssues runs one listing and parses it, one JSON object per line.
func readIssues(ctx context.Context, gh ghtracker.GhRunner, path string) ([]boardIssue, error) {
	out, err := gh.Run(ctx, "api", "-H", apiVersion, "--paginate", path, "--jq", ".[]")
	if err != nil {
		return nil, err
	}
	var issues []boardIssue
	for line := range strings.SplitSeq(string(out), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var i boardIssue
		if err := json.Unmarshal([]byte(line), &i); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		issues = append(issues, i)
	}
	return issues, nil
}

func refOf(repo string, num int) string { return repo + "#" + strconv.Itoa(num) }

// repoOfIssue is the owner/name of an issue's repository_url.
func repoOfIssue(url string) (string, bool) {
	_, repo, ok := strings.Cut(url, "/repos/")
	return repo, ok && repo != ""
}

// maxDepth bounds a walk over sub-issues or parents.
const maxDepth = 10

func subIssues(ctx context.Context, gh ghtracker.GhRunner, repo string, num int) ([]boardIssue, error) {
	subs, err := readIssues(ctx, gh, "repos/"+repo+"/issues/"+strconv.Itoa(num)+"/sub_issues?per_page=100")
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: read the sub-issues of %s: %w", refOf(repo, num), err)
	}
	return subs, nil
}

// openLeaves returns the open sub-issues of an issue, a sub-issue that is a
// parent itself replaced by its own open sub-issues. A sub-issue with an ignore
// label is left out with everything below it.
func openLeaves(ctx context.Context, gh ghtracker.GhRunner, repo string, num, depth int, seen map[string]bool, ignore []string) ([]string, error) {
	subs, err := subIssues(ctx, gh, repo, num)
	if err != nil {
		return nil, err
	}
	var leaves []string
	for _, s := range subs {
		if s.State != "open" || s.hasAnyLabel(ignore...) {
			continue
		}
		sRepo, ok := repoOfIssue(s.RepositoryURL)
		if !ok {
			return nil, fmt.Errorf("ticketstatus: a sub-issue of %s has no repository URL", refOf(repo, num))
		}
		ref := refOf(sRepo, s.Number)
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if s.openSubIssues() > 0 && depth < maxDepth {
			below, err := openLeaves(ctx, gh, sRepo, s.Number, depth+1, seen, ignore)
			if err != nil {
				return nil, err
			}
			if len(below) > 0 {
				leaves = append(leaves, below...)
				continue
			}
		}
		leaves = append(leaves, ref)
	}
	return leaves, nil
}

// Ticket is one row of `tickets list --json`.
type Ticket struct {
	Number            int      `json:"number"`
	Title             string   `json:"title"`
	Priority          string   `json:"priority"`
	Labels            []string `json:"labels"`
	Assignees         []string `json:"assignees"`
	CreatedAt         string   `json:"created_at"`
	UpdatedAt         string   `json:"updated_at"`
	Ref               string   `json:"ref"`
	Status            *string  `json:"status"`
	Workable          bool     `json:"workable"`
	OpenSubIssues     int      `json:"open_sub_issues"`
	Parent            bool     `json:"parent"`
	Epic              *string  `json:"epic"`
	InFlight          bool     `json:"in_flight"`
	Order             int      `json:"order"`
	NotBefore         *string  `json:"not_before"`
	AuthorAssociation *string  `json:"author_association"`
	Outside           bool     `json:"outside"`
}

// ListIntake is the status name of List that asks for what triage may queue:
// the Backlog issues plus the issues with no status.
const ListIntake = "intake"

// List returns the open issues of repo in the status (a NativeStatus name or
// ListIntake), without `run` tickets, by priority label then oldest, the
// in-flight epic's sub-issues first among the places epics' sub-issues take. A
// repository that cannot be read is an error, never an empty list; unreadable
// sub-issues only drop the epic order, and warn says so. An issue with an
// ignore label (any case) is left out before the in-flight epic is picked.
func List(ctx context.Context, gh ghtracker.GhRunner, repo, status string, ignore []string, warn func(string)) ([]Ticket, error) {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	intake := strings.EqualFold(status, ListIntake)
	want := NativeBacklog
	if !intake {
		var err error
		if want, err = NativeStatus(status); err != nil {
			return nil, err
		}
	}
	all, err := readIssues(ctx, gh, "repos/"+repo+"/issues?state=open&per_page=100")
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: list the open issues of %s: %w", repo, err)
	}
	all = slices.DeleteFunc(all, func(i boardIssue) bool { return i.isPullRequest() || i.hasAnyLabel(ignore...) })
	sort.SliceStable(all, func(a, b int) bool {
		if pa, pb := all[a].priority(), all[b].priority(); pa != pb {
			return pa < pb
		}
		return all[a].CreatedAt < all[b].CreatedAt
	})
	epicOf, inFlight := epicOrder(ctx, gh, repo, all, ignore, warn)

	rows := []Ticket{}
	for _, i := range all {
		if i.hasAnyLabel("run") || !(strings.EqualFold(i.statusName(), want) || (intake && i.Status == nil)) {
			continue
		}
		rows = append(rows, ticketRow(repo, i, intake))
		if epic, ok := epicOf[rows[len(rows)-1].Ref]; ok {
			rows[len(rows)-1].Epic = &epic
			rows[len(rows)-1].InFlight = epic == inFlight
		}
	}
	// The places the epics' sub-issues take are filled with the in-flight
	// epic's first; a ticket outside any epic keeps its place.
	var slots []int
	var first, rest []Ticket
	for n, r := range rows {
		if r.Epic == nil {
			continue
		}
		slots = append(slots, n)
		if r.InFlight {
			first = append(first, r)
		} else {
			rest = append(rest, r)
		}
	}
	refill := append(first, rest...)
	for k, n := range slots {
		rows[n] = refill[k]
	}
	for n := range rows {
		rows[n].Order = n + 1
	}
	return rows, nil
}

// epicOrder maps each open sub-issue of the repo's epics to its epic (the
// first in order wins) and returns the in-flight epic: the first with a
// sub-issue of this repo In progress or In review that does not wait for its
// reporter. sorted is in list order.
func epicOrder(ctx context.Context, gh ghtracker.GhRunner, repo string, sorted []boardIssue, ignore []string, warn func(string)) (map[string]string, string) {
	status := map[string]string{}
	for _, i := range sorted {
		if !i.waitsForReporter() {
			status[refOf(repo, i.Number)] = i.statusName()
		}
	}
	epicOf, inFlight := map[string]string{}, ""
	for _, e := range sorted {
		if !e.hasAnyLabel("epic") || e.openSubIssues() <= 0 {
			continue
		}
		epic := refOf(repo, e.Number)
		members, err := openLeaves(ctx, gh, repo, e.Number, 0, map[string]bool{epic: true}, ignore)
		if err != nil {
			warn(fmt.Sprintf("warning: no epic order: %v", err))
			return map[string]string{}, ""
		}
		for _, m := range members {
			if _, ok := epicOf[m]; !ok {
				epicOf[m] = epic
			}
			if s := status[m]; inFlight == "" && (strings.EqualFold(s, NativeInProgress) || strings.EqualFold(s, NativeInReview)) {
				inFlight = epic
			}
		}
	}
	return epicOf, inFlight
}

func ticketRow(repo string, i boardIssue, intake bool) Ticket {
	outside := !trustedAuthor(i)
	t := Ticket{
		Number: i.Number, Title: i.Title, Priority: i.priority(),
		Labels: i.labelNames(), Assignees: []string{},
		CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
		Ref:               refOf(repo, i.Number),
		OpenSubIssues:     i.openSubIssues(),
		Parent:            i.openSubIssues() > 0,
		AuthorAssociation: i.AuthorAssociation,
		Outside:           outside,
	}
	for _, a := range i.Assignees {
		t.Assignees = append(t.Assignees, a.Login)
	}
	if i.Status != nil {
		t.Status = &i.Status.Name
	}
	t.Workable = !outside && len(i.Assignees) == 0 && !held(i) && (intake || i.openSubIssues() == 0)
	if !outside {
		t.NotBefore = notBefore(i.Body)
	}
	return t
}

var pipelineBugMarker = regexp.MustCompile(`<!--[[:space:]]*pipeline-bug[[:space:]]+state=`)

// trustedAuthor reports whether the issue was opened by the repository's own
// people, or is a pipeline Bug the workflow filed.
func trustedAuthor(i boardIssue) bool {
	if i.User != nil && i.User.Login == "github-actions[bot]" && pipelineBugMarker.MatchString(i.Body) {
		return true
	}
	if i.AuthorAssociation == nil {
		return false
	}
	switch strings.ToUpper(*i.AuthorAssociation) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// held reports whether a label keeps the ticket from a worker.
func held(i boardIssue) bool {
	if i.hasAnyLabel("deferred", "parked", "stuck", "human", "run", "epic", "pending-verification") {
		return true
	}
	return i.hasAnyLabel("decision", "discussion") && !noLongerDecision(i.Body)
}

var (
	decisionsHeading = regexp.MustCompile(`(?i)^#{1,2}[ \t]+Decisions([^A-Za-z0-9].*)?$`)
	sectionHeading   = regexp.MustCompile(`^#{1,2}[ \t]`)
	noLonger         = regexp.MustCompile(`(?i)no longer a (decision|discussion)`)
)

// noLongerDecision reports whether the body's Decisions section says the
// ticket is no longer a decision, so its `decision` label is stale.
func noLongerDecision(body string) bool {
	in := false
	for line := range strings.SplitSeq(strings.ReplaceAll(body, "\r", ""), "\n") {
		switch {
		case decisionsHeading.MatchString(line):
			in = true
		case sectionHeading.MatchString(line):
			in = false
		case in && noLonger.MatchString(line):
			return true
		}
	}
	return false
}

var notBeforeLine = regexp.MustCompile("^[[:space:]]*(- )?([*][*])?[Nn]ot [Bb]efore:?([*][*])?:?[[:space:]]*`?" +
	"(([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)[[:space:]]+`?)?v?" +
	`(?P<v>[0-9]{4}-[0-9]{2}-[0-9]{2}([ T][0-9]{2}:[0-9]{2}(:[0-9]{2})?)?([[:space:]]*((UTC|GMT)[+-][0-9]{1,2}(:?[0-9]{2})?|UTC|Z|[+-][0-9]{2}:?[0-9]{2}|[A-Z]{2,5}))?|[0-9]+([.][0-9]+){0,2}(-[0-9A-Za-z.-]+)?)`)

// notBefore is the version or date of the body's first "Not before:" line.
func notBefore(body string) *string {
	for line := range strings.SplitSeq(strings.ReplaceAll(body, "\r", ""), "\n") {
		if m := notBeforeLine.FindStringSubmatch(line); m != nil {
			return &m[notBeforeLine.SubexpIndex("v")]
		}
	}
	return nil
}

// Epic is one row of `tickets epics --json`.
type Epic struct {
	Ref        string `json:"ref"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	Priority   string `json:"priority"`
	CreatedAt  string `json:"created_at"`
	Total      int    `json:"total"`
	Closed     int    `json:"closed"`
	Ready      int    `json:"ready"`
	InProgress int    `json:"in_progress"`
	InReview   int    `json:"in_review"`
	Blocked    int    `json:"blocked"`
	InFlight   bool   `json:"in_flight"`
	Ignored    int    `json:"ignored,omitempty"` // sub-issues left out by an ignore label
}

// Epics returns the open `epic` issues of the repos, by priority label then
// oldest across all of them; the first with a sub-issue In progress or In
// review is in flight. A sub-issue that waits for its reporter counts as
// neither. Ready counts the open sub-issues in Todo with no open
// blocker. A repository or sub-issue list that cannot be read is an error. An
// epic with an ignore label (any case) is left out, and a sub-issue with one is
// in none of the counts but Ignored.
func Epics(ctx context.Context, gh ghtracker.GhRunner, repos, ignore []string) ([]Epic, error) {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	rows := []Epic{}
	for _, repo := range repos {
		if _, _, ok := splitRepo(repo); !ok {
			return nil, fmt.Errorf("ticketstatus: repo must be owner/repo, got %q", repo)
		}
		issues, err := readIssues(ctx, gh, "repos/"+repo+"/issues?state=open&labels=epic&per_page=100")
		if err != nil {
			return nil, fmt.Errorf("ticketstatus: list the open epics of %s: %w", repo, err)
		}
		for _, i := range issues {
			if i.isPullRequest() || !i.hasAnyLabel("epic") || i.hasAnyLabel(ignore...) {
				continue
			}
			subs, err := subIssues(ctx, gh, repo, i.Number)
			if err != nil {
				return nil, err
			}
			e := Epic{
				Ref: refOf(repo, i.Number), Number: i.Number, Title: i.Title, Priority: i.priority(),
				CreatedAt: i.CreatedAt, Total: i.SubIssues.Total, Closed: i.SubIssues.Completed,
			}
			for _, s := range subs {
				if s.hasAnyLabel(ignore...) {
					e.Total--
					e.Ignored++
					if s.State != "open" {
						e.Closed--
					}
					continue
				}
				if s.State != "open" {
					continue
				}
				blocked := s.Dependencies.BlockedBy > 0
				if blocked {
					e.Blocked++
				}
				switch {
				case strings.EqualFold(s.statusName(), NativeTodo) && !blocked:
					e.Ready++
				case s.waitsForReporter():
				case strings.EqualFold(s.statusName(), NativeInProgress):
					e.InProgress++
				case strings.EqualFold(s.statusName(), NativeInReview):
					e.InReview++
				}
			}
			rows = append(rows, e)
		}
	}
	sort.SliceStable(rows, func(a, b int) bool {
		if rows[a].Priority != rows[b].Priority {
			return rows[a].Priority < rows[b].Priority
		}
		return rows[a].CreatedAt < rows[b].CreatedAt
	})
	for n := range rows {
		if rows[n].InProgress+rows[n].InReview > 0 {
			rows[n].InFlight = true
			break
		}
	}
	return rows, nil
}

func setNativeStatus(ctx context.Context, gh ghtracker.GhRunner, ref Ref, native string) error {
	if _, err := gh.Run(ctx, "api", "-H", apiVersion, "-X", "PATCH", issueAPIPath(ref), "-f", "status="+native); err != nil {
		return fmt.Errorf("ticketstatus: set the status of %s to %q: %w", ref, native, err)
	}
	return nil
}

// parentOf returns the issue's parent; found is false when it has none (REST
// answers 404). Any other failure is an error.
func parentOf(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (parent Ref, iss boardIssue, found bool, err error) {
	out, err := gh.Run(ctx, "api", "-H", apiVersion, issueAPIPath(ref)+"/parent")
	if err != nil {
		if isHTTP404(err) {
			return Ref{}, boardIssue{}, false, nil
		}
		return Ref{}, boardIssue{}, false, fmt.Errorf("ticketstatus: read the parent of %s: %w", ref, err)
	}
	if err := json.Unmarshal(out, &iss); err != nil {
		return Ref{}, boardIssue{}, false, fmt.Errorf("ticketstatus: parse the parent of %s: %w", ref, err)
	}
	repo, _ := repoOfIssue(iss.RepositoryURL)
	owner, name, ok := splitRepo(repo)
	if !ok || iss.Number <= 0 {
		return Ref{}, boardIssue{}, false, fmt.Errorf("ticketstatus: parse the parent of %s: no repository or number in the answer", ref)
	}
	return Ref{Owner: owner, Repo: name, Number: iss.Number}, iss, true, nil
}

func isStory(labels []string) bool {
	return slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(l, ghtracker.StatusLabelPrefix) })
}

// Move sets the ticket's native status (a NativeStatus name) and says each
// change through report. It adds no `status:` label and refuses a story. A
// ticket moved to In progress also moves its open parent from Backlog, Todo or
// no status, up the chain; a parent that is a story is left as it is.
func Move(ctx context.Context, gh ghtracker.GhRunner, ref Ref, native string, report func(string)) error {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	iss, err := GetIssue(ctx, gh, ref)
	if err != nil {
		return err
	}
	if iss.PullRequest {
		return fmt.Errorf("ticketstatus: %s is a pull request, not an issue", ref)
	}
	if isStory(iss.Labels) {
		return fmt.Errorf("ticketstatus: %s is a story (it has a %s label): its status is moved by the story flow, not by `tickets move`", ref, ghtracker.StatusLabelPrefix)
	}
	if err := setNativeStatus(ctx, gh, ref, native); err != nil {
		return err
	}
	report(ref.String() + " " + native)
	if native != NativeInProgress {
		return nil
	}
	seen := map[Ref]bool{ref: true}
	for child := ref; ; {
		parent, p, found, err := parentOf(ctx, gh, child)
		if err == nil && (!found || p.State != "open" || seen[parent]) {
			return nil
		}
		if err == nil {
			seen[parent] = true
			switch s := p.statusName(); {
			case s != "" && !strings.EqualFold(s, NativeBacklog) && !strings.EqualFold(s, NativeTodo):
				return nil
			case isStory(p.labelNames()):
				report(fmt.Sprintf("parent %s is a story: left as it is", parent))
				return nil
			}
			err = setNativeStatus(ctx, gh, parent, native)
		}
		if err != nil {
			return fmt.Errorf("moved %s, but not every parent above it (run the move again to retry): %w", ref, err)
		}
		report(fmt.Sprintf("parent %s %s", parent, native))
		child = parent
	}
}

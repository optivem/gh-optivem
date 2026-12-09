package ticketstatus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	ghtracker "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// Role is a status the acceptance pipeline moves a ticket to.
type Role string

// The roles this package writes.
const (
	RoleReady        Role = "ready"
	RoleInAcceptance Role = "inAcceptance"
	RoleInQa         Role = "inQa"
	RoleDone         Role = "done"
)

// Name returns the configured status name for the role, or an error when the
// role is unset (inQa) or unknown.
func (s Statuses) Name(r Role) (string, error) {
	var n string
	switch r {
	case RoleReady:
		n = s.Ready
	case RoleInAcceptance:
		n = s.InAcceptance
	case RoleInQa:
		n = s.InQa
	case RoleDone:
		n = s.Done
	default:
		return "", fmt.Errorf("ticketstatus: unknown role %q", r)
	}
	if n == "" {
		return "", fmt.Errorf("ticketstatus: no status name configured for role %q", r)
	}
	return n, nil
}

// labelPrefix and labelSlug follow the plugin's `status: <role>` label scheme.
const labelPrefix = "status: "

var labelSlug = map[Role]string{
	RoleReady:        "ready",
	RoleInAcceptance: "in-acceptance",
	RoleInQa:         "in-qa",
	RoleDone:         "done",
}

// ErrIssueNotFound is returned (wrapped) when GitHub says the referenced issue
// does not exist, e.g. a stray `#123456` in a commit message. Callers decide
// per ref whether to skip it; auth and 5xx failures are never this error.
var ErrIssueNotFound = errors.New("ticketstatus: issue not found")

func isHTTP404(err error) bool { return strings.Contains(err.Error(), "HTTP 404") }

// notFoundOr maps a 404 (REST) or "Could not resolve to an Issue" (GraphQL)
// failure to ErrIssueNotFound; any other error is wrapped with format, which
// must contain one %w.
func notFoundOr(err error, ref Ref, format string) error {
	if isHTTP404(err) || strings.Contains(err.Error(), "Could not resolve to an Issue") {
		return fmt.Errorf("%w: %s", ErrIssueNotFound, ref)
	}
	return fmt.Errorf(format, err)
}

// IsPullRequest reports whether the number refers to a pull request rather
// than an issue (REST /issues/N serves both). A missing issue is
// ErrIssueNotFound; any other failure is returned as is.
func IsPullRequest(ctx context.Context, gh ghtracker.GhRunner, ref Ref) (bool, error) {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	out, err := gh.Run(ctx, "api", issueAPIPath(ref))
	if err != nil {
		return false, notFoundOr(err, ref, fmt.Sprintf("ticketstatus: read %s: %%w", ref))
	}
	var resp struct {
		PullRequest json.RawMessage `json:"pull_request"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return false, fmt.Errorf("ticketstatus: parse %s: %w", ref, err)
	}
	return len(resp.PullRequest) > 0 && string(resp.PullRequest) != "null", nil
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

// Writer writes a ticket's status.
type Writer interface {
	Set(ctx context.Context, ref Ref, role Role) error
}

// Board is a repo's open linked GitHub project.
type Board struct {
	ID  string
	URL string
}

// Router picks, per ticket repo, the board writer or the label writer the way
// the plugin does: statusSource "labels" always labels, "board" always the
// board (an error when the repo has none), "auto" the board when the repo has
// an open linked project and labels otherwise. Lookup failures (auth, 5xx,
// malformed answers) are returned, never read as "no board".
type Router struct {
	gh       ghtracker.GhRunner
	statuses Statuses
	cache    map[string]Writer
}

// NewRouter builds a Router; gh == nil uses the real gh CLI.
func NewRouter(gh ghtracker.GhRunner, statuses Statuses) *Router {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	return &Router{gh: gh, statuses: statuses, cache: map[string]Writer{}}
}

// Set moves the ticket to the role's status.
func (r *Router) Set(ctx context.Context, ref Ref, role Role) error {
	w, err := r.writerFor(ctx, ref)
	if err != nil {
		return err
	}
	return w.Set(ctx, ref, role)
}

func (r *Router) writerFor(ctx context.Context, ref Ref) (Writer, error) {
	key := ref.Owner + "/" + ref.Repo
	if w, ok := r.cache[key]; ok {
		return w, nil
	}
	var w Writer
	switch r.statuses.StatusSource {
	case SourceLabels:
		w = &LabelWriter{gh: r.gh, statuses: r.statuses}
	case SourceBoard, SourceAuto, "":
		board, err := FindBoard(ctx, r.gh, ref.Owner, ref.Repo)
		if err != nil {
			return nil, err
		}
		switch {
		case board != nil:
			w = &BoardWriter{gh: r.gh, statuses: r.statuses, board: *board}
		case r.statuses.StatusSource == SourceBoard:
			return nil, fmt.Errorf("ticketstatus: statusSource is \"board\" but %s has no open linked project", key)
		default:
			w = &LabelWriter{gh: r.gh, statuses: r.statuses}
		}
	default:
		return nil, fmt.Errorf("ticketstatus: unknown statusSource %q", r.statuses.StatusSource)
	}
	r.cache[key] = w
	return w, nil
}

// gqlErrors is the "errors" array of a GraphQL answer.
type gqlErrors struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func (e gqlErrors) err(what string) error {
	if len(e.Errors) == 0 {
		return nil
	}
	msgs := make([]string, len(e.Errors))
	for i, x := range e.Errors {
		msgs[i] = x.Message
	}
	return fmt.Errorf("ticketstatus: %s: %s", what, strings.Join(msgs, "; "))
}

const boardQuery = `query($owner:String!,$repo:String!){repository(owner:$owner,name:$repo){projectsV2(first:20){nodes{id url closed}}}}`

// FindBoard returns the repo's first open linked project, or nil when the
// repo demonstrably has none. Any failure to find out is an error.
func FindBoard(ctx context.Context, gh ghtracker.GhRunner, owner, repo string) (*Board, error) {
	out, err := gh.Run(ctx, "api", "graphql", "-f", "owner="+owner, "-f", "repo="+repo, "-f", queryParam+boardQuery)
	if err != nil {
		return nil, fmt.Errorf("ticketstatus: look up board of %s/%s: %w", owner, repo, err)
	}
	var resp struct {
		gqlErrors
		Data struct {
			Repository *struct {
				ProjectsV2 struct {
					Nodes []struct {
						ID     string `json:"id"`
						URL    string `json:"url"`
						Closed bool   `json:"closed"`
					} `json:"nodes"`
				} `json:"projectsV2"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("ticketstatus: parse board lookup of %s/%s: %w", owner, repo, err)
	}
	if err := resp.err("board lookup of " + owner + "/" + repo); err != nil {
		return nil, err
	}
	if resp.Data.Repository == nil {
		return nil, fmt.Errorf("ticketstatus: repository %s/%s not found (or not visible to this token)", owner, repo)
	}
	for _, n := range resp.Data.Repository.ProjectsV2.Nodes {
		if n.Closed {
			continue
		}
		if n.ID == "" || n.URL == "" {
			return nil, fmt.Errorf("ticketstatus: board lookup of %s/%s returned a project without id or url", owner, repo)
		}
		return &Board{ID: n.ID, URL: n.URL}, nil
	}
	return nil, nil
}

// BoardWriter sets the Status column of the ticket's item on the repo board,
// adding the issue to the board when it is missing.
type BoardWriter struct {
	gh       ghtracker.GhRunner
	statuses Statuses
	board    Board
}

// NewBoardWriter builds a BoardWriter for a board found with FindBoard.
func NewBoardWriter(gh ghtracker.GhRunner, statuses Statuses, board Board) *BoardWriter {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	return &BoardWriter{gh: gh, statuses: statuses, board: board}
}

const issueItemsQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){issue(number:$number){id projectItems(first:50){nodes{id project{id}}}}}}`

const addItemMutation = `mutation($project:ID!,$content:ID!){addProjectV2ItemById(input:{projectId:$project,contentId:$content}){item{id}}}`

// Set implements Writer.
func (w *BoardWriter) Set(ctx context.Context, ref Ref, role Role) error {
	name, err := w.statuses.Name(role)
	if err != nil {
		return err
	}
	out, err := w.gh.Run(ctx, "api", "graphql", "-f", "owner="+ref.Owner, "-f", "repo="+ref.Repo,
		"-F", "number="+strconv.Itoa(ref.Number), "-f", queryParam+issueItemsQuery)
	if err != nil {
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: look up board item of %s: %%w", ref))
	}
	var resp struct {
		gqlErrors
		Data struct {
			Repository *struct {
				Issue *struct {
					ID           string `json:"id"`
					ProjectItems struct {
						Nodes []struct {
							ID      string `json:"id"`
							Project struct {
								ID string `json:"id"`
							} `json:"project"`
						} `json:"nodes"`
					} `json:"projectItems"`
				} `json:"issue"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return fmt.Errorf("ticketstatus: parse board item lookup of %s: %w", ref, err)
	}
	if err := resp.err("board item lookup of " + ref.String()); err != nil {
		return err
	}
	if resp.Data.Repository == nil || resp.Data.Repository.Issue == nil {
		return fmt.Errorf("%w: %s", ErrIssueNotFound, ref)
	}
	issue := resp.Data.Repository.Issue
	itemID := ""
	for _, n := range issue.ProjectItems.Nodes {
		if n.Project.ID == w.board.ID {
			itemID = n.ID
			break
		}
	}
	if itemID == "" {
		itemID, err = w.addToBoard(ctx, ref, issue.ID)
		if err != nil {
			return err
		}
	}
	tr, err := ghtracker.New(w.board.URL, w.gh)
	if err != nil {
		return fmt.Errorf("ticketstatus: board %s: %w", w.board.URL, err)
	}
	if err := tr.SetStatus(ctx, w.board.ID+":"+itemID, name); err != nil {
		return fmt.Errorf("ticketstatus: set %s to %q on %s: %w", ref, name, w.board.URL, err)
	}
	return nil
}

func (w *BoardWriter) addToBoard(ctx context.Context, ref Ref, contentID string) (string, error) {
	if contentID == "" {
		return "", fmt.Errorf("ticketstatus: issue %s has no node id", ref)
	}
	out, err := w.gh.Run(ctx, "api", "graphql", "-f", "project="+w.board.ID, "-f", "content="+contentID, "-f", queryParam+addItemMutation)
	if err != nil {
		return "", fmt.Errorf("ticketstatus: add %s to board %s: %w", ref, w.board.URL, err)
	}
	var resp struct {
		gqlErrors
		Data struct {
			Add struct {
				Item struct {
					ID string `json:"id"`
				} `json:"item"`
			} `json:"addProjectV2ItemById"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("ticketstatus: parse add-to-board answer for %s: %w", ref, err)
	}
	if err := resp.err("add " + ref.String() + " to board"); err != nil {
		return "", err
	}
	if resp.Data.Add.Item.ID == "" {
		return "", fmt.Errorf("ticketstatus: add %s to board %s returned no item id", ref, w.board.URL)
	}
	return resp.Data.Add.Item.ID, nil
}

// LabelWriter keeps one `status: <role>` label on the ticket, over REST.
type LabelWriter struct {
	gh       ghtracker.GhRunner
	statuses Statuses
}

// NewLabelWriter builds a LabelWriter; gh == nil uses the real gh CLI.
func NewLabelWriter(gh ghtracker.GhRunner, statuses Statuses) *LabelWriter {
	if gh == nil {
		gh = ghtracker.DefaultRunner()
	}
	return &LabelWriter{gh: gh, statuses: statuses}
}

const labelColor = "ededed"

// Set implements Writer: it creates the role's label when the repo lacks it,
// adds it to the issue, then removes the issue's other `status:` labels, so a
// failure midway never leaves the ticket with no status.
func (w *LabelWriter) Set(ctx context.Context, ref Ref, role Role) error {
	if _, err := w.statuses.Name(role); err != nil {
		return err
	}
	slug, ok := labelSlug[role]
	if !ok {
		return fmt.Errorf("ticketstatus: no label for role %q", role)
	}
	label := labelPrefix + slug
	repoPath := repoAPIPath(ref)

	if err := w.ensureLabel(ctx, repoPath, label); err != nil {
		return err
	}
	out, err := w.gh.Run(ctx, "api", issueAPIPath(ref)+"/labels?per_page=100")
	if err != nil {
		return notFoundOr(err, ref, fmt.Sprintf("ticketstatus: list labels of %s: %%w", ref))
	}
	var current []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &current); err != nil {
		return fmt.Errorf("ticketstatus: parse labels of %s: %w", ref, err)
	}
	has := false
	var stale []string
	for _, l := range current {
		switch {
		case l.Name == label:
			has = true
		case strings.HasPrefix(l.Name, labelPrefix):
			stale = append(stale, l.Name)
		}
	}
	issuePath := issueAPIPath(ref) + "/labels"
	if !has {
		if _, err := w.gh.Run(ctx, "api", "-X", "POST", issuePath, "-f", "labels[]="+label); err != nil {
			return fmt.Errorf("ticketstatus: add label %q to %s: %w", label, ref, err)
		}
	}
	for _, s := range stale {
		// 404: the label is already gone (removed concurrently), which is the state we want.
		if _, err := w.gh.Run(ctx, "api", "-X", "DELETE", issuePath+"/"+url.PathEscape(s)); err != nil && !isHTTP404(err) {
			return fmt.Errorf("ticketstatus: remove label %q from %s: %w", s, ref, err)
		}
	}
	return nil
}

// ensureLabel creates the repo label when GitHub answers 404 for it; any other
// failure is returned.
func (w *LabelWriter) ensureLabel(ctx context.Context, repoPath, label string) error {
	_, err := w.gh.Run(ctx, "api", repoPath+"/labels/"+url.PathEscape(label))
	if err == nil {
		return nil
	}
	if !isHTTP404(err) {
		return fmt.Errorf("ticketstatus: look up label %q in %s: %w", label, repoPath, err)
	}
	if _, err := w.gh.Run(ctx, "api", "-X", "POST", repoPath+"/labels", "-f", "name="+label, "-f", "color="+labelColor); err != nil {
		return fmt.Errorf("ticketstatus: create label %q in %s: %w", label, repoPath, err)
	}
	return nil
}

// queryParam is the gh api field name that carries a GraphQL document.
const queryParam = "query="

// repoAPIPath is the REST path of the ref's repository.
func repoAPIPath(ref Ref) string { return "repos/" + ref.Owner + "/" + ref.Repo }

// issueAPIPath is the REST path of the ref's issue.
func issueAPIPath(ref Ref) string { return repoAPIPath(ref) + "/issues/" + strconv.Itoa(ref.Number) }

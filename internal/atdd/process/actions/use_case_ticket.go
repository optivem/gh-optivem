package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// A ticket per characterize use case (optivem/gh-optivem#312): each call
// works on one use case under a GitHub issue titled with the use case id
// (UseCaseTicketTitle), so the use case carries a status and the `human`
// label like any story. open-use-case-ticket creates it, or reuses the open
// one with that exact title (found by listing the open issues labelled
// UseCaseTicketLabel: no search index, so a ticket created seconds ago is
// found), and stamps it into State; the spec PR and the tests PR link it.
//
// The run keeps its ticket-id "characterize" (the review branches, the resume
// trailers and the commit messages stay keyed on it); the use case ticket is
// the issue the PR step labels `human` when a use case's PR is closed
// unmerged (prstep.Request.Issue; the driver's review probe reads
// CtxKeyUseCaseIssue).
//
// Status (the canonical tracker statuses, tracker.Status*):
//
//   - Tests In Progress while an agent works on the use case (its spec or
//     its tests);
//   - Tests In Review while its spec PR or its tests PR waits for a person
//     (open-review-pr opened it, or the call found it open);
//   - Done once its tests PR is merged: pick-next-use-case moves the open
//     ticket of every covered use case (tests on the base branch, or tests PR
//     merged) to Done and closes it as completed, so the next call no longer
//     lists it.

// UseCaseTicketLabel marks the use case tickets of characterize.
const UseCaseTicketLabel = "characterize"

// State keys of the current use case's ticket.
const (
	// CtxKeyUseCaseIssue is the ticket's issue number.
	CtxKeyUseCaseIssue = "use-case-issue"
	// CtxKeyUseCaseIssueURL is the ticket's URL, for the PR bodies.
	CtxKeyUseCaseIssueURL = "use-case-issue-url"
	// CtxKeyUseCaseIssueHandle is the ticket's tracker handle
	// ("owner/repo#N"), for tracker.Tracker.SetStatus.
	CtxKeyUseCaseIssueHandle = "use-case-issue-handle"
)

// UseCaseTicketTitle is the title of a use case's ticket, stable across calls
// so a later call finds it.
func UseCaseTicketTitle(useCaseID string) string {
	return "Characterize " + useCaseID
}

// UseCaseTicket is one open use case ticket.
type UseCaseTicket struct {
	Number int
	Title  string
	URL    string
	Labels []string
}

// HasLabel reports whether the ticket carries label (case-insensitive).
func (t UseCaseTicket) HasLabel(label string) bool {
	for _, l := range t.Labels {
		if strings.EqualFold(l, label) {
			return true
		}
	}
	return false
}

// UseCaseTickets is the GitHub side of the use case tickets.
type UseCaseTickets interface {
	// OpenUseCaseTickets lists the open issues labelled UseCaseTicketLabel.
	OpenUseCaseTickets() ([]UseCaseTicket, error)
	// CreateUseCaseTicket opens an issue labelled UseCaseTicketLabel.
	CreateUseCaseTicket(title, body string) (UseCaseTicket, error)
	// CloseUseCaseTicket closes a Done ticket as completed.
	CloseUseCaseTicket(t UseCaseTicket) error
}

func (a actions) useCaseTickets() UseCaseTickets {
	if a.deps.UseCaseTickets != nil {
		return a.deps.UseCaseTickets
	}
	return ghUseCaseTickets{gh: a.deps.Gh}
}

// findUseCaseTicket returns the open ticket of a use case.
func findUseCaseTicket(tickets []UseCaseTicket, useCaseID string) (UseCaseTicket, bool) {
	title := UseCaseTicketTitle(useCaseID)
	for _, t := range tickets {
		if t.Title == title {
			return t, true
		}
	}
	return UseCaseTicket{}, false
}

func useCaseTicketBody(useCaseID string) string {
	return fmt.Sprintf("The characterization of use case **%s** (`gh optivem characterize`): its spec PR and its tests PR link here.\n\n"+
		"The status follows the run: Tests In Progress while an agent works on the use case, Tests In Review while its spec PR or tests PR waits for a review, Done (and closed) once its tests PR is merged. "+
		"The label `%s` means a person must decide something: a PR of the use case was closed unmerged, or a gate failed its one retry (the comment says what to decide); the run skips the use case until the label is removed.\n",
		useCaseID, statemachine.HumanLabel)
}

func (a actions) openUseCaseTicket(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("open-use-case-ticket: %w", err)}
	}
	id := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID))
	if id == "" {
		return fail(fmt.Errorf("%s is not in State; a use case must have been picked first", CtxKeyUseCaseID))
	}
	host := a.useCaseTickets()
	open, err := host.OpenUseCaseTickets()
	if err != nil {
		return fail(err)
	}
	t, found := findUseCaseTicket(open, id)
	if !found {
		if t, err = host.CreateUseCaseTicket(UseCaseTicketTitle(id), useCaseTicketBody(id)); err != nil {
			return fail(err)
		}
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: opened its ticket %s.\n", id, t.URL)
	} else {
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: its ticket is %s.\n", id, t.URL)
	}
	handle, err := ticketHandle(t.URL)
	if err != nil {
		return fail(err)
	}
	ctx.Set(CtxKeyUseCaseIssue, strconv.Itoa(t.Number))
	ctx.Set(CtxKeyUseCaseIssueURL, t.URL)
	ctx.Set(CtxKeyUseCaseIssueHandle, handle)
	// A gate that fails its retry hands this ticket to a person
	// (optivem/gh-optivem#289).
	ctx.Set(CtxKeyHumanTicket, t.URL)

	status := tracker.StatusTestsInProgress
	ticket := ctx.GetString("ticket-id")
	for _, prefix := range []string{CharacterizeSpecUnitPrefix, CharacterizeTestsUnitPrefix} {
		r, err := a.pickReview().UnitReview(ticket, UseCaseUnit(prefix, id, ctx.GetString(CtxKeyUseCaseRedo)))
		if err != nil {
			return fail(fmt.Errorf("use case %s: %w", id, err))
		}
		if r.Status == statemachine.ReviewOpen {
			status = tracker.StatusTestsInReview
		}
	}
	if err := a.setUseCaseStatus(ctx, status); err != nil {
		return fail(err)
	}
	return statemachine.Outcome{}
}

// setUseCaseStatus moves the current use case's ticket to status; a no-op
// with no ticket in State (the use case diagram's PR has none).
func (a actions) setUseCaseStatus(ctx *statemachine.Context, status string) error {
	handle := ctx.GetString(CtxKeyUseCaseIssueHandle)
	if handle == "" {
		return nil
	}
	return a.setTicketStatus(handle, ctx.GetString(CtxKeyUseCaseIssueURL), status)
}

func (a actions) setTicketStatus(handle, url, status string) error {
	if a.deps.Tracker == nil {
		return fmt.Errorf("no tracker to set ticket %s to %q", url, status)
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, status); err != nil {
		return fmt.Errorf("set ticket %s to %q: %w", url, status, err)
	}
	fmt.Fprintf(a.deps.Out.Phase, "Ticket %s: %s.\n", url, status)
	return nil
}

// markUseCaseDone moves a covered use case's open ticket to Done and closes
// it as completed; a use case without an open ticket is left alone. It
// returns the open tickets without the closed one.
func (a actions) markUseCaseDone(open []UseCaseTicket, useCaseID string) ([]UseCaseTicket, error) {
	t, found := findUseCaseTicket(open, useCaseID)
	if !found {
		return open, nil
	}
	handle, err := ticketHandle(t.URL)
	if err != nil {
		return open, err
	}
	if err := a.setTicketStatus(handle, t.URL, tracker.StatusDone); err != nil {
		return open, err
	}
	if err := a.useCaseTickets().CloseUseCaseTicket(t); err != nil {
		return open, fmt.Errorf("close ticket %s: %w", t.URL, err)
	}
	rest := make([]UseCaseTicket, 0, len(open))
	for _, o := range open {
		if o.Number != t.Number {
			rest = append(rest, o)
		}
	}
	return rest, nil
}

var issueURLPattern = regexp.MustCompile(`^https?://[^/]+/([^/]+)/([^/]+)/issues/(\d+)/?$`)

// ticketHandle is the github tracker handle ("owner/repo#N") of an issue URL.
func ticketHandle(url string) (string, error) {
	m := issueURLPattern.FindStringSubmatch(strings.TrimSpace(url))
	if m == nil {
		return "", fmt.Errorf("ticket URL %q is not a GitHub issue URL", url)
	}
	return m[1] + "/" + m[2] + "#" + m[3], nil
}

// ghUseCaseTickets is the real UseCaseTickets: the gh CLI against the current
// repository (the repository characterize runs in).
type ghUseCaseTickets struct {
	gh GhRunner
}

func (g ghUseCaseTickets) run(args ...string) ([]byte, error) {
	return g.gh.Run(context.Background(), args...)
}

func (g ghUseCaseTickets) OpenUseCaseTickets() ([]UseCaseTicket, error) {
	out, err := g.run("issue", "list", "--state", "open", "--label", UseCaseTicketLabel, "--limit", "1000", "--json", "number,title,url,labels")
	if err != nil {
		return nil, fmt.Errorf("list the open %q tickets: %w", UseCaseTicketLabel, err)
	}
	var issues []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		URL    string `json:"url"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal(out, &issues); err != nil {
		return nil, fmt.Errorf("parse gh issue list: %w", err)
	}
	tickets := make([]UseCaseTicket, 0, len(issues))
	for _, i := range issues {
		t := UseCaseTicket{Number: i.Number, Title: i.Title, URL: i.URL}
		for _, l := range i.Labels {
			t.Labels = append(t.Labels, l.Name)
		}
		tickets = append(tickets, t)
	}
	return tickets, nil
}

func (g ghUseCaseTickets) CreateUseCaseTicket(title, body string) (UseCaseTicket, error) {
	if err := ensureGhLabel(g.gh, UseCaseTicketLabel, "1D76DB", "A use case of gh optivem characterize"); err != nil {
		return UseCaseTicket{}, err
	}
	out, err := g.run("issue", "create", "--title", title, "--body", body, "--label", UseCaseTicketLabel)
	if err != nil {
		return UseCaseTicket{}, fmt.Errorf("open ticket %q: %w", title, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	url := strings.TrimSpace(lines[len(lines)-1])
	m := issueURLPattern.FindStringSubmatch(url)
	if m == nil {
		return UseCaseTicket{}, fmt.Errorf("open ticket %q: gh issue create printed no issue URL (%q)", title, url)
	}
	n, _ := strconv.Atoi(m[3])
	return UseCaseTicket{Number: n, Title: title, URL: url, Labels: []string{UseCaseTicketLabel}}, nil
}

func (g ghUseCaseTickets) CloseUseCaseTicket(t UseCaseTicket) error {
	_, err := g.run("issue", "close", t.URL, "--reason", "completed")
	return err
}

// ensureGhLabel creates the repository label name when it is missing (`gh
// issue create --label` needs it), failing loudly when it cannot.
func ensureGhLabel(gh GhRunner, name, color, description string) error {
	out, err := gh.Run(context.Background(), "label", "list", "--search", name, "--limit", "100", "--json", "name")
	if err != nil {
		return fmt.Errorf("look up label %q: %w", name, err)
	}
	var labels []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &labels); err != nil {
		return fmt.Errorf("parse gh label list: %w", err)
	}
	for _, l := range labels {
		if strings.EqualFold(l.Name, name) {
			return nil
		}
	}
	if _, err := gh.Run(context.Background(), "label", "create", name, "--color", color, "--description", description); err != nil {
		return fmt.Errorf("create label %q: %w", name, err)
	}
	return nil
}

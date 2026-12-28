package kickoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The progress ticket shows on GitHub how far the kickoff is. It only shows:
// the files in the repo stay the source, so no edit of the ticket changes what
// kickoff does, and no failure to update it stops kickoff.

const (
	progressTicketTitle = "Kickoff: from the description to the use case diagram"
	// progressTicketMarker finds the ticket of a run that ended before it could
	// note the number.
	progressTicketMarker = "<!-- gh-optivem: kickoff-progress -->"
	// progressTicketTimeout keeps an unreachable GitHub from holding up kickoff.
	progressTicketTimeout = time.Minute
)

// Ticket is the progress ticket as it is in the tracker.
type Ticket struct {
	Ref  string // owner/repo#number
	URL  string
	Body string
	Open bool
	api  string // the address of its updates
}

// TicketTracker holds the progress ticket.
type TicketTracker interface {
	// Where names the place new tickets are created in.
	Where() string
	// Get reads a ticket; nil when the tracker says it does not exist.
	Get(ctx context.Context, ref string) (*Ticket, error)
	// Find returns the ticket that starts with the marker, nil when none does.
	Find(ctx context.Context, marker string) (*Ticket, error)
	Create(ctx context.Context, title, body string) (*Ticket, error)
	// Update replaces the body, and closes or reopens the ticket.
	Update(ctx context.Context, t *Ticket, body string, open bool) error
}

// ProgressTicket keeps the progress ticket up to date during one command.
type ProgressTicket struct {
	// Tracker is nil in a project without a GitHub tracker.
	Tracker TicketTracker

	saidNone bool
	shown    string // the body of the last update that worked
}

// NewProgressTicket is the progress ticket of a project whose stories go to pub.
func NewProgressTicket(pub Publisher) *ProgressTicket {
	if gh, ok := pub.(GitHubPublisher); ok {
		return &ProgressTicket{Tracker: GitHubTickets{GH: gh.GH, Repo: gh.Repo}}
	}
	return &ProgressTicket{}
}

// showProgress brings the ticket up to date: the flow is at ph, whose output
// waits for approval or is being made; "" is after the last phase. A failure is
// said and nothing else: the next step tries again.
func (o Options) showProgress(ctx context.Context, prog *Progress, ph Phase, waiting bool) {
	p := o.Ticket
	if p == nil {
		return
	}
	st, err := Detect(o.Layout, prog)
	if err != nil {
		fmt.Fprintf(o.Stdout, "The progress ticket was not updated: %v\n", err)
		return
	}
	if (st.Next == "" || ph == "") && prog.Ticket == "" { // finished before there were progress tickets
		return
	}
	if p.Tracker == nil {
		if !p.saidNone && ph != "" {
			p.saidNone = true
			fmt.Fprintln(o.Stdout, "No ticket shows the progress of this kickoff, because the project has no GitHub tracker.")
		}
		return
	}
	body := progressTicketBody(st, ph, waiting)
	if body == p.shown {
		return
	}
	limited, cancel := context.WithTimeout(ctx, progressTicketTimeout)
	defer cancel()
	if err := p.update(limited, o, prog, body, ph != ""); err != nil {
		name := prog.Ticket
		if name == "" {
			name = "in " + p.Tracker.Where()
		}
		fmt.Fprintf(o.Stdout, "The progress ticket %s was not updated: %v\nKickoff goes on, and your approvals are kept. The next step or run updates the ticket again.\n", name, err)
		return
	}
	p.shown = body
}

func (p *ProgressTicket) update(ctx context.Context, o Options, prog *Progress, body string, open bool) error {
	t, err := p.current(ctx, o, prog, body, open)
	if err != nil || t == nil {
		return err
	}
	if t.Open == open && sameText(t.Body, body) {
		return nil
	}
	if err := p.Tracker.Update(ctx, t, body, open); err != nil {
		return err
	}
	switch {
	case t.Open && !open:
		fmt.Fprintf(o.Stdout, "Closed the progress ticket %s.\n", t.Ref)
	case !t.Open && open:
		fmt.Fprintf(o.Stdout, "Reopened the progress ticket %s.\n", t.Ref)
	}
	return nil
}

// current returns the noted ticket. Without a note, or when the noted one was
// deleted, it looks for the ticket by its marker, and only then creates one. A
// deleted one that only had to be closed is left deleted: nil.
func (p *ProgressTicket) current(ctx context.Context, o Options, prog *Progress, body string, open bool) (*Ticket, error) {
	old := prog.Ticket
	if old != "" {
		if t, err := p.Tracker.Get(ctx, old); err != nil || t != nil {
			return t, err
		}
		if !open {
			return nil, nil
		}
	}
	t, err := p.Tracker.Find(ctx, progressTicketMarker)
	if err != nil {
		return nil, fmt.Errorf("look for it before creating one: %w", err)
	}
	made := "Found"
	if t == nil {
		made = "Created"
		if t, err = p.Tracker.Create(ctx, progressTicketTitle, body); err != nil {
			return nil, fmt.Errorf("create it: %w", err)
		}
	}
	prog.Ticket = t.Ref
	if old != "" {
		fmt.Fprintf(o.Stdout, "The progress ticket %s was deleted. ", old)
	}
	fmt.Fprintf(o.Stdout, "%s the progress ticket %s: %s\n", made, t.Ref, t.URL)
	if err := prog.Save(o.Layout); err != nil {
		return nil, fmt.Errorf("note its number: %w", err)
	}
	fmt.Fprintf(o.Stdout, "Its number is noted in %s, which goes with the next commit of kickoff's files.\n", ProgressFile)
	return t, nil
}

func sameText(a, b string) bool {
	plain := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	return plain(a) == plain(b)
}

// progressTicketBody renders the steps with the flow at ph. A later step
// can be done already: an edited description does not undo its approval.
func progressTicketBody(st State, ph Phase, waiting bool) string {
	names := map[Phase]string{PhaseDescription: "Description", PhaseContext: "System context", PhaseDiagram: "Use case diagram", PhasePrototype: "Full prototype"}
	at := slices.Index(Phases, ph)
	if ph == "" {
		at = len(Phases)
	}
	var b strings.Builder
	b.WriteString(progressTicketMarker + "\nHow far `gh optivem kickoff` is in this project.\n\n")
	for i, step := range Phases {
		if st.Status(step).LeftOut {
			status := "optional"
			if st.Status(step).Done || ph == "" {
				status = "optional, left out"
			}
			fmt.Fprintf(&b, "- %s: %s\n", names[step], status)
			continue
		}
		mark, status := " ", "not started"
		switch {
		case i < at:
			mark, status = "x", "done"
		case i == at && waiting:
			status = "waiting for approval"
		case i == at:
			status = "in progress"
		case st.Status(step).Done:
			mark, status = "x", "done"
		}
		fmt.Fprintf(&b, "- [%s] %s: %s\n", mark, names[step], status)
	}
	next := "Run `gh optivem kickoff` in the project to go on."
	if ph == "" {
		next = "Kickoff is done. Go on with `gh optivem use-case UC-NNN`, one use case at a time."
	}
	fmt.Fprintf(&b, "\n%s\n\nThis ticket only shows the progress: kickoff keeps it in the repo and writes over changes made here.\n", next)
	return b.String()
}

// GitHubTickets is the TicketTracker over the issues of a repo. The issue gets
// no label, type or status, so nothing takes it for a story or for work to do.
type GitHubTickets struct {
	GH   GHRunner
	Repo string // owner/name
}

type progressIssue struct {
	Number  int    `json:"number"`
	URL     string `json:"url"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
	State   string `json:"state"`
}

func (i progressIssue) ticket(ref string) *Ticket {
	return &Ticket{Ref: ref, URL: i.HTMLURL, Body: i.Body, Open: i.State == "open", api: i.URL}
}

func readProgressIssue(out []byte) (progressIssue, error) {
	var i progressIssue
	if err := json.Unmarshal(out, &i); err != nil || i.Number == 0 || i.URL == "" || i.State != "open" && i.State != "closed" {
		return i, fmt.Errorf("unexpected response from GitHub %q", strings.TrimSpace(string(out)))
	}
	return i, nil
}

// Where is the repo.
func (g GitHubTickets) Where() string { return g.Repo }

var ticketRefRe = regexp.MustCompile(`^([\w.-]+/[\w.-]+)#([1-9]\d*)$`)

// goneRe matches how gh reports an issue GitHub does not have. A repo the user
// can't read looks the same, but there Find fails too, so nothing is created.
var goneRe = regexp.MustCompile(`\(HTTP (404|410)\)`)

// Get reads the issue. GitHub leads a moved one to its new repo.
func (g GitHubTickets) Get(ctx context.Context, ref string) (*Ticket, error) {
	m := ticketRefRe.FindStringSubmatch(ref)
	if m == nil {
		return nil, fmt.Errorf("progress-ticket in %s is not owner/repo#number; correct it, or remove that line to have the ticket looked up", ProgressFile)
	}
	out, err := g.GH.Run(ctx, "", "api", "repos/"+m[1]+"/issues/"+m[2])
	if err != nil {
		if !goneRe.MatchString(err.Error()) {
			return nil, err
		}
		if !strings.EqualFold(m[1], g.Repo) { // Find does not read this repo
			if _, err := g.GH.Run(ctx, "", "api", "repos/"+m[1]); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	i, err := readProgressIssue(out)
	if err != nil {
		return nil, err
	}
	return i.ticket(ref), nil
}

// Find reads every issue instead of searching: GitHub's search finds a new
// issue only after a while. An issue of somebody outside the project does not
// count, because anyone can write the marker in a public repo, and neither does
// one that has the marker further down: it only quotes the ticket.
func (g GitHubTickets) Find(ctx context.Context, marker string) (*Ticket, error) {
	filter := fmt.Sprintf(`.[] | select(.pull_request == null and ((.body // "") | startswith(%q)) and (.author_association | IN("OWNER", "MEMBER", "COLLABORATOR"))) | {number, url, html_url, body, state}`, marker)
	out, err := g.GH.Run(ctx, "", "api", "--paginate", "repos/"+g.Repo+"/issues?state=all&sort=created&direction=asc&per_page=100", "--jq", filter)
	if err != nil {
		return nil, err
	}
	first, _, _ := bytes.Cut(bytes.TrimSpace(out), []byte("\n")) // one issue per line, the oldest first
	if len(first) == 0 {
		return nil, nil // read to its end without an error, so there is none
	}
	i, err := readProgressIssue(first)
	if err != nil {
		return nil, err
	}
	return i.ticket(g.ref(i)), nil
}

func (g GitHubTickets) ref(i progressIssue) string { return fmt.Sprintf("%s#%d", g.Repo, i.Number) }

// Create creates the issue.
func (g GitHubTickets) Create(ctx context.Context, title, body string) (*Ticket, error) {
	i, err := g.write(ctx, "POST", "repos/"+g.Repo+"/issues", map[string]string{"title": title, "body": body})
	if err != nil {
		return nil, err
	}
	return i.ticket(g.ref(i)), nil
}

// Update replaces the issue's body and sets whether it is open.
func (g GitHubTickets) Update(ctx context.Context, t *Ticket, body string, open bool) error {
	change := map[string]string{"body": body, "state": "open"}
	if !open {
		change["state"], change["state_reason"] = "closed", "completed"
	}
	i, err := g.write(ctx, "PATCH", t.api, change)
	if err == nil && (i.State != change["state"] || !sameText(i.Body, body)) {
		err = errors.New("GitHub answered without making the change")
	}
	return err
}

func (g GitHubTickets) write(ctx context.Context, method, path string, change map[string]string) (progressIssue, error) {
	payload, err := json.Marshal(change)
	if err != nil {
		return progressIssue{}, err
	}
	out, err := g.GH.Run(ctx, string(payload), "api", "--method", method, path, "--input", "-")
	if err != nil {
		return progressIssue{}, err
	}
	return readProgressIssue(out)
}

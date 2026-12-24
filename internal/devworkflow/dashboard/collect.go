package dashboard

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
)

const (
	// maxRounds is how many closed tickets per repo have their events and
	// comments read (2 calls each).
	maxRounds = 25
	// minRefreshRuns is how many past builds a refresh estimate needs.
	minRefreshRuns = 3
	timeLayout     = "2006-01-02T15:04:05Z"
	// pendingLabel marks a fixed ticket that stays open until its reporter
	// confirms the fix (optivem/gh-optivem#601).
	pendingLabel = "pending-verification"
)

// neededLabels are the labels the workflow uses.
var neededLabels = []string{"p0", "p1", "p2", "p3", "decision", "spike", "human", "deferred", "live-check", "setup", "stuck", "run", pendingLabel}

// GitHub answers the calls of a build.
type GitHub struct {
	Get     pipelines.API
	GraphQL func(query string) ([]byte, error)
	// Rate reads the rate limit; it is free and not part of the call list.
	Rate func() ([]byte, error)
}

// GH is GitHub through the gh CLI.
func GH() GitHub {
	get := pipelines.GH(nil)
	return GitHub{
		Get:     get,
		GraphQL: ghGraphQL,
		Rate:    func() ([]byte, error) { return get("rate_limit") },
	}
}

func ghGraphQL(query string) ([]byte, error) {
	body, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "api", "graphql", "--input", "-")
	cmd.Stdin = strings.NewReader(string(body))
	cmd.WaitDelay = 2 * time.Second
	return cmd.Output()
}

// Options are the inputs of a build beside its scope.
type Options struct {
	Settings  pluginsettings.Settings // of the clone the build runs in
	Generated string                  // the built-at text
	Now       time.Time               // the time ages are counted from
}

// Collected is a build's data and what calls.log adds to it.
type Collected struct {
	Data     Data
	RateNote string
}

type collector struct {
	gh     GitHub
	opts   Options
	parked string
	since  string // start of the rounds window

	mu    sync.Mutex
	calls []Call
}

// Collect reads everything the page shows. A failed read is an entry in the
// repo's errors (or RunsError), never a silently smaller page.
func Collect(gh GitHub, scope Scope, opts Options) Collected {
	set := opts.Settings
	days := set.Int("dashboard.roundsDays", 7)
	c := &collector{
		calls: []Call{}, // never null in the saved data
		gh:    gh, opts: opts,
		parked: strings.ToLower(set.String("parkedLabel", "deferred")),
		since:  opts.Now.AddDate(0, 0, -days).UTC().Format(timeLayout),
	}
	track := set.String("homeRepo", "")
	d := Data{
		Scope: scope.Text, Generated: opts.Generated, Now: opts.Now.UTC().Format(timeLayout), Track: track,
		ReadyLow:      set.Int("dashboard.readyLow", 10),
		StaleHours:    set.Int("dashboard.staleHours", 2),
		RunStaleHours: set.Int("runStaleHours", 2),
		IPStaleHours:  set.Int("triage.staleInProgressHours", 1),
		StuckHours:    set.Int("stuckFlagHours", 4),
		RoundsDays:    days, Runs: []RunInfo{}, RunsClosed: []RunInfo{},
	}
	before, start := c.rate(), time.Now()
	d.Repos = make([]RepoData, len(scope.Repos))
	var wg sync.WaitGroup
	for i, r := range scope.Repos {
		wg.Go(func() { d.Repos[i] = c.repo(r) })
	}
	if track != "" && track != "none" {
		c.runTickets(track, &d)
		d.RefreshSecs, d.RefreshError = c.refreshEstimate(track)
	}
	wg.Wait()
	for _, m := range scope.Missing {
		d.Repos = append(d.Repos, unreadRepo(m, "listed in scope.json but not cloned in the workspace"))
	}
	after := c.rate()
	d.Seconds = int(time.Since(start).Round(time.Second).Seconds())
	d.Rate, d.CallList, d.Calls = after, c.calls, len(c.calls)
	return Collected{Data: d, RateNote: fmt.Sprintf("rate limit before: %s; after: %s", before, after)}
}

func unreadRepo(repo, why string) RepoData {
	return RepoData{Repo: repo, Errors: []string{why}, Issues: []Ticket{}, Rounds: []Round{}, ClosedStuck: []ClosedTicket{},
		Pipelines: []pipelines.Run{}, Watchers: []pipelines.Run{}, Setup: Setup{Watcher: "na", Unwatched: []string{}, Sonar: "na", MissingLabels: []string{}}}
}

func (c *collector) note(path string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, Call{At: time.Now().UTC().Format("15:04:05"), OK: err == nil, Path: path})
}

// api is the GitHub API with every call noted.
func (c *collector) api(path string) ([]byte, error) {
	body, err := c.gh.Get(path)
	c.note(path, err)
	return body, err
}

func (c *collector) get(path string, v any) error { return pipelines.Get(c.api, path, v) }

func (r *Rate) String() string {
	if r == nil {
		return "unknown"
	}
	return fmt.Sprintf("%d %d %d", r.Left, r.Limit, r.Reset)
}

func (c *collector) rate() *Rate {
	body, err := c.gh.Rate()
	if err != nil {
		return nil
	}
	var v struct {
		Resources struct {
			Core struct {
				Remaining int   `json:"remaining"`
				Limit     int   `json:"limit"`
				Reset     int64 `json:"reset"`
			} `json:"core"`
		} `json:"resources"`
	}
	if json.Unmarshal(body, &v) != nil {
		return nil
	}
	core := v.Resources.Core
	return &Rate{Left: core.Remaining, Limit: core.Limit, Reset: core.Reset}
}

type label struct {
	Name string `json:"name"`
}

type issue struct {
	Number    int     `json:"number"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Status    *label  `json:"status"`
	Labels    []label `json:"labels"`
	Updated   string  `json:"updated_at"`
	Closed    string  `json:"closed_at"`
	State     string  `json:"state"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	RepoURL     string          `json:"repository_url"`
	PullRequest json.RawMessage `json:"pull_request"`
	Deps        struct {
		BlockedBy int `json:"blocked_by"`
	} `json:"issue_dependencies_summary"`
}

func (i issue) labels() []string { return lowerNames(i.Labels) }

func (i issue) ref() string {
	return fmt.Sprintf("%s#%d", i.RepoURL[strings.LastIndex(i.RepoURL, "/repos/")+len("/repos/"):], i.Number)
}

func (i issue) isPR() bool { return len(i.PullRequest) > 0 && string(i.PullRequest) != "null" }

func lowerNames(labels []label) []string {
	names := make([]string, 0, len(labels))
	for _, l := range labels {
		names = append(names, strings.ToLower(l.Name))
	}
	return names
}

func hasAny(labels []string, wanted ...string) bool {
	return slices.ContainsFunc(wanted, func(w string) bool { return slices.Contains(labels, w) })
}

// repo collects one repo.
func (c *collector) repo(r Repo) RepoData {
	d := unreadRepo(r.Slug, "")
	d.Errors = []string{}
	fail := func(format string, args ...any) { d.Errors = append(d.Errors, fmt.Sprintf(format, args...)) }

	settings, err := pluginsettings.Load(r.Dir)
	if err != nil {
		// Without the cause: it names a local path, and the page can be public.
		fail("could not read the settings (.claude/optivem.json here or in the home folder)")
	}
	var ignored []string
	for _, l := range settings.Strings("ignoreLabels") {
		ignored = append(ignored, strings.ToLower(l))
	}
	d.Issues = c.tickets(r.Slug, ignored, fail)
	c.blockers(r.Slug, d.Issues, fail)
	c.stuckTimes(r.Slug, d.Issues, fail)
	c.pendingTimes(r.Slug, d.Issues, fail)
	d.ClosedStuck = c.closedStuck(r.Slug, ignored, fail)
	d.Rounds = c.rounds(r.Slug, fail)

	rep := pipelines.Read(c.api, r.Slug, r.Dir)
	d.Errors = append(d.Errors, rep.Errors...)
	for _, run := range rep.Runs {
		if run.Role == pipelines.RoleWatcher {
			d.Watchers = append(d.Watchers, run)
		} else {
			d.Pipelines = append(d.Pipelines, run)
		}
	}
	d.Setup = c.setup(r, settings, d.Pipelines, d.Watchers, fail)
	return d
}

type failFunc func(format string, args ...any)

var notBeforeRe = regexp.MustCompile(`(?m)^Not before:[ \t]*(?:[^ \t/]+/[^ \t]+[ \t]+)?v?([^ \t\r\n]+)`)

func (c *collector) tickets(repo string, ignored []string, fail failFunc) []Ticket {
	tickets := []Ticket{}
	for page := 1; ; page++ {
		var body []issue
		if err := c.get(fmt.Sprintf("repos/%s/issues?state=open&per_page=100&page=%d", repo, page), &body); err != nil {
			fail("could not list the open issues: %v", err)
			return tickets
		}
		for _, i := range body {
			if l := i.labels(); !i.isPR() && !hasAny(l, ignored...) {
				tickets = append(tickets, c.ticket(i, l))
			}
		}
		if len(body) < 100 {
			return tickets
		}
	}
}

func (c *collector) ticket(i issue, l []string) Ticket {
	t := Ticket{
		N: i.Number, Title: i.Title, Updated: i.Updated, Labels: l,
		Run:         hasAny(l, "run"),
		Deferred:    hasAny(l, c.parked, "deferred", "parked"),
		Decision:    strings.HasPrefix(strings.ToLower(i.Title), "decide:") || hasAny(l, "decision", "discussion"),
		Human:       hasAny(l, "human"),
		Stuck:       hasAny(l, "stuck"),
		Blocked:     i.Deps.BlockedBy > 0,
		PipelineRed: strings.HasPrefix(i.Title, pipelines.RedTitlePrefix),
	}
	if i.Status != nil {
		t.Status = &i.Status.Name
	}
	if hasAny(l, pendingLabel) {
		for _, a := range i.Assignees {
			t.Assignees = append(t.Assignees, a.Login)
		}
	}
	if m := notBeforeRe.FindStringSubmatch(i.Body); m != nil {
		t.NotBefore = &m[1]
	}
	return t
}

// blockers reads the open blockers of the blocked tickets: one query for the
// repo, or one call per ticket when GraphQL is refused.
func (c *collector) blockers(repo string, tickets []Ticket, fail failFunc) {
	var fields []string
	for _, t := range tickets {
		if t.Blocked {
			fields = append(fields, fmt.Sprintf("i%d: issue(number: %d) { blockedBy(first: 50) { nodes { number state repository { nameWithOwner } labels(first: 30) { nodes { name } } } } }", t.N, t.N))
		}
	}
	if len(fields) == 0 {
		return
	}
	owner, name, _ := strings.Cut(repo, "/")
	body, err := c.gh.GraphQL(fmt.Sprintf(`query { repository(owner: %q, name: %q) { %s } }`, owner, name, strings.Join(fields, " ")))
	c.note("graphql "+repo+" blockers", err)
	if err == nil {
		var v struct {
			Data struct {
				Repository map[string]struct {
					BlockedBy struct {
						Nodes []struct {
							Number     int
							State      string
							Repository struct{ NameWithOwner string }
							Labels     struct{ Nodes []label }
						}
					}
				}
			}
		}
		if err := json.Unmarshal(body, &v); err != nil {
			fail("could not parse the blockers: %v", err)
			return
		}
		for i, t := range tickets {
			for _, n := range v.Data.Repository[fmt.Sprintf("i%d", t.N)].BlockedBy.Nodes {
				if n.State == "OPEN" {
					tickets[i].Blockers = append(tickets[i].Blockers, Blocker{Ref: fmt.Sprintf("%s#%d", n.Repository.NameWithOwner, n.Number), Labels: lowerNames(n.Labels.Nodes)})
				}
			}
		}
		return
	}
	for i, t := range tickets {
		if !t.Blocked {
			continue
		}
		var by []issue
		if err := c.get(fmt.Sprintf("repos/%s/issues/%d/dependencies/blocked_by?per_page=100", repo, t.N), &by); err != nil {
			fail("could not read the blockers of #%d: %v", t.N, err)
			continue
		}
		for _, b := range by {
			if b.State == "open" {
				tickets[i].Blockers = append(tickets[i].Blockers, Blocker{Ref: b.ref(), Labels: b.labels()})
			}
		}
	}
}

type comment struct {
	Body    string `json:"body"`
	Created string `json:"created_at"`
}

var (
	stuckCommentRe = regexp.MustCompile(`^\s*(Stuck|Not refined):`)
	runCommentRe   = regexp.MustCompile(`^\s*In run ([^\s/#]+/[^\s/#]+#[0-9]+)`)
)

// stuckTimes sets how long each stuck ticket has been stuck: since its last
// `Stuck:` or `Not refined:` comment.
func (c *collector) stuckTimes(repo string, tickets []Ticket, fail failFunc) {
	for i, t := range tickets {
		if !t.Stuck || t.Run {
			continue
		}
		var comments []comment
		if err := c.get(fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", repo, t.N), &comments); err != nil {
			fail("could not read the comments of #%d: %v", t.N, err)
			continue
		}
		for _, cm := range comments {
			if stuckCommentRe.MatchString(cm.Body) {
				tickets[i].StuckSince = &cm.Created
			}
		}
	}
}

// pendingTimes sets since when each ticket that waits for its reporter has had
// the label: the last time it was added. A ticket whose time cannot be read is
// an error and keeps none, so the page shows it as unknown.
func (c *collector) pendingTimes(repo string, tickets []Ticket, fail failFunc) {
	for i, t := range tickets {
		if t.Run || !hasAny(t.Labels, pendingLabel) {
			continue
		}
		since, err := c.labelledAt(repo, t.N, pendingLabel)
		switch {
		case err != nil:
			fail("could not read the events of #%d: %v", t.N, err)
		case since == "":
			fail("#%d has no event that added the %s label", t.N, pendingLabel)
		default:
			tickets[i].PendingSince = &since
		}
	}
}

// labelledAt is when label was last added to the issue, "" when no event says.
func (c *collector) labelledAt(repo string, num int, label string) (string, error) {
	since := ""
	for page := 1; ; page++ {
		path := fmt.Sprintf("repos/%s/issues/%d/events?per_page=100", repo, num)
		if page > 1 {
			path += fmt.Sprintf("&page=%d", page)
		}
		var events []event
		if err := c.get(path, &events); err != nil {
			return "", err
		}
		for _, e := range events {
			if e.Event == "labeled" && strings.EqualFold(e.Label.Name, label) {
				since = e.Created
			}
		}
		if len(events) < 100 {
			return since, nil
		}
	}
}

// closedStuck lists the closed tickets still labelled stuck, in nobody's queue.
func (c *collector) closedStuck(repo string, ignored []string, fail failFunc) []ClosedTicket {
	out := []ClosedTicket{}
	var body []issue
	if err := c.get("repos/"+repo+"/issues?state=closed&labels=stuck&per_page=100", &body); err != nil {
		fail("could not list the closed stuck tickets: %v", err)
		return out
	}
	for _, i := range body {
		if !i.isPR() && !hasAny(i.labels(), ignored...) {
			out = append(out, ClosedTicket{N: i.Number, Title: i.Title, Closed: i.Closed})
		}
	}
	return out
}

// event is an issue event. GitHub names a status by a string or an object.
type event struct {
	Event          string          `json:"event"`
	Created        string          `json:"created_at"`
	Label          label           `json:"label"`
	To             json.RawMessage `json:"to"`
	ToStatus       json.RawMessage `json:"to_status"`
	Status         json.RawMessage `json:"status"`
	From           json.RawMessage `json:"from"`
	FromStatus     json.RawMessage `json:"from_status"`
	PreviousStatus json.RawMessage `json:"previous_status"`
}

func statusName(values ...json.RawMessage) string {
	for _, v := range values {
		var name string
		var obj label
		switch {
		case len(v) == 0 || string(v) == "null":
			continue
		case json.Unmarshal(v, &name) == nil:
			return strings.ToLower(name)
		case json.Unmarshal(v, &obj) == nil:
			return strings.ToLower(obj.Name)
		}
	}
	return ""
}

// wentBack reports a move back to Backlog.
func (e event) wentBack() bool {
	return strings.Contains(e.Event, "status") && statusName(e.To, e.ToStatus, e.Status) == "backlog" &&
		slices.Contains([]string{"todo", "ready", "in progress"}, statusName(e.From, e.FromStatus, e.PreviousStatus))
}

// rounds counts, for the tickets closed in the window, how often each went
// back to Backlog, got stuck, and in which runs it was.
func (c *collector) rounds(repo string, fail failFunc) []Round {
	rounds := []Round{}
	var closed []issue
	if err := c.get(fmt.Sprintf("repos/%s/issues?state=closed&since=%s&per_page=100", repo, c.since), &closed); err != nil {
		fail("could not list the closed tickets: %v", err)
		return rounds
	}
	closed = slices.DeleteFunc(closed, func(i issue) bool {
		return i.isPR() || i.Closed == "" || i.Closed < c.since || hasAny(i.labels(), "run")
	})
	slices.SortStableFunc(closed, func(a, b issue) int { return cmp.Compare(b.Closed, a.Closed) })
	_, name, _ := strings.Cut(repo, "/")
	for _, i := range closed[:min(len(closed), maxRounds)] {
		var events []event
		if err := c.get(fmt.Sprintf("repos/%s/issues/%d/events?per_page=100", repo, i.Number), &events); err != nil {
			fail("could not read the events of #%d: %v", i.Number, err)
			continue
		}
		var comments []comment
		if err := c.get(fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", repo, i.Number), &comments); err != nil {
			fail("could not read the comments of #%d: %v", i.Number, err)
			continue
		}
		r := Round{Ref: fmt.Sprintf("%s#%d", name, i.Number), URL: fmt.Sprintf("https://github.com/%s/issues/%d", repo, i.Number), Title: i.Title, Closed: i.Closed, Runs: []string{}}
		for _, e := range events {
			if e.wentBack() {
				r.Returns++
			}
			if e.Event == "labeled" && strings.EqualFold(e.Label.Name, "stuck") {
				r.Stuck++
			}
		}
		for _, cm := range comments {
			if m := runCommentRe.FindStringSubmatch(cm.Body); m != nil {
				r.Runs = append(r.Runs, m[1])
			}
		}
		slices.Sort(r.Runs)
		r.Runs = slices.Compact(r.Runs)
		rounds = append(rounds, r)
	}
	return rounds
}

func (c *collector) setup(r Repo, settings pluginsettings.Settings, runs, watchers []pipelines.Run, fail failFunc) Setup {
	s := Setup{Unwatched: []string{}, Sonar: "na"}
	state, unwatched := pipelines.Watched(r.Dir)
	switch {
	case state == pipelines.WatchMissing:
		s.Watcher = "bad"
	case state == pipelines.WatchNone || len(runs) == 0:
		s.Watcher = "na"
	case state == pipelines.WatchUnreadable:
		s.Watcher = "unreadable"
	default:
		s.Watcher = "ok"
	}
	for _, p := range runs {
		if slices.Contains(unwatched, p.Name) {
			s.Unwatched = append(s.Unwatched, p.Name)
		}
	}
	if settings.Bool("sonar.enabled") {
		s.Sonar = "bad"
		if slices.ContainsFunc(watchers, func(w pipelines.Run) bool { return w.File == "sonar-findings" }) {
			s.Sonar = "ok"
		}
	}
	have, err := c.labelNames(r.Slug)
	if err != nil {
		fail("could not list the labels: %v", err)
		return s
	}
	s.MissingLabels = []string{}
	for _, l := range neededLabels {
		if !slices.Contains(have, l) {
			s.MissingLabels = append(s.MissingLabels, l)
		}
	}
	return s
}

func (c *collector) labelNames(repo string) ([]string, error) {
	var names []string
	for page := 1; ; page++ {
		path := "repos/" + repo + "/labels?per_page=100"
		if page > 1 {
			path += fmt.Sprintf("&page=%d", page)
		}
		var body []label
		if err := c.get(path, &body); err != nil {
			return nil, err
		}
		names = append(names, lowerNames(body)...)
		if len(body) < 100 {
			return names, nil
		}
	}
}

var (
	checkboxRe = regexp.MustCompile(`(?m)^\s*- \[[ xX]\]`)
	checkedRe  = regexp.MustCompile(`(?m)^\s*- \[[xX]\]`)
)

// runTickets reads the open run tickets, and the closed ones of the window,
// whose titles tell which runs were refine passes.
func (c *collector) runTickets(track string, d *Data) {
	var open, closed []issue
	if err := c.get("repos/"+track+"/issues?state=open&labels=run&per_page=100", &open); err != nil {
		d.RunsError = fmt.Sprintf("could not list the open run tickets of %s", track)
	}
	for _, i := range open {
		d.Runs = append(d.Runs, RunInfo{Ref: i.ref(), Title: i.Title, Updated: i.Updated,
			Total: len(checkboxRe.FindAllString(i.Body, -1)), Done: len(checkedRe.FindAllString(i.Body, -1))})
	}
	if err := c.get(fmt.Sprintf("repos/%s/issues?state=closed&labels=run&since=%s&per_page=100", track, c.since), &closed); err != nil && d.RunsError == "" {
		d.RunsError = fmt.Sprintf("could not list the closed run tickets of %s", track)
	}
	for _, i := range closed {
		d.RunsClosed = append(d.RunsClosed, RunInfo{Ref: i.ref(), Title: i.Title})
	}
}

// refreshEstimate is the median duration of the last successful dashboard
// builds of the tracking repo, or why there is none.
func (c *collector) refreshEstimate(track string) (*float64, string) {
	var body struct {
		Runs []struct {
			Started time.Time `json:"run_started_at"`
			Updated time.Time `json:"updated_at"`
		} `json:"workflow_runs"`
	}
	if err := c.get("repos/"+track+"/actions/workflows/dashboard.yml/runs?status=success&per_page=10", &body); err != nil {
		return nil, "could not read the past dashboard runs of " + track
	}
	var secs []float64
	for _, r := range body.Runs {
		if !r.Started.IsZero() && !r.Updated.IsZero() {
			secs = append(secs, r.Updated.Sub(r.Started).Seconds())
		}
	}
	if len(secs) < minRefreshRuns {
		return nil, "fewer than 3 past dashboard runs"
	}
	slices.Sort(secs)
	return &secs[len(secs)/2], ""
}

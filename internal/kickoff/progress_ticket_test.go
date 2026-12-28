package kickoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	trackergithub "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
)

// fakeTickets is a TicketTracker in memory. fail is the error of every call,
// or of the named one.
type fakeTickets struct {
	tickets []*Ticket // a deleted one is nil
	history []string  // the state after each change: "open <steps>"
	fail    map[string]error
}

func (f *fakeTickets) failing(call string) error { return errors.Join(f.fail[""], f.fail[call]) }

func (f *fakeTickets) Where() string { return "acme/shop" }

func (f *fakeTickets) Get(_ context.Context, ref string) (*Ticket, error) {
	if err := f.failing("get"); err != nil {
		return nil, err
	}
	for i, t := range f.tickets {
		if t != nil && ref == fmt.Sprintf("acme/shop#%d", i+1) {
			c := *t
			return &c, nil
		}
	}
	return nil, nil
}

func (f *fakeTickets) Find(_ context.Context, marker string) (*Ticket, error) {
	if err := f.failing("find"); err != nil {
		return nil, err
	}
	for _, t := range f.tickets {
		if t != nil && strings.HasPrefix(t.Body, marker) {
			c := *t
			return &c, nil
		}
	}
	return nil, nil
}

func (f *fakeTickets) Create(_ context.Context, _, body string) (*Ticket, error) {
	if err := f.failing("create"); err != nil {
		return nil, err
	}
	ref := fmt.Sprintf("acme/shop#%d", len(f.tickets)+1)
	t := &Ticket{Ref: ref, URL: "https://github.com/" + ref, Body: body, Open: true}
	f.tickets = append(f.tickets, t)
	f.note(t)
	c := *t
	return &c, nil
}

func (f *fakeTickets) Update(_ context.Context, t *Ticket, body string, open bool) error {
	if err := f.failing("update"); err != nil {
		return err
	}
	for _, have := range f.tickets {
		if have != nil && have.Ref == t.Ref {
			have.Body, have.Open = body, open
			f.note(have)
		}
	}
	return nil
}

// note records the ticket as "open: x done, waiting for approval, not started".
func (f *fakeTickets) note(t *Ticket) {
	state := map[bool]string{true: "open", false: "closed"}[t.Open]
	for _, line := range strings.Split(t.Body, "\n") {
		if box, step, ok := strings.Cut(line, "] "); ok && strings.HasPrefix(box, "- [") {
			_, status, _ := strings.Cut(step, ": ")
			state += " | " + status
		}
	}
	f.history = append(f.history, state)
}

const (
	stDescription  = "open | waiting for approval | done | not started | not started"
	stDiagramRun   = "open | done | done | in progress | not started"
	stDiagram      = "open | done | done | waiting for approval | not started"
	stPrototypeRun = "open | done | done | done | in progress"
	stPrototype    = "open | done | done | done | waiting for approval"
	stDone         = "closed | done | done | done | done"
)

func wantHistory(t *testing.T, f *fakeTickets, want ...string) {
	t.Helper()
	if !slices.Equal(f.history, want) {
		t.Errorf("the ticket went through:\n%s\nwant:\n%s", strings.Join(f.history, "\n"), strings.Join(want, "\n"))
	}
	f.history = nil
}

// nextRun is what a new command starts with.
func nextRun(o Options, f *fakeTickets, answers string) Options {
	o.Ticket = &ProgressTicket{Tracker: f}
	o.Stdin = strings.NewReader(answers)
	return o
}

func TestProgressTicket_FollowsTheWholeFlow(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	f := &fakeTickets{}
	o = nextRun(o, f, "n\ny\nmake it blue\ny\ny\n")
	o.Description.Prompt = func() (string, error) { return goodDescription, nil }
	run(t, o)
	wantHistory(t, f, "open | in progress | not started | not started | not started", stDescription, stDiagramRun, stDiagram, stDiagramRun, stDiagram, stPrototypeRun, stPrototype, stDone)
	if len(f.tickets) != 1 || !strings.Contains(out.String(), "Created the progress ticket acme/shop#1: https://github.com/acme/shop#1") || !strings.Contains(out.String(), "Closed the progress ticket acme/shop#1.") {
		t.Errorf("%d tickets\n%s", len(f.tickets), out.String())
	}
	// The number goes with the first commit, and no file is left behind.
	if got := gitRun(t, root, "show", "HEAD~2:"+ProgressFile); !strings.Contains(got, "progress-ticket: acme/shop#1") {
		t.Errorf("the first commit has no number:\n%s", got)
	}
	if got := gitRun(t, root, "status", "--porcelain", "--", ProgressFile); got != "" || strings.Contains(out.String(), "Commit these files yourself") {
		t.Errorf("left behind: %s", got)
	}

	// Another computer has only the repo. Nothing is written when nothing changed.
	run(t, nextRun(o, f, ""))
	wantHistory(t, f)

	// Going back reopens the same ticket.
	out.Reset()
	o = nextRun(o, f, "y\ny\n")
	o.Redo = PhasePrototype
	run(t, o)
	if len(f.tickets) != 1 || !strings.HasPrefix(f.history[0], "open | done | ") || !strings.Contains(out.String(), "Reopened the progress ticket acme/shop#1.") {
		t.Errorf("%d tickets, %v\n%s", len(f.tickets), f.history, out.String())
	}
	if f.history[len(f.history)-1] != stDone {
		t.Errorf("not closed again: %v", f.history)
	}
}

func TestProgressTicket_StartingOverKeepsTheTicket(t *testing.T) {
	var out bytes.Buffer
	o, _, _ := newStartOver(t, &out)
	f := &fakeTickets{}
	if _, err := f.Create(context.Background(), "", progressTicketMarker); err != nil {
		t.Fatal(err)
	}
	f.tickets[0].Open, f.history = false, nil
	prog := mustLoadProgress(t, o.Layout)
	prog.Ticket = "acme/shop#1"
	if err := prog.Save(o.Layout); err != nil {
		t.Fatal(err)
	}
	o = nextRun(o, f, "")
	o.Yes = true
	run(t, o)
	wantHistory(t, f, stPrototypeRun, stPrototype)
	if got := mustLoadProgress(t, o.Layout).Ticket; got != "acme/shop#1" || len(f.tickets) != 1 {
		t.Errorf("noted %q, %d tickets", got, len(f.tickets))
	}
}

// Whatever happened to the ticket, kickoff goes on from its own files.
func TestProgressTicket_ResumesFromTheFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(f *fakeTickets, prog *Progress)
		tickets int
		says    string
	}{
		"edited":             {func(f *fakeTickets, _ *Progress) { f.tickets[0].Body = "- [x] Use case diagram: done" }, 1, ""},
		"closed":             {func(f *fakeTickets, _ *Progress) { f.tickets[0].Open = false }, 1, "Reopened the progress ticket acme/shop#1."},
		"deleted":            {func(f *fakeTickets, _ *Progress) { f.tickets[0] = nil }, 2, "The progress ticket acme/shop#1 was deleted. Created the progress ticket acme/shop#2"},
		"number never saved": {func(_ *fakeTickets, p *Progress) { p.Ticket = "" }, 1, "Found the progress ticket acme/shop#1"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			o, fa, root := newCommitFlow(t, &out, "")
			write(t, root, ProductFile, goodDescription)
			f := &fakeTickets{}
			run(t, nextRun(o, f, "y\n\n")) // stops at the diagram
			prog := mustLoadProgress(t, o.Layout)
			tc.change(f, prog)
			if err := prog.Save(o.Layout); err != nil {
				t.Fatal(err)
			}
			f.history, fa.ran = nil, nil
			out.Reset()
			run(t, nextRun(o, f, "\n"))
			last := f.tickets[len(f.tickets)-1]
			f.history = nil
			f.note(last)
			wantHistory(t, f, stDiagram)
			if len(f.tickets) != tc.tickets || len(fa.ran) != 0 || !strings.Contains(out.String(), tc.says) {
				t.Errorf("%d tickets, agents %v\n%s", len(f.tickets), fa.ran, out.String())
			}
			if got := mustLoadProgress(t, o.Layout).Ticket; got != last.Ref {
				t.Errorf("noted %q, want %q", got, last.Ref)
			}
			run(t, nextRun(o, f, "\n"))
			if len(f.tickets) != tc.tickets {
				t.Errorf("one more ticket: %d", len(f.tickets))
			}
		})
	}
}

func TestProgressTicket_AFailedUpdateStopsNothing(t *testing.T) {
	offline := errors.New("gh: no route to host")
	for _, call := range []string{"", "get", "find", "create", "update"} {
		t.Run("failing "+call, func(t *testing.T) {
			var out bytes.Buffer
			o, _, root := newCommitFlow(t, &out, "")
			write(t, root, ProductFile, goodDescription)
			f := &fakeTickets{fail: map[string]error{call: offline}}
			run(t, nextRun(o, f, "y\ny\n\n")) // stops at the prototype
			if got := subjects(t, root); got != "scaffold\nKickoff: approve description\nKickoff: approve use-case-diagram" {
				t.Errorf("commits:\n%s", got)
			}
			name, tickets := "acme/shop#1", 1
			if call != "get" && call != "update" {
				name, tickets = "in acme/shop", 0
			}
			if len(f.tickets) != tickets || !strings.Contains(out.String(), "The progress ticket "+name+" was not updated: ") || !strings.Contains(out.String(), "gh: no route to host") {
				t.Errorf("%d tickets\n%s", len(f.tickets), out.String())
			}
			// The next run catches up, with one ticket.
			f.fail = nil
			run(t, nextRun(o, f, "y\n"))
			if len(f.tickets) != 1 || f.tickets[0].Open || f.history[len(f.history)-1] != stDone {
				t.Errorf("%d tickets, %v", len(f.tickets), f.history)
			}
		})
	}
}

// The ticket exists, but its number could not be saved.
func TestProgressTicket_AFailedSaveMakesNoSecondTicket(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	o, _, _ := newFlowOptions(t, root, &out)
	f := &fakeTickets{}
	o = nextRun(o, f, "")
	if err := os.Mkdir(filepath.Join(root, ProgressFile), 0o755); err != nil {
		t.Fatal(err)
	}
	prog := &Progress{Approvals: map[string]Approval{}}
	o.showProgress(context.Background(), prog, PhaseDescription, false)
	if !strings.Contains(out.String(), "acme/shop#1 was not updated: note its number") {
		t.Errorf("output:\n%s", out.String())
	}
	if err := os.Remove(filepath.Join(root, ProgressFile)); err != nil {
		t.Fatal(err)
	}
	o = nextRun(o, f, "")
	o.showProgress(context.Background(), &Progress{Approvals: map[string]Approval{}}, PhaseDescription, false)
	if got := mustLoadProgress(t, o.Layout).Ticket; got != "acme/shop#1" || len(f.tickets) != 1 {
		t.Errorf("noted %q, %d tickets", got, len(f.tickets))
	}
}

func TestProgressTicket_NoneForAKickoffThatWasDone(t *testing.T) {
	f := newUseCaseFlow(t)
	tickets := &fakeTickets{}
	run(t, nextRun(f.Options, tickets, ""))
	if len(tickets.tickets) != 0 || strings.Contains(f.out.String(), "ticket") || mustLoadProgress(t, f.Layout).Ticket != "" {
		t.Errorf("%d tickets\n%s", len(tickets.tickets), f.out.String())
	}
	if got := gitRun(t, f.Layout.Root, "status", "--porcelain", "--", ProgressFile); got != "" {
		t.Errorf("changed: %s", got)
	}
}

// An edit of the description leaves the later approvals as they are.
func TestProgressTicket_AnEditedDescriptionKeepsTheLaterSteps(t *testing.T) {
	f := newUseCaseFlow(t)
	tickets := &fakeTickets{}
	if _, err := tickets.Create(context.Background(), "", progressTicketMarker); err != nil {
		t.Fatal(err)
	}
	tickets.tickets[0].Open, tickets.history = false, nil
	prog := mustLoadProgress(t, f.Layout)
	prog.Ticket = "acme/shop#1"
	if err := prog.Save(f.Layout); err != nil {
		t.Fatal(err)
	}
	write(t, f.Layout.Root, ProductFile, goodDescription+"\nAlso for schools.\n")
	run(t, nextRun(f.Options, tickets, "\n")) // stopped at the description
	wantHistory(t, tickets, "open | waiting for approval | done | done | done")
	run(t, nextRun(f.Options, tickets, "y\n"))
	wantHistory(t, tickets, stDone)
}

func TestProgressTicket_NoneForAnEditedDescriptionOfADoneKickoff(t *testing.T) {
	f := newUseCaseFlow(t)
	tickets := &fakeTickets{}
	write(t, f.Layout.Root, ProductFile, goodDescription+"\nAlso for schools.\n")
	run(t, nextRun(f.Options, tickets, "y\n"))
	if len(tickets.tickets) != 0 || mustLoadProgress(t, f.Layout).Ticket != "" {
		t.Errorf("%d tickets\n%s", len(tickets.tickets), f.out.String())
	}
}

// An issue that only quotes the ticket is somebody's own text.
func TestGitHubTickets_FindSkipsAnIssueThatQuotesTheTicket(t *testing.T) {
	var filter string
	g := GitHubTickets{Repo: "acme/shop", GH: ghFunc(func(args string) (string, error) {
		filter = args
		return "", nil
	})}
	if _, err := g.Find(context.Background(), progressTicketMarker); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filter, "startswith(") || strings.Contains(filter, "contains(") {
		t.Errorf("filter %s", filter)
	}
	if !strings.HasPrefix(progressTicketBody(State{}, PhasePrototype, false), progressTicketMarker) {
		t.Error("the ticket does not start with its marker")
	}
}

func TestProgressTicket_WithoutGitHubSaysSoOnce(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "y\ny\ny\n")
	write(t, root, ProductFile, goodDescription)
	o.Ticket = NewProgressTicket(MarkdownPublisher{BoardDir: root})
	run(t, o)
	if n := strings.Count(out.String(), "no GitHub tracker"); n != 1 || mustLoadProgress(t, o.Layout).Ticket != "" {
		t.Errorf("said %d times:\n%s", n, out.String())
	}
}

func TestProgressTicket_NoCommitNamesTheFile(t *testing.T) {
	var out bytes.Buffer
	o, _, root := newCommitFlow(t, &out, "")
	write(t, root, ProductFile, goodDescription)
	o.NoCommit = true
	run(t, nextRun(o, &fakeTickets{}, "y\n\n"))
	if got := subjects(t, root); got != "scaffold" || !strings.Contains(out.String(), "Files left to commit:\n  "+ProgressFile+"\n  docs/product.md\n") {
		t.Errorf("commits %q\n%s", got, out.String())
	}
}

// issuesGH answers gh for one repo with its issues in memory.
type issuesGH struct {
	issues []map[string]any
	calls  []string
}

func (g *issuesGH) Run(_ context.Context, stdin string, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	g.calls = append(g.calls, line)
	change := map[string]any{}
	if stdin != "" {
		if err := json.Unmarshal([]byte(stdin), &change); err != nil {
			return nil, err
		}
	}
	number := 0
	_, err := fmt.Sscanf(line[strings.LastIndex(line, "/")+1:], "%d", &number)
	switch {
	case strings.HasPrefix(line, "api --method POST repos/acme/shop/issues "):
		n := len(g.issues) + 1
		issue := map[string]any{"number": n, "state": "open", "labels": []any{}, "type": nil, "status": map[string]any{"name": "Backlog"},
			"url": fmt.Sprintf("https://api.github.com/repos/acme/shop/issues/%d", n), "html_url": fmt.Sprintf("https://github.com/acme/shop/issues/%d", n)}
		for k, v := range change {
			issue[k] = v
		}
		g.issues = append(g.issues, issue)
		return json.Marshal(issue)
	case strings.HasPrefix(line, "issue list "): // by label
		label := args[slices.Index(args, "--label")+1]
		found := []map[string]any{}
		for _, i := range g.issues {
			if strings.Contains(fmt.Sprint(i["labels"]), label) {
				found = append(found, i)
			}
		}
		return json.Marshal(found)
	case strings.Contains(line, "--paginate"):
		var out bytes.Buffer
		for _, i := range g.issues {
			if strings.HasSuffix(line, "--jq .[]") || strings.HasPrefix(fmt.Sprint(i["body"]), progressTicketMarker) {
				if err := json.NewEncoder(&out).Encode(i); err != nil {
					return nil, err
				}
			}
		}
		return out.Bytes(), nil
	case err == nil && number <= len(g.issues):
		for k, v := range change {
			g.issues[number-1][k] = v
		}
		return json.Marshal(g.issues[number-1])
	}
	return nil, fmt.Errorf("gh: Not Found (HTTP 404): %s", line)
}

// The real GitHub calls, with an answering gh.
func TestGitHubTickets(t *testing.T) {
	ctx := context.Background()
	gh := &issuesGH{}
	g := GitHubTickets{GH: gh, Repo: "acme/shop"}
	if got, err := g.Find(ctx, progressTicketMarker); got != nil || err != nil {
		t.Fatalf("find in an empty repo: %v, %v", got, err)
	}
	made, err := g.Create(ctx, "title", progressTicketBody(State{}, PhasePrototype, false))
	if err != nil || made.Ref != "acme/shop#1" || !made.Open || made.URL != "https://github.com/acme/shop/issues/1" {
		t.Fatalf("created %+v, %v", made, err)
	}
	if got, err := g.Find(ctx, progressTicketMarker); err != nil || got == nil || got.Ref != made.Ref {
		t.Fatalf("found %+v, %v", got, err)
	}
	if err := g.Update(ctx, made, progressTicketBody(State{}, "", false), false); err != nil {
		t.Fatal(err)
	}
	if got, err := g.Get(ctx, made.Ref); err != nil || got.Open || !strings.Contains(got.Body, "Use case diagram: done") {
		t.Fatalf("after closing: %+v, %v", got, err)
	}
	if got, err := g.Get(ctx, "acme/shop#2"); got != nil || err != nil {
		t.Errorf("a deleted one: %v, %v", got, err)
	}
	if _, err := g.Get(ctx, "acme/other#2"); err == nil {
		t.Error("an unreadable repo counts as a deleted ticket")
	}
	if _, err := g.Get(ctx, "12"); err == nil || !strings.Contains(err.Error(), ProgressFile) {
		t.Errorf("a broken note: %v", err)
	}
	for _, cause := range []string{"HTTP 401", "HTTP 403", "HTTP 502", "dial tcp: timeout"} {
		g.GH = ghFunc(func(string) (string, error) { return "", errors.New("gh: (" + cause + ")") })
		if _, err := g.Get(ctx, made.Ref); err == nil {
			t.Errorf("%s counts as a deleted ticket", cause)
		}
	}
	// A redirected change can come back as a plain read.
	g.GH = ghFunc(func(string) (string, error) {
		return `{"number":1,"url":"u","state":"open","body":"old"}`, nil
	})
	if err := g.Update(ctx, made, "new", true); err == nil {
		t.Error("a change that GitHub did not make is not reported")
	}
}

// Nothing takes the progress ticket for a story or for work that is ready.
func TestProgressTicket_IsNoStory(t *testing.T) {
	ctx := context.Background()
	gh := &issuesGH{}
	pub := GitHubPublisher{GH: gh, Repo: "acme/shop"}
	var out bytes.Buffer
	o, _, _ := newFlowOptions(t, t.TempDir(), &out)
	o.Ticket = NewProgressTicket(pub)
	prog := &Progress{Approvals: map[string]Approval{}}
	for _, ph := range []Phase{PhaseDescription, ""} { // open, then closed
		o.showProgress(ctx, prog, ph, false)
		if len(gh.issues) != 1 || gh.issues[0]["type"] != nil || len(gh.issues[0]["labels"].([]any)) != 0 {
			t.Fatalf("issues %v\n%s", gh.issues, out.String())
		}
		all, err := pub.Existing(ctx)
		if err != nil || len(all) != 0 {
			t.Errorf("stories %v, %v", all, err)
		}
		open, err := pub.Open(ctx)
		if err != nil || len(open) != 0 {
			t.Errorf("open stories %v, %v", open, err)
		}
		if green, err := OwnStoryGreen(ctx, pub); err != nil || green {
			t.Errorf("a story is done: %v, %v", green, err)
		}
		tr, err := trackergithub.New("https://github.com/acme/shop", trackerGH{gh})
		if err != nil {
			t.Fatal(err)
		}
		if ready, err := tr.ListByStatus(ctx, tracker.StatusReady); err != nil || len(ready) != 0 {
			t.Errorf("ready to implement: %v, %v", ready, err)
		}
	}
	if gh.issues[0]["state"] != "closed" {
		t.Errorf("not closed: %v\n%s", gh.issues[0], out.String())
	}
}

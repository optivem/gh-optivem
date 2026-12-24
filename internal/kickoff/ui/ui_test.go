package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// TestMain also plays the `gh optivem spec validate` child that kickoff starts
// from its own binary: the use cases are invalid while the file "invalid"
// exists.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "spec" {
		if _, err := os.Stat("invalid"); err == nil {
			fmt.Println("UC-001 has no criteria")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const (
	product   = "A booking site for small yoga studios where members book and cancel classes."
	narrative = "---\nid: UC-001\ntitle: Book Class\n---\n\n# UC-001 Book Class\n\n- UC-001.1: A class is booked.\n"
	storyText = "# Book a class\n\n## Description\nA member books a class. Covers: UC-001.1\n\n## Acceptance Criteria\n@UC-001.1\nScenario: member books a class\n  Given a class with free seats\n  When a member books it\n  Then the booking is confirmed\n"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeAgents writes what the agents write. fail fails the next run, after it
// wrote its output.
type fakeAgents struct {
	t       *testing.T
	root    string
	mu      sync.Mutex
	runs    []string // "<agent>: <feedback>"
	fail    error
	stories string        // what the story writer writes; storyText when empty
	gate    chan struct{} // when set, an agent runs until it is closed
	replies string        // what the mockup agent answers to the comments
	remove  string        // a mockup the mockup agent deletes
}

func (f *fakeAgents) Run(_ context.Context, name string, vars map[string]string) error {
	f.mu.Lock()
	f.runs = append(f.runs, name+": "+vars["feedback"])
	n, err, gate, text := len(f.runs), f.fail, f.gate, f.stories
	replies, remove := f.replies, f.remove
	f.fail, f.stories, f.replies, f.remove = nil, "", "", ""
	if text == "" {
		text = storyText
	}
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	switch name {
	case kickoff.AgentPrototyper:
		write(f.t, f.root, "docs/mockups/index.html", fmt.Sprintf("<h1>version %d</h1>", n))
		if replies != "" {
			write(f.t, f.root, kickoff.MockupReplies, replies)
		}
		if remove != "" {
			if err := os.Remove(filepath.Join(f.root, "docs", "mockups", remove)); err != nil {
				f.t.Error(err)
			}
		}
	case kickoff.AgentDiagramWriter:
		write(f.t, f.root, "docs/use-cases/use-cases.md", "the diagram")
	case kickoff.AgentUseCaseWriter:
		write(f.t, f.root, "docs/use-cases/UC-001-book.md", narrative)
	case kickoff.AgentStoryWriter:
		write(f.t, f.root, kickoff.StoriesDraft+"/001-book.md", text)
	}
	return err
}

func (f *fakeAgents) ran() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.runs, "\n")
}

func (f *fakeAgents) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

type fakePublisher struct{ created []kickoff.Created }

func (p *fakePublisher) Publish(_ context.Context, d []kickoff.StoryDraft) ([]kickoff.Created, error) {
	for _, s := range d {
		p.created = append(p.created, kickoff.Created{ID: "1", Title: s.Title})
	}
	return p.created, nil
}
func (p *fakePublisher) Finish(context.Context, string) error                { return nil }
func (p *fakePublisher) Existing(context.Context) ([]kickoff.Created, error) { return p.created, nil }
func (p *fakePublisher) Open(context.Context) ([]kickoff.Created, error)     { return p.created, nil }

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// project is a kickoff project in a real git repo.
type project struct {
	t      *testing.T
	root   string
	agents *fakeAgents
	opts   kickoff.Options
}

func newProject(t *testing.T) *project {
	root := t.TempDir()
	git(t, root, "init", "-q")
	for _, kv := range [][2]string{{"user.name", "tester"}, {"user.email", "tester@example.com"}, {"commit.gpgsign", "false"}, {"core.autocrlf", "false"}} {
		git(t, root, "config", kv[0], kv[1])
	}
	write(t, root, "own.txt", "mine")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "scaffold")
	fa := &fakeAgents{t: t, root: root}
	return &project{t, root, fa, kickoff.Options{
		Layout: kickoff.Layout{Root: root}, Stdout: &bytes.Buffer{}, Agents: fa, Publisher: &fakePublisher{},
		Commits: kickoff.GitCommitter{Root: root}, User: "tester",
	}}
}

// describedProject is one whose description is approved and committed.
func describedProject(t *testing.T) *project {
	p := newProject(t)
	write(t, p.root, kickoff.ProductFile, product)
	git(t, p.root, "add", "-A")
	git(t, p.root, "commit", "-q", "-m", "description")
	return p
}

func (p *project) subjects() string { return git(p.t, p.root, "log", "--reverse", "--format=%s") }

// browser is a page open in a browser: it knows only the address.
type browser struct {
	t      *testing.T
	base   string
	secret string
	view   view
	done   chan error
	stop   context.CancelFunc
}

func (p *project) open() *browser {
	ctx, cancel := context.WithCancel(context.Background())
	b := &browser{t: p.t, done: make(chan error, 1), stop: cancel}
	url := make(chan string, 1)
	go func() {
		b.done <- Run(ctx, p.opts, func(u string) error { url <- u; return nil })
	}()
	p.t.Cleanup(cancel)
	b.base, b.secret, _ = strings.Cut(<-url, "/#")
	return b
}

func (b *browser) request(method, path, secret, body string, change func(*http.Request)) (int, string) {
	b.t.Helper()
	req, err := http.NewRequest(method, path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set(secretHeader, secret)
	}
	if change != nil {
		change(req)
	}
	client := http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

// until follows the state, as the page does, until it has status in phase.
func (b *browser) until(status string, ph kickoff.Phase) view {
	b.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for seen := -1; time.Now().Before(deadline); seen = b.view.Version {
		code, body := b.request("GET", fmt.Sprintf("%s/api/state?seen=%d", b.base, seen), b.secret, "", nil)
		b.view = view{}
		if err := json.Unmarshal([]byte(body), &b.view); code != 200 || err != nil {
			b.t.Fatalf("state: %d %s (%v)", code, body, err)
		}
		if b.view.Status == status && (ph == "" || b.view.Phase == ph) {
			return b.view
		}
		if b.view.Status == statusFailed {
			b.t.Fatalf("failed while waiting for %s %s: %s", status, ph, b.view.Error)
		}
	}
	b.t.Fatalf("no %s %s within 30s; last %+v", status, ph, b.view)
	return view{}
}

func (b *browser) answer(answer, text string) (int, string) {
	b.t.Helper()
	body, err := json.Marshal(request{Ask: b.view.Ask, Answer: answer, Text: text})
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/answer", b.secret, string(body), nil)
}

func (b *browser) mustAnswer(answer, text string) {
	b.t.Helper()
	if code, body := b.answer(answer, text); code != http.StatusNoContent {
		b.t.Fatalf("%s: %d %s", answer, code, body)
	}
}

func (b *browser) ended() error {
	b.t.Helper()
	select {
	case err := <-b.done:
		return err
	case <-time.After(20 * time.Second):
		b.t.Fatal("kickoff did not end")
		return nil
	}
}

// mockups goes to the first review of the mockups: no own ones.
func (b *browser) mockups() view {
	b.t.Helper()
	if v := b.until(statusWaiting, kickoff.PhaseMockup); !strings.Contains(v.Question, "mockups of your own") {
		b.t.Fatalf("want the question about own mockups: %+v", v)
	}
	b.mustAnswer(answerNo, "")
	return b.until(statusWaiting, kickoff.PhaseMockup)
}

func stepStatuses(v view) string {
	var out []string
	for _, s := range v.Steps {
		out = append(out, s.Status)
	}
	return strings.Join(out, " ")
}

func TestApproveEveryStepOnThePage(t *testing.T) {
	p := newProject(t)
	b := p.open()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); !v.Describe || stepStatuses(v) != "waiting todo todo todo todo" {
		t.Fatalf("first view: %+v", v)
	}
	if code, body := b.answer(answerDescribe, "tiny"); code != http.StatusBadRequest || !strings.Contains(body, "too short") {
		t.Fatalf("a short description: %d %s", code, body)
	}
	b.mustAnswer(answerDescribe, product)

	v := b.until(statusWaiting, kickoff.PhaseDescription)
	if len(v.Docs) != 1 || strings.TrimSpace(v.Docs[0].Text) != product || !v.Commits || strings.Join(v.Files, ",") != kickoff.ProductFile {
		t.Fatalf("description view: %+v", v)
	}
	b.mustAnswer(answerApprove, product+" Not yet: payments.")

	v = b.mockups()
	if mockupList(v.Mockups) != "General: index.html = index.html" || strings.Join(v.Files, ",") != "docs/mockups/index.html,"+kickoff.ProgressFile {
		t.Fatalf("mockups view: %+v", v)
	}
	if stepStatuses(v) != "done waiting todo todo todo" {
		t.Errorf("steps: %s", stepStatuses(v))
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhaseDiagram); v.Docs[0].Text != "the diagram" {
		t.Fatalf("diagram view: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhaseUseCases); len(v.Docs) != 1 || v.Docs[0].Path != "docs/use-cases/UC-001-book.md" {
		t.Fatalf("use cases view: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhaseStories); len(v.Stories) != 1 || v.Stories[0].Title != "Book a class" {
		t.Fatalf("stories view: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusDone, ""); stepStatuses(v) != "done done done done done" {
		t.Errorf("steps at the end: %s", stepStatuses(v))
	}
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	want := "scaffold\nKickoff: approve description\nKickoff: approve mockup\nKickoff: approve use-case-diagram\nKickoff: approve use-cases"
	if got := p.subjects(); got != want {
		t.Errorf("commits:\n%s", got)
	}
	if got := git(t, p.root, "show", "HEAD~3:"+kickoff.ProductFile); got != product+" Not yet: payments." {
		t.Errorf("the edit on the page was not committed: %q", got)
	}
}

func TestFeedbackRunsTheAgentAgain(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	if code, _ := b.answer(answerFeedback, "  "); code != http.StatusBadRequest {
		t.Fatalf("empty feedback: %d", code)
	}
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	first := b.view
	b.mustAnswer(answerFeedback, "show the seats")
	for b.until(statusRunning, kickoff.PhaseMockup).Agent == "" {
	}
	if v := b.view; v.Agent != kickoff.AgentPrototyper || v.Feedback != oneComment(1, "show the seats") || v.Started == 0 || stepStatuses(v) != "done running todo todo todo" {
		t.Errorf("while the agent runs: %+v", v)
	}
	b.view = first
	if code, _ := b.answer(answerApprove, ""); code != http.StatusConflict {
		t.Errorf("a second answer to the same question: %d", code)
	}
	close(gate)
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	if _, body := b.request("GET", v.MockupsURL+"/", "", "", nil); !strings.HasPrefix(body, "<h1>version 2</h1>") {
		t.Errorf("mockup after the feedback: %s", body)
	}
	if got := p.agents.ran(); got != kickoff.AgentPrototyper+": (none)\n"+kickoff.AgentPrototyper+": "+oneComment(1, "show the seats")+"\n\n"+replyInstructions {
		t.Errorf("agents:\n%s", got)
	}
	if got := p.subjects(); got != "scaffold\ndescription" {
		t.Errorf("feedback committed something:\n%s", got)
	}
}

// oneComment is the feedback of one general comment.
func oneComment(id int, text string) string {
	return fmt.Sprintf("Comment %d, on the mockups as a whole:\n> %s", id, text)
}

func TestFailedAgentShowsItsMessageAndCanBeRetried(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	p.agents.set(func() { p.agents.fail = errors.New("the usage limit is reached") })
	b.mustAnswer(answerFeedback, "show the seats")
	v := b.until(statusFailed, kickoff.PhaseMockup)
	if !strings.Contains(v.Error, "the usage limit is reached") || stepStatuses(v) != "done failed todo todo todo" {
		t.Fatalf("failed view: %+v", v)
	}
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhaseMockup)
	if got := p.agents.ran(); strings.Count(got, kickoff.AgentPrototyper+": "+oneComment(1, "show the seats")) != 2 {
		t.Errorf("the retry must repeat the feedback:\n%s", got)
	}

	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.mustAnswer(answerApprove, "")
	b.until(statusFailed, kickoff.PhaseDiagram)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err == nil || !strings.Contains(err.Error(), "no network") {
		t.Fatalf("the command must end with the failure, got %v", err)
	}
	if got := p.subjects(); got != "scaffold\ndescription\nKickoff: approve mockup" {
		t.Errorf("commits:\n%s", got)
	}
}

// Output that failed validation is not offered for approval: the retry writes
// it again.
func TestInvalidUseCasesAreWrittenAgainOnRetry(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	write(t, p.root, "invalid", "")
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusFailed, kickoff.PhaseUseCases); !strings.Contains(v.Error, "UC-001 has no criteria") {
		t.Fatalf("error: %s", v.Error)
	}
	if err := os.Remove(filepath.Join(p.root, "invalid")); err != nil {
		t.Fatal(err)
	}
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhaseUseCases)
	if got := strings.Count(p.agents.ran(), kickoff.AgentUseCaseWriter); got != 2 {
		t.Errorf("the use case writer ran %d times, want 2", got)
	}
}

func TestStoppingKeepsApprovedStepsAndResumes(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.stop() // the command is stopped, with the page open
	if err := b.ended(); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped command: %v", err)
	}
	ran := p.agents.ran()

	b = p.open()
	if v := b.until(statusWaiting, kickoff.PhaseDiagram); stepStatuses(v) != "done done waiting todo todo" {
		t.Fatalf("resumed at %s", stepStatuses(v))
	}
	if p.agents.ran() != ran {
		t.Errorf("resuming ran an agent again:\n%s", p.agents.ran())
	}
	b.mustAnswer(answerStop, "")
	b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		t.Fatalf("stop on the page: %v", err)
	}
	if got := p.subjects(); got != "scaffold\ndescription\nKickoff: approve mockup" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestChangedFilesAreShownBeforeTheyAreApproved(t *testing.T) {
	p := newProject(t)
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseDescription)
	write(t, p.root, kickoff.ProductFile, product+" Edited in the editor.")
	if code, body := b.answer(answerApprove, product); code != http.StatusBadRequest || !strings.Contains(body, "changed") {
		t.Fatalf("approving old text: %d %s", code, body)
	}
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	if v.Docs[0].Text != product+" Edited in the editor." {
		t.Fatalf("the page still shows %q", v.Docs[0].Text)
	}
	// Stopping saves an edit made on the page, and commits nothing.
	b.mustAnswer(answerStop, product+" Edited on the page.")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(p.root, "docs", "product.md"))
	if err != nil || strings.TrimSpace(string(data)) != product+" Edited on the page." {
		t.Errorf("saved %q (%v)", data, err)
	}
	if got := p.subjects(); got != "scaffold" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestOnlyThePageCanAnswer(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.mockups()
	approve := fmt.Sprintf(`{"ask":%d,"answer":"approve"}`, v.Ask)
	for name, tc := range map[string]struct {
		secret string
		change func(*http.Request)
	}{
		"no secret":        {"", nil},
		"wrong secret":     {strings.Repeat("0", 64), nil},
		"another website":  {b.secret, func(r *http.Request) { r.Header.Set("Origin", "https://example.com") }},
		"a mockup, no key": {"", func(r *http.Request) { r.Header.Set("Origin", v.MockupsURL) }},
		"a mockup":         {b.secret, func(r *http.Request) { r.Header.Set("Origin", v.MockupsURL) }},
		"another host":     {b.secret, func(r *http.Request) { r.Host = "example.com" }},
	} {
		if code, _ := b.request("POST", b.base+"/api/answer", tc.secret, approve, tc.change); code != http.StatusForbidden {
			t.Errorf("%s: answer got %d, want 403", name, code)
		}
		if code, _ := b.request("POST", b.base+"/api/comment", tc.secret, `{"action":"add","text":"hi"}`, tc.change); code != http.StatusForbidden {
			t.Errorf("%s: comment got %d, want 403", name, code)
		}
	}
	if code, _ := b.request("GET", b.base+"/api/state", "", "", nil); code != http.StatusForbidden {
		t.Errorf("state without the secret: %d", code)
	}
	if code, _ := b.request("GET", v.MockupsURL+"/", "", "", func(r *http.Request) { r.Host = "example.com" }); code != http.StatusForbidden {
		t.Errorf("mockups through another host: %d", code)
	}
	if _, body := b.request("GET", b.base+"/", "", "", nil); strings.Contains(body, b.secret) {
		t.Error("the page gives the secret to anyone who opens it")
	}
	if got := p.subjects(); got != "scaffold\ndescription" {
		t.Errorf("a refused answer committed:\n%s", got)
	}
	if !strings.HasPrefix(b.base, "http://127.0.0.1:") || !strings.HasPrefix(v.MockupsURL, "http://127.0.0.1:") || b.base == v.MockupsURL {
		t.Errorf("addresses: %s and %s", b.base, v.MockupsURL)
	}
}

func TestMockupsAddressServesOnlyTheMockups(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.mockups()
	write(t, p.root, "docs/mockups/shop/app.js", "let a;")
	if code, body := b.request("GET", v.MockupsURL+"/shop/app.js", "", "", nil); code != 200 || body != "let a;" {
		t.Errorf("a file in a folder: %d %s", code, body)
	}
	linked := os.Symlink(filepath.Join(p.root, "own.txt"), filepath.Join(p.root, "docs", "mockups", "link.txt")) == nil
	for _, path := range []string{"/../product.md", "/%2e%2e/product.md", "/..%2fproduct.md", "/..%5cproduct.md", "/link.txt", "/C:/Windows/win.ini"} {
		if path == "/link.txt" && !linked {
			t.Log("links are not allowed on this computer: the link case is not checked")
			continue
		}
		code, body := b.request("GET", v.MockupsURL+path, "", "", nil)
		if code == 200 || strings.Contains(body, "yoga") || strings.Contains(body, "mine") {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, _ := b.request("POST", v.MockupsURL+"/index.html", "", "", nil); code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", code)
	}
}

func TestOwnMockupsAreAskedForOnThePage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustAnswer(answerYes, "")
	if v := b.until(statusWaiting, kickoff.PhaseMockup); !v.AskZip || v.MaxZip != maxUpload || v.StartOver {
		t.Fatalf("want the question for a zip: %+v", v)
	}
	b.mustUpload("no zip")
	if v := b.until(statusWaiting, kickoff.PhaseMockup); !v.AskZip || !strings.Contains(v.Notes, "can't be used: the file you picked is not a zip file") {
		t.Fatalf("a refused file must be reported and asked again: %+v", v)
	}
	p.wantNoUpload()
	b.mustUpload(zipOf(t, "home.html", "my own"))
	if v := b.until(statusWaiting, kickoff.PhaseMockup); !strings.Contains(v.Question, "exactly as they are") {
		t.Fatalf("want the question how to use them: %+v", v)
	}
	b.mustAnswer(answerYes, "")
	if v := b.until(statusWaiting, kickoff.PhaseMockup); mockupList(v.Mockups) != "General: home.html = home.html" || p.agents.ran() != "" {
		t.Fatalf("own mockups: %+v; agents %q", v, p.agents.ran())
	}
	p.wantNoUpload()
}

func TestDeletingTheMockupsIsConfirmedOnThePage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	p.opts.Redo, p.opts.FromScratch = kickoff.PhaseMockup, true

	b = p.open()
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	if !strings.Contains(v.Question, "Delete these files (1)") || !strings.Contains(v.Notes, "docs/mockups/index.html") {
		t.Fatalf("want the files and the question: %+v", v)
	}
	b.mustAnswer(answerNo, "")
	b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.root, "docs", "mockups", "index.html")); err != nil {
		t.Fatalf("no must delete nothing: %v", err)
	}

	b = p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustAnswer(answerYes, "")
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustAnswer(answerNo, "") // no own mockups
	b.until(statusFailed, kickoff.PhaseMockup)
	b.mustAnswer(answerRetry, "")
	if v := b.until(statusWaiting, kickoff.PhaseMockup); v.Question != "" || len(v.Mockups) != 1 {
		t.Fatalf("a retry must not ask to delete again: %+v", v)
	}
}

func TestNoCommitMentionsNoCommit(t *testing.T) {
	p := newProject(t)
	p.opts.NoCommit = true
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); v.Commits || len(v.Files) != 0 {
		t.Fatalf("description view: %+v", v)
	}
	b.mustAnswer(answerApprove, product)
	if v := b.mockups(); v.Commits || len(v.Files) != 0 {
		t.Fatalf("mockups view: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := p.subjects(); got != "scaffold" {
		t.Errorf("commits:\n%s", got)
	}
}

// A file added after the list was shown is not committed unseen: kickoff
// refuses the approval, and the page says why it asks again.
func TestAnApprovalCommitsOnlyTheListedFiles(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	write(t, p.root, "docs/mockups/late.txt", "added meanwhile")
	b.mustAnswer(answerApprove, "")
	v := b.until(statusWaiting, kickoff.PhaseDiagram)
	if !strings.Contains(v.Notes, "files changed") || !strings.Contains(strings.Join(v.Files, ","), "late.txt") || strings.Contains(p.subjects(), "use-case-diagram") {
		t.Fatalf("after a late file: %+v", v)
	}
}

// toUseCases approves everything up to the use cases review.
func (b *browser) toUseCases() {
	b.t.Helper()
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseUseCases)
}

func TestFailedStoryDraftsAreWrittenAgainOnRetry(t *testing.T) {
	for name, set := range map[string]func(*fakeAgents){
		"invalid drafts":        func(f *fakeAgents) { f.stories = "no story" },
		"writer failed halfway": func(f *fakeAgents) { f.fail = errors.New("no network") },
	} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			b := p.open()
			b.toUseCases()
			p.agents.set(func() { set(p.agents) })
			b.mustAnswer(answerApprove, "")
			b.until(statusFailed, kickoff.PhaseStories)
			b.mustAnswer(answerRetry, "")
			if v := b.until(statusWaiting, kickoff.PhaseStories); len(v.Stories) != 1 {
				t.Fatalf("stories: %+v", v)
			}
			if got := strings.Count(p.agents.ran(), kickoff.AgentStoryWriter); got != 2 {
				t.Errorf("the story writer ran %d times, want 2", got)
			}
			kept, err := filepath.Glob(filepath.Join(p.root, filepath.FromSlash(kickoff.StoriesDraft)+"-old-*", "001-book.md"))
			if err != nil || len(kept) != 1 {
				t.Errorf("the failed drafts must be kept aside: %v (%v)", kept, err)
			}
		})
	}
}

// Drafts an earlier run left invalid fail before any agent runs.
func TestInvalidDraftsOfAnEarlierRunAreWrittenAgainOnRetry(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.toUseCases()
	write(t, p.root, kickoff.StoriesDraft+"/001-book.md", "no story")
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusFailed, kickoff.PhaseStories); stepStatuses(v) != "done done done done failed" {
		t.Errorf("steps: %s", stepStatuses(v))
	}
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhaseStories)
}

// link makes a folder link: a junction on Windows, which needs no rights.
func link(t *testing.T, target, at string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func TestALinkedMockupsFolderIsNotServed(t *testing.T) {
	for _, linked := range []string{"docs", "docs/mockups"} {
		t.Run(linked, func(t *testing.T) {
			outside, root := t.TempDir(), t.TempDir()
			write(t, outside, "secret.html", "secret")
			write(t, outside, "mockups/secret.html", "secret")
			at := filepath.Join(root, filepath.FromSlash(linked))
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			link(t, outside, at)
			l := kickoff.Layout{Root: root}
			rec := httptest.NewRecorder()
			mockupsHandler(l, "").ServeHTTP(rec, httptest.NewRequest("GET", "/secret.html", nil))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "is a link") {
				t.Errorf("served: %d %s", rec.Code, rec.Body)
			}
			if files, err := mockupFiles(l); err == nil {
				t.Errorf("listed %v", files)
			}
		})
	}
}

// mockupList is the list as the sidebar shows it: "<group>: <file> = <title>".
func mockupList(pages []mockup) string {
	var out []string
	for _, m := range pages {
		out = append(out, m.Group+": "+m.File+" = "+m.Title)
	}
	return strings.Join(out, "\n")
}

func TestMockupsAreListedByTitleAndKindOfUser(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		start string
		want  string
	}{
		"the agent's pages": {
			map[string]string{
				"book.html":     "<!doctype html>\n<!-- actor: Member -->\n<!-- actor: Owner -->\n<title>Book a class</title>",
				"calendar.html": "<!-- external system: Payment provider -->\n<!--ACTOR: member-->\n<TITLE lang=\"en\">\n  Classes &amp;\n  <b>seats</b>\n</TITLE>",
				"index.html":    "<title>Yoga</title>",
				"report.html":   "<!-- actor: Owner, Member --><head><!-- <title>Old</title> --></head><body><svg><title>Icon</title></svg>",
				"screens.html":  "<title>All screens</title>",
				"plain.html":    "<!-- actor: --><title> </title>",
				"style.css":     "",
			},
			"index.html",
			"General: index.html = Yoga\nGeneral: screens.html = All screens\nGeneral: plain.html = plain.html\n" +
				"Member: book.html = Book a class\nMember: calendar.html = Classes & <b>seats</b>\nOwner: report.html = report.html",
		},
		"the user's own images": {
			map[string]string{"b/pay.PNG": "\x89PNG", "a.svg": "<!-- actor: Member --><svg><title>Drawing</title></svg>"},
			"a.svg",
			"General: a.svg = a.svg\nGeneral: b/pay.PNG = b/pay.PNG",
		},
		"the start page belongs to a kind of user": {
			map[string]string{"index.html": "<!-- actor: Member --><title>Home</title>", "logo.png": ""},
			"index.html",
			"General: logo.png = logo.png\nMember: index.html = Home",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for f, content := range tc.files {
				write(t, root, kickoff.MockupsDir+"/"+f, content)
			}
			pages, err := mockupFiles(kickoff.Layout{Root: root})
			if err != nil {
				t.Fatal(err)
			}
			if got := mockupList(pages); got != tc.want {
				t.Errorf("list:\n%s\nwant:\n%s", got, tc.want)
			}
			for _, m := range pages {
				if m.Start != (m.File == tc.start) {
					t.Errorf("%s: start is %v", m.File, m.Start)
				}
			}
		})
	}
}

func TestABrokenServerEndsTheRun(t *testing.T) {
	for i, what := range []string{"the review page", "the mockups"} {
		t.Run(what, func(t *testing.T) {
			var listeners []net.Listener
			listen = func(network, address string) (net.Listener, error) {
				l, err := net.Listen(network, address)
				listeners = append(listeners, l)
				return l, err
			}
			defer func() { listen = net.Listen }()
			b := describedProject(t).open()
			b.until(statusWaiting, kickoff.PhaseMockup)
			listeners[i].Close()
			if err := b.ended(); err == nil || !strings.Contains(err.Error(), "server of "+what+" stopped working") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// history is what the page shows for a step; "" is what belongs to no step.
func history(t *testing.T, v view, ph kickoff.Phase) string {
	t.Helper()
	var out []string
	last := int64(1)
	for _, e := range v.Log {
		if e.At < last {
			t.Errorf("out of order, or without a time: %+v", e)
		}
		last = e.At
		if e.Phase == ph {
			out = append(out, map[bool]string{true: "ERROR "}[e.Error]+e.Text)
		}
	}
	return strings.Join(out, "\n")
}

// inOrder checks that text holds every want, one after the other.
func inOrder(t *testing.T, text string, want ...string) {
	t.Helper()
	rest := text
	for _, w := range want {
		_, after, ok := strings.Cut(rest, w)
		if !ok {
			t.Fatalf("no %q in its place in:\n%s", w, text)
		}
		rest = after
	}
}

func TestEachStepHasItsOwnHistory(t *testing.T) {
	p := newProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerDescribe, product)
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	v := b.mockups()
	if got := history(t, v, kickoff.PhaseDiagram); got != "" {
		t.Errorf("a step that did not start has a history:\n%s", got)
	}
	p.agents.set(func() { p.agents.fail = errors.New("the usage limit is reached") })
	b.mustAnswer(answerFeedback, "show the seats")
	b.until(statusFailed, kickoff.PhaseMockup)
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustAnswer(answerApprove, "")
	v = b.until(statusWaiting, kickoff.PhaseDiagram)

	inOrder(t, history(t, v, kickoff.PhaseDescription), "Wrote docs/product.md", "Committing the approved description", "Committed ")
	mockup := history(t, v, kickoff.PhaseMockup)
	inOrder(t, mockup, "Running the "+kickoff.AgentPrototyper, "The "+kickoff.AgentPrototyper+" agent finished.", "your feedback: Comment 1", "> show the seats",
		"ERROR the usage limit is reached", "your feedback: Comment 1", "> show the seats", "agent finished.", "Approved mockup", "Committed ")
	if n := strings.Count(mockup, "agent finished."); n != 2 {
		t.Errorf("%d runs finished, want 2 of 3:\n%s", n, mockup)
	}
	diagram := history(t, v, kickoff.PhaseDiagram)
	inOrder(t, diagram, "Running the "+kickoff.AgentDiagramWriter, "agent finished.")
	if strings.Contains(diagram, "mockup agent") || strings.Contains(mockup, kickoff.AgentDiagramWriter) {
		t.Errorf("mixed steps:\n%s\n---\n%s", mockup, diagram)
	}
	if got := history(t, v, ""); got != "" {
		t.Errorf("belongs to no step:\n%s", got)
	}
	if v.Steps[1].ApprovedBy != "" {
		t.Errorf("approved in this run, shown as earlier: %+v", v.Steps[1])
	}
	if out := p.opts.Stdout.(*bytes.Buffer).String(); strings.Contains(out, "agent finished") {
		t.Errorf("the terminal output changed:\n%s", out)
	}
}

func TestAnEarlierApprovalSaysWhoAndWhen(t *testing.T) {
	p := newProject(t)
	p.opts.NoCommit = true // the progress file then records the description too
	p.opts.Now = func() time.Time { return time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC) }
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	b.mockups()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}

	p.opts.Now = nil
	b = p.open()
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	v := b.until(statusWaiting, kickoff.PhaseUseCases)
	for i, want := range []string{"tester 2026-05-04T10:00:00Z", "tester 2026-05-04T10:00:00Z", " ", " ", " "} {
		if got := v.Steps[i].ApprovedBy + " " + v.Steps[i].ApprovedAt; got != want {
			t.Errorf("%s: approved earlier by %q, want %q", v.Steps[i].Title, got, want)
		}
	}
	if got := history(t, v, kickoff.PhaseMockup); got != "" {
		t.Errorf("nothing happened at the mockups in this run:\n%s", got)
	}
}

// The mockups changed between the runs, so the diagram is only done again once
// they are approved again: by its approval of the earlier run.
func TestAnEarlierApprovalCountsAfterAnEarlierStepIsApprovedAgain(t *testing.T) {
	p := describedProject(t)
	p.opts.Now = func() time.Time { return time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC) }
	b := p.open()
	b.toUseCases()
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	write(t, p.root, "docs/mockups/index.html", "edited")

	p.opts.Now = nil
	b = p.open()
	if v := b.until(statusWaiting, kickoff.PhaseMockup); v.Steps[2].Status != "todo" {
		t.Fatalf("the diagram must wait for the mockups: %+v", v.Steps[2])
	}
	b.mustAnswer(answerApprove, "")
	v := b.until(statusWaiting, kickoff.PhaseUseCases)
	if d := v.Steps[2]; d.Status != "done" || d.ApprovedBy != "tester" || d.ApprovedAt != "2026-05-04T10:00:00Z" {
		t.Errorf("the diagram's earlier approval is not shown: %+v", d)
	}
	if m := v.Steps[1]; m.ApprovedBy != "" {
		t.Errorf("approved in this run, shown as earlier: %+v", m)
	}
}

func TestWhatIsLeftToDoIsShownAtTheEnd(t *testing.T) {
	for _, noCommit := range []bool{false, true} {
		t.Run(fmt.Sprintf("no commit %v", noCommit), func(t *testing.T) {
			p := describedProject(t)
			p.opts.NoCommit = true
			b := p.open()
			b.toUseCases()
			b.mustAnswer(answerApprove, "")
			b.until(statusWaiting, kickoff.PhaseStories)
			b.mustAnswer(answerStop, "")
			if err := b.ended(); err != nil {
				t.Fatal(err)
			}
			p.opts.NoCommit = noCommit
			b = p.open()
			b.until(statusWaiting, kickoff.PhaseStories)
			b.mustAnswer(answerApprove, "")
			v := b.until(statusDone, "")
			left := history(t, v, "")
			inOrder(t, left, "All kickoff phases are done")
			if noCommit {
				left = strings.Join(v.Files, "\n")
			} else {
				inOrder(t, left, "Commit these files yourself")
			}
			inOrder(t, left, "docs/mockups/index.html", kickoff.ProgressFile)
			inOrder(t, history(t, v, kickoff.PhaseStories), "Created 1 Book a class")
			if err := b.ended(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStepsAreShownWhenNothingWasAsked(t *testing.T) {
	p := describedProject(t)
	p.opts.Mockups = filepath.Join(p.root, "nowhere")
	b := p.open()
	if v := b.until(statusFailed, ""); stepStatuses(v) != "done todo todo todo todo" {
		t.Errorf("steps: %q", stepStatuses(v))
	}
}

// TestPage runs each testdata/*.test.js: the real page/app.js under node, with
// the small document of testdata/dom.js.
func TestPage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("the page's tests need node: %v", err)
		}
		t.Skipf("the page's tests did not run, they need node: %v", err)
	}
	files, err := filepath.Glob(filepath.Join("testdata", "*.test.js"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no page tests found (%v)", err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if out, err := exec.CommandContext(ctx, node, f).CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

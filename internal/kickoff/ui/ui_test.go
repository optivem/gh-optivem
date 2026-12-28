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
	"github.com/optivem/gh-optivem/internal/spec"
)

const (
	product   = "A booking site for small yoga studios where members book and cancel classes."
	narrative = "---\nid: UC-001\ntitle: Book Class\n---\n\n# UC-001 Book Class\n\n- UC-001.1: A class is booked.\n"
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
// wrote its output. A stopped one writes nothing.
type fakeAgents struct {
	t       *testing.T
	root    string
	mu      sync.Mutex
	runs    []string // "<agent>: <feedback>"
	fail    error
	gate    chan struct{} // when set, an agent runs until it is closed
	short   string        // what the agent of the short narrative writes
	replies string        // what the agent answers to the messages
	linger  chan struct{} // when set, a stopped run ends only when it is closed
	finish  bool          // a stopped run gets to its end after all
	live    *liveAgent    // when set, the next run takes messages while it works
	idle    bool          // the next run changes no file of its step
	remove  string        // a prototype the prototype agent deletes
	context string        // the system context its agent writes, instead of contextFile
	// recognized is the list of use cases that is recognized in own mockups; ""
	// writes none.
	recognized string
}

func (f *fakeAgents) Run(ctx context.Context, name string, vars map[string]string) error {
	f.mu.Lock()
	f.runs = append(f.runs, name+": "+vars["feedback"])
	n, err, gate := len(f.runs), f.fail, f.gate
	replies, remove, live, linger, finish, systemContext := f.replies, f.remove, f.live, f.linger, f.finish, f.context
	recognized, idle := f.recognized, f.idle
	f.fail, f.replies, f.remove, f.live, f.linger, f.finish, f.idle = nil, "", "", nil, nil, false, false
	f.mu.Unlock()
	if live != nil {
		live.input = kickoff.InputOf(ctx)
		live.input.Open(live)
		defer live.input.Close()
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			if linger != nil {
				<-linger
			}
			if !finish {
				return ctx.Err()
			}
		}
	}
	if replies != "" {
		write(f.t, f.root, kickoff.AgentReplies, replies)
	}
	if idle {
		return err
	}
	switch name {
	case kickoff.AgentDescriber:
		write(f.t, f.root, kickoff.DescriptionDraft, descriptionDraft)
	case kickoff.AgentContextWriter:
		if systemContext == "" {
			systemContext = contextFile
		}
		write(f.t, f.root, kickoff.Layout{}.ContextFile(), systemContext)
	case kickoff.AgentShortWriter:
		write(f.t, f.root, shortNarrativeFile, fmt.Sprintf("%s\nVersion %d.\n", f.short, n))
	case kickoff.AgentPrototyper:
		if vars["use-case"] != "" { // the mockup of one use case
			write(f.t, f.root, "docs/prototype/book.html", fmt.Sprintf("<h1>version %d</h1>", n))
			write(f.t, f.root, kickoff.RoutesFile, strings.Replace(goodRoutes, "index.html", "book.html", 1))
			break
		}
		write(f.t, f.root, "docs/prototype/index.html", fmt.Sprintf("<h1>version %d</h1>", n))
		if _, err := os.Stat(filepath.Join(f.root, kickoff.RoutesFile)); err != nil {
			write(f.t, f.root, kickoff.RoutesFile, goodRoutes)
		}
		if remove != "" {
			if err := os.Remove(filepath.Join(f.root, "docs", "prototype", remove)); err != nil {
				f.t.Error(err)
			}
		}
	case kickoff.AgentRecognizer:
		if recognized != "" {
			write(f.t, f.root, kickoff.RoutesFile, recognized)
		}
	case kickoff.AgentDiagramWriter:
		write(f.t, f.root, "docs/use-cases/use-cases.md", useCaseList)
	case kickoff.AgentUseCaseWriter:
		write(f.t, f.root, narrativeFile, fmt.Sprintf("%s\nVersion %d.\n", narrative, n))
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
		Layout: kickoff.Layout{Root: root}, Stdout: &bytes.Buffer{}, Agents: fa,
		Commits: kickoff.GitCommitter{Root: root}, User: "tester",
	}}
}

// useCaseList is what the agent of the diagram writes, and diagram what kickoff
// makes of it.
const useCaseList = "| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Book Class | Classes | Member | None |\n"

var diagram = spec.ParseUseCaseList(useCaseList).Render(spec.ParseSystemContext(contextFile))

// editedDiagram is the diagram after a change by hand of its list.
var editedDiagram = spec.ParseUseCaseList(strings.Replace(useCaseList, "Book Class", "Book a Class", 1)).Render(spec.ParseSystemContext(contextFile))

// contextFile is a system context whose user is in every stand-in output.
var contextFile = spec.SystemContext{Users: []spec.SystemContextEntry{{Name: "Member", What: "books classes"}}}.Render()

// describedProject is one whose description, system context and use case diagram
// are approved and committed, and whose user chose the full prototype.
func describedProject(t *testing.T) *project {
	p := projectAtContext(t)
	write(t, p.root, p.opts.Layout.DiagramFile(), diagram)
	full := true
	p.approved(&full, kickoff.PhaseContext, kickoff.PhaseDiagram)
	return p
}

// projectAtDiagram is one whose description and system context are approved.
func projectAtDiagram(t *testing.T) *project {
	p := projectAtContext(t)
	p.approved(nil, kickoff.PhaseContext)
	return p
}

// approved commits the approval of phases, and whether to make the full prototype.
func (p *project) approved(full *bool, phases ...kickoff.Phase) {
	t, l := p.t, p.opts.Layout
	t.Helper()
	prog, err := kickoff.LoadProgress(l)
	if err != nil {
		t.Fatal(err)
	}
	prog.FullPrototype = full
	for _, ph := range phases {
		if err := prog.Approve(l, ph, "tester", time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	git(t, p.root, "add", "-A")
	git(t, p.root, "commit", "-q", "--amend", "--no-edit")
}

// projectAtContext is one whose system context is made and not approved.
func projectAtContext(t *testing.T) *project {
	p := projectWithoutContext(t)
	write(t, p.root, p.opts.Layout.ContextFile(), contextFile)
	return p
}

// projectWithoutContext is a new product whose description is approved and
// committed.
func projectWithoutContext(t *testing.T) *project {
	p := newProject(t)
	write(t, p.root, kickoff.ProductFile, product)
	existing := false
	if err := (&kickoff.Progress{ExistingSystem: &existing}).Save(p.opts.Layout); err != nil {
		t.Fatal(err)
	}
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
	agents *fakeAgents
	done   chan error
	stop   context.CancelFunc
}

func (p *project) open() *browser {
	ctx, cancel := context.WithCancel(context.Background())
	b := &browser{t: p.t, agents: p.agents, done: make(chan error, 1), stop: cancel}
	url := make(chan string, 1)
	over := make(chan struct{})
	go func() {
		defer close(over)
		b.done <- Run(ctx, p.opts, Browser{Open: func(u string) error { url <- u; return nil }, Required: true})
	}()
	p.endWithTheTest(cancel, over)
	b.base, b.secret, _ = strings.Cut(<-url, "/#")
	return b
}

// endWithTheTest cancels kickoff when the test ends and waits until it is over:
// it may still write to the project's folder, which is removed next.
func (p *project) endWithTheTest(cancel context.CancelFunc, over <-chan struct{}) {
	p.t.Cleanup(func() {
		cancel()
		select {
		case <-over:
		case <-time.After(30 * time.Second):
			p.t.Error("kickoff did not end within 30 s of being cancelled")
		}
	})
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

// prototype goes to the first review of the full prototype: no own ones, and the
// system context and the diagram as the agents made them.
func (b *browser) prototype() view {
	b.t.Helper()
	for {
		switch v := b.until(statusWaiting, ""); {
		case strings.Contains(v.Question, "mockups of your own"):
			b.mustAnswer(answerNo, "")
		case v.Question == kickoff.FullPrototypeQuestion:
			b.mustAnswer(answerYes, "")
		case v.Phase == kickoff.PhasePrototype:
			return v
		case (v.Phase == kickoff.PhaseContext || v.Phase == kickoff.PhaseDiagram) && v.Question == "":
			b.mustAnswer(answerApprove, "")
		default:
			b.t.Fatalf("on the way to the prototype: %+v", v)
		}
	}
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
	b.newProduct()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); !v.Describe || stepStatuses(v) != "waiting todo todo" {
		t.Fatalf("first view: %+v", v)
	}
	if code, body := b.answer(answerDescribe, "tiny"); code != http.StatusBadRequest || !strings.Contains(body, "too short") {
		t.Fatalf("a short description: %d %s", code, body)
	}
	b.mustAnswer(answerDescribe, product)

	v := b.until(statusWaiting, kickoff.PhaseDescription)
	if len(v.Docs) != 1 || strings.TrimSpace(v.Docs[0].Text) != product || !v.Commits || strings.Join(v.Files, ",") != kickoff.ProductFile+","+kickoff.ProgressFile {
		t.Fatalf("description view: %+v", v)
	}
	b.mustAnswer(answerApprove, product+" Not yet: payments.")

	if v = b.toDiagram(); v.Docs[0].Text != diagram || len(v.Written) != 0 || stepStatuses(v) != "done done waiting" {
		t.Fatalf("diagram view: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Question != kickoff.FullPrototypeQuestion {
		t.Fatalf("want the question about the full prototype: %+v", v)
	}
	v = b.prototype()
	if prototypeList(v.Prototype) != "General: index.html = index.html" || strings.Join(v.Files, ",") != "docs/prototype/index.html,"+kickoff.RoutesFile+","+kickoff.ProgressFile {
		t.Fatalf("prototype view: %+v", v)
	}
	if stepStatuses(v) != "done done done waiting" {
		t.Errorf("steps: %s", stepStatuses(v))
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusDone, ""); stepStatuses(v) != "done done done done" {
		t.Errorf("steps at the end: %s", stepStatuses(v))
	}
	if v.Next == nil || v.Next.Command != "gh optivem use-case UC-001" {
		t.Errorf("next: %+v", v.Next)
	}
	b.close()
	want := "scaffold\nKickoff: approve description\nKickoff: approve system-context\nKickoff: approve use-case-diagram\nKickoff: approve prototype"
	if got := p.subjects(); got != want {
		t.Errorf("commits:\n%s", got)
	}
	if got := git(t, p.root, "show", "HEAD~3:"+kickoff.ProductFile); got != product+" Not yet: payments." {
		t.Errorf("the edit on the page was not committed: %q", got)
	}
}

// Without the full prototype kickoff is complete, and it can be added later.
func TestTheFullPrototypeIsLeftOutAndAddedOnThePage(t *testing.T) {
	p := projectAtDiagram(t)
	b := p.open()
	b.toDiagram()
	v := b.leaveOut()
	if stepStatuses(v) != "done done done" || !v.Reopen || v.Next == nil || strings.Contains(p.agents.ran(), kickoff.AgentPrototyper) {
		t.Errorf("without it: %+v", v)
	}
	if got := p.subjects(); !strings.HasSuffix(got, "Kickoff: approve use-case-diagram\nKickoff: leave out the full prototype") {
		t.Errorf("commits:\n%s", got)
	}
	if code, _ := b.request("GET", b.base+"/api/step?phase=prototype", b.secret, "", nil); code != http.StatusNotFound {
		t.Errorf("the prototype that was left out: %d", code)
	}
	b.mustAnswer(answerOver, "")
	if v = b.prototype(); stepStatuses(v) != "done done done waiting" || len(v.Prototype) != 1 {
		t.Errorf("added: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.close()
}

func TestAMessageRunsTheAgentAgain(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	if code, _ := b.post(messageRequest{Action: messageSend, Text: "  "}); code != http.StatusBadRequest {
		t.Fatalf("an empty message: %d", code)
	}
	if code, _ := b.answer("feedback", "x"); code != http.StatusBadRequest {
		t.Fatalf("feedback without a message: %d", code)
	}
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	first := b.view
	b.send("show the seats")
	for b.until(statusRunning, kickoff.PhasePrototype).Agent == "" {
	}
	if v := b.view; v.Agent != kickoff.AgentPrototyper || messages(v) != "1 sending: show the seats" || v.Started == 0 || stepStatuses(v) != "done done done running" {
		t.Errorf("while the agent runs: %+v", v)
	}
	b.view = first
	if code, _ := b.answer(answerApprove, ""); code != http.StatusConflict {
		t.Errorf("a second answer to the same question: %d", code)
	}
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if _, body := b.request("GET", v.PrototypeURL+"/", "", "", nil); !strings.HasPrefix(body, "<h1>version 2</h1>") {
		t.Errorf("prototype after the feedback: %s", body)
	}
	if got := p.agents.ran(); got != kickoff.AgentPrototyper+": (none)\n"+kickoff.AgentPrototyper+": "+oneMessage(1, "show the seats")+"\n\n"+replyInstructions {
		t.Errorf("agents:\n%s", got)
	}
	if got := p.subjects(); got != "scaffold\ndescription" {
		t.Errorf("feedback committed something:\n%s", got)
	}
}

// oneMessage is the feedback of one message about the prototype.
func oneMessage(id int, text string) string {
	return fmt.Sprintf("Message %d, on the prototype as a whole:\n> %s", id, text)
}

func TestFailedAgentShowsItsMessageAndCanBeRetried(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	p.agents.set(func() { p.agents.fail = errors.New("the usage limit is reached") })
	b.send("show the seats")
	v := b.until(statusFailed, kickoff.PhasePrototype)
	if !strings.Contains(v.Error, "the usage limit is reached") || stepStatuses(v) != "done done done failed" {
		t.Fatalf("failed view: %+v", v)
	}
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhasePrototype)
	if got := p.agents.ran(); strings.Count(got, kickoff.AgentPrototyper+": "+oneMessage(1, "show the seats")) != 2 {
		t.Errorf("the retry must repeat the feedback:\n%s", got)
	}

	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.send("and faster")
	b.until(statusFailed, kickoff.PhasePrototype)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err == nil || !strings.Contains(err.Error(), "no network") {
		t.Fatalf("the command must end with the failure, got %v", err)
	}
	if got := p.subjects(); got != "scaffold\ndescription" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestStoppingKeepsApprovedStepsAndResumes(t *testing.T) {
	p := projectAtDiagram(t)
	b := p.open()
	b.toDiagram()
	b.choosePrototype()
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.stop() // the command is stopped, with the page open
	if err := b.ended(); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped command: %v", err)
	}
	ran := p.agents.ran()

	b = p.open()
	if v := b.until(statusWaiting, kickoff.PhasePrototype); stepStatuses(v) != "done done done waiting" {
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
	if got := p.subjects(); got != "scaffold\ndescription\nKickoff: approve use-case-diagram" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestChangedFilesAreShownBeforeTheyAreApproved(t *testing.T) {
	p := newProject(t)
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.newProduct()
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
	v := b.prototype()
	approve := fmt.Sprintf(`{"ask":%d,"answer":"approve"}`, v.Ask)
	for name, tc := range map[string]struct {
		secret string
		change func(*http.Request)
	}{
		"no secret":           {"", nil},
		"wrong secret":        {strings.Repeat("0", 64), nil},
		"another website":     {b.secret, func(r *http.Request) { r.Header.Set("Origin", "https://example.com") }},
		"a prototype, no key": {"", func(r *http.Request) { r.Header.Set("Origin", v.PrototypeURL) }},
		"a prototype":         {b.secret, func(r *http.Request) { r.Header.Set("Origin", v.PrototypeURL) }},
		"another host":        {b.secret, func(r *http.Request) { r.Host = "example.com" }},
	} {
		if code, _ := b.request("POST", b.base+"/api/answer", tc.secret, approve, tc.change); code != http.StatusForbidden {
			t.Errorf("%s: answer got %d, want 403", name, code)
		}
		if code, _ := b.request("POST", b.base+"/api/message", tc.secret, `{"action":"send","text":"hi"}`, tc.change); code != http.StatusForbidden {
			t.Errorf("%s: message got %d, want 403", name, code)
		}
		if code, _ := b.request("POST", b.base+"/api/halt", tc.secret, "", tc.change); code != http.StatusForbidden {
			t.Errorf("%s: halt got %d, want 403", name, code)
		}
	}
	if code, _ := b.request("GET", b.base+"/api/state", "", "", nil); code != http.StatusForbidden {
		t.Errorf("state without the secret: %d", code)
	}
	if code, _ := b.request("GET", v.PrototypeURL+"/", "", "", func(r *http.Request) { r.Host = "example.com" }); code != http.StatusForbidden {
		t.Errorf("prototype through another host: %d", code)
	}
	if _, body := b.request("GET", b.base+"/", "", "", nil); strings.Contains(body, b.secret) {
		t.Error("the page gives the secret to anyone who opens it")
	}
	if got := p.subjects(); got != "scaffold\ndescription" {
		t.Errorf("a refused answer committed:\n%s", got)
	}
	if !strings.HasPrefix(b.base, "http://127.0.0.1:") || !strings.HasPrefix(v.PrototypeURL, "http://127.0.0.1:") || b.base == v.PrototypeURL {
		t.Errorf("addresses: %s and %s", b.base, v.PrototypeURL)
	}
}

func TestPrototypeAddressServesOnlyThePrototype(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.prototype()
	write(t, p.root, "docs/prototype/shop/app.js", "let a;")
	if code, body := b.request("GET", v.PrototypeURL+"/shop/app.js", "", "", nil); code != 200 || body != "let a;" {
		t.Errorf("a file in a folder: %d %s", code, body)
	}
	linked := os.Symlink(filepath.Join(p.root, "own.txt"), filepath.Join(p.root, "docs", "prototype", "link.txt")) == nil
	for _, path := range []string{"/../product.md", "/%2e%2e/product.md", "/..%2fproduct.md", "/..%5cproduct.md", "/link.txt", "/C:/Windows/win.ini"} {
		if path == "/link.txt" && !linked {
			t.Log("links are not allowed on this computer: the link case is not checked")
			continue
		}
		code, body := b.request("GET", v.PrototypeURL+path, "", "", nil)
		if code == 200 || strings.Contains(body, "yoga") || strings.Contains(body, "mine") {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	if code, _ := b.request("POST", v.PrototypeURL+"/index.html", "", "", nil); code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", code)
	}
}

func TestOwnMockupsAreAskedForOnThePage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerYes, "")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); !v.AskZip || v.MaxZip != maxUpload || v.StartOver {
		t.Fatalf("want the question for a zip: %+v", v)
	}
	b.mustUpload("no zip")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); !v.AskZip || !strings.Contains(v.Notes, "can't be used: the file you picked is not a zip file") {
		t.Fatalf("a refused file must be reported and asked again: %+v", v)
	}
	p.wantNoUpload()
	b.mustUpload(zipOf(t, "home.html", "my own"))
	if v := b.until(statusWaiting, kickoff.PhasePrototype); !strings.Contains(v.Question, "exactly as they are") {
		t.Fatalf("want the question how to use them: %+v", v)
	}
	b.mustAnswer(answerYes, "")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); v.Question != "" || !strings.Contains(strings.Join(v.Files, ","), "docs/prototype/home.html") || prototypeList(v.Prototype) != "General: home.html = home.html" || strings.Contains(p.agents.ran(), kickoff.AgentPrototyper) {
		t.Fatalf("own mockups: %+v; agents %q", v, p.agents.ran())
	}
	p.wantNoUpload()
}

func TestDeletingThePrototypeIsConfirmedOnThePage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	p.opts.Redo, p.opts.FromScratch = kickoff.PhasePrototype, true

	b = p.open()
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if !strings.Contains(v.Question, "Delete these files (2)") || !strings.Contains(v.Notes, "docs/prototype/index.html") {
		t.Fatalf("want the files and the question: %+v", v)
	}
	b.mustAnswer(answerNo, "")
	b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.root, "docs", "prototype", "index.html")); err != nil {
		t.Fatalf("no must delete nothing: %v", err)
	}

	b = p.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerYes, "")
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerNo, "") // no own mockups
	b.until(statusFailed, kickoff.PhasePrototype)
	b.mustAnswer(answerRetry, "")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); v.Question != "" || len(v.Prototype) != 1 {
		t.Fatalf("a retry must not ask to delete again: %+v", v)
	}
}

func TestNoCommitMentionsNoCommit(t *testing.T) {
	p := newProject(t)
	p.opts.NoCommit = true
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.newProduct()
	if v := b.until(statusWaiting, kickoff.PhaseDescription); v.Commits || len(v.Files) != 0 {
		t.Fatalf("description view: %+v", v)
	}
	b.mustAnswer(answerApprove, product)
	if v := b.prototype(); v.Commits || len(v.Files) != 0 {
		t.Fatalf("prototype view: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	if got := p.subjects(); got != "scaffold" {
		t.Errorf("commits:\n%s", got)
	}
}

// A file added after the list was shown is not committed unseen: the page shows
// the new version first, then kickoff refuses the approval of the old list, and
// the page says why it asks again.
func TestAnApprovalCommitsOnlyTheListedFiles(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	write(t, p.root, "docs/prototype/late.txt", "added meanwhile")
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "files changed") {
		t.Fatalf("approved: %d %s", code, body)
	}
	b.refresh()
	b.mustAnswer(answerApprove, "")
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if !strings.Contains(v.Notes, "files changed") || !strings.Contains(strings.Join(v.Files, ","), "late.txt") || strings.Contains(p.subjects(), "approve") {
		t.Fatalf("after a late file: %+v", v)
	}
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

func TestALinkedPrototypeFolderIsNotServed(t *testing.T) {
	for _, linked := range []string{"docs", "docs/prototype"} {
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
			prototypeHandler(l, "").ServeHTTP(rec, httptest.NewRequest("GET", "/secret.html", nil))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "is a link") {
				t.Errorf("served: %d %s", rec.Code, rec.Body)
			}
			if files, err := prototypePages(l); err == nil {
				t.Errorf("listed %v", files)
			}
		})
	}
}

// prototypeList is the list as the sidebar shows it: "<group>: <file> = <title>".
func prototypeList(pages []prototypePage) string {
	var out []string
	for _, m := range pages {
		out = append(out, m.Group+": "+m.File+" = "+m.Title)
	}
	return strings.Join(out, "\n")
}

func TestPrototypeAreListedByTitleAndKindOfUser(t *testing.T) {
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
				write(t, root, kickoff.PrototypeDir+"/"+f, content)
			}
			pages, err := prototypePages(kickoff.Layout{Root: root})
			if err != nil {
				t.Fatal(err)
			}
			if got := prototypeList(pages); got != tc.want {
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
	for i, what := range []string{"the review page", "the prototype"} {
		t.Run(what, func(t *testing.T) {
			var listeners []net.Listener
			listen = func(network, address string) (net.Listener, error) {
				l, err := net.Listen(network, address)
				listeners = append(listeners, l)
				return l, err
			}
			defer func() { listen = net.Listen }()
			b := describedProject(t).open()
			b.until(statusWaiting, kickoff.PhasePrototype)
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
	b.newProduct()
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerDescribe, product)
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	v := b.toDiagram()
	if got := history(t, v, kickoff.PhasePrototype); got != "" {
		t.Errorf("a step that did not start has a history:\n%s", got)
	}
	p.agents.set(func() { p.agents.fail = errors.New("the usage limit is reached") })
	b.send("show the seats")
	b.until(statusFailed, kickoff.PhaseDiagram)
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.choosePrototype()
	v = b.until(statusWaiting, kickoff.PhasePrototype)

	inOrder(t, history(t, v, kickoff.PhaseDescription), "Wrote docs/product.md", "Committing the approved description", "Committed ")
	diagram := history(t, v, kickoff.PhaseDiagram)
	inOrder(t, diagram, "Running the "+kickoff.AgentDiagramWriter, "The "+kickoff.AgentDiagramWriter+" agent finished.", "your feedback: Message 1", "> show the seats",
		"ERROR the usage limit is reached", "your feedback: Message 1", "> show the seats", "agent finished.", "Approved use-case-diagram", "Committed ")
	if n := strings.Count(diagram, "agent finished."); n != 2 {
		t.Errorf("%d runs finished, want 2 of 3:\n%s", n, diagram)
	}
	prototype := history(t, v, kickoff.PhasePrototype)
	inOrder(t, prototype, "Running the "+kickoff.AgentPrototyper, "agent finished.")
	if strings.Contains(diagram, kickoff.AgentPrototyper) || strings.Contains(prototype, kickoff.AgentDiagramWriter) {
		t.Errorf("mixed steps:\n%s\n---\n%s", prototype, diagram)
	}
	if got := history(t, v, ""); got != "" {
		t.Errorf("belongs to no step:\n%s", got)
	}
	if v.Steps[2].ApprovedBy != "" {
		t.Errorf("approved in this run, shown as earlier: %+v", v.Steps[2])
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
	b.newProduct()
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	b.toDiagram()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhasePrototype) // whether to make the full prototype
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}

	p.opts.Now = nil
	b = p.open()
	b.prototype()
	b.mustAnswer(answerApprove, "")
	v := b.until(statusDone, "")
	for i, want := range []string{"tester 2026-05-04T10:00:00Z", "tester 2026-05-04T10:00:00Z", "tester 2026-05-04T10:00:00Z", " "} {
		if got := v.Steps[i].ApprovedBy + " " + v.Steps[i].ApprovedAt; got != want {
			t.Errorf("%s: approved earlier by %q, want %q", v.Steps[i].Title, got, want)
		}
	}
	if got := history(t, v, kickoff.PhaseDiagram); got != "" {
		t.Errorf("nothing happened at the diagram in this run:\n%s", got)
	}
}

// The description changed between the runs. The later steps keep their approvals
// of the earlier run once it is approved again.
func TestAnEarlierApprovalCountsAfterAnEarlierStepIsApprovedAgain(t *testing.T) {
	p := newProject(t)
	p.opts.NoCommit = true
	p.opts.Now = func() time.Time { return time.Date(2026, 5, 4, 10, 0, 0, 0, time.UTC) }
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.newProduct()
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	b.prototype()
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.close()
	write(t, p.root, kickoff.ProductFile, product+" Edited.")

	p.opts.Now = nil
	b = p.open()
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	v = b.until(statusDone, "")
	if d := v.Steps[3]; d.Status != "done" || d.ApprovedBy != "tester" || d.ApprovedAt != "2026-05-04T10:00:00Z" {
		t.Errorf("the prototype's earlier approval is not shown: %+v", d)
	}
	if m := v.Steps[0]; m.ApprovedBy != "" {
		t.Errorf("approved in this run, shown as earlier: %+v", m)
	}
}

func TestWhatIsLeftToDoIsShownAtTheEnd(t *testing.T) {
	for _, noCommit := range []bool{false, true} {
		t.Run(fmt.Sprintf("no commit %v", noCommit), func(t *testing.T) {
			p := describedProject(t)
			p.opts.NoCommit = true
			b := p.open()
			b.prototype()
			b.mustAnswer(answerApprove, "")
			b.until(statusDone, "")
			b.close()
			p.opts.NoCommit = noCommit
			b = p.open()
			v := b.until(statusDone, "")
			left := history(t, v, "")
			inOrder(t, left, "Kickoff is done")
			if noCommit {
				left = strings.Join(v.Files, "\n")
			} else {
				inOrder(t, left, "Commit these files yourself")
			}
			inOrder(t, left, "docs/prototype/index.html", kickoff.ProgressFile)
			b.close()
		})
	}
}

// toDiagram approves everything up to the review of the diagram.
func (b *browser) toDiagram() view {
	b.t.Helper()
	for {
		v := b.until(statusWaiting, "")
		if v.Phase == kickoff.PhaseDiagram {
			return v
		}
		if v.Phase != kickoff.PhaseContext {
			b.t.Fatalf("on the way to the diagram: %+v", v)
		}
		b.mustAnswer(answerApprove, "")
	}
}

// choosePrototype approves the diagram, chooses the full prototype and has no own
// mockups, so its agent starts.
func (b *browser) choosePrototype() {
	b.t.Helper()
	b.mustAnswer(answerApprove, "")
	for _, answer := range []string{answerYes, answerNo} {
		if v := b.until(statusWaiting, kickoff.PhasePrototype); v.Question == "" {
			b.t.Fatalf("no question before the prototype: %+v", v)
		}
		b.mustAnswer(answer, "")
	}
}

// leaveOut approves the diagram and makes no full prototype.
func (b *browser) leaveOut() view {
	b.t.Helper()
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); v.Question != kickoff.FullPrototypeQuestion {
		b.t.Fatalf("want the question about the full prototype: %+v", v)
	}
	b.mustAnswer(answerNo, "")
	return b.until(statusDone, "")
}

func TestTheDiagramNamesTheUseCasesThatAreWritten(t *testing.T) {
	p := projectAtDiagram(t)
	write(t, p.root, "docs/use-cases/UC-001-book.md", narrative)
	b := p.open()
	v := b.toDiagram()
	if strings.Join(v.Written, ",") != "docs/use-cases/UC-001-book.md" || len(v.Docs) != 1 {
		t.Errorf("diagram view: %+v", v)
	}
	if v = b.leaveOut(); v.Next == nil || !strings.Contains(v.Next.Text, "not approved") {
		t.Errorf("next: %+v", v.Next)
	}
}

func TestStepsAreShownWhenNothingWasAsked(t *testing.T) {
	p := describedProject(t)
	p.opts.Mockups = filepath.Join(p.root, "nowhere")
	b := p.open()
	if v := b.until(statusFailed, ""); stepStatuses(v) != "done done done todo" {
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

// A stop before anything is made takes the yes to the full prototype back.
func TestAStopAtTheOwnMockupsTakesTheFullPrototypeBack(t *testing.T) {
	for name, answers := range map[string][]string{
		"have any":    {},
		"as they are": {answerYes, zipOf(t, "home.html", "my own")},
	} {
		t.Run(name, func(t *testing.T) {
			p := projectAtDiagram(t)
			b := p.open()
			b.toDiagram()
			b.mustAnswer(answerApprove, "")
			if v := b.until(statusWaiting, kickoff.PhasePrototype); v.Question != kickoff.FullPrototypeQuestion {
				t.Fatalf("want the question about the full prototype: %+v", v)
			}
			b.mustAnswer(answerYes, "")
			v := b.until(statusWaiting, kickoff.PhasePrototype)
			if !strings.Contains(v.Question, "mockups of your own") {
				t.Fatalf("want the question about own mockups: %+v", v)
			}
			if len(answers) > 0 {
				b.mustAnswer(answers[0], "")
				b.until(statusWaiting, kickoff.PhasePrototype)
				b.mustUpload(answers[1])
				if v = b.until(statusWaiting, kickoff.PhasePrototype); !strings.Contains(v.Question, "exactly as they are") {
					t.Fatalf("want the question how to use them: %+v", v)
				}
			}
			b.mustAnswer(answerStop, "")
			b.until(statusStopped, "")
			if err := b.ended(); err != nil {
				t.Fatalf("a stop is no failure: %v", err)
			}
			prog, err := kickoff.LoadProgress(p.opts.Layout)
			if err != nil || prog.FullPrototype != nil {
				t.Errorf("the yes was not taken back (%v): %v", err, prog.FullPrototype)
			}
			if has, err := kickoff.HasPrototype(p.opts.Layout); err != nil || has {
				t.Errorf("something was made (%v)", err)
			}
		})
	}
}

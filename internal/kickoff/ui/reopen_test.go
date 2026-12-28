package ui

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// close closes kickoff when every step is approved.
func (b *browser) close() {
	b.t.Helper()
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); !v.Closed || stepStatuses(v) != "done done done done" {
		b.t.Errorf("closed: %+v", v)
	}
	if err := b.ended(); err != nil {
		b.t.Fatal(err)
	}
}

// look opens a step, as a click at the top of the page does.
func (b *browser) look(ph kickoff.Phase) content {
	b.t.Helper()
	code, body := b.request("GET", b.base+"/api/step?phase="+string(ph), b.secret, "", nil)
	var c content
	if err := json.Unmarshal([]byte(body), &c); code != http.StatusOK || err != nil {
		b.t.Fatalf("open %s: %d %s (%v)", ph, code, body, err)
	}
	return c
}

func (b *browser) reopen(c content, text string) (int, string) {
	b.t.Helper()
	r := request{Ask: b.view.Ask, Answer: answerReopen, Step: c.Phase, Mark: c.Mark}
	if c.Phase == kickoff.PhaseDescription {
		r.Text = text
	} else {
		r.Message = &messageRequest{Text: text}
	}
	body, err := json.Marshal(r)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/answer", b.secret, string(body), nil)
}

func (b *browser) mustReopen(ph kickoff.Phase, text string) {
	b.t.Helper()
	if code, body := b.reopen(b.look(ph), text); code != http.StatusNoContent {
		b.t.Fatalf("change %s: %d %s", ph, code, body)
	}
}

// finishedProject is one with every step approved and a use case written.
func finishedProject(t *testing.T) *project {
	t.Helper()
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.close()
	write(t, p.root, "docs/use-cases/UC-001-book.md", narrative)
	return p
}

func TestOpeningAFinishedKickoffChangesNothing(t *testing.T) {
	p := finishedProject(t)
	before, ran, commits := p.files(), p.agents.ran(), p.subjects()
	b := p.open()
	v := b.until(statusDone, "")
	if !v.Reopen || v.Next == nil || stepStatuses(v) != "done done done done" {
		t.Errorf("finished: %+v", v)
	}
	if c := b.look(kickoff.PhaseDescription); strings.TrimSpace(c.Docs[0].Text) != product {
		t.Errorf("description: %+v", c)
	}
	if c := b.look(kickoff.PhasePrototype); prototypeList(c.Prototype) != "General: index.html = index.html" {
		t.Errorf("prototype: %+v", c)
	}
	if c := b.look(kickoff.PhaseDiagram); c.Docs[0].Text != diagram || strings.Join(c.Written, ",") != "docs/use-cases/UC-001-book.md" {
		t.Errorf("diagram: %+v", c)
	}
	b.close()
	if now := p.files(); !maps.Equal(before, now) {
		t.Errorf("files changed:\n%v\nwant\n%v", now, before)
	}
	if p.agents.ran() != ran || p.subjects() != commits {
		t.Errorf("agents:\n%s\ncommits:\n%s", p.agents.ran(), p.subjects())
	}
}

func TestStepsOpenAtEveryPoint(t *testing.T) {
	p := newProject(t)
	b := p.open()
	b.newProduct()
	b.until(statusWaiting, kickoff.PhaseDescription)
	get := func(path, secret string) (int, string) { return b.request("GET", b.base+path, secret, "", nil) }
	for _, ph := range kickoff.Phases {
		if code, body := get("/api/step?phase="+string(ph), b.secret); code != http.StatusNotFound || !strings.Contains(body, "nothing to look at") {
			t.Errorf("%s before it is made: %d %s", ph, code, body)
		}
	}
	if code, _ := get("/api/step?phase=nonsense", b.secret); code != http.StatusBadRequest {
		t.Errorf("an unknown step: %d", code)
	}
	if code, _ := get("/api/step?phase=description", "wrong"); code != http.StatusForbidden {
		t.Errorf("without the key: %d", code)
	}
	b.mustAnswer(answerDescribe, product)
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	b.toDiagram()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	b.send("add the bank")
	b.working(kickoff.PhaseDiagram)
	if c := b.look(kickoff.PhaseContext); len(c.Docs) != 1 {
		t.Errorf("while the agent works: %+v", c)
	}
	if code, _ := b.reopen(b.look(kickoff.PhaseContext), "add the trainer"); code != http.StatusConflict {
		t.Errorf("a change while the agent works: %d", code)
	}
	close(gate)
	b.until(statusWaiting, kickoff.PhaseDiagram)
}

func TestAChangeOfTheDiagramReopensThePrototype(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.replies = gate, `{"1": "It is there."}` })
	b.mustReopen(kickoff.PhaseDiagram, "add the bank")
	if v := b.working(kickoff.PhaseDiagram); stepStatuses(v) != "done done running todo" || len(v.Docs) != 1 {
		t.Errorf("while it is changed: %+v", v)
	}
	close(gate)
	v := b.until(statusWaiting, kickoff.PhaseDiagram)
	wantMessages(t, v, "1 answered: add the bank = It is there.")
	if stepStatuses(v) != "done done waiting todo" || history(t, v, "") != "" {
		t.Errorf("reopened: %+v", v)
	}
	inOrder(t, history(t, v, kickoff.PhaseDiagram), "Reopened use-case-diagram")
	p.agents.set(func() { p.agents.runs = nil; p.agents.gate = nil })
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhasePrototype); len(v.Prototype) != 1 || v.Question != "" || p.agents.ran() != "" {
		t.Errorf("the prototype is reviewed as it is: %+v\n%s", v, p.agents.ran())
	}

	// Also from the prototype's review, before it is approved.
	b.mustReopen(kickoff.PhaseDiagram, "add the clerk")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	if got := p.agents.ran(); strings.Count(got, kickoff.AgentDiagramWriter) != 1 || strings.Contains(got, kickoff.AgentPrototyper) || !strings.Contains(got, "> add the clerk") {
		t.Errorf("agents:\n%s", got)
	}
	b.close()
}

func TestAChangeOfThePrototypeReopensOnlyThePrototype(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	b.mustReopen(kickoff.PhasePrototype, "blue")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); stepStatuses(v) != "done done done waiting" {
		t.Errorf("reopened: %s", stepStatuses(v))
	}
	if got := p.agents.lastRun(); !strings.Contains(got, "> blue") {
		t.Errorf("the agent got:\n%s", got)
	}
}

func TestAFailedChangeCanBeTriedAgain(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	p.agents.set(func() { p.agents.fail = errors.New("the usage limit is reached") })
	b.mustReopen(kickoff.PhasePrototype, "blue")
	if v := b.until(statusFailed, kickoff.PhasePrototype); !v.Chat {
		t.Errorf("failed: %+v", v)
	}
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhasePrototype)
	if got := p.agents.lastRun(); !strings.Contains(got, "> blue") {
		t.Errorf("the retry got:\n%s", got)
	}
}

func TestAChangedDescriptionReopensEveryStep(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	ran := p.agents.ran()
	b.mustReopen(kickoff.PhaseDescription, product+" Payments too.")
	if v := b.until(statusWaiting, kickoff.PhaseDescription); stepStatuses(v) != "waiting todo todo todo" || strings.TrimSpace(v.Docs[0].Text) != product+" Payments too." {
		t.Fatalf("reopened: %+v", v)
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	b = p.open()
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	if v = b.until(statusWaiting, kickoff.PhaseContext); v.Question != "" || stepStatuses(v) != "done waiting todo todo" {
		t.Fatalf("the system context is reviewed as it is: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhaseDiagram); len(v.Docs) != 1 || stepStatuses(v) != "done done waiting todo" {
		t.Fatalf("the diagram is reviewed as it is: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Prototype == nil || v.Question != "" || stepStatuses(v) != "done done done waiting" {
		t.Fatalf("the prototype is reviewed as it is: %+v", v)
	}
	if got := p.agents.ran(); got != ran {
		t.Errorf("nobody asked for a change, but an agent ran:\n%s", got)
	}

	// The steps can still be changed on the way, and the later ones stay.
	b.mustReopen(kickoff.PhaseDescription, product+" Payments and refunds.")
	v = b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, v.Docs[0].Text)
	b.until(statusWaiting, kickoff.PhaseContext)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.send("add the refund")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhasePrototype)
	if got := p.agents.lastRun(); !strings.HasPrefix(got, kickoff.AgentDiagramWriter+": ") || !strings.Contains(got, "> add the refund") {
		t.Errorf("the last agent:\n%s", got)
	}
}

func TestRefusedChanges(t *testing.T) {
	p := finishedProject(t)
	before := p.files()
	b := p.open()
	b.until(statusDone, "")
	prototype, diagram, text := b.look(kickoff.PhasePrototype), b.look(kickoff.PhaseDiagram), b.look(kickoff.PhaseDescription)
	refused := func(c content, change, want string) {
		t.Helper()
		if code, body := b.reopen(c, change); code != http.StatusBadRequest || !strings.Contains(body, want) {
			t.Errorf("%s %q: %d %s", c.Phase, change, code, body)
		}
		b.refresh()
	}
	refused(prototype, " ", "write a message first")
	refused(text, product, "change the text first")
	refused(text, "tiny", "too short")
	refused(content{Phase: "nonsense"}, "x", "not an approved step")
	refused(content{Phase: kickoff.PhasePrototype, Mark: "old"}, "blue", "changed since")
	if now := p.files(); !maps.Equal(before, now) {
		t.Errorf("a refused change wrote files:\n%v", now)
	}

	b.mustReopen(kickoff.PhasePrototype, "blue")
	b.until(statusWaiting, kickoff.PhasePrototype)
	refused(b.look(kickoff.PhasePrototype), "more", "not an approved step")
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.send("larger")
	b.until(statusFailed, kickoff.PhasePrototype)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err == nil {
		t.Fatal("the command must end with the failure")
	}
	b = p.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	refused(diagram, "add the bank", "messages about the full prototype")
}

func TestRedoEverything(t *testing.T) {
	p := finishedProject(t)
	write(t, p.root, "docs/prototype/new.html", "never committed")
	b := p.open()
	// The new page reopened the prototype.
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	write(t, p.root, "docs/prototype/later.html", "never committed")
	before, ran := p.files(), p.agents.ran()

	b.mustAnswer(answerEverything, "")
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	if !v.StartOver || !v.Everything || !strings.Contains(v.Question, "Delete these files (6, of which 1") {
		t.Fatalf("want the question about the deletion: %+v", v)
	}
	inOrder(t, v.Notes, "These stay: docs/product.md, for you to edit", "docs/use-cases/UC-001-book.md", "Starting again deletes", "docs/prototype/index.html\n",
		"docs/prototype/later.html (never committed to git, can't be restored)", "docs/prototype/new.html", "docs/use-cases/system-context.md", "docs/use-cases/use-cases.md")
	for _, no := range []string{answerNo, answerStop} {
		b.mustAnswer(no, "")
		b.until(statusWaiting, kickoff.PhasePrototype) // later.html is not approved
		if now := p.files(); !maps.Equal(before, now) {
			t.Fatalf("%s changed files:\n%v", no, now)
		}
		b.mustAnswer(answerEverything, "")
		b.until(statusWaiting, kickoff.PhaseDescription)
	}
	b.mustAnswer(answerYes, "")
	for v = b.until(statusWaiting, kickoff.PhaseDescription); v.Question != ""; v = b.until(statusWaiting, kickoff.PhaseDescription) {
	}
	if stepStatuses(v) != "waiting todo todo" || strings.TrimSpace(v.Docs[0].Text) != product || v.PrototypeSet != 1 || strings.Join(v.Files, ",") != kickoff.ProgressFile {
		t.Fatalf("at the description again: %+v", v)
	}
	now := p.files()
	for f := range before {
		_, there := now[f]
		if gone := strings.HasPrefix(f, "docs/prototype/") || f == "docs/use-cases/use-cases.md" || f == "docs/use-cases/system-context.md"; there == gone {
			t.Errorf("%s: still there %v", f, there)
		}
	}
	if now["docs/use-cases/UC-001-book.md"] != narrative || p.agents.ran() != ran {
		t.Errorf("the use case or an agent: %v\n%s", now, p.agents.ran())
	}

	// A later run is still at the description, also with the text as it was.
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	b = p.open()
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerApprove, product)
	b.toDiagram()
	if got := p.agents.lastRun(); !strings.Contains(got, "take the numbers from the use cases that are already written") || !strings.Contains(got, "UC-001-book.md") {
		t.Errorf("the diagram's agent got:\n%s", got)
	}
	b.choosePrototype()
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.close()
	if got := git(t, p.root, "status", "--porcelain"); got != "?? docs/use-cases/UC-001-book.md" {
		t.Errorf("left behind:\n%s", got)
	}
}

// It is offered at a review too, where the chat goes with it.
func TestRedoEverythingFromAReview(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	p.agents.set(func() { p.agents.replies = `{"1": "It is blue."}` })
	b.send("blue")
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerEverything, "")
	v := b.until(statusWaiting, kickoff.PhaseDescription)
	inOrder(t, v.Notes, "docs/prototype/index.html", "your messages", kickoff.ChatFile)
	b.mustAnswer(answerStop, "")
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 answered: blue = It is blue.")
	b.mustAnswer(answerEverything, "")
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerYes, "")
	for v = b.until(statusWaiting, kickoff.PhaseDescription); v.Question != ""; v = b.until(statusWaiting, kickoff.PhaseDescription) {
	}
	wantMessages(t, v, "")
	if _, err := os.Stat(filepath.Join(p.root, kickoff.ChatFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the chat is still there: %v", err)
	}
}

func TestStartThePrototypeAgainWhenEverythingIsApproved(t *testing.T) {
	p := finishedProject(t)
	b := p.open()
	b.until(statusDone, "")
	b.startOver()
	b.mustAnswer(answerStop, "")
	b.until(statusDone, "")
	b.startOver()
	b.yes()
	b.mustAnswer(answerNo, "")
	if v := b.until(statusWaiting, kickoff.PhasePrototype); stepStatuses(v) != "done done done waiting" {
		t.Errorf("started again: %+v", v)
	}
}

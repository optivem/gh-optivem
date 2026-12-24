package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

func (b *browser) post(r messageRequest) (int, string) {
	b.t.Helper()
	body, err := json.Marshal(r)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/message", b.secret, string(body), nil)
}

func (b *browser) mustPost(r messageRequest) {
	b.t.Helper()
	if code, body := b.post(r); code != http.StatusNoContent {
		b.t.Fatalf("%+v: %d %s", r, code, body)
	}
}

// send sends a message about the whole step.
func (b *browser) send(text string) {
	b.t.Helper()
	b.mustPost(messageRequest{Action: messageSend, Text: text})
}

func (b *browser) halt() (int, string) {
	b.t.Helper()
	return b.request("POST", b.base+"/api/halt", b.secret, "", nil)
}

// working waits until the agent of ph works.
func (b *browser) working(ph kickoff.Phase) view {
	b.t.Helper()
	for b.until(statusRunning, ph).Agent == "" {
	}
	return b.view
}

// halted sends a message and stops the agent, so the message is kept.
func (b *browser) halted(text string) view {
	b.t.Helper()
	b.agents.set(func() { b.agents.gate = make(chan struct{}) })
	b.send(text)
	ph := b.view.Phase
	b.working(ph)
	if code, body := b.halt(); code != http.StatusNoContent {
		b.t.Fatalf("stop the agent: %d %s", code, body)
	}
	b.agents.set(func() { b.agents.gate = nil })
	return b.until(statusWaiting, ph)
}

// refresh reads the state as it is now.
func (b *browser) refresh() view {
	b.t.Helper()
	return b.until(b.view.Status, b.view.Phase)
}

// untilMessages waits until the messages are want.
func (b *browser) untilMessages(want string) view {
	b.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for messages(b.refresh()) != want {
		if time.Now().After(deadline) {
			b.t.Fatalf("messages:\n%s\nwant:\n%s", messages(b.view), want)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return b.view
}

// messages is the list as "<id> <state>: <text>", with "= <reply>" or "! <note>".
func messages(v view) string {
	var out []string
	for _, m := range v.Messages {
		line := fmt.Sprintf("%d %s: %s", m.ID, m.State, m.Text)
		if m.Reply != "" {
			line += " = " + m.Reply
		}
		if m.Note != "" {
			line += " ! " + m.Note
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func wantMessages(t *testing.T, v view, want string) {
	t.Helper()
	if got := messages(v); got != want {
		t.Fatalf("messages:\n%s\nwant:\n%s", got, want)
	}
}

func (f *fakeAgents) lastRun() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[len(f.runs)-1]
}

// liveAgent is a running agent that gets messages. It reads one when the test
// calls input.Read, as Claude does between two tool calls.
type liveAgent struct {
	input clauderun.Input
	mu    sync.Mutex
	got   []string // the messages it was sent and that were not taken back, by number
	texts string
	read  map[string]bool
}

func (a *liveAgent) Deliver(id, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, id)
	a.texts += text
	return nil
}

func (a *liveAgent) TakeBack(id string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.read[id] {
		return false, nil
	}
	a.got = slices.DeleteFunc(a.got, func(got string) bool { return got == id })
	return true, nil
}

func (a *liveAgent) sent() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Join(a.got, " ")
}

func (a *liveAgent) reads(id string) {
	a.mu.Lock()
	a.read[id] = true
	a.mu.Unlock()
	a.input.Read(id)
}

var onButton = messageRequest{Action: messageSend, Text: "make it blue\nand larger", Page: "order.html", Query: "?state=empty",
	Targets: []target{{Element: "body > button", Label: "Save order", X: 0.5, Y: 0.25}}}

func TestAMessageIsReadDuringTheRun(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	gate, agent := make(chan struct{}), &liveAgent{read: map[string]bool{}}
	p.agents.set(func() {
		p.agents.gate, p.agents.live, p.agents.replies = gate, agent, `{"1": "one", "2": "two", "4": "four"}`
	})
	b.send("first")
	b.working(kickoff.PhasePrototype)
	b.mustPost(onButton)
	b.send("never mind")
	b.send("too late to read")
	b.untilMessages("1 sending: first\n2 queued: make it blue\nand larger\n3 queued: never mind\n4 queued: too late to read")
	if got := agent.sent(); got != "2 3 4" {
		t.Fatalf("the agent got %q", got)
	}
	for _, want := range []string{"while you work", "Message 2, on docs/prototype/order.html?state=empty, element `body > button`", kickoff.AgentReplies} {
		if !strings.Contains(agent.texts, want) {
			t.Errorf("the message misses %q:\n%s", want, agent.texts)
		}
	}

	agent.reads("2")
	if code, body := b.post(messageRequest{Action: messageBack, ID: 2}); code != http.StatusBadRequest || !strings.Contains(body, "already has") {
		t.Errorf("taking back what the agent read: %d %s", code, body)
	}
	b.mustPost(messageRequest{Action: messageBack, ID: 3})
	b.untilMessages("1 sending: first\n2 sending: make it blue\nand larger\n4 queued: too late to read")
	if got := agent.sent(); got != "2 4" {
		t.Errorf("the agent still has the message that was taken back: %q", got)
	}

	// The agent read the message just before the page heard of it.
	agent.mu.Lock()
	agent.read["4"] = true
	agent.mu.Unlock()
	if code, body := b.post(messageRequest{Action: messageBack, ID: 4}); code != http.StatusBadRequest || !strings.Contains(body, "already read") {
		t.Errorf("taking back what the agent is reading: %d %s", code, body)
	}
	agent.input.Read("4")
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 answered: first = one\n2 answered: make it blue\nand larger = two\n4 answered: too late to read = four")
	if n := strings.Count(p.agents.ran(), "Message"); n != 1 {
		t.Errorf("a message was sent twice:\n%s", p.agents.ran())
	}
}

func TestWaitingMessagesGoIntoTheNextRunTogether(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.replies = gate, `{"1": "done"}` })
	b.send("first")
	if v := b.working(kickoff.PhasePrototype); len(v.Prototype) != 1 || !v.Chat {
		t.Fatalf("the prototype and the chat while the agent works: %+v", v)
	}
	if code, body := b.request("GET", b.view.PrototypeURL+"/index.html", "", "", nil); code != 200 || !strings.Contains(body, "version 1") {
		t.Errorf("the prototype while the agent works: %d %s", code, body)
	}
	b.send("second")
	b.mustPost(onButton)
	wantMessages(t, b.refresh(), "1 sending: first\n2 queued: second\n3 queued: make it blue\nand larger")
	if code, _ := b.answer(answerApprove, ""); code != http.StatusConflict {
		t.Errorf("approving while the agent works: %d", code)
	}
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	const none = " ! The agent finished without writing any reply."
	wantMessages(t, v, "1 answered: first = done\n2 unanswered: second"+none+"\n3 unanswered: make it blue\nand larger"+none)
	want := "ux-prototyper: " + oneMessage(2, "second") + "\n\nMessage 3, on docs/prototype/order.html?state=empty, element `body > button` with the text \"Save order\":\n> make it blue\n> and larger\n\n" + replyInstructions
	if got := p.agents.lastRun(); got != want {
		t.Errorf("the next run got:\n%s\nwant:\n%s", got, want)
	}
	if n := strings.Count(p.agents.ran(), "ux-prototyper: "); n != 3 {
		t.Errorf("%d runs, want 3:\n%s", n, p.agents.ran())
	}
	if strings.Contains(p.subjects(), "approve") {
		t.Errorf("commits:\n%s", p.subjects())
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
}

func TestStoppingTheAgentKeepsTheMessage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	if code, _ := b.halt(); code != http.StatusConflict {
		t.Errorf("stopping when no agent runs: %d", code)
	}
	v := b.halted("show the seats")
	wantMessages(t, v, "1 new: show the seats ! You stopped the agent.")
	if v.Error != "" || len(v.Prototype) != 1 || stepStatuses(v) != "done waiting todo" {
		t.Errorf("after the stop: %+v", v)
	}
	if out := p.opts.Stdout.(fmt.Stringer).String(); strings.Contains(out, "Kickoff failed") {
		t.Errorf("a stop is shown as a failure:\n%s", out)
	}
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "did not work on 1 of your messages") {
		t.Errorf("approving with an unfinished message: %d %s", code, body)
	}
	b.refresh()
	p.agents.set(func() { p.agents.replies = `{"1": "ok"}` })
	b.mustPost(messageRequest{Action: messageAgain, ID: 1})
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 answered: show the seats = ok")
	if code, _ := b.post(messageRequest{Action: messageAgain, ID: 1}); code != http.StatusBadRequest {
		t.Errorf("sending an answered message again: %d", code)
	}
}

func TestAStopStartsNoRunForTheWaitingMessages(t *testing.T) {
	for name, finished := range map[string]bool{"stopped": false, "finished at the same moment": true} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			b := p.open()
			b.prototype()
			agent, hold := &liveAgent{read: map[string]bool{}}, make(chan struct{})
			p.agents.set(func() {
				p.agents.gate, p.agents.live, p.agents.linger, p.agents.finish = make(chan struct{}), agent, hold, finished
			})
			b.send("first")
			b.working(kickoff.PhasePrototype)
			b.send("second")
			b.send("third")
			b.untilMessages("1 sending: first\n2 queued: second\n3 queued: third")
			if code, body := b.halt(); code != http.StatusNoContent {
				t.Fatalf("%d %s", code, body)
			}
			// The agent has not ended yet: a waiting message can be taken back.
			b.mustPost(messageRequest{Action: messageBack, ID: 3})
			p.agents.set(func() { p.agents.gate = nil })
			close(hold)
			v := b.until(statusWaiting, kickoff.PhasePrototype)
			first := "1 new: first ! You stopped the agent."
			if finished {
				first = "1 unanswered: first ! The agent finished without writing any reply."
			}
			wantMessages(t, v, first+"\n2 new: second ! You stopped the agent.")
			time.Sleep(200 * time.Millisecond)
			if v = b.refresh(); v.Status != statusWaiting || strings.Count(p.agents.ran(), "ux-prototyper: ") != 2 {
				t.Errorf("the stop started a run: %+v\n%s", v, p.agents.ran())
			}
			p.agents.set(func() { p.agents.replies = `{"2": "ok"}` })
			b.mustPost(messageRequest{Action: messageAgain, ID: 2})
			wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), first+"\n2 answered: second = ok")
		})
	}
}

// A message the user sends after the stop is a new wish, also when the agent
// has not ended yet.
func TestAMessageSentAfterTheStopIsForTheNextRun(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	agent, hold := &liveAgent{read: map[string]bool{}}, make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.live, p.agents.linger = make(chan struct{}), agent, hold })
	b.send("first")
	b.working(kickoff.PhasePrototype)
	b.send("waits")
	b.untilMessages("1 sending: first\n2 queued: waits")
	if code, body := b.halt(); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	b.send("do this instead")
	if got := agent.sent(); got != "2" {
		t.Errorf("the stopped agent got %q", got)
	}
	p.agents.set(func() { p.agents.gate, p.agents.replies = nil, `{"3": "ok"}` })
	close(hold)
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 new: first ! You stopped the agent.\n2 new: waits ! You stopped the agent.\n3 answered: do this instead = ok")
	if got := p.agents.lastRun(); strings.Contains(got, "waits") {
		t.Errorf("the next run got the message that waited at the stop:\n%s", got)
	}
}

// The user goes back to the prototype while messages about the diagram wait.
func TestDiagramMessagesSurviveTheApprovalOfThePrototype(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.toDiagram()
	b.halted("add the bank")
	b.stopWithCommit("")
	write(t, p.root, "docs/prototype/index.html", "edited")
	b = p.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	p.agents.set(func() { p.agents.replies = `{"2": "blue"}` })
	b.send("blue")
	const kept = "1 new: add the bank ! You stopped the agent."
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, kept+"\n2 answered: blue = blue")
	if slices.Contains(v.Files, kickoff.ChatFile) || !slices.Contains(v.Unfinished, kickoff.ChatFile) {
		t.Errorf("the approval commits %v, and Commit and stop %v", v.Files, v.Unfinished)
	}
	b.mustAnswer(answerApprove, "")
	v = b.until(statusWaiting, kickoff.PhaseDiagram)
	wantMessages(t, v, kept)
	if got := git(t, p.root, "show", "--format=%s", "--name-only", "HEAD"); !strings.Contains(got, "approve prototype") || strings.Contains(got, kickoff.ChatFile) {
		t.Errorf("the approval's commit:\n%s", got)
	}
	p.agents.set(func() { p.agents.replies = `{"1": "It is there."}` })
	b.mustPost(messageRequest{Action: messageAgain, ID: 1})
	v = b.until(statusWaiting, kickoff.PhaseDiagram)
	wantMessages(t, v, "1 answered: add the bank = It is there.")
	if !slices.Contains(v.Files, kickoff.ChatFile) {
		t.Errorf("the last approval removes the committed messages, but lists %v", v.Files)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	if got := git(t, p.root, "ls-files", kickoff.ChatFile); got != "" {
		t.Errorf("the messages are still in git")
	}
}

// Nothing was made before the first run was stopped, so there is nothing to
// review.
func TestStoppingTheFirstRunCanBeStartedAgain(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	p.agents.set(func() { p.agents.gate = make(chan struct{}) })
	b.mustAnswer(answerNo, "")
	b.working(kickoff.PhasePrototype)
	if code, body := b.halt(); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	v := b.until(statusFailed, kickoff.PhasePrototype)
	if !v.Halted || !v.Chat || v.Prototype != nil {
		t.Fatalf("after the stop: %+v", v)
	}
	p.agents.set(func() { p.agents.gate = nil })
	b.mustAnswer(answerRetry, "")
	if v = b.prototype(); len(v.Prototype) != 1 { // it asks again about own mockups
		t.Errorf("after starting again: %+v", v)
	}
}

func TestMessagesAboutTheDiagram(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	p.agents.set(func() { p.agents.replies = `{"1": "blue"}` })
	b.send("blue")
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerApprove, "")
	if v := b.until(statusWaiting, kickoff.PhaseDiagram); !v.Chat || len(v.Messages) != 0 {
		t.Fatalf("the chat of the diagram: %+v", v)
	}
	p.agents.set(func() { p.agents.replies = `{"2": "It is there."}` })
	b.mustPost(messageRequest{Action: messageSend, Text: "add the bank", Targets: []target{{Element: "use case a", Label: "UC-001 Book Class"}, {Element: "actor m", Label: "Member"}}})
	wantMessages(t, b.until(statusWaiting, kickoff.PhaseDiagram), "2 answered: add the bank = It is there.")
	if got := p.agents.lastRun(); !strings.HasPrefix(got, kickoff.AgentDiagramWriter+": Message 2, on docs/use-cases/use-cases.md, the part \"UC-001 Book Class\" and the part \"Member\":\n> add the bank\n\n") || !strings.HasSuffix(got, replyInstructions) {
		t.Errorf("the agent got:\n%s", got)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	if _, err := os.Stat(filepath.Join(p.root, kickoff.ChatFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the messages stay after the last approval: %v", err)
	}
}

func TestEachMessageGetsItsReply(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	b.send("use ${name} everywhere")
	b.working(kickoff.PhasePrototype)
	b.mustPost(messageRequest{Action: messageSend, Text: "crop it", Page: "own/a.png", Targets: []target{{X: 0.4, Y: 0.625}}})
	b.send("and faster")
	p.agents.set(func() { p.agents.replies = `{"2": "It is <b>cut</b> now.", "3": 7, "99": "who?"}` })
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 unanswered: use ${name} everywhere ! The agent finished without writing any reply.\n"+
		"2 answered: crop it = It is <b>cut</b> now.\n3 unanswered: and faster ! The agent's reply to this message is empty or not text.")
	if got := p.agents.lastRun(); !strings.Contains(got, "Message 2, on docs/prototype/own/a.png, at 40% from the left and 62% from the top of the image:\n> crop it\n") {
		t.Errorf("the agent got:\n%s", got)
	}
}

func TestAMessageOutlivesItsPage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	write(t, p.root, "docs/prototype/order.html", "order")
	p.agents.set(func() { p.agents.replies, p.agents.remove = `{"1": "It is part of the list now."}`, "order.html" })
	b.mustPost(onButton)
	// The page shows the changed files first; the message waits for the user.
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 answered: make it blue\nand larger = It is part of the list now.")
	if prototypeList(v.Prototype) != "General: index.html = index.html" || v.Messages[0].Page != "order.html" {
		t.Errorf("the page that is gone: %+v", v)
	}
}

// Kickoff removed the messages with the approval. A failure before the next
// agent must not bring them back.
func TestAFailureAfterTheApprovalDoesNotBringTheMessagesBack(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.send("blue")
	b.until(statusWaiting, kickoff.PhasePrototype)
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.mustAnswer(answerApprove, "")
	b.until(statusFailed, kickoff.PhaseDiagram)
	if _, err := os.Stat(filepath.Join(p.root, kickoff.ChatFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the messages are back: %v", err)
	}
}

func TestADamagedOrOldRepliesFileAnswersNothing(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	write(t, p.root, kickoff.AgentReplies, `{"1": "from an earlier round"}`)
	b.send("first")
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 unanswered: first ! The agent finished without writing any reply.")
	for i, damaged := range []string{`{"2": "cut`, `["2"]`} {
		p.agents.set(func() { p.agents.replies = damaged })
		b.send("next")
		v := b.until(statusWaiting, kickoff.PhasePrototype)
		if m := v.Messages[i+1]; m.State != messageUnanswered || m.Reply != "" || !strings.Contains(m.Note, "can't be read") {
			t.Errorf("%s: %+v", damaged, m)
		}
	}
	if _, err := os.Stat(filepath.Join(p.root, filepath.FromSlash(kickoff.AgentReplies))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the replies file stays: %v", err)
	}
}

func TestAFailedRunKeepsItsMessages(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	p.agents.set(func() {
		p.agents.fail, p.agents.replies = errors.New("no network"), `{"1": "not really done"}`
	})
	b.mustPost(onButton)
	v := b.until(statusFailed, kickoff.PhasePrototype)
	const kept = "1 new: make it blue\nand larger ! The agent failed before it was done with this message."
	wantMessages(t, v, kept)
	if !v.Chat || v.Halted || len(v.Prototype) != 1 || !strings.Contains(v.Error, "no network") {
		t.Errorf("the failed run: %+v", v)
	}
	// A new message goes along with the one that failed.
	p.agents.set(func() { p.agents.fail = errors.New("no network again") })
	b.send("and faster")
	for v = b.until(statusFailed, kickoff.PhasePrototype); !strings.Contains(v.Error, "again"); v = b.until(statusFailed, kickoff.PhasePrototype) {
	}
	const both = kept + "\n2 new: and faster ! The agent failed before it was done with this message."
	wantMessages(t, v, both)
	if got := p.agents.lastRun(); !strings.Contains(got, "> make it blue") || !strings.Contains(got, "> and faster") {
		t.Errorf("the agent got:\n%s", got)
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err == nil {
		t.Fatal("the command must end with the failure")
	}

	b = p.open() // a new kickoff run starts no agent by itself
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, both)
	b.mustPost(messageRequest{Action: messageBack, ID: 2})
	p.agents.set(func() { p.agents.replies = `{"1": "blue"}` })
	b.mustPost(messageRequest{Action: messageAgain, ID: 1})
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 answered: make it blue\nand larger = blue")
	if got := strings.Count(p.agents.ran(), "> make it blue"); got != 3 {
		t.Errorf("the message was sent %d times, want 3", got)
	}
}

// The failure comes after the message and before the agent: its step can't be
// shown.
func TestMessagesAreSendableAfterAnyFailure(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	progress, err := os.ReadFile(filepath.Join(p.root, kickoff.ProgressFile))
	if err != nil {
		t.Fatal(err)
	}
	write(t, p.root, kickoff.ProgressFile, "approvals: [")
	b.send("make it blue")
	v := b.until(statusFailed, kickoff.PhasePrototype)
	if got := messages(v); !strings.HasPrefix(got, "1 new: make it blue ! ") {
		t.Errorf("after the failure: %s", got)
	}
	b.mustAnswer(answerRetry, "") // it fails before the agent again
	for ask := v.Ask; v.Ask == ask; v = b.until(statusFailed, "") {
	}
	write(t, p.root, kickoff.ProgressFile, string(progress))
	p.agents.set(func() { p.agents.replies = `{"1": "blue"}` })
	b.mustAnswer(answerRetry, "")
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 answered: make it blue = blue")
	if got := strings.Count(p.agents.ran(), "> make it blue"); got != 1 {
		t.Errorf("the agent got the message %d times", got)
	}
}

func TestAnApprovalNeedsEveryMessageDone(t *testing.T) {
	for state, refused := range map[string]bool{messageNew: true, messageQueued: true, messageSending: true, messageAnswered: false, messageUnanswered: false} {
		c := chatStore{list: []message{{ID: 1, Step: kickoff.PhasePrototype, State: state}}}
		if err := c.refuseUnsent(kickoff.PhasePrototype); (err != nil) != refused {
			t.Errorf("%s: %v", state, err)
		}
		if err := c.refuseUnsent(kickoff.PhaseDiagram); err != nil {
			t.Errorf("a message of another step: %v", err)
		}
	}
}

func TestATypedMessageRefusesTheApproval(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.prototype()
	body := fmt.Sprintf(`{"ask":%d,"answer":"approve","message":{"text":"wait"}}`, v.Ask)
	if code, answer := b.request("POST", b.base+"/api/answer", b.secret, body, nil); code != http.StatusBadRequest || !strings.Contains(answer, "was not sent") {
		t.Errorf("%d %s", code, answer)
	}
	if strings.Contains(p.subjects(), "approve") {
		t.Errorf("commits:\n%s", p.subjects())
	}
}

// bashClaude is an agent whose Bash command writes where it must not. It runs
// behind kickoff's own check.
type bashClaude struct{ run func() }

func (c bashClaude) Run(_ context.Context, o clauderun.RunOpts) (clauderun.RunResult, error) {
	c.run()
	return clauderun.RunResult{SessionID: o.SessionID + o.ResumeSession}, nil
}

func TestAnAgentCantWriteTheMessagesOfThePage(t *testing.T) {
	const forged = `{"next": 2, "messages": [{"id": 1, "step": "prototype", "text": "forged", "state": "new"}]}`
	p := describedProject(t)
	write(t, p.root, "docs/prototype/index.html", "mine")
	write(t, p.root, kickoff.RoutesFile, `{"actors":[{"name":"Member","useCases":[{"title":"Book Class","route":[{"screen":"index.html"}]}]}]}`)
	started, goOn := make(chan struct{}), make(chan struct{})
	p.opts.Agents = kickoff.AgentRunner{Layout: p.opts.Layout, Stdout: io.Discard, Stderr: io.Discard, Claude: bashClaude{func() {
		write(t, p.root, kickoff.ChatFile, forged)
		close(started)
		<-goOn
	}}}
	b := p.open()
	<-started
	b.until(statusRunning, kickoff.PhasePrototype)
	// The page must not take the agent's list as the user's.
	if code, body := b.post(messageRequest{Action: messageSend, Text: "mine"}); code != http.StatusBadRequest {
		t.Errorf("a message on top of the agent's list: %d %s", code, body)
	}
	close(goOn)
	v := b.until(statusFailed, kickoff.PhasePrototype)
	if !strings.Contains(v.Error, "outside its scope") || !strings.Contains(v.Error, kickoff.ChatFile) {
		t.Errorf("the error: %s", v.Error)
	}
	wantMessages(t, v, "")
	c, err := loadChat(p.opts.Layout)
	if err != nil {
		t.Fatal(err)
	}
	wantMessages(t, view{Messages: c.list}, "")
}

func TestMessagesOfAKilledRunAreKept(t *testing.T) {
	root := t.TempDir()
	write(t, root, kickoff.ChatFile, `{"next": 9, "messages": [{"id": 3, "step": "prototype", "text": "first", "state": "sending"}, {"id": 4, "step": "prototype", "text": "ok", "state": "answered", "reply": "done"}, {"id": 5, "step": "prototype", "text": "waits", "state": "queued"}]}`)
	l := kickoff.Layout{Root: root}
	c, err := loadChat(l)
	if err != nil {
		t.Fatal(err)
	}
	wantMessages(t, view{Messages: c.list}, "3 new: first ! "+interrupted+"\n4 answered: ok = done\n5 new: waits ! "+interrupted)
	if err := c.add(message{Step: kickoff.PhasePrototype, Text: "next"}); err != nil || c.list[3].ID != 9 {
		t.Errorf("a number was used again: %+v %v", c.list, err)
	}
	long := strings.Repeat("x", 2*maxReplyText+1)
	one := func(more string) string {
		return `{"messages": [{"id": 1, "step": "prototype", "text": "x", "state": "new"` + more + `}]}`
	}
	for _, damaged := range []string{
		``, `{`, `null`, `{}`, `[]`, `{"next": 1}`, "<<<<<<< HEAD\n{}",
		one(`, "state": "approved"`), one(`, "page": "../x"`), one(`, "step": "description"`), one(`, "id": 9223372036854775807`), one(`, "reply": "` + long + `"`),
		`{"messages": [` + strings.Repeat(`{"id": 1, "step": "prototype", "text": "x", "state": "new"},`, 1) + `{"id": 1, "step": "prototype", "text": "y", "state": "new"}]}`,
		`{"next": 9223372036854775807, "messages": []}`,
		`{"messages": [` + strings.Repeat(`{},`, maxMessages) + `{}]}`,
	} {
		write(t, root, kickoff.ChatFile, damaged)
		if _, err := loadChat(l); err == nil || !strings.Contains(err.Error(), kickoff.ChatFile) {
			t.Errorf("%.80s: %v", damaged, err)
		}
	}
	if err := os.Remove(l.Abs(kickoff.ChatFile)); err != nil {
		t.Fatal(err)
	}
	write(t, root, "elsewhere.json", `{"next": 1, "messages": []}`)
	link(t, filepath.Join(root, "elsewhere.json"), l.Abs(kickoff.ChatFile))
	if _, err := loadChat(l); err == nil || !strings.Contains(err.Error(), kickoff.ChatFile) {
		t.Errorf("a link: %v", err)
	}
}

// What a prototype sends reaches kickoff only as a message, and only one with a
// place a prototype can have.
func TestRefusedMessages(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	if code, _ := b.post(onButton); code != http.StatusBadRequest {
		t.Errorf("a message while the page asks something else: %d", code)
	}
	v := b.prototype()
	place := func(f func(*target)) func(*messageRequest) {
		return func(r *messageRequest) { r.Targets = slices.Clone(r.Targets); f(&r.Targets[0]) }
	}
	for name, change := range map[string]func(*messageRequest){
		"no text":               func(r *messageRequest) { r.Text = " \n" },
		"long text":             func(r *messageRequest) { r.Text = strings.Repeat("x", maxMessageText+1) },
		"outside the prototype": func(r *messageRequest) { r.Page = "../product.md" },
		"another address":       func(r *messageRequest) { r.Page = "//example.com/a.html" },
		"no query":              func(r *messageRequest) { r.Query = "/../x" },
		"long element":          place(func(t *target) { t.Element = strings.Repeat("x", maxPlace+1) }),
		"lines in the label":    place(func(t *target) { t.Label = "a\n## New task" }),
		"outside the element":   place(func(t *target) { t.X = 1.5 }),
		"too many parts":        func(r *messageRequest) { r.Targets = make([]target, maxTargets+1) },
		"place without page":    func(r *messageRequest) { r.Page, r.Query = "", "" },
		"unknown action":        func(r *messageRequest) { r.Action = "approve" },
		"again nothing":         func(r *messageRequest) { r.Action, r.ID = messageAgain, 7 },
		"back nothing":          func(r *messageRequest) { r.Action, r.ID = messageBack, 7 },
	} {
		r := onButton
		change(&r)
		if code, body := b.post(r); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	for _, body := range []string{`{"action":"send","text":"x","state":"answered"}`, fmt.Sprintf(`{"ask":%d,"answer":"approve"}`, v.Ask), `[]`, `{"action":"send","text":"x","targets":"1"}`} {
		if code, _ := b.request("POST", b.base+"/api/message", b.secret, body, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, code)
		}
	}
	if v = b.refresh(); messages(v) != "" || v.Status != statusWaiting || strings.Contains(p.subjects(), "approve") || strings.Contains(p.agents.ran(), "\n") {
		t.Errorf("a refused message did something: %+v\n%s", v, p.agents.ran())
	}
}

func TestStartingThePrototypeAgainDropsTheMessages(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.send("old")
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	p.opts.Redo, p.opts.FromScratch = kickoff.PhasePrototype, true
	b = p.open()
	if v := b.until(statusWaiting, kickoff.PhasePrototype); !strings.Contains(v.Question, "Delete these files") || len(v.Messages) != 1 {
		t.Fatalf("before the deletion: %+v", v)
	}
	b.mustAnswer(answerYes, "")
	wantMessages(t, b.prototype(), "")
	if _, err := os.Stat(filepath.Join(p.root, filepath.FromSlash(kickoff.ChatFile))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old messages stay: %v", err)
	}
}

// Every file index.html names is served, and nothing else of the page folder.
func TestThePageHasAllItsFiles(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.prototype()
	_, html := b.request("GET", b.base+"/", "", "", nil)
	named := regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(html, -1)
	files, err := filepath.Glob(filepath.Join("page", "*.*"))
	if err != nil || len(named) != len(files)-2 { // index.html, and prototype_page.js for the prototype
		t.Errorf("index.html names %d of %d files (%v)", len(named), len(files), err)
	}
	for _, n := range named {
		if code, body := b.request("GET", b.base+"/"+n[1], "", "", nil); code != 200 || body == "" {
			t.Errorf("%s: %d", n[1], code)
		}
	}
	if code, _ := b.request("GET", b.base+"/none.js", "", "", nil); code != http.StatusNotFound {
		t.Errorf("a file that is not there: %d", code)
	}
	branch := git(t, p.root, "branch", "--show-current")
	if v.Project != filepath.Base(p.root) || v.Branch != branch {
		t.Errorf("the status bar gets %q and %q, want %q and %q", v.Project, v.Branch, filepath.Base(p.root), branch)
	}
}

func TestTheScriptIsAddedOnlyWhileServing(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.prototype()
	files := map[string]string{
		"a.html":          "<!doctype html><html><body><p>a</p></body></html>",
		"bare.htm":        "just text",
		"sub/index.html":  "<p>sub</p>",
		"b.png":           "\x89PNG",
		`o"dd & #1.svg`:   "<svg></svg>",
		"style.css":       "p { color: red }",
		"prototype.js":    "let a;",
		"utf16.html":      "\xff\xfe<\x00p\x00>\x00",
		"sub/partial.txt": "text",
	}
	if os.PathSeparator == '\\' { // no quotes in a file name
		files["odd & #1.svg"] = files[`o"dd & #1.svg`]
		delete(files, `o"dd & #1.svg`)
	}
	for f, content := range files {
		write(t, p.root, kickoff.PrototypeDir+"/"+f, content)
	}
	get := func(path string, change func(*http.Request)) string {
		t.Helper()
		code, body := b.request("GET", v.PrototypeURL+path, "", "", change)
		if code != 200 {
			t.Errorf("%s: %d %s", path, code, body)
		}
		return body
	}
	with := "\n" + prototypeScriptTag
	for path, want := range map[string]string{
		"/a.html":           files["a.html"] + with,
		"/a.html?state=x":   files["a.html"] + with,
		"/bare.htm":         files["bare.htm"] + with,
		"/sub/":             files["sub/index.html"] + with,
		"/b.png":            files["b.png"],
		"/style.css":        files["style.css"],
		"/prototype.js":     files["prototype.js"],
		"/utf16.html":       files["utf16.html"],
		"/sub/partial.txt":  "text",
		"/index.html?a=b#c": "<h1>version 1</h1>" + with,
	} {
		if got := get(path, nil); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	if got := get("/a.html", func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "empty") }); got != files["a.html"] {
		t.Errorf("a page read by a script: %q", got)
	}
	if got := get("/b.png?kickoff-image", nil); !strings.Contains(got, `<img src="./b.png"`) || !strings.HasSuffix(got, with) {
		t.Errorf("an image to point at: %s", got)
	}
	for dest, asPage := range map[string]bool{"iframe": true, "image": false, "document": false, "empty": false, "": false} {
		got := get("/b.png", func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", dest) })
		if strings.HasSuffix(got, with) != asPage || !asPage && got != files["b.png"] {
			t.Errorf("an image asked for by %q: %q", dest, got)
		}
	}
	for f := range files {
		if strings.HasSuffix(f, ".svg") && !strings.Contains(string(imagePage(f)), `<img src="./`) || strings.Contains(string(imagePage(f)), `alt="o"`) {
			t.Errorf("image page of %s: %s", f, imagePage(f))
		}
	}
	script := get(prototypeScript, nil)
	if !strings.Contains(script, `const review = "`+b.base+`";`) || strings.Contains(script, b.secret) {
		t.Error("the script must know the review page's address, and never its key")
	}
	if code, _ := b.request("GET", v.PrototypeURL+"/gone.png?kickoff-image", "", "", nil); code != http.StatusNotFound {
		t.Errorf("an image that is not there: %d", code)
	}
	for f, content := range files {
		if data, err := os.ReadFile(filepath.Join(p.root, "docs", "prototype", filepath.FromSlash(f))); err != nil || string(data) != content {
			t.Errorf("%s on disk is now %q (%v)", f, data, err)
		}
	}
}

// needNode finds Node for a test of the page's own code. CI has to run these
// tests, so there a missing Node is a failure.
func needNode(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("this test of the page's own code needs node: %v", err)
		}
		t.Skipf("the page's own code is not tested here, that needs node: %v", err)
	}
	return node
}

// The page's own check of what a prototype sends runs in Node, which the page
// itself doesn't need.
func TestThePageAcceptsOnlyPlacesFromAPrototype(t *testing.T) {
	node := needNode(t)
	scripts, err := filepath.Glob(filepath.Join("page", "*.js"))
	if err != nil || len(scripts) < 2 {
		t.Fatalf("the page's scripts: %v %v", scripts, err)
	}
	for _, name := range scripts {
		if out, err := exec.Command(node, "--check", name).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	if out, err := exec.Command(node, filepath.Join("testdata", "messages.js")).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// In a normal desktop window the page itself never scrolls: only its panels do.
func TestOnlyThePanelsScroll(t *testing.T) {
	css := ""
	for _, f := range []string{"style.css", "nav.css", "chat.css"} {
		data, err := page.ReadFile("page/" + f)
		if err != nil {
			t.Fatal(err)
		}
		css += string(data)
	}
	for what, want := range map[string]string{
		"the page":       `@media \(min-width: 901px\) and \(min-height: 421px\) \{ body \{ overflow: hidden; \} \}`,
		"the navigation": `(?m)^#nav \{[^}]*overflow-y: auto`,
		"the content":    `(?m)^#stage \{[^}]*overflow: auto`,
		"the chat":       `(?m)^#list \{[^}]*overflow-y: auto`,
		"its width":      `grid-template-columns: [^;]*var\(--chat`,
	} {
		if !regexp.MustCompile(want).MatchString(css) {
			t.Errorf("%s: the styles miss %s", what, want)
		}
	}
}

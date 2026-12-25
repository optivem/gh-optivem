package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

const (
	stopNote = " ! " + stoppedNote
	failNote = " ! The agent failed before it was done with this message."
)

// approve approves without the messages ignore.
func (b *browser) approve(ignore ...int) (int, string) {
	b.t.Helper()
	body, err := json.Marshal(request{Ask: b.view.Ask, Answer: answerApprove, Ignore: ignore})
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/answer", b.secret, string(body), nil)
}

func (b *browser) mustHalt() {
	b.t.Helper()
	if code, body := b.halt(); code != http.StatusNoContent {
		b.t.Fatalf("stop the agent: %d %s", code, body)
	}
}

func newLive() *liveAgent { return &liveAgent{read: map[string]bool{}} }

// told is the order in which the last run got its messages.
func (f *fakeAgents) told() string {
	var ids []string
	for _, line := range strings.Split(f.lastRun(), "\n") {
		if _, rest, ok := strings.Cut(line, "Message "); ok && strings.HasSuffix(line, ":") {
			id, _, _ := strings.Cut(rest, ",")
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, " ")
}

// What happened in a real project: 4 messages were stopped, 6 newer ones are
// answered, and the approval was refused.
func TestStoppedMessagesDoNotBlockTheApproval(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	agent := newLive()
	p.agents.set(func() { p.agents.gate, p.agents.live = make(chan struct{}), agent })
	b.send("m1")
	b.working(kickoff.PhasePrototype)
	want := "1 stopped: m1" + stopNote
	for i := 2; i <= 4; i++ {
		b.send(fmt.Sprintf("m%d", i))
		agent.reads(fmt.Sprint(i))
		want += fmt.Sprintf("\n%d stopped: m%d%s", i, i, stopNote)
	}
	b.mustHalt()
	p.agents.set(func() { p.agents.gate = nil })
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), want)
	for i := 5; i <= 10; i++ {
		p.agents.set(func() { p.agents.replies = fmt.Sprintf(`{"%d": "ok"}`, i) })
		b.send(fmt.Sprintf("m%d", i))
		want += fmt.Sprintf("\n%d answered: m%d = ok", i, i)
		wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), want)
	}
	if got := p.agents.told(); got != "10" {
		t.Errorf("the last run got the messages %q", got)
	}
	// Also after a restart they are stopped, not failed.
	b.mustAnswer(answerStop, "")
	b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	b = p.open()
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), want)
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
}

func TestAStopGoesOnWithTheWaitingMessages(t *testing.T) {
	for name, finished := range map[string]bool{"stopped": false, "finished at the same moment": true} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			b := p.open()
			b.prototype()
			agent, hold := newLive(), make(chan struct{})
			p.agents.set(func() {
				p.agents.gate, p.agents.live, p.agents.linger, p.agents.finish = make(chan struct{}), agent, hold, finished
			})
			b.send("first")
			b.working(kickoff.PhasePrototype)
			for _, text := range []string{"read at the stop", "third", "fourth", "taken back"} {
				b.send(text)
			}
			b.mustHalt()
			// The agent has not ended yet. It read one before it heard of the stop,
			// and a waiting message can be taken back.
			agent.reads("2")
			b.mustPost(messageRequest{Action: messageBack, ID: 5})
			b.untilMessages("1 stopping: first\n2 stopping: read at the stop\n3 queued: third\n4 queued: fourth")
			if code, _ := b.post(messageRequest{Action: messageAgain, ID: 1}); code != http.StatusBadRequest {
				t.Errorf("sending again what the agent still has: %d", code)
			}
			if data, err := os.ReadFile(filepath.Join(p.root, kickoff.ChatFile)); err != nil || strings.Count(string(data), `"stopping"`) != 2 {
				t.Errorf("the stop is not saved: %v\n%s", err, data)
			}
			p.agents.set(func() { p.agents.gate, p.agents.replies = nil, `{"3": "ok", "4": "ok"}` })
			close(hold)
			v := b.until(statusWaiting, kickoff.PhasePrototype)
			end := " stopped: %s" + stopNote
			if finished {
				end = " unanswered: %s ! The agent finished without writing any reply."
			}
			wantMessages(t, v, fmt.Sprintf("1"+end+"\n2"+end, "first", "read at the stop")+"\n3 answered: third = ok\n4 answered: fourth = ok")
			if got := p.agents.told(); got != "3 4" {
				t.Errorf("the next run got the messages %q", got)
			}
			// Nothing waits now, so no other run starts.
			time.Sleep(200 * time.Millisecond)
			if v = b.refresh(); v.Status != statusWaiting || strings.Count(p.agents.ran(), "ux-prototyper: ") != 3 {
				t.Errorf("a run too many: %+v\n%s", v, p.agents.ran())
			}
			if !finished {
				p.agents.set(func() { p.agents.replies = `{"1": "after all"}` })
				b.mustPost(messageRequest{Action: messageAgain, ID: 1})
				if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Messages[0].Reply != "after all" || v.Messages[1].State != messageStopped {
					t.Errorf("sent again: %s", messages(v))
				}
			}
		})
	}
}

func TestStopAndSend(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	agent, hold := newLive(), make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.live, p.agents.linger = make(chan struct{}), agent, hold })
	b.send("first")
	b.working(kickoff.PhasePrototype)
	b.send("second")
	b.send("third")
	if code, _ := b.post(messageRequest{Action: messageStop, Text: " "}); code != http.StatusBadRequest {
		t.Errorf("without a text: %d", code)
	}
	b.untilMessages("1 sending: first\n2 queued: second\n3 queued: third")
	b.mustPost(messageRequest{Action: messageStop, Text: "this now"})
	b.untilMessages("1 stopping: first\n4 queued: this now\n2 queued: second\n3 queued: third")
	b.send("and this")
	b.mustPost(messageRequest{Action: messageStop, Text: "no, this"}) // the agent has not ended yet
	if got := agent.sent(); got != "2 3" {
		t.Errorf("the stopped agent got %q", got)
	}
	p.agents.set(func() { p.agents.gate, p.agents.replies = nil, `{"2": "b", "3": "c", "4": "d", "5": "e", "6": "f"}` })
	close(hold)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 stopped: first"+stopNote+"\n6 answered: no, this = f\n4 answered: this now = d\n2 answered: second = b\n3 answered: third = c\n5 answered: and this = e")
	if got := p.agents.told(); got != "6 4 2 3 5" {
		t.Errorf("the next run got the messages in the order %q", got)
	}
	if n := strings.Count(p.agents.ran(), "ux-prototyper: "); n != 3 {
		t.Errorf("%d runs, want 3", n)
	}

	// The agent was done just before: it is an ordinary message then.
	p.agents.set(func() { p.agents.replies = `{"7": "ok"}` })
	b.mustPost(messageRequest{Action: messageStop, Text: "late"})
	if v = b.until(statusWaiting, kickoff.PhasePrototype); v.Messages[6].Reply != "ok" {
		t.Errorf("after the run: %s", messages(v))
	}

	// One that is sent again comes after the ones that wait already.
	p.agents.set(func() { p.agents.gate = make(chan struct{}) })
	b.send("eighth")
	b.working(kickoff.PhasePrototype)
	b.send("ninth")
	b.mustPost(messageRequest{Action: messageAgain, ID: 1})
	p.agents.set(func() { p.agents.gate = nil })
	b.mustHalt()
	b.until(statusWaiting, kickoff.PhasePrototype)
	if got := p.agents.told(); got != "9 1" {
		t.Errorf("the next run got the messages in the order %q", got)
	}
}

// Kickoff is killed after the stop, before the agent ended.
func TestAStopOutlivesKickoff(t *testing.T) {
	root := t.TempDir()
	write(t, root, kickoff.ChatFile, `{"next": 4, "messages": [{"id": 1, "step": "prototype", "text": "a", "state": "stopping"}, {"id": 2, "step": "prototype", "text": "b", "state": "stopped", "note": "`+stoppedNote+`"}, {"id": 3, "step": "prototype", "text": "c", "state": "ignored"}]}`)
	c, err := loadChat(kickoff.Layout{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	wantMessages(t, view{Messages: c.list}, "1 stopped: a"+stopNote+"\n2 stopped: b"+stopNote+"\n3 ignored: c")
	if err := c.refuseUnsent(kickoff.PhasePrototype); err != nil {
		t.Error(err)
	}
}

// Kickoff ends together with the agent the user stopped.
func TestKickoffEndsDuringTheStop(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	hold := make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.linger = make(chan struct{}), hold })
	b.send("first")
	b.working(kickoff.PhasePrototype)
	b.send("waits")
	b.mustHalt()
	b.stop()
	close(hold)
	if err := b.ended(); err == nil {
		t.Error("the command was cancelled")
	}
	ran := p.agents.ran()
	b = p.open()
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 stopped: first"+stopNote+"\n2 new: waits ! "+interrupted)
	if p.agents.ran() != ran {
		t.Error("opening the page started an agent")
	}
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "did not work on 1 of your messages") {
		t.Errorf("approving with a message no agent read: %d %s", code, body)
	}
}

// Nothing was made yet, so there is no review the waiting messages can start
// from. The question about own mockups is answered already.
func TestStoppingTheFirstRunGoesOnWithTheWaitingMessages(t *testing.T) {
	p := projectAtContext(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseContext)
	agent := newLive()
	p.agents.set(func() { p.agents.gate, p.agents.live = make(chan struct{}), agent })
	b.mustAnswer(answerApprove, "")
	b.working(kickoff.PhasePrototype)
	b.send("read")
	agent.reads("1")
	b.send("waits")
	p.agents.set(func() { p.agents.gate, p.agents.replies = nil, `{"2": "ok"}` })
	b.mustHalt()
	var v view
	for v.Prototype == nil {
		v = b.until(statusWaiting, kickoff.PhasePrototype)
		if v.Question != "" {
			t.Fatalf("it asks again: %s", v.Question)
		}
	}
	wantMessages(t, v, "1 stopped: read"+stopNote+"\n2 answered: waits = ok")
	if got := p.agents.told(); got != "2" {
		t.Errorf("the next run got the messages %q", got)
	}
}

// failedOnce leaves two messages the agent failed on, in a new run of kickoff.
func failedOnce(t *testing.T, p *project) *browser {
	b := p.open()
	b.prototype()
	p.agents.set(func() { p.agents.gate, p.agents.fail = make(chan struct{}), errors.New("no network") })
	b.send("one")
	b.working(kickoff.PhasePrototype)
	p.agents.set(func() { close(p.agents.gate); p.agents.gate = nil })
	b.until(statusFailed, kickoff.PhasePrototype)
	p.agents.set(func() { p.agents.fail = errors.New("no network again") })
	b.send("two")
	for v := b.view; !strings.Contains(v.Error, "again"); v = b.until(statusFailed, kickoff.PhasePrototype) {
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err == nil {
		t.Fatal("the command must end with the failure")
	}
	b = p.open()
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 new: one"+failNote+"\n2 new: two"+failNote)
	return b
}

func TestIgnoreTheFailedMessagesAndApprove(t *testing.T) {
	p := describedProject(t)
	b := failedOnce(t, p)
	b.stopWithCommit("") // the chat is in git now
	b = p.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	for name, ignore := range map[string][]int{"none": nil, "only one": {2}, "others": {7}} {
		if code, body := b.approve(ignore...); code != http.StatusBadRequest || !strings.Contains(body, "did not work on") {
			t.Errorf("ignoring %s: %d %s", name, code, body)
		}
		wantMessages(t, b.refresh(), "1 new: one"+failNote+"\n2 new: two"+failNote)
	}

	// The commit fails, so the step is not approved yet: they are marked.
	lock := filepath.Join(p.root, ".git", "index.lock")
	write(t, p.root, ".git/index.lock", "")
	if code, body := b.approve(1, 2); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	b.until(statusFailed, "")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	ran := p.agents.ran()
	b.mustAnswer(answerRetry, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := strings.TrimPrefix(p.agents.ran(), ran); strings.Contains(got, "> one") || strings.Contains(got, "> two") {
		t.Errorf("an agent got an ignored message:\n%s", got)
	}
}

// An approval that kickoff has to ask for again leaves them ignored, and they
// can be sent again.
func TestIgnoredMessagesCanBeSentAgain(t *testing.T) {
	p := describedProject(t)
	b := failedOnce(t, p)
	p.agents.set(func() { p.agents.replies = `{"1": "ok"}` })
	c, err := loadChat(p.opts.Layout)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := &session{chat: c}
	if err := elsewhere.approveWithout(&view{}, kickoff.PhasePrototype, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	// The page takes over the file, as after a failed approval.
	if code, _ := b.answer(answerApprove, ""); code != http.StatusBadRequest {
		t.Errorf("the list is shown first: %d", code)
	}
	wantMessages(t, b.refresh(), "1 ignored: one\n2 ignored: two")
	b.mustPost(messageRequest{Action: messageAgain, ID: 1})
	wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "1 answered: one = ok\n2 ignored: two")
	if got := p.agents.told(); got != "1" {
		t.Errorf("the run got the messages %q", got)
	}
	b.mustPost(messageRequest{Action: messageBack, ID: 2})
	b.refresh()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
}

func TestAMessageTheAgentWorksOnCantBeIgnored(t *testing.T) {
	root := t.TempDir()
	write(t, root, kickoff.ChatFile, `{"next": 3, "messages": [{"id": 1, "step": "prototype", "text": "a", "state": "new"}, {"id": 2, "step": "prototype", "text": "b", "state": "new"}]}`)
	c, err := loadChat(kickoff.Layout{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	c.list[0].State = messageSending
	s, shown := &session{chat: c}, &view{}
	if err := s.approveWithout(shown, kickoff.PhasePrototype, []int{1, 2}); err == nil {
		t.Error("it was ignored")
	}
	wantMessages(t, *shown, "1 sending: a\n2 new: b")
}

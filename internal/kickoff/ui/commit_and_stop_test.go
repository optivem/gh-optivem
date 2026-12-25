package ui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

// stopWithCommit presses "Commit and stop" and returns the last view.
func (b *browser) stopWithCommit(typed string) view {
	b.t.Helper()
	if code, body := b.commitAndStop(typed); code != http.StatusNoContent {
		b.t.Fatalf("commit and stop: %d %s", code, body)
	}
	v := b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		b.t.Fatal(err)
	}
	return v
}

// commitAndStop does it with what is typed in the chat's box, if anything.
func (b *browser) commitAndStop(typed string) (int, string) {
	b.t.Helper()
	r := request{Ask: b.view.Ask, Answer: answerCommit}
	if typed != "" {
		r.Message = &messageRequest{Text: typed}
	}
	body, err := json.Marshal(r)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/answer", b.secret, string(body), nil)
}

// clone is the project on another computer: only what was committed.
func (p *project) clone() *project {
	p.t.Helper()
	root := p.t.TempDir()
	git(p.t, p.root, "clone", "-q", p.root, root)
	for _, kv := range [][2]string{{"user.name", "other"}, {"user.email", "other@example.com"}, {"commit.gpgsign", "false"}} {
		git(p.t, root, "config", kv[0], kv[1])
	}
	fa := &fakeAgents{t: p.t, root: root}
	o := p.opts
	o.Layout.Root, o.Stdout, o.Agents, o.Commits = root, &bytes.Buffer{}, fa, kickoff.GitCommitter{Root: root}
	return &project{p.t, root, fa, o}
}

func (p *project) committed() string {
	return git(p.t, p.root, "show", "--format=%s", "--name-only", "HEAD")
}

func TestCommitAndStopContinuesInAFreshClone(t *testing.T) {
	p := describedProject(t)
	write(t, p.root, "own.txt", "changed by the user")
	write(t, p.root, "staged.txt", "staged by the user")
	git(t, p.root, "add", "staged.txt")
	b := p.open()
	v := b.prototype()
	const prototypeOnly = "docs/prototype/index.html," + kickoff.RoutesFile + "," + kickoff.ProgressFile
	if strings.Join(v.Unfinished, ",") != prototypeOnly || v.ChatFile != kickoff.ChatFile {
		t.Fatalf("the files before any message: %+v", v)
	}
	p.agents.set(func() { p.agents.replies = `{"1": "It is blue."}` })
	b.mustPost(onButton)
	const withChat = "docs/prototype/index.html," + kickoff.RoutesFile + "," + kickoff.ChatFile + "," + kickoff.ProgressFile
	if v = b.until(statusWaiting, kickoff.PhasePrototype); strings.Join(v.Unfinished, ",") != withChat {
		t.Fatalf("the files with a message: %+v", v)
	}
	b.halted("waits")
	v = b.stopWithCommit("and faster")
	if !strings.Contains(v.Notes, `"Kickoff: prototype in progress"`) || !strings.Contains(v.Notes, "run `git push` to continue on another computer") {
		t.Errorf("the page at the end: %q", v.Notes)
	}
	if got := p.committed(); got != "Kickoff: prototype in progress\n\n"+strings.ReplaceAll(withChat, ",", "\n") {
		t.Fatalf("the commit holds:\n%s", got)
	}
	if got := git(t, p.root, "status", "--porcelain"); got != "M own.txt\nA  staged.txt" {
		t.Errorf("the user's own work was touched, or something was left out: %q", got)
	}
	if got := git(t, p.root, "show", "HEAD:"+kickoff.ProgressFile); strings.Contains(got, "\n    prototype:") {
		t.Errorf("an approval was recorded:\n%s", got)
	}

	const list = "1 answered: make it blue\nand larger = It is blue.\n2 stopped: waits ! You stopped the agent.\n3 new: and faster ! " + savedNote
	other := p.clone()
	b = other.open()
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, list)
	if m := v.Messages[0]; m.Page != "order.html" || m.Targets[0].Element != "body > button" || v.Question != "" || len(v.Prototype) != 1 || len(v.Unfinished) != 0 {
		t.Errorf("the page in the clone: %+v", v)
	}
	if code, body := b.request("GET", v.PrototypeURL+"/index.html", "", "", nil); code != 200 || !strings.Contains(body, "version 2") {
		t.Errorf("the prototype in the clone: %d %s", code, body)
	}
	if got := other.agents.ran(); got != "" {
		t.Fatalf("the clone ran an agent:\n%s", got)
	}

	// Nothing changed there: it stops and says so.
	head := git(t, other.root, "rev-parse", "HEAD")
	if v = b.stopWithCommit(""); !strings.Contains(v.Notes, "Nothing to commit") || git(t, other.root, "rev-parse", "HEAD") != head {
		t.Errorf("with nothing to commit: %q", v.Notes)
	}

	// A second round trip: a newer list replaces the first, and the approval
	// removes the file in its own commit.
	b = other.open()
	b.until(statusWaiting, kickoff.PhasePrototype)
	b.mustPost(messageRequest{Action: messageBack, ID: 3})
	if v = b.refresh(); strings.Join(v.Unfinished, ",") != kickoff.ChatFile {
		t.Errorf("the files after a message was taken back: %v", v.Unfinished)
	}
	b.stopWithCommit("")
	if got := other.committed(); got != "Kickoff: prototype in progress\n\n"+kickoff.ChatFile {
		t.Fatalf("the second commit holds:\n%s", got)
	}
	git(t, p.root, "pull", "-q", "--ff-only", other.root, "HEAD")
	b = p.open()
	v = b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 answered: make it blue\nand larger = It is blue.\n2 stopped: waits ! You stopped the agent.")
	b.mustPost(messageRequest{Action: messageBack, ID: 2})
	if v = b.refresh(); strings.Join(v.Files, ",") != kickoff.ChatFile+","+kickoff.ProgressFile {
		t.Errorf("the approval's files: %v", v.Files)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := git(t, p.root, "show", "--format=%s", "--name-status", "HEAD"); got != "Kickoff: approve prototype\n\nD\t"+kickoff.ChatFile+"\nM\t"+kickoff.ProgressFile {
		t.Errorf("the approval's commit:\n%s", got)
	}
	if got := git(t, p.root, "log", "--format=%H", "--all", "--", ".gh-optivem"); got != "" {
		t.Errorf("run data was committed: %s", got)
	}
}

func TestCommitAndStopAtTheDiagram(t *testing.T) {
	const doc = "docs/use-cases/use-cases.md"
	p := describedProject(t)
	b := p.open()
	v := b.toDiagram()
	if strings.Join(v.Unfinished, ",") != doc || v.ChatFile != kickoff.ChatFile {
		t.Errorf("the listed files: %+v", v)
	}
	b.stopWithCommit("show the bank")
	if got := p.committed(); got != "Kickoff: use-case-diagram in progress\n\n"+doc+"\n"+kickoff.ChatFile {
		t.Errorf("the commit holds:\n%s", got)
	}
	other := p.clone()
	b = other.open()
	v = b.until(statusWaiting, kickoff.PhaseDiagram)
	if len(v.Docs) != 1 || v.Docs[0].Path != doc || other.agents.ran() != "" {
		t.Errorf("the clone: %+v\n%s", v, other.agents.ran())
	}
	wantMessages(t, v, "1 new: show the bank ! "+savedNote)
}

func TestAFailedCommitAndStopStaysAtTheStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	write(t, p.root, ".git/index.lock", "")
	if code, body := b.commitAndStop("keep me"); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	if !strings.Contains(v.Notes, "Nothing was committed") || !strings.Contains(v.Notes, "index.lock") {
		t.Fatalf("the page does not say why: %+v", v)
	}
	wantMessages(t, v, "1 new: keep me ! "+savedNote)
	if err := os.Remove(filepath.Join(p.root, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	if v = b.stopWithCommit(""); !strings.Contains(v.Notes, "prototype in progress") {
		t.Errorf("the second try: %+v", v)
	}
}

// Stopping without a commit after one that failed is an ordinary stop.
func TestStopForNowCommitsNothing(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	b.halted("waits")
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); v.Notes != "" {
		t.Errorf("notes %q", v.Notes)
	}
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	if got := p.subjects(); got != "scaffold\ndescription" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestCommitAndStopIsRefusedWhereItIsNotOffered(t *testing.T) {
	p := newProject(t)
	write(t, p.root, kickoff.ProductFile, product)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseDescription)
	if code, _ := b.commitAndStop(product); code != http.StatusBadRequest {
		t.Errorf("at the description: %d", code)
	}
	b.until(statusWaiting, kickoff.PhaseDescription)
	b.mustAnswer(answerStop, product)
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}

	p = describedProject(t)
	p.opts.NoCommit = true
	b = p.open()
	if v := b.prototype(); v.Commits || v.Unfinished != nil {
		t.Errorf("with --no-commit: %+v", v)
	}
	if code, _ := b.commitAndStop("x"); code != http.StatusBadRequest {
		t.Errorf("with --no-commit: %d", code)
	}
	if v := b.refresh(); len(v.Messages) != 0 || p.subjects() != "scaffold\ndescription" {
		t.Errorf("a refused answer did something: %+v", v)
	}
}

const savedNote = "Saved with “Commit and stop”, not sent."

// The file is the only copy, so what git pull brings is never written over.
func TestMessagesChangedOutsideThePageAreShownFirst(t *testing.T) {
	const pulled = `{"next": 8, "messages": [{"id": 7, "step": "prototype", "text": "from elsewhere", "state": "new"}]}`
	for name, act := range map[string]func(b *browser) (int, string){
		"send":    func(b *browser) (int, string) { return b.post(messageRequest{Action: messageSend, Text: "mine"}) },
		"approve": func(b *browser) (int, string) { return b.answer(answerApprove, "") },
		"commit":  func(b *browser) (int, string) { return b.commitAndStop("mine") },
	} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			b := p.open()
			b.prototype()
			b.halted("older")
			ran := p.agents.ran()
			write(t, p.root, kickoff.ChatFile, pulled)
			if code, body := act(b); code != http.StatusBadRequest || !strings.Contains(body, "changed outside this page") {
				t.Fatalf("%d %s", code, body)
			}
			wantMessages(t, b.refresh(), "7 new: from elsewhere")
			if p.agents.ran() != ran {
				t.Errorf("a refused message started the agent:\n%s", p.agents.ran())
			}
			p.agents.set(func() { p.agents.replies = `{"8": "ok"}` })
			b.send("mine")
			wantMessages(t, b.until(statusWaiting, kickoff.PhasePrototype), "7 new: from elsewhere\n8 answered: mine = ok")
		})
	}
}

func TestMessagesChangedWhileTheAgentRanAreKeptAside(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.prototype()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.replies = gate, `{"1": "done"}` })
	b.send("first")
	b.working(kickoff.PhasePrototype)
	write(t, p.root, kickoff.ChatFile, "another version")
	close(gate)
	v := b.until(statusWaiting, kickoff.PhasePrototype)
	wantMessages(t, v, "1 answered: first = done")
	if data, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(kickoff.ChatAside))); err != nil || string(data) != "another version" {
		t.Errorf("the other version: %q %v", data, err)
	}
	if said := history(t, v, kickoff.PhasePrototype); !strings.Contains(said, kickoff.ChatAside) {
		t.Errorf("it is not said:\n%s", said)
	}
}

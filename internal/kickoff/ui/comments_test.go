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
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

func (b *browser) comment(r commentRequest) (int, string) {
	b.t.Helper()
	body, err := json.Marshal(r)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.request("POST", b.base+"/api/comment", b.secret, string(body), nil)
}

func (b *browser) mustComment(r commentRequest) {
	b.t.Helper()
	if code, body := b.comment(r); code != http.StatusNoContent {
		b.t.Fatalf("%+v: %d %s", r, code, body)
	}
}

// refresh reads the state as it is now.
func (b *browser) refresh() view {
	b.t.Helper()
	return b.until(b.view.Status, b.view.Phase)
}

// comments is the list as "<id> <state>: <text>", with "= <reply>" or "! <note>".
func comments(v view) string {
	var out []string
	for _, c := range v.Comments {
		line := fmt.Sprintf("%d %s: %s", c.ID, c.State, c.Text)
		if c.Reply != "" {
			line += " = " + c.Reply
		}
		if c.Note != "" {
			line += " ! " + c.Note
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func wantComments(t *testing.T, v view, want string) {
	t.Helper()
	if got := comments(v); got != want {
		t.Fatalf("comments:\n%s\nwant:\n%s", got, want)
	}
}

func (f *fakeAgents) lastRun() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[len(f.runs)-1]
}

var onButton = commentRequest{Action: "add", Text: "make it blue\nand larger", Page: "order.html", Query: "?state=empty", Element: "body > button", Label: "Save order", X: 0.5, Y: 0.25}

func TestCommentsAreSentTogetherAndEachGetsItsReply(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustComment(onButton)
	b.mustComment(commentRequest{Action: "add", Text: "a typo"})
	b.mustComment(commentRequest{Action: "add", Text: "crop it", Page: "own/a.png", X: 0.4, Y: 0.625})
	b.mustComment(commentRequest{Action: "edit", ID: 2, Text: "use ${name} everywhere"})
	b.mustComment(commentRequest{Action: "add", Text: "never mind"})
	b.mustComment(commentRequest{Action: "delete", ID: 4})
	wantComments(t, b.refresh(), "1 new: make it blue\nand larger\n2 new: use ${name} everywhere\n3 new: crop it")
	if c := b.view.Comments[0]; c.Page != "order.html" || c.Query != "?state=empty" || c.Element != "body > button" || c.X != 0.5 {
		t.Fatalf("the place of the comment: %+v", c)
	}
	if got := p.agents.ran(); strings.Contains(got, "\n") {
		t.Fatalf("a comment started the agent:\n%s", got)
	}

	p.agents.set(func() { p.agents.replies = `{"1": "It is <b>blue</b> now.", "3": 7, "99": "who?"}` })
	b.mustAnswer(answerFeedback, "and faster")
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	want := "ux-prototyper: Comment 1, on docs/mockups/order.html?state=empty, element `body > button` with the text \"Save order\":\n> make it blue\n> and larger\n\n" +
		oneComment(2, "use ${name} everywhere") + "\n\n" +
		"Comment 3, on docs/mockups/own/a.png, at 40% from the left and 62% from the top of the image:\n> crop it\n\n" +
		oneComment(5, "and faster") + "\n\n" + replyInstructions
	if got := p.agents.lastRun(); got != want {
		t.Errorf("the agent got:\n%s\nwant:\n%s", got, want)
	}
	wantComments(t, v, "1 answered: make it blue\nand larger = It is <b>blue</b> now.\n"+
		"2 unanswered: use ${name} everywhere ! The agent wrote no reply to this comment.\n"+
		"3 unanswered: crop it ! The agent's reply to this comment is empty or not text.\n"+
		"5 unanswered: and faster ! The agent wrote no reply to this comment.")

	for _, r := range []commentRequest{{Action: "edit", ID: 1, Text: "x"}, {Action: "delete", ID: 1}, {Action: "resolve", ID: 99}} {
		if code, _ := b.comment(r); code != http.StatusBadRequest {
			t.Errorf("%+v on a sent comment: %d", r, code)
		}
	}
	b.mustComment(commentRequest{Action: "resolve", ID: 2})
	again := onButton
	again.Text, again.After = "darker", 1
	b.mustComment(again)
	b.refresh()
	b.mustAnswer(answerFeedback, "")
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	if got := p.agents.lastRun(); !strings.Contains(got, "> darker\nIt follows comment 1:\n> make it blue\n> and larger\nYour reply to that was:\n> It is <b>blue</b> now.") || strings.Contains(got, "Comment 2,") {
		t.Errorf("the agent got:\n%s", got)
	}
	// The replies of the round before are not read as this round's.
	if got := comments(v); !strings.Contains(got, "2 resolved: ") || !strings.HasSuffix(got, "6 unanswered: darker ! The agent finished without writing any reply.") {
		t.Errorf("comments:\n%s", got)
	}
}

func TestACommentOutlivesItsPage(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	write(t, p.root, "docs/mockups/order.html", "order")
	b.mustComment(onButton)
	b.refresh()
	p.agents.set(func() { p.agents.replies, p.agents.remove = `{"1": "It is part of the list now."}`, "order.html" })
	b.mustAnswer(answerFeedback, "")
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, "1 answered: make it blue\nand larger = It is part of the list now.")
	if mockupList(v.Mockups) != "General: index.html = index.html" || v.Comments[0].Page != "order.html" {
		t.Errorf("the page that is gone: %+v", v)
	}
}

// Kickoff removed the comments with the approval. A failure before the next
// agent must not bring them back.
func TestAFailureAfterTheApprovalDoesNotBringTheCommentsBack(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerFeedback, "blue")
	b.until(statusWaiting, kickoff.PhaseMockup)
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b.mustAnswer(answerApprove, "")
	b.until(statusFailed, kickoff.PhaseDiagram)
	if _, err := os.Stat(filepath.Join(p.root, kickoff.MockupComments)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the comments are back: %v", err)
	}
}

func TestADamagedOrOldRepliesFileAnswersNothing(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	write(t, p.root, kickoff.MockupReplies, `{"1": "from an earlier round"}`)
	b.mustAnswer(answerFeedback, "first")
	wantComments(t, b.until(statusWaiting, kickoff.PhaseMockup), "1 unanswered: first ! The agent finished without writing any reply.")
	for i, damaged := range []string{`{"2": "cut`, `["2"]`} {
		p.agents.set(func() { p.agents.replies = damaged })
		b.mustAnswer(answerFeedback, "next")
		v := b.until(statusWaiting, kickoff.PhaseMockup)
		if c := v.Comments[i+1]; c.State != commentUnanswered || c.Reply != "" || !strings.Contains(c.Note, "can't be read") {
			t.Errorf("%s: %+v", damaged, c)
		}
	}
	if _, err := os.Stat(filepath.Join(p.root, filepath.FromSlash(kickoff.MockupReplies))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the replies file stays: %v", err)
	}
}

func TestCommentsWaitWhileTheAgentWorks(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.replies = gate, `{"1": "done"}` })
	b.mustAnswer(answerFeedback, "first")
	for b.until(statusRunning, kickoff.PhaseMockup).Agent == "" {
		if b.view.Mockups == nil {
			t.Fatal("the mockups are gone between Send and the agent")
		}
	}
	if len(b.view.Mockups) != 1 {
		t.Fatalf("the mockups are not shown while the agent works: %+v", b.view)
	}
	if code, body := b.request("GET", b.view.MockupsURL+"/index.html", "", "", nil); code != 200 || !strings.Contains(body, "version 1") {
		t.Errorf("the mockup while the agent works: %d %s", code, body)
	}
	b.mustComment(commentRequest{Action: "add", Text: "second"})
	if code, _ := b.comment(commentRequest{Action: "edit", ID: 1, Text: "x"}); code != http.StatusBadRequest {
		t.Errorf("editing a comment the agent has: %d", code)
	}
	wantComments(t, b.refresh(), "1 sending: first\n2 new: second")
	close(gate)
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, "1 answered: first = done\n2 new: second")
	if strings.Contains(p.agents.lastRun(), "second") {
		t.Errorf("a waiting comment was sent:\n%s", p.agents.lastRun())
	}
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "1 comment was not sent") {
		t.Fatalf("approving with an unsent comment: %d %s", code, body)
	}
	if strings.Contains(p.subjects(), "approve") {
		t.Fatalf("commits:\n%s", p.subjects())
	}
	b.mustComment(commentRequest{Action: "delete", ID: 2})
	b.refresh()
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if code, _ := b.comment(commentRequest{Action: "add", Text: "too late"}); code != http.StatusBadRequest {
		t.Errorf("a comment after the mockup step: %d", code)
	}
}

func TestAFailedRoundKeepsItsComments(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustComment(onButton)
	b.refresh()
	p.agents.set(func() {
		p.agents.fail, p.agents.replies = errors.New("no network"), `{"1": "not really done"}`
	})
	b.mustAnswer(answerFeedback, "")
	v := b.until(statusFailed, kickoff.PhaseMockup)
	const kept = "1 new: make it blue\nand larger ! The agent failed before it was done with this comment. The next Send sends it again."
	wantComments(t, v, kept)
	p.agents.set(func() { p.agents.fail = errors.New("no network again") })
	b.mustAnswer(answerRetry, "")
	for v = b.until(statusFailed, kickoff.PhaseMockup); !strings.Contains(v.Error, "again"); v = b.until(statusFailed, kickoff.PhaseMockup) {
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err == nil {
		t.Fatal("the command must end with the failure")
	}

	b = p.open() // a new kickoff run
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, kept)
	p.agents.set(func() { p.agents.replies = `{"1": "blue"}` })
	b.mustAnswer(answerFeedback, "")
	wantComments(t, b.until(statusWaiting, kickoff.PhaseMockup), "1 answered: make it blue\nand larger = blue")
	if got := strings.Count(p.agents.ran(), "> make it blue"); got != 3 {
		t.Errorf("the comment was sent %d times, want 3", got)
	}
}

// The failure comes after Send and before the agent: its step can't be shown.
func TestCommentsAreSendableAfterAnyFailure(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	progress, err := os.ReadFile(filepath.Join(p.root, kickoff.ProgressFile))
	if err != nil {
		t.Fatal(err)
	}
	write(t, p.root, kickoff.ProgressFile, "approvals: [")
	b.mustAnswer(answerFeedback, "make it blue")
	v := b.until(statusFailed, kickoff.PhaseMockup)
	if got := comments(v); !strings.HasPrefix(got, "1 new: make it blue ! ") {
		t.Errorf("after the failure: %s", got)
	}
	b.mustAnswer(answerRetry, "") // it fails before the agent again
	for ask := v.Ask; v.Ask == ask; v = b.until(statusFailed, "") {
	}
	write(t, p.root, kickoff.ProgressFile, string(progress))
	p.agents.set(func() { p.agents.replies = `{"1": "blue"}` })
	b.mustAnswer(answerRetry, "")
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, "1 answered: make it blue = blue")
	if got := strings.Count(p.agents.ran(), "> make it blue"); got != 1 {
		t.Errorf("the agent got the comment %d times", got)
	}
}

func TestAnApprovalNeedsEveryCommentSentAndDone(t *testing.T) {
	for state, refused := range map[string]bool{commentNew: true, commentSending: true, commentAnswered: false, commentUnanswered: false, commentResolved: false} {
		c := commentStore{list: []comment{{ID: 1, State: state}}}
		if err := c.refuseUnsent(); (err != nil) != refused {
			t.Errorf("%s: %v", state, err)
		}
	}
}

// bashClaude is an agent whose Bash command writes where it must not. It runs
// behind kickoff's own check.
type bashClaude struct{ run func() }

func (c bashClaude) Run(_ context.Context, o clauderun.RunOpts) (clauderun.RunResult, error) {
	c.run()
	return clauderun.RunResult{SessionID: o.SessionID + o.ResumeSession}, nil
}

func TestAnAgentCantWriteTheCommentsOfThePage(t *testing.T) {
	const forged = `{"next": 2, "comments": [{"id": 1, "text": "forged", "state": "new"}]}`
	for name, tc := range map[string]struct {
		during string // a comment the user adds while the agent runs
		want   string
		fails  bool
	}{
		"empty list":      {"", "", true},
		"the user writes": {"mine", "1 new: mine", false},
	} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			write(t, p.root, "docs/mockups/index.html", "mine")
			started, goOn := make(chan struct{}), make(chan struct{})
			p.opts.Agents = kickoff.AgentRunner{Layout: p.opts.Layout, Stdout: io.Discard, Stderr: io.Discard, Claude: bashClaude{func() {
				if tc.fails {
					write(t, p.root, kickoff.MockupComments, forged)
				}
				close(started)
				<-goOn
			}}}
			b := p.open()
			<-started
			b.until(statusRunning, kickoff.PhaseMockup)
			if tc.fails { // the page must not take the agent's list as the user's
				if code, body := b.comment(commentRequest{Action: "add", Text: "mine"}); code != http.StatusBadRequest {
					t.Errorf("a comment on top of the agent's list: %d %s", code, body)
				}
			} else {
				b.mustComment(commentRequest{Action: "add", Text: tc.during})
			}
			close(goOn)
			status := statusWaiting
			if tc.fails {
				status = statusFailed
			}
			v := b.until(status, kickoff.PhaseMockup)
			if tc.fails && (!strings.Contains(v.Error, "outside its scope") || !strings.Contains(v.Error, kickoff.MockupComments)) {
				t.Errorf("the error: %s", v.Error)
			}
			wantComments(t, v, tc.want)
			c, err := loadComments(p.opts.Layout)
			if err != nil {
				t.Fatal(err)
			}
			wantComments(t, view{Comments: c.list}, tc.want)
		})
	}
}

func TestCommentsOfAKilledRunAreSentAgain(t *testing.T) {
	root := t.TempDir()
	write(t, root, kickoff.MockupComments, `{"next": 9, "comments": [{"id": 3, "text": "first", "state": "sending"}, {"id": 4, "text": "ok", "state": "answered", "reply": "done"}]}`)
	l := kickoff.Layout{Root: root}
	c, err := loadComments(l)
	if err != nil {
		t.Fatal(err)
	}
	wantComments(t, view{Comments: c.list}, "3 new: first ! "+interrupted+"\n4 answered: ok = done")
	if err := c.send("next"); err != nil || c.list[2].ID != 9 {
		t.Errorf("a number was used again: %+v %v", c.list, err)
	}
	long := strings.Repeat("x", 2*maxReplyText+1)
	for _, damaged := range []string{
		``, `{`, `null`, `{}`, `[]`, `{"next": 1}`, "<<<<<<< HEAD\n{}",
		`{"comments": [{"id": 1, "text": "x", "state": "approved"}]}`,
		`{"comments": [{"id": 1, "text": "x", "state": "new", "page": "../x"}]}`,
		`{"comments": [{"id": 1, "text": "x", "state": "new"}, {"id": 1, "text": "y", "state": "new"}]}`,
		`{"comments": [{"id": 9223372036854775807, "text": "x", "state": "new"}]}`,
		`{"next": 9223372036854775807, "comments": []}`,
		`{"comments": [{"id": 1, "text": "x", "state": "answered", "reply": "` + long + `"}]}`,
		`{"comments": [` + strings.Repeat(`{"id": 1, "text": "x", "state": "new"},`, maxComments) + `{"id": 2, "text": "x", "state": "new"}]}`,
	} {
		write(t, root, kickoff.MockupComments, damaged)
		if _, err := loadComments(l); err == nil || !strings.Contains(err.Error(), kickoff.MockupComments) {
			t.Errorf("%.80s: %v", damaged, err)
		}
	}
	if err := os.Remove(l.Abs(kickoff.MockupComments)); err != nil {
		t.Fatal(err)
	}
	write(t, root, "elsewhere.json", `{"next": 1, "comments": []}`)
	link(t, filepath.Join(root, "elsewhere.json"), l.Abs(kickoff.MockupComments))
	if _, err := loadComments(l); err == nil || !strings.Contains(err.Error(), kickoff.MockupComments) {
		t.Errorf("a link: %v", err)
	}
}

// What a mockup sends reaches kickoff only as a comment, and only a comment
// with a place a mockup can have.
func TestRefusedComments(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.mockups()
	for name, change := range map[string]func(*commentRequest){
		"no text":             func(r *commentRequest) { r.Text = " \n" },
		"long text":           func(r *commentRequest) { r.Text = strings.Repeat("x", maxCommentText+1) },
		"outside the mockups": func(r *commentRequest) { r.Page = "../product.md" },
		"another address":     func(r *commentRequest) { r.Page = "//example.com/a.html" },
		"no query":            func(r *commentRequest) { r.Query = "/../x" },
		"long element":        func(r *commentRequest) { r.Element = strings.Repeat("x", maxPlace+1) },
		"lines in the label":  func(r *commentRequest) { r.Label = "a\n## New task" },
		"outside the element": func(r *commentRequest) { r.X = 1.5 },
		"place without page":  func(r *commentRequest) { r.Page, r.Query = "", "" },
		"unknown action":      func(r *commentRequest) { r.Action = "approve" },
		"follows nothing":     func(r *commentRequest) { r.After = 7 },
	} {
		r := onButton
		change(&r)
		if code, body := b.comment(r); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	for _, body := range []string{`{"action":"add","text":"x","state":"answered"}`, fmt.Sprintf(`{"ask":%d,"answer":"approve"}`, v.Ask), `[]`, `{"action":"add","text":"x","x":"1"}`} {
		if code, _ := b.request("POST", b.base+"/api/comment", b.secret, body, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, code)
		}
	}
	if v = b.refresh(); comments(v) != "" || v.Status != statusWaiting || strings.Contains(p.subjects(), "approve") || strings.Contains(p.agents.ran(), "\n") {
		t.Errorf("a refused comment did something: %+v\n%s", v, p.agents.ran())
	}
}

func TestStartingTheMockupsAgainDropsTheComments(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustAnswer(answerFeedback, "old")
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	p.opts.Redo, p.opts.FromScratch = kickoff.PhaseMockup, true
	b = p.open()
	if v := b.until(statusWaiting, kickoff.PhaseMockup); !strings.Contains(v.Question, "Delete these files") || len(v.Comments) != 1 {
		t.Fatalf("before the deletion: %+v", v)
	}
	b.mustAnswer(answerYes, "")
	wantComments(t, b.mockups(), "")
	if _, err := os.Stat(filepath.Join(p.root, filepath.FromSlash(kickoff.MockupComments))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old comments stay: %v", err)
	}
}

func TestTheScriptIsAddedOnlyWhileServing(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	v := b.mockups()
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
		write(t, p.root, kickoff.MockupsDir+"/"+f, content)
	}
	get := func(path string, change func(*http.Request)) string {
		t.Helper()
		code, body := b.request("GET", v.MockupsURL+path, "", "", change)
		if code != 200 {
			t.Errorf("%s: %d %s", path, code, body)
		}
		return body
	}
	with := "\n" + commentScriptTag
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
		t.Errorf("an image to comment on: %s", got)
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
	script := get(commentScript, nil)
	if !strings.Contains(script, `const review = "`+b.base+`";`) || strings.Contains(script, b.secret) {
		t.Error("the script must know the review page's address, and never its key")
	}
	if code, _ := b.request("GET", v.MockupsURL+"/gone.png?kickoff-image", "", "", nil); code != http.StatusNotFound {
		t.Errorf("an image that is not there: %d", code)
	}
	for f, content := range files {
		if data, err := os.ReadFile(filepath.Join(p.root, "docs", "mockups", filepath.FromSlash(f))); err != nil || string(data) != content {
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

// The page's own check of what a mockup sends runs in Node, which the page
// itself doesn't need.
func TestThePageAcceptsOnlyPlacesFromAMockup(t *testing.T) {
	node := needNode(t)
	for name := range map[string]bool{"app.js": true, "comments.js": true, "mockup.js": true} {
		if out, err := exec.Command(node, "--check", filepath.Join("page", name)).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	if out, err := exec.Command(node, filepath.Join("testdata", "messages.js")).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

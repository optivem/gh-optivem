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
func (b *browser) stopWithCommit(text string, box *commentRequest) view {
	b.t.Helper()
	if code, body := b.commitAndStop(text, box); code != http.StatusNoContent {
		b.t.Fatalf("commit and stop: %d %s", code, body)
	}
	v := b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		b.t.Fatal(err)
	}
	return v
}

func (b *browser) commitAndStop(text string, box *commentRequest) (int, string) {
	b.t.Helper()
	body, err := json.Marshal(request{Ask: b.view.Ask, Answer: answerCommit, Text: text, Comment: box})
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
	v := b.mockups()
	const mockupsOnly = "docs/mockups/index.html," + kickoff.ProgressFile
	if strings.Join(v.Unfinished, ",") != mockupsOnly || v.CommentsFile != kickoff.MockupComments {
		t.Fatalf("the files before any comment: %+v", v)
	}
	p.agents.set(func() { p.agents.replies = `{"1": "It is blue."}` })
	b.mustComment(onButton)
	const withComments = "docs/mockups/index.html," + kickoff.MockupComments + "," + kickoff.ProgressFile
	if v = b.refresh(); strings.Join(v.Unfinished, ",") != withComments || strings.Join(v.Files, ",") != mockupsOnly {
		t.Fatalf("the files with a comment: %+v", v)
	}
	b.mustAnswer(answerFeedback, "")
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustComment(commentRequest{Action: "add", Text: "waits"})
	b.refresh()

	// The open box edits the waiting comment, and the general box holds text.
	v = b.stopWithCommit("and faster", &commentRequest{Action: "edit", ID: 2, Text: "waits, edited"})
	if !strings.Contains(v.Notes, `"Kickoff: mockup in progress"`) || !strings.Contains(v.Notes, "run `git push` to continue on another computer") {
		t.Errorf("the page at the end: %q", v.Notes)
	}
	if got := p.committed(); got != "Kickoff: mockup in progress\n\n"+strings.ReplaceAll(withComments, ",", "\n") {
		t.Fatalf("the commit holds:\n%s", got)
	}
	if got := git(t, p.root, "status", "--porcelain"); got != "M own.txt\nA  staged.txt" {
		t.Errorf("the user's own work was touched, or something was left out: %q", got)
	}
	if got := git(t, p.root, "show", "HEAD:"+kickoff.ProgressFile); strings.Contains(got, "approvals:") {
		t.Errorf("an approval was recorded:\n%s", got)
	}

	const list = "1 answered: make it blue\nand larger = It is blue.\n2 new: waits, edited\n3 new: and faster"
	other := p.clone()
	b = other.open()
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, list)
	if c := v.Comments[0]; c.Page != "order.html" || c.Element != "body > button" || v.Question != "" || len(v.Mockups) != 1 || len(v.Unfinished) != 0 {
		t.Errorf("the page in the clone: %+v", v)
	}
	if code, body := b.request("GET", v.MockupsURL+"/index.html", "", "", nil); code != 200 || !strings.Contains(body, "version 2") {
		t.Errorf("the mockup in the clone: %d %s", code, body)
	}
	if got := other.agents.ran(); got != "" {
		t.Fatalf("the clone ran an agent:\n%s", got)
	}

	// Nothing changed there: it stops and says so.
	head := git(t, other.root, "rev-parse", "HEAD")
	if v = b.stopWithCommit("", nil); !strings.Contains(v.Notes, "Nothing to commit") || git(t, other.root, "rev-parse", "HEAD") != head {
		t.Errorf("with nothing to commit: %q", v.Notes)
	}

	// A second round trip: a newer list replaces the first, and the approval
	// removes the file in its own commit.
	b = other.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustComment(commentRequest{Action: "delete", ID: 3})
	b.refresh()
	b.stopWithCommit("", nil)
	if got := other.committed(); got != "Kickoff: mockup in progress\n\n"+kickoff.MockupComments {
		t.Fatalf("the second commit holds:\n%s", got)
	}
	git(t, p.root, "pull", "-q", "--ff-only", other.root, "HEAD")
	b = p.open()
	v = b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, "1 answered: make it blue\nand larger = It is blue.\n2 new: waits, edited")
	b.mustComment(commentRequest{Action: "delete", ID: 2})
	if v = b.refresh(); strings.Join(v.Files, ",") != kickoff.MockupComments+","+kickoff.ProgressFile {
		t.Errorf("the approval's files: %v", v.Files)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := git(t, p.root, "show", "--format=%s", "--name-status", "HEAD"); got != "Kickoff: approve mockup\n\nD\t"+kickoff.MockupComments+"\nM\t"+kickoff.ProgressFile {
		t.Errorf("the approval's commit:\n%s", got)
	}
	if got := git(t, p.root, "log", "--format=%H", "--all", "--", ".gh-optivem"); got != "" {
		t.Errorf("run data was committed: %s", got)
	}
}

func TestCommitAndStopAtTheDiagramAndTheUseCases(t *testing.T) {
	for _, tc := range []struct {
		phase        kickoff.Phase
		subject, doc string
	}{
		{kickoff.PhaseDiagram, "Kickoff: use-case-diagram in progress", "docs/use-cases/use-cases.md"},
		{kickoff.PhaseUseCases, "Kickoff: use-cases in progress", "docs/use-cases/UC-001-book.md"},
	} {
		t.Run(string(tc.phase), func(t *testing.T) {
			p := describedProject(t)
			b := p.open()
			b.mockups()
			b.mustAnswer(answerApprove, "")
			v := b.until(statusWaiting, kickoff.PhaseDiagram)
			if tc.phase == kickoff.PhaseUseCases {
				b.mustAnswer(answerApprove, "")
				v = b.until(statusWaiting, kickoff.PhaseUseCases)
			}
			if strings.Join(v.Unfinished, ",") != tc.doc || v.CommentsFile != "" {
				t.Errorf("the listed files: %+v", v)
			}
			// Text that was typed is not lost silently.
			if code, body := b.commitAndStop("show the bank", nil); code != http.StatusBadRequest || !strings.Contains(body, "does not keep the feedback") {
				t.Fatalf("with unsent feedback: %d %s", code, body)
			}
			b.until(statusWaiting, tc.phase)
			b.stopWithCommit("", nil)
			if got := p.committed(); got != tc.subject+"\n\n"+tc.doc {
				t.Errorf("the commit holds:\n%s", got)
			}
			other := p.clone()
			b = other.open()
			v = b.until(statusWaiting, tc.phase)
			if len(v.Docs) != 1 || v.Docs[0].Path != tc.doc || other.agents.ran() != "" {
				t.Errorf("the clone: %+v\n%s", v, other.agents.ran())
			}
		})
	}
}

func TestAFailedCommitAndStopStaysAtTheStep(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	write(t, p.root, ".git/index.lock", "")
	if code, body := b.commitAndStop("keep me", nil); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, body)
	}
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	if !strings.Contains(v.Notes, "Nothing was committed") || !strings.Contains(v.Notes, "index.lock") {
		t.Fatalf("the page does not say why: %+v", v)
	}
	wantComments(t, v, "1 new: keep me")
	if err := os.Remove(filepath.Join(p.root, ".git", "index.lock")); err != nil {
		t.Fatal(err)
	}
	if v = b.stopWithCommit("", nil); !strings.Contains(v.Notes, "mockup in progress") {
		t.Errorf("the second try: %+v", v)
	}
}

// Stopping without a commit after one that failed is an ordinary stop.
func TestStopForNowCommitsNothing(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustComment(onButton)
	b.refresh()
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
	if code, _ := b.commitAndStop(product, nil); code != http.StatusBadRequest {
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
	if v := b.mockups(); v.Commits || v.Unfinished != nil {
		t.Errorf("with --no-commit: %+v", v)
	}
	if code, _ := b.commitAndStop("x", nil); code != http.StatusBadRequest {
		t.Errorf("with --no-commit: %d", code)
	}
	if v := b.refresh(); len(v.Comments) != 0 || p.subjects() != "scaffold\ndescription" {
		t.Errorf("a refused answer did something: %+v", v)
	}
}

// The file is the only copy, so what git pull brings is never written over.
func TestCommentsChangedOutsideThePageAreShownFirst(t *testing.T) {
	const pulled = `{"next": 8, "comments": [{"id": 7, "text": "from elsewhere", "state": "new"}]}`
	for name, act := range map[string]func(b *browser) (int, string){
		"add":     func(b *browser) (int, string) { return b.comment(commentRequest{Action: "add", Text: "mine"}) },
		"send":    func(b *browser) (int, string) { return b.answer(answerFeedback, "mine") },
		"approve": func(b *browser) (int, string) { return b.answer(answerApprove, "") },
		"commit":  func(b *browser) (int, string) { return b.commitAndStop("mine", nil) },
	} {
		t.Run(name, func(t *testing.T) {
			p := describedProject(t)
			b := p.open()
			b.mockups()
			b.mustComment(commentRequest{Action: "add", Text: "older"})
			b.refresh()
			write(t, p.root, kickoff.MockupComments, pulled)
			if code, body := act(b); code != http.StatusBadRequest || !strings.Contains(body, "changed outside this page") {
				t.Fatalf("%d %s", code, body)
			}
			wantComments(t, b.refresh(), "7 new: from elsewhere")
			b.mustComment(commentRequest{Action: "add", Text: "mine"})
			wantComments(t, b.refresh(), "7 new: from elsewhere\n8 new: mine")
		})
	}
}

func TestCommentsChangedWhileTheAgentRanAreKeptAside(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate, p.agents.replies = gate, `{"1": "done"}` })
	b.mustAnswer(answerFeedback, "first")
	for b.until(statusRunning, kickoff.PhaseMockup).Agent == "" {
	}
	write(t, p.root, kickoff.MockupComments, "another version")
	close(gate)
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	wantComments(t, v, "1 answered: first = done")
	if data, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(kickoff.MockupCommentsAside))); err != nil || string(data) != "another version" {
		t.Errorf("the other version: %q %v", data, err)
	}
	if said := history(t, v, kickoff.PhaseMockup); !strings.Contains(said, kickoff.MockupCommentsAside) {
		t.Errorf("it is not said:\n%s", said)
	}
}

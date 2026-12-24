package ui

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

const uploads = ".gh-optivem/kickoff/mockups-upload"

// zipOf is a zip with the given entries, in name, content pairs.
func zipOf(t *testing.T, pairs ...string) string {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for i := 0; i < len(pairs); i += 2 {
		e, err := w.Create(pairs[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(e, pairs[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func (b *browser) upload(content string) (int, string) {
	b.t.Helper()
	return b.request("POST", b.base+"/api/mockups?ask="+strconv.Itoa(b.view.Ask), b.secret, content, nil)
}

func (b *browser) mustUpload(content string) {
	b.t.Helper()
	if code, body := b.upload(content); code != http.StatusNoContent {
		b.t.Fatalf("upload: %d %s", code, body)
	}
}

func (p *project) wantNoUpload() {
	p.t.Helper()
	if _, err := os.Lstat(filepath.Join(p.root, filepath.FromSlash(uploads))); !errors.Is(err, fs.ErrNotExist) {
		p.t.Errorf("the uploaded copy is still there (%v)", err)
	}
}

// files is every file of the project outside .git, with its content.
func (p *project) files() map[string]string {
	p.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(p.root, func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		data, err := os.ReadFile(f)
		out[strings.TrimPrefix(filepath.ToSlash(f), filepath.ToSlash(p.root)+"/")] = string(data)
		return err
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

// startOver presses "Start the mockups again" and returns the question.
func (b *browser) startOver() view {
	b.t.Helper()
	b.mustAnswer(answerOver, "")
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	if !v.StartOver || !strings.Contains(v.Question, "Delete these files") {
		b.t.Fatalf("want the question about the deletion: %+v", v)
	}
	return v
}

func (b *browser) yes() view {
	b.t.Helper()
	b.mustAnswer(answerYes, "")
	return b.until(statusWaiting, kickoff.PhaseMockup)
}

func TestStartTheMockupsAgainOnThePage(t *testing.T) {
	old := maxUpload
	maxUpload = 5000
	t.Cleanup(func() { maxUpload = old })
	p := describedProject(t)
	b := p.open()
	b.mockups()
	p.agents.set(func() { p.agents.replies = `{"1": "It is blue."}` })
	b.mustAnswer(answerFeedback, "blue")
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustComment(commentRequest{Action: "add", Text: "waits"})
	write(t, p.root, kickoff.MockupsSession, "{}")
	before, comments := p.files(), comments(b.refresh())
	unchanged := func(when string) {
		t.Helper()
		v := b.until(statusWaiting, kickoff.PhaseMockup)
		if v.Mockups == nil || v.StartOver || v.MockupSet != 0 {
			t.Fatalf("%s: want the review of the mockups: %+v", when, v)
		}
		wantComments(t, v, comments)
		if now := p.files(); !maps.Equal(before, now) {
			t.Fatalf("%s: files changed:\n%v\nwant\n%v", when, now, before)
		}
	}

	v := b.startOver()
	for _, want := range []string{"docs/mockups/index.html (never committed to git, can't be restored)", kickoff.MockupComments + " (1 comment was not sent to the agent; never committed"} {
		if !strings.Contains(v.Notes, want) {
			t.Errorf("the list misses %q:\n%s", want, v.Notes)
		}
	}
	if !strings.Contains(v.Question, "(2, of which 2 can't") {
		t.Errorf("question: %s", v.Question)
	}
	b.mustAnswer(answerNo, "")
	unchanged("no")
	b.startOver()
	b.mustAnswer(answerStop, "")
	unchanged("back at the deletion")
	b.startOver()
	if v = b.yes(); !strings.Contains(v.Question, "mockups of your own") {
		t.Fatalf("want the question about own mockups: %+v", v)
	}
	b.mustAnswer(answerStop, "")
	unchanged("back at the own mockups")
	b.startOver()
	b.yes()
	if v = b.yes(); !v.AskZip || !v.StartOver {
		t.Fatalf("want the question for a zip: %+v", v)
	}
	b.mustAnswer(answerStop, "")
	unchanged("back at the zip")

	b.startOver()
	b.yes()
	b.yes()
	for name, tc := range map[string]struct{ content, want string }{
		"no zip":       {"<h1>hi</h1>", "not a zip file"},
		"no mockup":    {zipOf(t, "notes.txt", "x"), "no image"},
		"outside path": {zipOf(t, "index.html", "x", "../evil.html", "x"), "outside the mockups folder"},
		"empty":        {"", "not a zip file"},
	} {
		b.mustUpload(tc.content)
		if v = b.until(statusWaiting, kickoff.PhaseMockup); !v.AskZip || !strings.Contains(v.Notes, tc.want) || strings.Contains(v.Notes, "upload-") {
			t.Fatalf("%s: %+v", name, v)
		}
		if now := p.files(); !maps.Equal(before, now) {
			t.Fatalf("%s: files changed: %v", name, now)
		}
		p.wantNoUpload()
	}
	for name, change := range map[string]func(*http.Request){
		"too large":                 nil,
		"too large, size not given": func(r *http.Request) { r.ContentLength = -1 },
	} {
		code, body := b.request("POST", b.base+"/api/mockups?ask="+strconv.Itoa(v.Ask), b.secret, strings.Repeat("a", 5001), change)
		if code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "too large") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		p.wantNoUpload()
	}
	b.mustUpload(zipOf(t, "home.html", "my own"))
	if v = b.until(statusWaiting, kickoff.PhaseMockup); !strings.Contains(v.Question, "exactly as they are") {
		t.Fatalf("want the question how to use them: %+v", v)
	}
	p.wantNoUpload()
	b.mustAnswer(answerStop, "")
	unchanged("back after a good zip")

	ran := p.agents.ran()
	b.startOver()
	b.yes()
	b.yes()
	b.mustUpload(zipOf(t, "home.html", "my own"))
	b.until(statusWaiting, kickoff.PhaseMockup)
	v = b.yes()
	if mockupList(v.Mockups) != "General: home.html = home.html" || len(v.Comments) != 0 || v.MockupSet != 1 || v.StartOver || p.agents.ran() != ran {
		t.Fatalf("after starting again: %+v", v)
	}
	now := p.files()
	for _, gone := range []string{"docs/mockups/index.html", kickoff.MockupComments, kickoff.MockupsSession} {
		if _, ok := now[gone]; ok {
			t.Errorf("%s is still there", gone)
		}
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
}

// The mockups were approved and committed, so the page is at a later step.
func TestStartTheMockupsAgainAfterTheirApproval(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.toUseCases()
	head := git(t, p.root, "rev-parse", "HEAD")
	v := b.startOver()
	if strings.Contains(v.Notes, "can't be restored") || v.Question != "Delete these files (1)?" {
		t.Errorf("committed files can be restored: %s\n%s", v.Question, v.Notes)
	}
	b.mustAnswer(answerNo, "")
	if v = b.until(statusWaiting, kickoff.PhaseUseCases); len(v.Docs) != 1 || git(t, p.root, "status", "--porcelain", "--", "docs/mockups", kickoff.ProgressFile) != "" {
		t.Fatalf("no must go back to the use cases: %+v", v)
	}

	b.startOver()
	b.yes()
	b.yes()
	b.mustUpload(zipOf(t, "home.html", "my own"))
	b.until(statusWaiting, kickoff.PhaseMockup)
	if v = b.yes(); stepStatuses(v) != "done waiting todo todo todo" || git(t, p.root, "rev-parse", "HEAD") != head {
		t.Fatalf("after starting again: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := git(t, p.root, "show", "--no-renames", "--format=%s", "--name-status", "HEAD"); !strings.Contains(got, "D\tdocs/mockups/index.html") || !strings.Contains(got, "A\tdocs/mockups/home.html") {
		t.Errorf("the approval's commit:\n%s", got)
	}
	if got := strings.Count(p.agents.ran(), kickoff.AgentDiagramWriter); got != 2 {
		t.Errorf("the diagram agent ran %d times, want 2:\n%s", got, p.agents.ran())
	}
}

// Without own mockups the agent makes new ones, and the page doesn't ask twice.
// The committed comments go with the next approval. The flags the command was
// started with answer nothing here.
func TestStartTheMockupsAgainWithTheAgent(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.mockups()
	b.mustComment(commentRequest{Action: "add", Text: "blue"})
	b.refresh()
	b.stopWithCommit("", nil)

	p.opts.Redo, p.opts.FromScratch, p.opts.Yes, p.opts.MockupsAsIs = kickoff.PhaseMockup, true, true, true
	p.opts.Mockups = t.TempDir()
	write(t, p.opts.Mockups, "flag.html", "from the flag")
	b = p.open()
	if v := b.until(statusWaiting, kickoff.PhaseMockup); mockupList(v.Mockups) != "General: flag.html = flag.html" {
		t.Fatalf("the flags: %+v", v)
	}
	b.startOver()
	b.yes()
	gate := make(chan struct{})
	p.agents.set(func() { p.agents.gate = gate })
	b.mustAnswer(answerNo, "")
	for b.until(statusRunning, kickoff.PhaseMockup).Agent == "" {
	}
	if code, _ := b.answer(answerOver, ""); code != http.StatusConflict {
		t.Errorf("starting again while an agent works: %d", code)
	}
	if code, _ := b.upload(zipOf(t, "a.html", "x")); code != http.StatusConflict {
		t.Errorf("an upload while an agent works: %d", code)
	}
	p.wantNoUpload()
	close(gate)
	v := b.until(statusWaiting, kickoff.PhaseMockup)
	if v.Question != "" || mockupList(v.Mockups) != "General: index.html = index.html" {
		t.Fatalf("after the agent: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusWaiting, kickoff.PhaseDiagram)
	if got := git(t, p.root, "show", "--no-renames", "--format=%s", "--name-status", "HEAD"); !strings.Contains(got, "D\t"+kickoff.MockupComments) {
		t.Errorf("the approval's commit:\n%s", got)
	}
}

func TestOnlyThePageCanUpload(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	good := zipOf(t, "home.html", "my own")
	b.until(statusWaiting, kickoff.PhaseMockup)
	if code, _ := b.upload(good); code != http.StatusConflict {
		t.Errorf("an upload nobody asked for: %d", code)
	}
	v := b.yes()
	at := b.base + "/api/mockups?ask=" + strconv.Itoa(v.Ask)
	for name, tc := range map[string]struct {
		secret, origin string
	}{
		"no secret":        {"", ""},
		"wrong secret":     {strings.Repeat("0", 64), ""},
		"another website":  {b.secret, "https://example.com"},
		"a mockup":         {b.secret, v.MockupsURL},
		"a mockup, no key": {"", v.MockupsURL},
	} {
		if code, _ := b.request("POST", at, tc.secret, good, func(r *http.Request) {
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
		}); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, code)
		}
	}
	for name, body := range map[string]string{
		"a path":            `{"ask":` + strconv.Itoa(v.Ask) + `,"answer":"path","text":"own.txt"}`,
		"a zip by its path": `{"ask":` + strconv.Itoa(v.Ask) + `,"answer":"zip","text":"own.zip","upload":"own.zip"}`,
	} {
		if code, _ := b.request("POST", b.base+"/api/answer", b.secret, body, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	p.wantNoUpload()
	b.refresh()
	b.mustUpload(good)
	b.until(statusWaiting, kickoff.PhaseMockup)
}

// The command is stopped while the browser still sends the file.
func TestStoppingRemovesAnUploadOnItsWay(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	v := b.yes()
	body, file := io.Pipe()
	req, err := http.NewRequest("POST", b.base+"/api/mockups?ask="+strconv.Itoa(v.Ask), body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(secretHeader, b.secret)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	if _, err := io.WriteString(file, "the first part"); err != nil {
		t.Fatal(err)
	}
	saving := func() bool {
		found, err := filepath.Glob(filepath.Join(p.root, filepath.FromSlash(uploads), "upload-*.zip"))
		return err == nil && len(found) == 1
	}
	for deadline := time.Now().Add(20 * time.Second); !saving(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the upload was never saved")
		}
	}
	b.stop()
	if err := b.ended(); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped command: %v", err)
	}
	p.wantNoUpload()
	file.Close()
	<-sent
}

// A zip that was handed in just as the command stopped is removed too.
func TestClosingRemovesAZipNobodyUsed(t *testing.T) {
	p := describedProject(t)
	srv, err := startServer(p.opts.Layout, func(err error) { t.Error(err) })
	if err != nil {
		t.Fatal(err)
	}
	zip, err := kickoff.SaveMockupsUpload(p.opts.Layout, strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	srv.session.uploads = []string{zip}
	srv.close()
	p.wantNoUpload()
}

func TestUploadsOfAKilledRunAreRemovedAtTheNextStart(t *testing.T) {
	p := describedProject(t)
	write(t, p.root, uploads+"/upload-123.zip", "left behind")
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	p.wantNoUpload()
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}

	write(t, p.root, uploads+"/upload-123.zip", "left behind")
	write(t, p.root, uploads+"/mine.zip", "the user's")
	b = p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	now := p.files()
	if _, ok := now[uploads+"/upload-123.zip"]; ok || now[uploads+"/mine.zip"] != "the user's" {
		t.Errorf("want only kickoff's own file removed: %v", now)
	}
}

// holdUpload makes the file that is being received impossible to remove until
// release is called.
func holdUpload(t *testing.T, path string) (release func()) {
	t.Helper()
	if runtime.GOOS == "windows" { // an open file can't be removed
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return func() { f.Close() }
	}
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	return func() { os.Chmod(dir, 0o755) }
}

// A part that can't be removed is reported, and removed at the end of the run.
func TestAnUploadThatCannotBeRemovedIsReported(t *testing.T) {
	old := maxUpload
	maxUpload = 5000
	t.Cleanup(func() { maxUpload = old })
	p := describedProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	v := b.yes()
	body, file := io.Pipe()
	released := make(chan func(), 1)
	go func() {
		defer file.Close()
		if _, err := io.WriteString(file, "the first part"); err != nil {
			t.Error(err)
		}
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if found, _ := filepath.Glob(filepath.Join(p.root, filepath.FromSlash(uploads), "upload-*.zip")); len(found) == 1 {
				released <- holdUpload(t, found[0])
				io.WriteString(file, strings.Repeat("a", 5001))
				return
			}
		}
		t.Error("the upload was never saved")
		released <- func() {}
	}()
	code, answer := b.request("POST", b.base+"/api/mockups?ask="+strconv.Itoa(v.Ask), b.secret, "", func(r *http.Request) {
		r.Body, r.ContentLength = body, -1
	})
	release := <-released
	defer release()
	if code != http.StatusRequestEntityTooLarge || !strings.Contains(answer, "too large") || !strings.Contains(answer, "remove the copy of the zip you picked") {
		t.Errorf("%d %s", code, answer)
	}
	release()
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
	p.wantNoUpload()
}

// With mockups in place the terminal takes --mockups only when it starts over.
func TestTheZipQuestionKnowsWhetherThereAreMockups(t *testing.T) {
	p := describedProject(t)
	b := p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.yes()
	if _, state := b.request("GET", b.base+"/api/state", b.secret, "", nil); !strings.Contains(state, `"askZip":true`) || strings.Contains(state, `"replaces":true`) {
		t.Errorf("without mockups: %s", state)
	}
	b.mustAnswer(answerStop, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}

	write(t, p.root, "docs/mockups/index.html", "old")
	p.opts.Redo, p.opts.FromScratch = kickoff.PhaseMockup, true
	b = p.open()
	b.until(statusWaiting, kickoff.PhaseMockup)
	b.yes()
	b.yes()
	if _, state := b.request("GET", b.base+"/api/state", b.secret, "", nil); !strings.Contains(state, `"askZip":true`) || !strings.Contains(state, `"replaces":true`) {
		t.Errorf("with mockups: %s", state)
	}
}

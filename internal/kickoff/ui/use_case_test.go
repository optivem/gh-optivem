package ui

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

const (
	narrativeFile      = "docs/use-cases/UC-001-book.md"
	shortNarrativeFile = "docs/use-cases/short-narratives/UC-001-book.md"
	shortNarrative     = "---\nid: UC-001\ntitle: Book Class\n---\n\n# UC-001 Book Class\n\n## Main scenario\n1. Member books.\n"
)

var (
	shortStep     = kickoff.ShortStep("UC-001")
	mockupStep    = kickoff.MockupStep("UC-001")
	narrativeStep = kickoff.FinalStep("UC-001")
)

// useCaseProject is one whose use case is at its final narrative: the short one
// is approved, and changes no screen.
func useCaseProject(t *testing.T) *project {
	t.Helper()
	p := newUseCaseProject(t)
	p.agents.set(func() {
		p.agents.short = strings.Replace(shortNarrative, "\n---\n\n", "\nscreens: unchanged\n---\n\n", 1)
	})
	b := p.openUseCase()
	b.until(statusWaiting, shortStep)
	p.agents.set(func() { p.agents.idle, p.agents.fail = true, errors.New("not yet") })
	b.mustAnswer(answerApprove, "")
	b.until(statusFailed, narrativeStep)
	b.mustAnswer(answerStop, "")
	b.until(statusStopped, "")
	if err := b.ended(); err == nil {
		t.Fatal("the failure is lost")
	}
	p.agents.set(func() { p.agents.runs = nil })
	return p
}

// newUseCaseProject is one whose diagram is approved and whose use case is not
// written.
func newUseCaseProject(t *testing.T) *project {
	t.Helper()
	p := finishedProject(t)
	if err := os.Remove(p.opts.Layout.Abs(narrativeFile)); err != nil {
		t.Fatal(err)
	}
	p.agents.set(func() { p.agents.runs, p.agents.short = nil, shortNarrative })
	return p
}

// openUseCase runs the narrative command with the page open.
func (p *project) openUseCase() *browser {
	ctx, cancel := context.WithCancel(context.Background())
	b := &browser{t: p.t, agents: p.agents, done: make(chan error, 1), stop: cancel}
	url := make(chan string, 1)
	o := p.opts
	o.UseCasePage = func(ctx context.Context, o kickoff.Options, run kickoff.UseCaseRun) (bool, error) {
		return RunUseCase(ctx, o, Browser{Open: func(u string) error { url <- u; return nil }, Required: true}, run)
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		b.done <- kickoff.RunNarrative(ctx, o, "UC-001")
	}()
	p.endWithTheTest(cancel, over)
	b.base, b.secret, _ = strings.Cut(<-url, "/#")
	return b
}

// useCaseApproved reports whether the use case is approved as its file is now.
func (p *project) useCaseApproved() bool {
	p.t.Helper()
	steps, err := kickoff.UseCaseSteps(p.opts.Layout, "UC-001")
	if err != nil {
		p.t.Fatal(err)
	}
	return steps[2].Done
}

func (b *browser) closeUseCase() {
	b.t.Helper()
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); !v.Closed || strings.Trim(stepStatuses(v), "done ") != "" {
		b.t.Errorf("closed: %+v", v)
	}
	if err := b.ended(); err != nil {
		b.t.Fatal(err)
	}
}

func TestCommentApproveAndReopenANarrativeOnThePage(t *testing.T) {
	p := useCaseProject(t)
	b := p.openUseCase()
	v := b.until(statusWaiting, narrativeStep)
	if v.UseCase != "UC-001" || v.Command != "gh optivem use-case narrative UC-001" || v.Stories || stepStatuses(v) != "done waiting" || v.Steps[1].Title != "Final narrative" {
		t.Errorf("view: %+v", v)
	}
	if len(v.Docs) != 1 || v.Docs[0].Path != narrativeFile || !strings.Contains(v.Pages[0].Text, "Version 1.") || strings.Contains(v.Pages[0].Text, "title:") {
		t.Errorf("content: %+v %+v", v.Docs, v.Pages)
	}
	if !strings.Contains(strings.Join(v.Files, " "), narrativeFile) {
		t.Errorf("files to commit: %v", v.Files)
	}

	// A comment gives a new version, and the agent's reply to it.
	p.agents.set(func() { p.agents.replies = `{"1": "It has one now."}` })
	b.send("add the price")
	for !strings.Contains(v.Pages[0].Text, "Version 2.") {
		v = b.until(statusWaiting, narrativeStep)
	}
	wantMessages(t, v, "1 answered: add the price = It has one now.")
	if got := p.agents.lastRun(); !strings.Contains(got, "Message 1, on the final narrative of UC-001:\n> add the price") {
		t.Errorf("the agent was told: %s", got)
	}
	if p.useCaseApproved() {
		t.Error("approved before the answer")
	}

	b.mustAnswer(answerApprove, "")
	if v = b.until(statusDone, ""); stepStatuses(v) != "done done" || v.Next != nil || len(v.Messages) != 0 || !p.useCaseApproved() {
		t.Errorf("approved: %+v", v)
	}
	if got := p.subjects(); !strings.HasSuffix(got, "Kickoff: approve UC-001 final narrative") {
		t.Errorf("commits:\n%s", got)
	}

	// A change of the approved narrative needs a new approval.
	b.mustReopen(narrativeStep, "shorter")
	if v = b.until(statusWaiting, narrativeStep); !strings.Contains(v.Pages[0].Text, "Version 3.") || p.useCaseApproved() {
		t.Errorf("reopened: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.closeUseCase()
	if got := p.subjects(); strings.Count(got, "Kickoff: approve UC-001 final narrative") != 2 || !p.useCaseApproved() {
		t.Errorf("commits:\n%s", got)
	}
	if left := git(t, p.root, "status", "--porcelain"); left != "" {
		t.Errorf("left behind:\n%s", left)
	}
}

// An approved use case opens with nothing to answer, so it can be reopened.
func TestAnApprovedNarrativeOpensWithoutAnAgent(t *testing.T) {
	p := useCaseProject(t)
	b := p.openUseCase()
	b.until(statusWaiting, narrativeStep)
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.closeUseCase()
	ran := p.agents.ran()

	b = p.openUseCase()
	if v := b.until(statusDone, ""); v.Steps[1].ApprovedBy != "tester" {
		t.Errorf("steps: %+v", v.Steps)
	}
	if c := b.look(narrativeStep); len(c.Docs) != 1 || c.Mark == "" {
		t.Errorf("opened: %+v", c)
	}
	for _, wrong := range []string{answerOver, answerEverything, answerApprove} {
		if code, _ := b.answer(wrong, ""); code != http.StatusBadRequest {
			t.Errorf("%s: %d", wrong, code)
		}
	}
	b.closeUseCase()
	if p.agents.ran() != ran {
		t.Errorf("an agent ran: %s", p.agents.ran())
	}
}

// A change that was asked for is never dropped behind the old approval, whatever
// becomes of the agent that got it.
func TestAReopenedNarrativeThatDidNotChangeNeedsANewApproval(t *testing.T) {
	for name, tc := range map[string]struct {
		agent  func(*fakeAgents)
		halt   bool
		status string // where the user stops
	}{
		"the agent is stopped":   {func(a *fakeAgents) { a.gate = make(chan struct{}) }, true, statusWaiting},
		"the agent fails":        {func(a *fakeAgents) { a.idle, a.fail = true, errors.New("no network") }, false, statusFailed},
		"the agent only replies": {func(a *fakeAgents) { a.idle, a.replies = true, `{"1": "It is short."}` }, false, statusWaiting},
	} {
		t.Run(name, func(t *testing.T) {
			p := useCaseProject(t)
			b := p.openUseCase()
			b.until(statusWaiting, narrativeStep)
			b.mustAnswer(answerApprove, "")
			b.until(statusDone, "")
			p.agents.set(func() { tc.agent(p.agents) })
			b.mustReopen(narrativeStep, "shorter")
			if tc.halt {
				b.working(narrativeStep)
				if p.useCaseApproved() {
					t.Fatal("still approved while the agent works on the change")
				}
				if code, body := b.halt(); code != http.StatusNoContent {
					t.Fatalf("stop the agent: %d %s", code, body)
				}
				p.agents.set(func() { p.agents.gate = nil })
			}
			b.until(tc.status, narrativeStep)
			if p.useCaseApproved() {
				t.Fatal("still approved after the change was asked for")
			}
			b.mustAnswer(answerStop, "")
			if v := b.until(statusStopped, ""); v.Closed {
				t.Errorf("stopped: %+v", v)
			}
			if err := b.ended(); (err != nil) != (tc.status == statusFailed) {
				t.Errorf("ended: %v", err)
			}

			// The next run asks for the approval, about the same text.
			b = p.openUseCase()
			if v := b.until(statusWaiting, narrativeStep); !strings.Contains(v.Docs[0].Text, "Version 1.") || p.useCaseApproved() {
				t.Errorf("again: %+v", v)
			}
			if !strings.Contains(messages(b.view), "shorter") {
				t.Errorf("the message is gone: %s", messages(b.view))
			}
		})
	}
}

// After a commit that failed the page names what is left, also in a later run.
func TestTheEndNamesTheFilesOfAFailedCommit(t *testing.T) {
	p := useCaseProject(t)
	b := p.openUseCase()
	b.until(statusWaiting, narrativeStep)
	hook := filepath.Join(p.root, ".git", "hooks", "pre-commit")
	if err := errors.Join(os.MkdirAll(filepath.Dir(hook), 0o755), os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusFailed, narrativeStep)
	b.mustAnswer(answerRetry, "")
	left := func(v view) {
		t.Helper()
		if files := strings.Join(v.Files, " "); !v.Commits || !strings.Contains(files, narrativeFile) || !strings.Contains(files, kickoff.ProgressFile) {
			t.Errorf("left to commit: %v %q", v.Commits, files)
		}
	}
	left(b.until(statusDone, ""))
	b.closeUseCase()
	b = p.openUseCase()
	left(b.until(statusDone, ""))
	b.closeUseCase()

	git(t, p.root, "add", "docs", kickoff.ProgressFile)
	git(t, p.root, "commit", "-q", "--no-verify", "-m", "by hand")
	b = p.openUseCase()
	if v := b.until(statusDone, ""); len(v.Files) != 0 {
		t.Errorf("all is committed: %q", v.Files)
	}
}

func TestStopAtANarrativeKeepsIt(t *testing.T) {
	p := useCaseProject(t)
	b := p.openUseCase()
	b.until(statusWaiting, narrativeStep)
	for _, wrong := range []string{answerCommit, answerOver, answerEverything} {
		if code, _ := b.answer(wrong, ""); code != http.StatusBadRequest {
			t.Errorf("%s: %d", wrong, code)
		}
	}
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); v.Closed {
		t.Errorf("stopped: %+v", v)
	}
	if err := b.ended(); err != nil || p.useCaseApproved() {
		t.Errorf("after the stop: %v, approved %v", err, p.useCaseApproved())
	}
	b = p.openUseCase()
	if v := b.until(statusWaiting, narrativeStep); !strings.Contains(v.Docs[0].Text, "Version 1.") || v.Notes != "" {
		t.Errorf("again: %+v", v)
	}
}

func TestAChangeByHandNeedsANewApproval(t *testing.T) {
	p := useCaseProject(t)
	b := p.openUseCase()
	b.until(statusWaiting, narrativeStep)
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	b.closeUseCase()
	write(t, p.root, narrativeFile, narrative+"\nby hand\n")
	b = p.openUseCase()
	v := b.until(statusWaiting, narrativeStep)
	if !strings.Contains(v.Notes, "changed since its approval by tester") {
		t.Errorf("notes: %q", v.Notes)
	}
	// Never an approval of content the page did not show.
	write(t, p.root, narrativeFile, narrative+"\nby hand again\n")
	if code, body := b.answer(answerApprove, ""); code != http.StatusBadRequest || !strings.Contains(body, "files changed") || p.useCaseApproved() {
		t.Errorf("approve: %d %s", code, body)
	}
	b.refresh()
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
}

func TestTryTheNarrativeAgainAfterAFailure(t *testing.T) {
	p := useCaseProject(t)
	p.agents.set(func() { p.agents.fail = errors.New("no network") })
	b := p.openUseCase()
	if v := b.until(statusFailed, narrativeStep); !strings.Contains(v.Error, "no network") || !v.Chat {
		t.Errorf("failed: %+v", v)
	}
	b.mustAnswer(answerRetry, "")
	// The failed run left a file. It is not taken for a finished one.
	if v := b.until(statusWaiting, narrativeStep); !strings.Contains(v.Docs[0].Text, "Version 2.") || !strings.Contains(p.agents.lastRun(), "did not finish") {
		t.Errorf("after the retry: %+v\n%s", v.Docs, p.agents.lastRun())
	}
}

func TestStopTheAgentOfANarrative(t *testing.T) {
	p := useCaseProject(t)
	b := p.openUseCase()
	b.until(statusWaiting, narrativeStep)
	if v := b.halted("add the price"); !strings.Contains(v.Docs[0].Text, "Version 1.") {
		t.Errorf("after the stop: %+v", v.Docs)
	}
	wantMessages(t, b.view, "1 stopped: add the price ! You stopped the agent.")
	if code, body := b.approve(); code != http.StatusNoContent {
		t.Fatalf("approve: %d %s", code, body)
	}
	b.until(statusDone, "")
}

// The three approvals on the page, and back to the first one.
func TestTheThreeStepsOfAUseCaseOnThePage(t *testing.T) {
	p := newUseCaseProject(t)
	b := p.openUseCase()
	v := b.until(statusWaiting, shortStep)
	if stepStatuses(v) != "waiting todo todo" || len(v.Docs) != 1 || v.Docs[0].Path != shortNarrativeFile || v.Short != "" {
		t.Errorf("short narrative: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	v = b.until(statusWaiting, mockupStep)
	if stepStatuses(v) != "done waiting todo" || v.Routes == nil || len(v.Docs) != 0 || v.Recognize {
		t.Errorf("mockup: %+v", v)
	}
	for _, page := range v.Prototype {
		if page.Start != (page.File == "book.html") {
			t.Errorf("starts at %+v", page)
		}
	}
	if files := strings.Join(v.Files, " "); !strings.Contains(files, "docs/prototype/book.html") {
		t.Errorf("files to commit: %s", files)
	}
	// A message about a place on a screen of the mockup.
	b.mustPost(messageRequest{Action: messageSend, Text: "bigger", Page: "book.html"})
	for !strings.Contains(p.agents.lastRun(), "bigger") {
		b.refresh()
	}
	if v = b.until(statusWaiting, mockupStep); !strings.Contains(p.agents.lastRun(), "book.html") {
		t.Errorf("the agent was told: %s", p.agents.lastRun())
	}
	b.mustAnswer(answerApprove, "")
	v = b.until(statusWaiting, narrativeStep)
	if stepStatuses(v) != "done done waiting" || v.Docs[0].Path != narrativeFile || !strings.Contains(v.Short, "Member books.") {
		t.Errorf("final narrative: %+v", v)
	}
	b.mustAnswer(answerApprove, "")
	b.until(statusDone, "")
	if c := b.look(mockupStep); len(c.Prototype) == 0 || c.Mark == "" {
		t.Errorf("opened mockup: %+v", c)
	}
	if c := b.look(narrativeStep); c.Short == "" {
		t.Errorf("opened final narrative: %+v", c)
	}
	b.mustReopen(shortStep, "shorter")
	if v = b.until(statusWaiting, shortStep); stepStatuses(v) != "waiting todo todo" || p.useCaseApproved() {
		t.Errorf("reopened: %+v", v)
	}
	b.mustAnswer(answerStop, "")
	b.until(statusStopped, "")
	if err := b.ended(); err != nil {
		t.Fatal(err)
	}
}

func TestSectionPages(t *testing.T) {
	var got []string
	for _, p := range sectionPages("---\r\nid: UC-001\r\n---\r\n\r\n# UC-001 Book\r\n\r\nActor.\r\n\r\n## Main scenario\r\n1. A\r\n```\r\n## code\r\n```\r\n## Extensions\r\n").Pages {
		got = append(got, p.Name+"="+p.Text)
	}
	want := "UC-001 Book=# UC-001 Book\n\nActor.\n|Main scenario=## Main scenario\n1. A\n```\n## code\n```\n|Extensions=## Extensions\n"
	if strings.Join(got, "|") != want {
		t.Errorf("got %q\nwant %q", strings.Join(got, "|"), want)
	}
	if p := sectionPages("No heading.").Pages; len(p) != 1 || p[0].Name != "Start" {
		t.Errorf("without a heading: %+v", p)
	}
}

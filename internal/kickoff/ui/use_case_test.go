package ui

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/kickoff"
)

const narrativeFile = "docs/use-cases/UC-001-book.md"

var narrativeStep = kickoff.NarrativeStep("UC-001")

// useCaseProject is one whose diagram is approved and whose use case is not
// written.
func useCaseProject(t *testing.T) *project {
	t.Helper()
	p := finishedProject(t)
	if err := os.Remove(p.opts.Layout.Abs(narrativeFile)); err != nil {
		t.Fatal(err)
	}
	p.agents.set(func() { p.agents.runs = nil })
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
	go func() { b.done <- kickoff.RunNarrative(ctx, o, "UC-001") }()
	p.t.Cleanup(cancel)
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
	return steps[0].Done
}

func (b *browser) closeUseCase() {
	b.t.Helper()
	b.mustAnswer(answerStop, "")
	if v := b.until(statusStopped, ""); !v.Closed || stepStatuses(v) != "done" {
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
	if v.UseCase != "UC-001" || v.Command != "gh optivem use-case narrative UC-001" || v.Stories || stepStatuses(v) != "waiting" || v.Steps[0].Title != "Narrative" {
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
	if got := p.agents.lastRun(); !strings.Contains(got, "Message 1, on the narrative of UC-001:\n> add the price") {
		t.Errorf("the agent was told: %s", got)
	}
	if p.useCaseApproved() {
		t.Error("approved before the answer")
	}

	b.mustAnswer(answerApprove, "")
	if v = b.until(statusDone, ""); stepStatuses(v) != "done" || v.Next != nil || len(v.Messages) != 0 || !p.useCaseApproved() {
		t.Errorf("approved: %+v", v)
	}
	if got := p.subjects(); !strings.HasSuffix(got, "Kickoff: approve UC-001") {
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
	if got := p.subjects(); strings.Count(got, "Kickoff: approve UC-001") != 2 || !p.useCaseApproved() {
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
	if v := b.until(statusDone, ""); v.Steps[0].ApprovedBy != "tester" {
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

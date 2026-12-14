package actions

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// fakeUseCaseTickets holds the open use case tickets; a created ticket is
// open from then on.
type fakeUseCaseTickets struct {
	open    []UseCaseTicket
	created []string
	closed  []int
}

func (f *fakeUseCaseTickets) CloseUseCaseTicket(t UseCaseTicket) error {
	f.closed = append(f.closed, t.Number)
	var rest []UseCaseTicket
	for _, o := range f.open {
		if o.Number != t.Number {
			rest = append(rest, o)
		}
	}
	f.open = rest
	return nil
}

func (f *fakeUseCaseTickets) OpenUseCaseTickets() ([]UseCaseTicket, error) {
	return slices.Clone(f.open), nil
}

func (f *fakeUseCaseTickets) CreateUseCaseTicket(title, _ string) (UseCaseTicket, error) {
	f.created = append(f.created, title)
	n := 40 + len(f.created)
	t := UseCaseTicket{Number: n, Title: title, URL: "https://github.com/o/r/issues/" + strconv.Itoa(n), Labels: []string{UseCaseTicketLabel}}
	f.open = append(f.open, t)
	return t, nil
}

// useCaseStatusTracker records SetStatus moves as "<handle>=<status>".
type useCaseStatusTracker struct {
	tracker.Tracker
	moves []string
}

func (s *useCaseStatusTracker) SetStatus(_ context.Context, handle, status string) error {
	s.moves = append(s.moves, handle+"="+status)
	return nil
}

func openTicket(t *testing.T, tickets *fakeUseCaseTickets, review *fakePickReview) (*statemachine.Context, *useCaseStatusTracker) {
	t.Helper()
	tr := &useCaseStatusTracker{}
	a := newActions(Deps{Stdout: &bytes.Buffer{}, UseCaseTickets: tickets, Review: review, Tracker: tr})
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "characterize")
	ctx.Set(CtxKeyUseCaseID, "UC-001")
	if o := a.openUseCaseTicket(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	return ctx, tr
}

// optivem/gh-optivem#312: the first call on a use case opens its ticket,
// titled with the use case id, stamps it into State and moves it to In
// progress.
func TestOpenUseCaseTicket_NewTicket(t *testing.T) {
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{
		{Number: 3, Title: "Characterize UC-0011", URL: "https://github.com/o/r/issues/3"},
		{Number: 4, Title: "Characterize UC-001: looks wrong: x", URL: "https://github.com/o/r/issues/4"},
	}}
	ctx, tr := openTicket(t, tickets, &fakePickReview{})
	if want := []string{"Characterize UC-001"}; !slices.Equal(tickets.created, want) {
		t.Errorf("created = %q, want %q (no exact title among the open tickets)", tickets.created, want)
	}
	if got := ctx.GetString(CtxKeyUseCaseIssue); got != "41" {
		t.Errorf("%s = %q, want 41", CtxKeyUseCaseIssue, got)
	}
	if got := ctx.GetString(CtxKeyUseCaseIssueURL); got != "https://github.com/o/r/issues/41" {
		t.Errorf("%s = %q", CtxKeyUseCaseIssueURL, got)
	}
	if want := []string{"o/r#41=" + tracker.StatusTestsInProgress}; !slices.Equal(tr.moves, want) {
		t.Errorf("moves = %q, want %q", tr.moves, want)
	}
}

// A later call reuses the open ticket with the exact title; with the use
// case's spec PR open the ticket shows In review (tests).
func TestOpenUseCaseTicket_ReusesTheOpenTicket(t *testing.T) {
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{{Number: 7, Title: "Characterize UC-001", URL: "https://github.com/o/r/issues/7"}}}
	review := &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeSpecUnitPrefix + "UC-001": statemachine.ReviewOpen}}
	ctx, tr := openTicket(t, tickets, review)
	if len(tickets.created) != 0 {
		t.Errorf("created = %q, want none (the open ticket is reused)", tickets.created)
	}
	if got := ctx.GetString(CtxKeyUseCaseIssueHandle); got != "o/r#7" {
		t.Errorf("%s = %q, want o/r#7", CtxKeyUseCaseIssueHandle, got)
	}
	if want := []string{"o/r#7=" + tracker.StatusTestsInReview}; !slices.Equal(tr.moves, want) {
		t.Errorf("moves = %q, want %q", tr.moves, want)
	}
}

// The pick that finds a use case's tests PR merged moves its ticket to Done.
func TestPickNextUseCase_MergedTestsPRMarksTicketDone(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{{Number: 8, Title: "Characterize UC-002", URL: "https://github.com/o/r/issues/8"}}}
	tr := &useCaseStatusTracker{}
	review := &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewMerged}}
	review.onMerge = func(string) { tagUseCase(t, root, "UC-002") }
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: review, UseCaseTickets: tickets, Tracker: tr})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	if o := a.pickNextUseCase(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if got := ctx.GetString(CtxKeyUseCaseID); got != "UC-001" {
		t.Errorf("picked %q, want UC-001", got)
	}
	if want := []string{"o/r#8=" + tracker.StatusDone}; !slices.Equal(tr.moves, want) {
		t.Errorf("moves = %q, want %q", tr.moves, want)
	}
	if !slices.Equal(tickets.closed, []int{8}) {
		t.Errorf("closed = %v, want [8]", tickets.closed)
	}
}

// A use case covered by tests already on the base branch (the merge pulled
// without this pick seeing it) with its ticket still open: Done and closed,
// once.
func TestPickNextUseCase_CoveredUseCaseTicketIsDone(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	tagUseCase(t, root, "UC-002")
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{{Number: 8, Title: "Characterize UC-002", URL: "https://github.com/o/r/issues/8"}}}
	tr := &useCaseStatusTracker{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: &fakePickReview{}, UseCaseTickets: tickets, Tracker: tr})
	for range 2 {
		ctx := layerCtx(t, root, "", "")
		ctx.Set("ticket-id", "characterize")
		if o := a.pickNextUseCase(ctx); o.Err != nil {
			t.Fatal(o.Err)
		}
		if got := ctx.GetString(CtxKeyUseCaseID); got != "UC-001" {
			t.Errorf("picked %q, want UC-001", got)
		}
	}
	if want := []string{"o/r#8=" + tracker.StatusDone}; !slices.Equal(tr.moves, want) {
		t.Errorf("moves = %q, want %q (once)", tr.moves, want)
	}
	if !slices.Equal(tickets.closed, []int{8}) {
		t.Errorf("closed = %v, want [8]", tickets.closed)
	}
}

func TestGhUseCaseTickets(t *testing.T) {
	list := []string{"issue", "list", "--state", "open", "--label", "characterize", "--limit", "1000", "--json", "number,title,url,labels"}
	gh := newFakeRunner(t, "gh")
	gh.on(list, []byte(`[{"number":7,"title":"Characterize UC-001","url":"https://github.com/o/r/issues/7","labels":[{"name":"characterize"},{"name":"human"}]}]`), nil)
	got, err := ghUseCaseTickets{gh: gh}.OpenUseCaseTickets()
	if err != nil || len(got) != 1 || got[0].Number != 7 || !slices.Equal(got[0].Labels, []string{"characterize", "human"}) {
		t.Fatalf("OpenUseCaseTickets = %+v, %v", got, err)
	}

	gh = newFakeRunner(t, "gh")
	gh.on([]string{"label", "list", "--search", "characterize", "--limit", "100", "--json", "name"}, []byte(`[]`), nil)
	gh.on([]string{"label", "create", "characterize", "--color", "1D76DB", "--description", "A use case of gh optivem characterize"}, nil, nil)
	gh.on([]string{"issue", "create", "--title", "Characterize UC-002", "--body", "b", "--label", "characterize"}, []byte("https://github.com/o/r/issues/9\n"), nil)
	tk, err := ghUseCaseTickets{gh: gh}.CreateUseCaseTicket("Characterize UC-002", "b")
	if err != nil || tk.Number != 9 || tk.URL != "https://github.com/o/r/issues/9" {
		t.Fatalf("CreateUseCaseTicket = %+v, %v", tk, err)
	}
}

// optivem/gh-optivem#289: a use case whose open ticket is labelled `human`
// (a gate failed its retry) waits for a person: the pick skips it and takes
// the next one; with every uncovered use case waiting, none is left.
func TestPickNextUseCase_SkipsUseCaseWaitingForAPerson(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	human := UseCaseTicket{Number: 8, Title: "Characterize UC-002", URL: "https://github.com/o/r/issues/8", Labels: []string{UseCaseTicketLabel, statemachine.HumanLabel}}
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{human}}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: &fakePickReview{}, UseCaseTickets: tickets, Tracker: &useCaseStatusTracker{}})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	if o := a.pickNextUseCase(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if got := ctx.GetString(CtxKeyUseCaseID); got != "UC-001" {
		t.Errorf("picked %q, want UC-001 (UC-002 waits for a person)", got)
	}

	tickets.open = append(tickets.open, UseCaseTicket{Number: 9, Title: "Characterize UC-001", URL: "https://github.com/o/r/issues/9", Labels: []string{"Human"}})
	ctx = layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	if o := a.pickNextUseCase(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if left, _ := ctx.Get(CtxKeyUseCaseLeft).(bool); left {
		t.Errorf("%s = true, want false (every uncovered use case waits for a person)", CtxKeyUseCaseLeft)
	}
}

// open-use-case-ticket names the ticket a failed retry hands to a person
// (optivem/gh-optivem#289).
func TestOpenUseCaseTicket_SetsTheHumanTicket(t *testing.T) {
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{{Number: 7, Title: "Characterize UC-001", URL: "https://github.com/o/r/issues/7"}}}
	ctx, _ := openTicket(t, tickets, &fakePickReview{})
	if got := ctx.GetString(CtxKeyHumanTicket); got != "https://github.com/o/r/issues/7" {
		t.Errorf("%s = %q, want the use case ticket's URL", CtxKeyHumanTicket, got)
	}
}

package actions

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// fakeBaselineRunner fails the tests it names; err makes every run have no
// verdict.
type fakeBaselineRunner struct {
	failing map[string]bool
	err     error
	runs    [][]string
}

func (f *fakeBaselineRunner) RunTests(_ context.Context, _ string, names []string) (map[string]bool, error) {
	f.runs = append(f.runs, names)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]bool{}
	for _, n := range names {
		if f.failing[n] {
			out[n] = true
		}
	}
	return out, nil
}

func baselineRedActions(runner *fakeBaselineRunner, tickets *fakeUseCaseTickets, h *fakeHandoff, out *bytes.Buffer) actions {
	return newActions(Deps{Config: loopConfig(), Stdout: out, BaselineTests: runner, UseCaseTickets: tickets, Handoff: h})
}

// optivem/gh-optivem#385: a red existing test labels its use case's ticket
// human with the regression vs intended-change choice (the ticket is opened
// when none is open); a green use case is left alone; the run goes on.
func TestCheckBaselineTests_RedTestHandsUseCaseToHuman(t *testing.T) {
	runner := &fakeBaselineRunner{failing: map[string]bool{"shouldApplyDiscount": true}}
	tickets := &fakeUseCaseTickets{}
	h := &fakeHandoff{}
	out := &bytes.Buffer{}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyCoverageBaselineTests, "UC-001: shouldBrowse\nUC-002: shouldPlaceOrder,shouldApplyDiscount")
	if o := baselineRedActions(runner, tickets, h, out).checkBaselineTests(ctx); o.Err != nil {
		t.Fatalf("a red old test must not fail the step: %v", o.Err)
	}
	if len(runner.runs) != 2 || !slices.Equal(runner.runs[1], []string{"shouldPlaceOrder", "shouldApplyDiscount"}) {
		t.Errorf("runs = %q, want one per use case with its tagged tests", runner.runs)
	}
	if got := ctx.GetString(CtxKeyBaselineRedUseCases); got != "UC-002" {
		t.Errorf("%s = %q, want UC-002", CtxKeyBaselineRedUseCases, got)
	}
	if !slices.Equal(tickets.created, []string{UseCaseTicketTitle("UC-002")}) {
		t.Errorf("created tickets = %q, want UC-002's", tickets.created)
	}
	if !slices.Equal(h.labels, []string{"https://github.com/o/r/issues/41:" + statemachine.HumanLabel}) {
		t.Errorf("labels = %q", h.labels)
	}
	if len(h.comments) != 1 {
		t.Fatalf("comments = %d, want 1", len(h.comments))
	}
	c := h.comments[0]
	for _, want := range []string{"`shouldApplyDiscount`", BaselineRedQuestion, "**Regression**", "**Intended change**", "pull request for review", "never remove an assertion"} {
		if !strings.Contains(c, want) {
			t.Errorf("comment lacks %q:\n%s", want, c)
		}
	}
	if strings.Contains(c, "`shouldPlaceOrder`") {
		t.Errorf("comment names a passing test:\n%s", c)
	}
}

// A ticket already labelled human (a rerun while the person decides) is not
// labelled or commented again.
func TestCheckBaselineTests_AlreadyHumanIsLeftAlone(t *testing.T) {
	runner := &fakeBaselineRunner{failing: map[string]bool{"shouldBrowse": true}}
	tickets := &fakeUseCaseTickets{open: []UseCaseTicket{{Number: 7, Title: UseCaseTicketTitle("UC-001"), URL: "https://github.com/o/r/issues/7", Labels: []string{UseCaseTicketLabel, statemachine.HumanLabel}}}}
	h := &fakeHandoff{}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyCoverageBaselineTests, "UC-001: shouldBrowse")
	if o := baselineRedActions(runner, tickets, h, &bytes.Buffer{}).checkBaselineTests(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if len(h.labels)+len(h.comments) != 0 || len(tickets.created) != 0 {
		t.Errorf("labels %q comments %d created %q, want nothing", h.labels, len(h.comments), tickets.created)
	}
	if got := ctx.GetString(CtxKeyBaselineRedUseCases); got != "UC-001" {
		t.Errorf("%s = %q, want UC-001", CtxKeyBaselineRedUseCases, got)
	}
}

// No covered use case: nothing runs. A run with no verdict fails the step.
func TestCheckBaselineTests_NothingToRunAndNoVerdict(t *testing.T) {
	runner := &fakeBaselineRunner{}
	if o := baselineRedActions(runner, &fakeUseCaseTickets{}, &fakeHandoff{}, &bytes.Buffer{}).checkBaselineTests(statemachine.NewContext()); o.Err != nil || len(runner.runs) != 0 {
		t.Errorf("err %v runs %q, want nothing run", o.Err, runner.runs)
	}
	runner = &fakeBaselineRunner{err: errors.New("no verdict (crash)")}
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyCoverageBaselineTests, "UC-001: shouldBrowse")
	if o := baselineRedActions(runner, &fakeUseCaseTickets{}, &fakeHandoff{}, &bytes.Buffer{}).checkBaselineTests(ctx); o.Err == nil || !strings.Contains(o.Err.Error(), "no verdict") {
		t.Errorf("err = %v, want the run's no-verdict error", o.Err)
	}
}

// The baseline's tests survive State as lines and read back.
func TestCoverageBaselineTests_RoundTrip(t *testing.T) {
	m := CoverageModel{UseCases: []CoveredUseCase{{ID: "UC-001", Tests: []string{"a", "b"}}, {ID: "UC-002"}, {ID: "UC-003", Tests: []string{"c"}}}}
	got := ParseCoverageBaselineTests(m.TestsLines())
	if len(got) != 2 || !slices.Equal(got["UC-001"], []string{"a", "b"}) || !slices.Equal(got["UC-003"], []string{"c"}) {
		t.Errorf("round trip = %v", got)
	}
}

package process_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

type redBaselineRunner struct{ failing map[string]bool }

func (r redBaselineRunner) RunTests(_ context.Context, _ string, names []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, n := range names {
		if r.failing[n] {
			out[n] = true
		}
	}
	return out, nil
}

type redBaselineTickets struct{ created []string }

func (f *redBaselineTickets) OpenUseCaseTickets() ([]actions.UseCaseTicket, error) { return nil, nil }
func (f *redBaselineTickets) CloseUseCaseTicket(actions.UseCaseTicket) error       { return nil }
func (f *redBaselineTickets) CreateUseCaseTicket(title, _ string) (actions.UseCaseTicket, error) {
	f.created = append(f.created, title)
	return actions.UseCaseTicket{Number: 9, Title: title, URL: "https://github.com/o/r/issues/9"}, nil
}

type redBaselineHandoff struct{ labels, comments []string }

func (h *redBaselineHandoff) LabelIssue(issue, label string) error {
	h.labels = append(h.labels, issue+":"+label)
	return nil
}

func (h *redBaselineHandoff) CommentIssue(issue, body string) error {
	h.comments = append(h.comments, body)
	return nil
}

// optivem/gh-optivem#385: on a rerun an existing tagged test that fails
// against the system hands its use case's ticket to a person (label human,
// the regression vs intended-change choice) right after the system starts,
// and the run goes on to characterize the uncovered use cases: no halt, no
// error.
func TestCharacterize_RedOldTestHandsUseCaseToHuman(t *testing.T) {
	tickets := &redBaselineTickets{}
	h := &redBaselineHandoff{}
	reg := actions.New()
	actions.RegisterAll(reg, actions.Deps{
		Config:         behaviourGuardConfig(),
		Stdout:         &bytes.Buffer{},
		Stderr:         &bytes.Buffer{},
		BaselineTests:  redBaselineRunner{failing: map[string]bool{"shouldKeepOldDiscount": true}},
		UseCaseTickets: tickets,
		Handoff:        h,
	})
	sc := happyScenario()
	sc.baselineCheck = reg.Lookup(actions.ActionCheckBaselineTests)
	run := runChar(t, "characterize", sc, func(ctx *statemachine.Context) {
		ctx.Set(actions.CtxKeyCoverageBaselineTests, "UC-009: shouldKeepOldDiscount,shouldKeepOldPrice")
	})
	if run.err != nil {
		t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	run.wantInOrder(t,
		"cmd:start-system",
		"action:check-baseline-tests",
		"agent:legacy-use-case-diagram-writer",
		"pr:Characterize UC-001: tests",
		// optivem/gh-optivem#527: the red test is handed over, not edited, so
		// the no-removed-assertions safety gate still runs and passes.
		"action:check-no-assertion-removed",
		"cmd:stop-system",
	)
	if len(tickets.created) != 1 || tickets.created[0] != actions.UseCaseTicketTitle("UC-009") {
		t.Errorf("tickets created = %q, want UC-009's", tickets.created)
	}
	if len(h.labels) != 1 || h.labels[0] != "https://github.com/o/r/issues/9:"+statemachine.HumanLabel {
		t.Errorf("labels = %q, want UC-009's ticket labelled human", h.labels)
	}
	if len(h.comments) != 1 || !strings.Contains(h.comments[0], actions.BaselineRedQuestion) || !strings.Contains(h.comments[0], "`shouldKeepOldDiscount`") {
		t.Errorf("comments = %q, want the choice and the red test", h.comments)
	}
}

// optivem/gh-optivem#527: handing a red old test to a person does not weaken
// the no-removed-assertions safety gate: a removed assertion later in the
// same run still halts it.
func TestCharacterize_RedOldTestKeepsAssertionGate(t *testing.T) {
	reg := actions.New()
	actions.RegisterAll(reg, actions.Deps{
		Config:         behaviourGuardConfig(),
		Stdout:         &bytes.Buffer{},
		Stderr:         &bytes.Buffer{},
		BaselineTests:  redBaselineRunner{failing: map[string]bool{"shouldKeepOldDiscount": true}},
		UseCaseTickets: &redBaselineTickets{},
		Handoff:        &redBaselineHandoff{},
	})
	sc := happyScenario()
	sc.baselineCheck = reg.Lookup(actions.ActionCheckBaselineTests)
	sc.assertionRemovedAt = 2
	run := runChar(t, "characterize", sc, func(ctx *statemachine.Context) {
		ctx.Set(actions.CtxKeyCoverageBaselineTests, "UC-009: shouldKeepOldDiscount")
	})
	if run.err == nil || !strings.Contains(run.err.Error(), "ASSERTION_REMOVED_HALT") {
		t.Fatalf("err = %v, want ASSERTION_REMOVED_HALT", run.err)
	}
	if run.count("action:check-baseline-tests") != 1 {
		t.Errorf("check-baseline-tests ran %d times, want 1 (the hand-off came first)", run.count("action:check-baseline-tests"))
	}
	assertHaltedAtSafetyGate(t, run)
}

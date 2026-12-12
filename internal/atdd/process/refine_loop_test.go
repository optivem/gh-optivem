package process_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/gates"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// scriptedPrompter answers every Ask with the same line and counts the calls.
type scriptedPrompter struct {
	answer string
	asks   int
}

func (p *scriptedPrompter) Ask(string) (string, error) {
	p.asks++
	return p.answer + "\n", nil
}

// refineLoopRun is the observable trail of one refine-backlog-item walk with
// the Align loop (plan 20261109-1255).
type refineLoopRun struct {
	refinerCalls  int
	feedbackSeen  []string // refinement-feedback at each refiner dispatch
	feedbackAsks  int
	stderr        string
	finalFeedback string
	err           error
}

// runRefineLoop drives refine-backlog-item with a synthetic refiner that
// always raises one open question. The Three Amigos decline the refiner's
// POST approval on the first `disagreeRounds` rounds and agree after. The
// two Align gates and the two Align actions are the real implementations, so
// the test pins the YAML wiring and the Go code together. Loop-hazard audit:
// the reachable back-edges are FIX -> RUN_AGENT (never taken: validation
// passes), REQUEST_REVISION -> RUN_AGENT (never taken: no reviewer) and
// RECORD_REFINEMENT_FEEDBACK -> REFINE_ACCEPTANCE_CRITERIA (max-visits 5), so
// the walk is bounded for any stub verdict.
func runRefineLoop(t *testing.T, disagreeRounds int) refineLoopRun {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	prompter := &scriptedPrompter{answer: "the fee applies per order, not per item"}
	var stderr bytes.Buffer
	realActions := actions.New()
	actions.RegisterAll(realActions, actions.Deps{Stdout: &bytes.Buffer{}, Stderr: &stderr, Prompter: prompter})
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})

	var run refineLoopRun
	eng.ActionFn = func(name string) statemachine.NodeFn {
		switch name {
		case "validate-outputs-and-scopes":
			return func(ctx *statemachine.Context) statemachine.Outcome {
				ctx.Set("outputs-and-scopes-valid", true)
				return statemachine.Outcome{}
			}
		case "record-refinement-feedback", "report-unresolved-refinement":
			return realActions.Lookup(name)
		default:
			return func(ctx *statemachine.Context) statemachine.Outcome { return statemachine.Outcome{} }
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		n := name
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch n {
			case "acceptance-criteria-refiner":
				run.refinerCalls++
				run.feedbackSeen = append(run.feedbackSeen, ctx.GetString("refinement-feedback"))
				ctx.Set("open-questions", "Is the fee waived for orders over $100?")
			case "human":
				outcome := "approved"
				if strings.HasPrefix(ctx.Params["question"], "Approve output") && run.refinerCalls <= disagreeRounds {
					outcome = "rejected"
				}
				ctx.Set("approval-outcome", outcome)
			}
			return statemachine.Outcome{}
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		switch name {
		case "approval-outcome", "return-on-post-rejection", "reviewer-configured":
			return realGates.Lookup(name)
		default:
			return capLoopGateFn()(name)
		}
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	ctx := statemachine.NewContext()
	run.err = eng.RunProcess("refine-backlog-item", ctx)
	run.feedbackAsks = prompter.asks
	run.stderr = stderr.String()
	run.finalFeedback = ctx.GetString("refinement-feedback")
	return run
}

// TestRefineBacklogItem_AgreedFirstRound: the Three Amigos agree on the
// first draft — one refiner dispatch, no feedback prompt, no feedback shown.
func TestRefineBacklogItem_AgreedFirstRound(t *testing.T) {
	run := runRefineLoop(t, 0)
	if run.err != nil {
		t.Fatalf("RunProcess: %v", run.err)
	}
	if run.refinerCalls != 1 || run.feedbackAsks != 0 {
		t.Errorf("refiner=%d asks=%d, want 1/0", run.refinerCalls, run.feedbackAsks)
	}
	if run.feedbackSeen[0] != "" {
		t.Errorf("first round saw feedback %q, want none", run.feedbackSeen[0])
	}
}

// TestRefineBacklogItem_LoopsUntilAgreed: a "no" at the refiner's POST
// approval returns instead of halting; the next round sees the operator's
// feedback and the previous round's open questions; the loop ends on "yes".
func TestRefineBacklogItem_LoopsUntilAgreed(t *testing.T) {
	run := runRefineLoop(t, 2)
	if run.err != nil {
		t.Fatalf("RunProcess: %v", run.err)
	}
	if run.refinerCalls != 3 || run.feedbackAsks != 2 {
		t.Errorf("refiner=%d asks=%d, want 3/2", run.refinerCalls, run.feedbackAsks)
	}
	for _, want := range []string{"per order, not per item", "- Is the fee waived for orders over $100?"} {
		if !strings.Contains(run.feedbackSeen[1], want) {
			t.Errorf("second round feedback missing %q:\n%s", want, run.feedbackSeen[1])
		}
	}
}

// TestRefineBacklogItem_RoundCapHalts: Three Amigos that never agree get
// exactly 5 refinement rounds, then the run halts at AC_REFINEMENT_EXHAUSTED
// with the unresolved questions printed.
func TestRefineBacklogItem_RoundCapHalts(t *testing.T) {
	run := runRefineLoop(t, 99)
	if run.err == nil {
		t.Fatal("RunProcess returned nil; want halt at AC_REFINEMENT_EXHAUSTED")
	}
	if !strings.Contains(run.err.Error(), "AC_REFINEMENT_EXHAUSTED") {
		t.Fatalf("error = %q, want it to reference AC_REFINEMENT_EXHAUSTED", run.err.Error())
	}
	if run.refinerCalls != 5 {
		t.Errorf("refiner=%d, want 5 rounds", run.refinerCalls)
	}
	for _, want := range []string{"did not agree", "per order, not per item", "Is the fee waived"} {
		if !strings.Contains(run.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, run.stderr)
		}
	}
}

// TestExecuteAgent_PostRejectionStillHalts: without return-on-post-rejection
// (every call site but refine-acceptance-criteria), a rejected output still
// halts at EXECUTE_AGENT_OUTPUT_REJECTED_END.
func TestExecuteAgent_PostRejectionStillHalts(t *testing.T) {
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			if name == "validate-outputs-and-scopes" {
				ctx.Set("outputs-and-scopes-valid", true)
			}
			return statemachine.Outcome{}
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			if name == "human" {
				outcome := "approved"
				if strings.HasPrefix(ctx.Params["question"], "Approve output") {
					outcome = "rejected"
				}
				ctx.Set("approval-outcome", outcome)
			}
			return statemachine.Outcome{}
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		switch name {
		case "approval-outcome", "return-on-post-rejection", "reviewer-configured":
			return realGates.Lookup(name)
		default:
			return capLoopGateFn()(name)
		}
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx := statemachine.NewContext()
	ctx.Params["agent"] = "synthetic-writer"
	ctx.Params["task-name"] = "synthetic-task"
	ctx.Params["category"] = "test-agent"
	err = eng.RunProcess("execute-agent", ctx)
	if err == nil || !strings.Contains(err.Error(), "EXECUTE_AGENT_OUTPUT_REJECTED_END") {
		t.Fatalf("RunProcess err = %v, want halt at EXECUTE_AGENT_OUTPUT_REJECTED_END", err)
	}
}

// bodyTracker is a tracker.Tracker holding one ticket body: ReadBody returns
// it and WriteBody replaces it, counting the writes. The other methods are
// never reached by refine-ticket's body steps.
type bodyTracker struct {
	body   string
	writes int
}

func (b *bodyTracker) FindIssue(context.Context, string) (tracker.Issue, error) {
	return tracker.Issue{}, nil
}
func (b *bodyTracker) SetStatus(context.Context, string, string) error { return nil }
func (b *bodyTracker) Verify(context.Context) error                    { return nil }
func (b *bodyTracker) Classify(context.Context, tracker.Issue) (string, bool, error) {
	return "story", true, nil
}
func (b *bodyTracker) Subtypes(context.Context, tracker.Issue) ([]string, error) { return nil, nil }
func (b *bodyTracker) ReadBody(context.Context, tracker.Issue) (string, error)   { return b.body, nil }
func (b *bodyTracker) WriteBody(_ context.Context, _ tracker.Issue, body string) error {
	b.body = body
	b.writes++
	return nil
}

// queuePrompter answers each Ask with the next line of a script.
type queuePrompter struct {
	answers   []string
	questions []string
}

func (q *queuePrompter) Ask(question string) (string, error) {
	q.questions = append(q.questions, question)
	if len(q.answers) == 0 {
		return "\n", nil
	}
	a := q.answers[0]
	q.answers = q.answers[1:]
	return a + "\n", nil
}

const refineStoryBody = "## Description\n\nCustomers pay a delivery fee per order.\n\n" +
	"## Acceptance Criteria\n\nScenario: fee per order\n  Given an order of 3 items\n  When the customer checks out\n  Then the fee is $5\n"

// refineTicketRun drives refine-ticket end to end with a synthetic refiner
// that proposes useCase and related (its optional outputs), Three Amigos who
// agree at once, and the real confirm-use-case-and-related action against a
// tracker holding refineStoryBody. answers are the person's answers at the
// confirm step.
func refineTicketRun(t *testing.T, useCase, related string, answers ...string) (*bodyTracker, *queuePrompter, *statemachine.Context, string) {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	tk := &bodyTracker{body: refineStoryBody}
	prompter := &queuePrompter{answers: answers}
	var stdout bytes.Buffer
	realActions := actions.New()
	actions.RegisterAll(realActions, actions.Deps{Stdout: &stdout, Stderr: &bytes.Buffer{}, Prompter: prompter, Tracker: tk})
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		switch name {
		case "validate-outputs-and-scopes":
			return func(ctx *statemachine.Context) statemachine.Outcome {
				ctx.Set("outputs-and-scopes-valid", true)
				return statemachine.Outcome{}
			}
		case "confirm-use-case-and-related":
			return realActions.Lookup(name)
		default:
			return func(ctx *statemachine.Context) statemachine.Outcome { return statemachine.Outcome{} }
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		n := name
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch n {
			case "acceptance-criteria-refiner":
				if useCase != "" {
					ctx.Set("use-case", useCase)
					ctx.Set("use-case-why", "the story changes how checkout prices an order")
				}
				if related != "" {
					ctx.Set("related-stories", related)
				}
			case "human":
				ctx.Set("approval-outcome", "approved")
			}
			return statemachine.Outcome{}
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		switch name {
		case "approval-outcome", "return-on-post-rejection", "reviewer-configured":
			return realGates.Lookup(name)
		default:
			return capLoopGateFn()(name)
		}
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx := statemachine.NewContext()
	ctx.Set("issue-num", "42")
	ctx.Set("issue-url", "https://github.com/example/shop/issues/42")
	ctx.Set("issue-handle", "example/shop#42")
	if err := eng.RunProcess("refine-ticket", ctx); err != nil {
		t.Fatalf("RunProcess(refine-ticket): %v", err)
	}
	return tk, prompter, ctx, stdout.String()
}

// TestRefineTicket_ProposesUseCaseAndRelated: the refiner's proposal is shown
// with its lines of why, the person keeps it, the criteria get the @UC tag and
// the body a Related: line that RelatedRefs reads back.
func TestRefineTicket_ProposesUseCaseAndRelated(t *testing.T) {
	tk, prompter, ctx, out := refineTicketRun(t, "UC-012",
		"#17 - also changes the checkout fee\n#23 - same use case, the fee waiver", "", "")
	for _, want := range []string{"UC-012 - the story changes how checkout prices an order", "#17 - also changes the checkout fee", "#23 - same use case"} {
		if !strings.Contains(out, want) {
			t.Errorf("proposal output missing %q:\n%s", want, out)
		}
	}
	if len(prompter.questions) != 2 {
		t.Fatalf("asked %d questions, want 2 (use case, close stories)", len(prompter.questions))
	}
	if !strings.Contains(tk.body, "@UC-012\nScenario: fee per order") {
		t.Errorf("criteria not tagged @UC-012:\n%s", tk.body)
	}
	if !strings.Contains(tk.body, "Related: #17, #23") {
		t.Errorf("body missing the Related: line:\n%s", tk.body)
	}
	if _, err := intake.Parse(tk.body); err != nil {
		t.Errorf("written body no longer parses: %v\n%s", err, tk.body)
	}
	if got := actions.RelatedRefs(tk.body); strings.Join(got, ",") != "#17,#23" {
		t.Errorf("RelatedRefs = %v, want [#17 #23]", got)
	}
	if got := ctx.GetString("use-case"); got != "UC-012" {
		t.Errorf("use-case = %q, want UC-012", got)
	}
}

// TestRefineTicket_PersonCorrectsProposal: the person corrects the use case
// and the close stories in the same sitting; the corrections are written.
func TestRefineTicket_PersonCorrectsProposal(t *testing.T) {
	tk, _, _, _ := refineTicketRun(t, "UC-012", "#17 - also changes the checkout fee", "UC-007", "#31, #40")
	if !strings.Contains(tk.body, "@UC-007\nScenario:") || strings.Contains(tk.body, "UC-012") {
		t.Errorf("criteria not retagged @UC-007:\n%s", tk.body)
	}
	if !strings.Contains(tk.body, "Related: #31, #40") || strings.Contains(tk.body, "#17") {
		t.Errorf("Related: line not corrected:\n%s", tk.body)
	}
}

// TestRefineTicket_NoCloseStoryNoRelatedLine: a story with no close ready
// story gets no Related: line (it runs with k = 1); so does one whose close
// stories the person removes with "-".
func TestRefineTicket_NoCloseStoryNoRelatedLine(t *testing.T) {
	tk, _, _, _ := refineTicketRun(t, "UC-012", "", "", "")
	if strings.Contains(tk.body, "Related:") || actions.RelatedRefs(tk.body) != nil {
		t.Errorf("body has a Related: line with no close story:\n%s", tk.body)
	}
	if !strings.Contains(tk.body, "@UC-012") {
		t.Errorf("criteria not tagged:\n%s", tk.body)
	}
	tk, _, _, _ = refineTicketRun(t, "UC-012", "#17 - close", "", "-")
	if strings.Contains(tk.body, "Related:") {
		t.Errorf("Related: line kept after the person answered '-':\n%s", tk.body)
	}
}

// TestRefineTicket_NoProposalTouchesNothing: a bug or task refinement
// proposes no use case; the confirm step asks nothing and writes nothing.
func TestRefineTicket_NoProposalTouchesNothing(t *testing.T) {
	tk, prompter, _, _ := refineTicketRun(t, "", "")
	if len(prompter.questions) != 0 || tk.writes != 0 {
		t.Errorf("asked %d, wrote %d; want 0/0", len(prompter.questions), tk.writes)
	}
}

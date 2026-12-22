package process_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/process/gates"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/github"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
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
	preparerCalls int
	feedbackSeen  []string // refinement-feedback at each preparer dispatch
	feedbackAsks  int
	stderr        string
	finalFeedback string
	err           error
}

// runRefineLoop drives refine-backlog-item with a synthetic preparer that
// always raises one open question. The Three Amigos decline the preparer's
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
	actions.RegisterAll(realActions, actions.Deps{Stdout: &bytes.Buffer{}, Stderr: &stderr, Prompter: prompter, Tracker: &bodyTracker{body: refineStoryBody}})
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
		case "record-refinement-feedback", "report-unresolved-refinement", "write-refinement-file", "write-agreed-criteria", "record-preparation":
			return realActions.Lookup(name)
		default:
			return func(ctx *statemachine.Context) statemachine.Outcome { return statemachine.Outcome{} }
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		n := name
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch n {
			case "acceptance-criteria-preparer":
				prepare(ctx)
				run.preparerCalls++
				run.feedbackSeen = append(run.feedbackSeen, ctx.GetString("refinement-feedback"))
				ctx.Set("open-questions", "Is the fee waived for orders over $100?")
			case "human":
				outcome := "approved"
				if strings.HasPrefix(ctx.Params["question"], "Approve output") && run.preparerCalls <= disagreeRounds {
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

	ctx := refineContext(t)
	run.err = eng.RunProcess("refine-backlog-item", ctx)
	run.feedbackAsks = prompter.asks
	run.stderr = stderr.String()
	run.finalFeedback = ctx.GetString("refinement-feedback")
	return run
}

// TestRefineBacklogItem_AgreedFirstRound: the Three Amigos agree on the
// first draft — one preparer dispatch, no feedback prompt, no feedback shown.
func TestRefineBacklogItem_AgreedFirstRound(t *testing.T) {
	run := runRefineLoop(t, 0)
	if run.err != nil {
		t.Fatalf("RunProcess: %v", run.err)
	}
	if run.preparerCalls != 1 || run.feedbackAsks != 0 {
		t.Errorf("preparer=%d asks=%d, want 1/0", run.preparerCalls, run.feedbackAsks)
	}
	if run.feedbackSeen[0] != "" {
		t.Errorf("first round saw feedback %q, want none", run.feedbackSeen[0])
	}
}

// TestRefineBacklogItem_LoopsUntilAgreed: a "no" at the preparer's POST
// approval returns instead of halting; the next round sees the operator's
// feedback and the previous round's open questions; the loop ends on "yes".
func TestRefineBacklogItem_LoopsUntilAgreed(t *testing.T) {
	run := runRefineLoop(t, 2)
	if run.err != nil {
		t.Fatalf("RunProcess: %v", run.err)
	}
	if run.preparerCalls != 3 || run.feedbackAsks != 2 {
		t.Errorf("preparer=%d asks=%d, want 3/2", run.preparerCalls, run.feedbackAsks)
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
	if run.preparerCalls != 5 {
		t.Errorf("preparer=%d, want 5 rounds", run.preparerCalls)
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
// it and WriteBody replaces it, counting the writes. CreateIssue and
// LinkBlocker go to the real github adapter over gh (the cover-legacy step).
// The other methods are never reached by refine-ticket's body steps.
type bodyTracker struct {
	body   string
	cs     []tracker.Comment
	csErr  error
	kind   string // "" is a story
	writes int
	gh     *github.Tracker
}

func (b *bodyTracker) CreateIssue(ctx context.Context, near string, n tracker.NewIssue) (tracker.Issue, bool, error) {
	return b.gh.CreateIssue(ctx, near, n)
}
func (b *bodyTracker) LinkBlocker(ctx context.Context, blocked, blocker string) error {
	return b.gh.LinkBlocker(ctx, blocked, blocker)
}

func (b *bodyTracker) FindIssue(context.Context, string) (tracker.Issue, error) {
	return tracker.Issue{}, nil
}
func (b *bodyTracker) SetStatus(context.Context, string, string) error     { return nil }
func (b *bodyTracker) Claim(context.Context, string, string, string) error { return nil }
func (b *bodyTracker) Verify(context.Context) error                        { return nil }
func (b *bodyTracker) Classify(context.Context, tracker.Issue) (string, bool, error) {
	if b.kind != "" {
		return b.kind, true, nil
	}
	return "story", true, nil
}
func (b *bodyTracker) Comments(context.Context, string) ([]tracker.Comment, error) {
	return b.cs, b.csErr
}
func (b *bodyTracker) AddComment(_ context.Context, _, body string) (tracker.Comment, error) {
	c := tracker.Comment{ID: strconv.Itoa(len(b.cs) + 1), Body: body}
	b.cs = append(b.cs, c)
	return c, nil
}
func (b *bodyTracker) EditComment(_ context.Context, _, id, body string) (tracker.Comment, error) {
	for i := range b.cs {
		if b.cs[i].ID == id {
			b.cs[i].Body = body
			return b.cs[i], nil
		}
	}
	return tracker.Comment{}, errors.New("no comment " + id)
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

// refineTicketRun drives refine-ticket end to end with a synthetic preparer
// that proposes useCase and related (its optional outputs), Three Amigos who
// agree at once, and the real confirm-use-case-and-related action against a
// tracker holding refineStoryBody. answers are the person's answers at the
// confirm step.
func refineTicketRun(t *testing.T, useCase, related string, answers ...string) (*bodyTracker, *queuePrompter, *statemachine.Context, string) {
	t.Helper()
	// The acceptance tests already carry every use case tag the tests
	// below confirm, so the coverage check files nothing.
	dir := t.TempDir()
	writeAcceptanceTest(t, dir, "@UC-012 @UC-007")
	return refineTicketRunIn(t, dir, &fakeGh{}, useCase, related, answers...)
}

// prepare sets the preparer's required outputs.
func prepare(ctx *statemachine.Context) {
	ctx.Set("product-today", "Checkout charges a delivery fee per order.")
	ctx.Set("story-changes", "The fee becomes $6.")
}

// refineRig walks refine-backlog-item with the real refinement actions and
// gates. preApprove and postApprove answer the two approvals of each round (1
// is the first dispatch attempt); agent is the preparer's round; answers are
// the person's answers to "what did the discovery settle".
type refineRig struct {
	tk                     *bodyTracker
	preApprove, postReject func(round int) bool
	agent                  func(round int, ctx *statemachine.Context)
	answers                []string

	asked  []string
	stderr string
	ctx    *statemachine.Context
}

func (r *refineRig) run(t *testing.T) error {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	prompter := &queuePrompter{answers: r.answers}
	var stderr bytes.Buffer
	realActions := actions.New()
	actions.RegisterAll(realActions, actions.Deps{Stdout: &bytes.Buffer{}, Stderr: &stderr, Prompter: prompter, Tracker: r.tk})
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		if name == "validate-outputs-and-scopes" || name == "snapshot-working-tree" {
			return func(ctx *statemachine.Context) statemachine.Outcome {
				ctx.Set("outputs-and-scopes-valid", true)
				return statemachine.Outcome{}
			}
		}
		return realActions.Lookup(name)
	}
	pre, post, agents := 0, 0, 0
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch {
			case name == "acceptance-criteria-preparer":
				agents++
				prepare(ctx)
				r.agent(agents, ctx)
			case name == "human" && strings.HasPrefix(ctx.Params["question"], "Approve output"):
				post++
				ctx.Set("approval-outcome", "approved")
				if r.postReject != nil && r.postReject(post) {
					ctx.Set("approval-outcome", "rejected")
				}
			case name == "human":
				pre++
				ctx.Set("approval-outcome", "approved")
				if r.preApprove != nil && !r.preApprove(pre) {
					ctx.Set("approval-outcome", "rejected")
				}
			}
			return statemachine.Outcome{}
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		switch name {
		case "scope-exception-requested", "outputs-and-scopes-valid":
			return capLoopGateFn()(name)
		}
		return realGates.Lookup(name)
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	r.ctx = refineContext(t)
	err = eng.RunProcess("refine-backlog-item", r.ctx)
	r.asked, r.stderr = prompter.questions, stderr.String()
	return err
}

// feedbackPrompt is the feedback section of the preparer's prompt for the
// round, "" when there is none.
func feedbackPrompt(t *testing.T, ctx *statemachine.Context) string {
	t.Helper()
	answered, _ := ctx.Get("refinement-answered").(bool)
	prompt, err := clauderun.RenderPrompt(clauderun.Options{Agent: "acceptance-criteria-preparer", IssueNum: 42, ParsedConcepts: "x.md",
		RefinementFeedback: ctx.GetString("refinement-feedback"), RefinementAnswered: answered})
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(prompt, "### Feedback from the previous round")
	section, _, _ = strings.Cut(section, "## Outputs")
	return section
}

const writeUp = "Write up the acceptance criteria"

// Only a real answer sends the next round to the write-up: after an empty
// answer it prepares again, after a declined dispatch it starts as round one
// (optivem/gh-optivem#569).
func TestRefineBacklogItem_OnlyAnAnswerLeadsToTheWriteUp(t *testing.T) {
	first := func(round int) bool { return round == 1 }
	run := func(answers []string, pre, reject func(int) bool) (sections []string, r *refineRig) {
		r = &refineRig{tk: &bodyTracker{body: refineStoryBody}, preApprove: pre, postReject: reject, answers: answers}
		r.agent = func(_ int, ctx *statemachine.Context) {
			sections = append(sections, feedbackPrompt(t, ctx))
			ctx.Set("open-questions", "Is the fee waived over $100?")
		}
		if err := r.run(t); err != nil {
			t.Fatal(err)
		}
		return sections, r
	}

	s, _ := run([]string{"  "}, nil, first)
	if len(s) != 2 || strings.Contains(s[1], writeUp) || !strings.Contains(s[1], "Prepare again") || !strings.Contains(s[1], "Is the fee waived over $100?") {
		t.Errorf("empty answer: round 2 is told\n%s", s)
	}
	s, r := run(nil, func(round int) bool { return round != 1 }, nil)
	if len(s) != 1 || s[0] != "" || len(r.asked) != 0 {
		t.Errorf("declined dispatch: the round is told %q, asked %q; want a first round and no question", s, r.asked)
	}
	s, _ = run([]string{"the fee is $6"}, nil, first)
	if len(s) != 2 || !strings.Contains(s[1], writeUp) || !strings.Contains(s[1], "the fee is $6") {
		t.Errorf("an answer: round 2 is told\n%s", s)
	}
}

// The preparation is one comment on the ticket, replaced by the next round,
// and the ticket's body is not touched by it.
func TestRefineBacklogItem_ThePreparationIsOnTheTicket(t *testing.T) {
	mine := tracker.Comment{ID: "1", Body: "A person's comment."}
	r := &refineRig{tk: &bodyTracker{body: refineStoryBody, cs: []tracker.Comment{mine}}, answers: []string{"yes, waived"}}
	r.postReject = func(round int) bool { return round == 1 }
	r.agent = func(round int, ctx *statemachine.Context) {
		if round == 1 {
			ctx.Set("conflicts", "UC-012.3 waives the fee over $50")
			ctx.Set("open-questions", "Is the fee waived over $100?")
			return
		}
		if len(r.tk.cs) != 2 {
			t.Fatalf("the preparation is not on the ticket: %+v", r.tk.cs)
		}
		first := r.tk.cs[1].Body
		for _, want := range []string{"Checkout charges a delivery fee", "The fee becomes $6.", "UC-012.3 waives", "Is the fee waived over $100?", "Routine: no"} {
			if !strings.Contains(first, want) {
				t.Errorf("the preparation lacks %q:\n%s", want, first)
			}
		}
	}
	if err := r.run(t); err != nil {
		t.Fatal(err)
	}
	if len(r.tk.cs) != 2 || r.tk.cs[0] != mine {
		t.Fatalf("comments %+v", r.tk.cs)
	}
	// Discovered, so not routine, though nothing is open any more.
	if b := r.tk.cs[1].Body; strings.Contains(b, "Is the fee waived over $100?") || !strings.Contains(b, "Routine: no") {
		t.Errorf("the second round did not replace the preparation:\n%s", b)
	}
	if r.tk.body != refineStoryBody {
		t.Errorf("the body changed:\n%s", r.tk.body)
	}

	routine := &refineRig{tk: &bodyTracker{body: refineStoryBody}, agent: func(int, *statemachine.Context) {}}
	if err := routine.run(t); err != nil || len(routine.tk.cs) != 1 || !strings.Contains(routine.tk.cs[0].Body, "Routine: yes") {
		t.Errorf("%v, comments %+v; want a routine preparation", err, routine.tk.cs)
	}

	broken := &refineRig{tk: &bodyTracker{body: refineStoryBody, csErr: errors.New("HTTP 403")}, agent: func(int, *statemachine.Context) {}}
	if err := broken.run(t); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("err = %v; a preparation that cannot be written stops the run", err)
	}
}

const noCriteriaBody = "## Description\n\nCustomers pay a delivery fee per order.\n"

// A "yes" on a story with no acceptance criteria is not an agreement: the flow
// says why and goes back to the feedback, within the round cap.
func TestRefineBacklogItem_NoCriteriaIsNotApproved(t *testing.T) {
	r := &refineRig{tk: &bodyTracker{body: noCriteriaBody}, answers: []string{"fee $6"}}
	r.agent = func(round int, ctx *statemachine.Context) {
		ctx.Set("open-questions", "Which fee?")
		if round == 2 {
			path := ctx.GetString("parsed_concepts")
			if err := os.WriteFile(path, []byte(refineStoryBody), 0o644); err != nil {
				t.Error(err)
			}
		}
	}
	if err := r.run(t); err != nil {
		t.Fatal(err)
	}
	if len(r.asked) != 1 || !strings.Contains(r.stderr, "no acceptance criteria") || !strings.Contains(r.tk.body, "Scenario: fee per order") {
		t.Errorf("asked %q, stderr %q, ticket:\n%s", r.asked, r.stderr, r.tk.body)
	}

	never := &refineRig{tk: &bodyTracker{body: noCriteriaBody}, agent: func(int, *statemachine.Context) {}}
	if err := never.run(t); err == nil || !strings.Contains(err.Error(), "AC_REFINEMENT_EXHAUSTED") {
		t.Errorf("err = %v, want the round cap", err)
	}

	gone := &refineRig{tk: &bodyTracker{body: refineStoryBody}}
	gone.agent = func(_ int, ctx *statemachine.Context) { _ = os.Remove(ctx.GetString("parsed_concepts")) }
	if err := gone.run(t); err == nil || strings.Contains(err.Error(), "EXHAUSTED") {
		t.Errorf("err = %v, want an error: whether criteria exist cannot be told", err)
	}

	task := &refineRig{tk: &bodyTracker{body: "## Checklist\n\n- [ ] x\n", kind: "task"}, agent: func(int, *statemachine.Context) {}}
	if err := task.run(t); err != nil {
		t.Errorf("a task needs no acceptance criteria: %v", err)
	}
}

// Criteria a person changes on the ticket during the rounds are never
// overwritten: a "yes" is refused with the reason, and the agent's copy and its
// own version go into the next round (optivem/gh-optivem#569).
func TestRefineBacklogItem_APersonsCriteriaAreKept(t *testing.T) {
	setFee := func(s, fee string) string { return strings.Replace(s, "fee is $5", "fee is "+fee, 1) }
	readCopy := func(ctx *statemachine.Context) string {
		raw, err := os.ReadFile(ctx.GetString("parsed_concepts"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for name, tc := range map[string]struct {
		ticket, person string
		agentWrites    bool
		reject         bool // the first round ends with a "no"
		refused        bool
	}{
		"the agent wrote nothing":           {ticket: refineStoryBody, person: setFee(refineStoryBody, "$7"), refused: true},
		"a person added the first criteria": {ticket: noCriteriaBody, person: setFee(refineStoryBody, "$7"), refused: true},
		"both wrote":                        {ticket: refineStoryBody, person: setFee(refineStoryBody, "$7"), agentWrites: true, refused: true},
		"only the ticket, after a no":       {ticket: refineStoryBody, person: setFee(refineStoryBody, "$7"), reject: true},
		"both wrote, after a no":            {ticket: refineStoryBody, person: setFee(refineStoryBody, "$7"), agentWrites: true, reject: true},
	} {
		t.Run(name, func(t *testing.T) {
			var second, told string
			r := &refineRig{tk: &bodyTracker{body: tc.ticket}, answers: []string{"see the ticket"}}
			r.postReject = func(round int) bool { return tc.reject && round == 1 }
			r.agent = func(round int, ctx *statemachine.Context) {
				if round == 2 {
					second, told = readCopy(ctx), feedbackPrompt(t, ctx)
				}
				if round != 1 {
					return
				}
				if tc.agentWrites {
					if err := os.WriteFile(ctx.GetString("parsed_concepts"), []byte(setFee(readCopy(ctx), "$6")), 0o644); err != nil {
						t.Error(err)
					}
				}
				r.tk.body = tc.person
			}
			if err := r.run(t); err != nil {
				t.Fatal(err)
			}
			if r.tk.body != tc.person || r.tk.writes != 0 {
				t.Errorf("%d writes; the person's text is lost:\n%s", r.tk.writes, r.tk.body)
			}
			if !strings.Contains(second, "fee is $7") || len(r.asked) != 1 {
				t.Errorf("asked %q; round 2 works from\n%s", r.asked, second)
			}
			if tc.agentWrites != strings.Contains(told, "fee is $6") {
				t.Errorf("the agent's own version, in round 2's feedback:\n%s", told)
			}
			if got := strings.Contains(r.stderr, "not approved") && strings.Contains(r.stderr, "changed on the ticket"); got != tc.refused {
				t.Errorf("refused %v, want %v: %q", got, tc.refused, r.stderr)
			}
		})
	}
}

// A conflict stays on the ticket and in the feedback until a round says it is
// settled; leaving it out does not settle it (optivem/gh-optivem#569).
func TestRefineBacklogItem_ConflictsAreCarried(t *testing.T) {
	const conflict = "UC-012.3 waives the fee over $50"
	var told, comments []string
	r := &refineRig{tk: &bodyTracker{body: refineStoryBody}, answers: []string{"the fee is $6", "UC-012.3 goes"}}
	r.postReject = func(round int) bool { return round < 3 }
	r.agent = func(round int, ctx *statemachine.Context) {
		told = append(told, feedbackPrompt(t, ctx))
		if round > 1 {
			comments = append(comments, r.tk.cs[0].Body)
		}
		switch round {
		case 1:
			ctx.Set("conflicts", conflict)
		case 3:
			ctx.Set("conflicts", "none")
		}
	}
	if err := r.run(t); err != nil {
		t.Fatal(err)
	}
	for i, c := range comments {
		if !strings.Contains(c, conflict) || !strings.Contains(told[i+1], conflict) {
			t.Errorf("round %d: the conflict is lost; told\n%s\nticket\n%s", i+2, told[i+1], c)
		}
	}
	if b := r.tk.cs[0].Body; strings.Contains(b, conflict) {
		t.Errorf("the settled conflict is still there:\n%s", b)
	}

	never := &refineRig{tk: &bodyTracker{body: refineStoryBody}, postReject: func(int) bool { return true }}
	never.agent = func(round int, ctx *statemachine.Context) {
		if round == 1 {
			ctx.Set("conflicts", conflict)
		}
	}
	if err := never.run(t); err == nil || !strings.Contains(never.stderr, conflict) {
		t.Errorf("err %v; the round-cap report lacks the conflict:\n%s", err, never.stderr)
	}
}

// Only the process's own comment is replaced, not a person's under the same
// heading.
func TestRefineBacklogItem_APersonsCommentIsNotThePreparation(t *testing.T) {
	mine := tracker.Comment{ID: "1", Body: "### Acceptance criteria preparation\n\nMy own notes."}
	r := &refineRig{tk: &bodyTracker{body: refineStoryBody, cs: []tracker.Comment{mine}}, agent: func(int, *statemachine.Context) {}}
	r.postReject = func(round int) bool { return round == 1 }
	if err := r.run(t); err != nil {
		t.Fatal(err)
	}
	if len(r.tk.cs) != 2 || r.tk.cs[0] != mine {
		t.Errorf("comments %+v", r.tk.cs)
	}
}

// preparer, when set, is what the synthetic preparer does in its round.
var preparer func(ctx *statemachine.Context)

// refineContext is the Context a refinement starts with.
func refineContext(t *testing.T) *statemachine.Context {
	t.Helper()
	ctx := statemachine.NewContext()
	ctx.Set("run_dir", filepath.Join(t.TempDir(), "run"))
	ctx.Set("issue-num", "42")
	ctx.Set("issue-url", "https://github.com/example/shop/issues/42")
	ctx.Set("issue-handle", "example/shop#42")
	return ctx
}

// TestRefineTicket_TheAgentsCriteriaReachTheTicket: the preparer gets the
// ticket as a file, and the criteria it writes there are on the ticket once the
// Three Amigos agreed; nothing else of its copy is (optivem/gh-optivem#569).
func TestRefineTicket_TheAgentsCriteriaReachTheTicket(t *testing.T) {
	preparer = func(ctx *statemachine.Context) {
		path := ctx.GetString("parsed_concepts")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("the agent has no copy of the ticket (%q): %v", path, err)
			return
		}
		s := strings.Replace(string(raw), "fee is $5", "fee is $6", 1)
		s = strings.Replace(s, "Customers pay", "Nobody pays", 1)
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Error(err)
		}
	}
	defer func() { preparer = nil }()
	tk, _, _, _ := refineTicketRun(t, "", "")
	if !strings.Contains(tk.body, "fee is $6") || !strings.Contains(tk.body, "Customers pay") {
		t.Errorf("ticket:\n%s", tk.body)
	}
}

// refineTicketRunIn is refineTicketRun against the repo at repoDir (whose
// acceptance tests are under at-test) and the gh fake gh.
func refineTicketRunIn(t *testing.T, repoDir string, gh *fakeGh, useCase, related string, answers ...string) (*bodyTracker, *queuePrompter, *statemachine.Context, string) {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ghTracker, err := github.New("https://github.com/example/shop", gh)
	if err != nil {
		t.Fatal(err)
	}
	tk := &bodyTracker{body: refineStoryBody, gh: ghTracker}
	prompter := &queuePrompter{answers: answers}
	var stdout bytes.Buffer
	realActions := actions.New()
	cfg := &projectconfig.Config{}
	cfg.SystemTest.Paths = map[string]string{"at-test": "system-test/acceptance"}
	actions.RegisterAll(realActions, actions.Deps{Stdout: &stdout, Stderr: &bytes.Buffer{}, Prompter: prompter, Tracker: tk, Gh: gh, Config: cfg, RepoPath: repoDir})
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		switch name {
		case "validate-outputs-and-scopes":
			return func(ctx *statemachine.Context) statemachine.Outcome {
				ctx.Set("outputs-and-scopes-valid", true)
				return statemachine.Outcome{}
			}
		case "confirm-use-case-and-related", "check-use-case-coverage", "write-refinement-file", "write-agreed-criteria", "record-preparation":
			return realActions.Lookup(name)
		default:
			return func(ctx *statemachine.Context) statemachine.Outcome { return statemachine.Outcome{} }
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		n := name
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch n {
			case "acceptance-criteria-preparer":
				prepare(ctx)
				if preparer != nil {
					preparer(ctx)
				}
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
	ctx := refineContext(t)
	if err := eng.RunProcess("refine-ticket", ctx); err != nil {
		t.Fatalf("RunProcess(refine-ticket): %v", err)
	}
	return tk, prompter, ctx, stdout.String()
}

// TestRefineTicket_ProposesUseCaseAndRelated: the preparer's proposal is shown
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

// writeAcceptanceTest writes one acceptance test carrying tags under the
// at-test path of repoDir.
func writeAcceptanceTest(t *testing.T, repoDir, tags string) {
	t.Helper()
	dir := filepath.Join(repoDir, "system-test", "acceptance")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "// " + tags + "\nfunc TestCheckoutFee(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "checkout_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeGh answers the GitHub REST calls of the cover-legacy step: the open
// cover-legacy tasks (openTasks, JSON), a filed task (#51), the story's
// blockers (none), a read of the blocker (#51 or #33) and the link. It
// records every call.
type fakeGh struct {
	openTasks string
	calls     []string
}

func (g *fakeGh) Run(_ context.Context, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	g.calls = append(g.calls, call)
	switch {
	case strings.Contains(call, "issues?state=open"):
		if g.openTasks == "" {
			return []byte("[]"), nil
		}
		return []byte(g.openTasks), nil
	case strings.HasPrefix(call, "api -X POST repos/example/shop/issues "):
		return []byte(`{"id":900,"number":51}`), nil
	case strings.HasPrefix(call, "api repos/example/shop/issues/42/dependencies/blocked_by"):
		return []byte("[]"), nil
	case call == "api repos/example/shop/issues/51":
		return []byte(`{"id":900,"number":51}`), nil
	case call == "api repos/example/shop/issues/33":
		return []byte(`{"id":700,"number":33}`), nil
	default:
		return []byte("{}"), nil
	}
}

// called reports whether a recorded call starts with prefix.
func (g *fakeGh) called(prefix string) string {
	for _, c := range g.calls {
		if strings.HasPrefix(c, prefix) {
			return c
		}
	}
	return ""
}

// TestRefineTicket_UntestedUseCaseFilesCoverLegacy: no acceptance test
// carries UC-012, the person takes the recommendation, so a cover-legacy Task
// is filed for UC-012 and linked as blocking the story.
func TestRefineTicket_UntestedUseCaseFilesCoverLegacy(t *testing.T) {
	dir := t.TempDir()
	writeAcceptanceTest(t, dir, "@UC-0123 @UC-007.2")
	gh := &fakeGh{}
	tk, prompter, _, out := refineTicketRunIn(t, dir, gh, "UC-012", "", "", "", "")
	if !strings.Contains(out, "UC-012 has no acceptance tests") || !strings.Contains(out, "Recommended: cover UC-012 first") {
		t.Errorf("recommendation not shown:\n%s", out)
	}
	if len(prompter.questions) != 3 {
		t.Errorf("asked %d questions, want 3 (use case, close stories, cover first)", len(prompter.questions))
	}
	create := gh.called("api -X POST repos/example/shop/issues ")
	for _, want := range []string{"title=Cover UC-012 with acceptance tests", "type=Task", "labels[]=subtype:legacy-coverage"} {
		if !strings.Contains(create, want) {
			t.Errorf("filed task missing %q: %q", want, create)
		}
	}
	if link := gh.called("api -X POST repos/example/shop/issues/42/dependencies/blocked_by"); !strings.Contains(link, "issue_id=900") {
		t.Errorf("story not blocked by the filed task; calls:\n%s", strings.Join(gh.calls, "\n"))
	}
	if strings.Contains(tk.body, "## Decisions") {
		t.Errorf("a Decisions entry was written though the person agreed:\n%s", tk.body)
	}
}

// TestRefineTicket_UntestedUseCaseFindsOpenCoverLegacy: an open cover-legacy
// Task for the use case already exists, so it is linked, not filed again.
func TestRefineTicket_UntestedUseCaseFindsOpenCoverLegacy(t *testing.T) {
	gh := &fakeGh{openTasks: `[{"id":700,"number":33,"title":"Cover UC-012 with acceptance tests","body":""}]`}
	refineTicketRunIn(t, t.TempDir(), gh, "UC-012", "", "", "", "y")
	if c := gh.called("api -X POST repos/example/shop/issues "); c != "" {
		t.Errorf("filed a second task: %q", c)
	}
	if link := gh.called("api -X POST repos/example/shop/issues/42/dependencies/blocked_by"); !strings.Contains(link, "issue_id=700") {
		t.Errorf("story not blocked by the open task #33; calls:\n%s", strings.Join(gh.calls, "\n"))
	}
}

// TestRefineTicket_UntestedUseCaseDeclined: the person declines to cover
// first; nothing is filed and the decline is written under Decisions.
func TestRefineTicket_UntestedUseCaseDeclined(t *testing.T) {
	gh := &fakeGh{}
	tk, _, _, _ := refineTicketRunIn(t, t.TempDir(), gh, "UC-012", "", "", "", "n", "the change is a copy fix")
	if len(gh.calls) != 0 {
		t.Errorf("gh called after a decline: %v", gh.calls)
	}
	if !strings.Contains(tk.body, "## Decisions\n\n- Change UC-012 without covering it with acceptance tests first") || !strings.Contains(tk.body, "the change is a copy fix") {
		t.Errorf("decline not recorded under Decisions:\n%s", tk.body)
	}
	if _, err := intake.Parse(tk.body); err != nil {
		t.Errorf("body with Decisions no longer parses: %v", err)
	}
}

// TestRefineTicket_TestedUseCaseFilesNothing: a use case that already has
// acceptance tests asks nothing more and files nothing.
func TestRefineTicket_TestedUseCaseFilesNothing(t *testing.T) {
	dir := t.TempDir()
	writeAcceptanceTest(t, dir, "@UC-012.3")
	gh := &fakeGh{}
	_, prompter, _, out := refineTicketRunIn(t, dir, gh, "UC-012", "", "", "")
	if len(gh.calls) != 0 || len(prompter.questions) != 2 || strings.Contains(out, "no acceptance tests") {
		t.Errorf("gh calls %v, questions %d, output:\n%s", gh.calls, len(prompter.questions), out)
	}
}

package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
)

func reportRunState() *runState {
	rs := &runState{}
	rs.appendRecord(dispatchRecord{
		agent: "acceptance-test-writer", model: "opus", elapsed: time.Second,
		usage: &clauderun.TokenUsage{InputTokens: 1000, OutputTokens: 200, CacheReadInputTokens: 5000,
			CacheCreationInputTokens: 300, TotalCostUSD: 0.5, APIKeySource: "none"},
	})
	rs.appendRecord(dispatchRecord{
		agent: "dsl-implementer", channel: "api", model: "sonnet", elapsed: time.Second,
		usage: &clauderun.TokenUsage{InputTokens: 10, OutputTokens: 20, CacheReadInputTokens: 30,
			CacheCreationInputTokens: 40, TotalCostUSD: 0.25},
	})
	return rs
}

func TestBuildRunReport_Done_CommitsAndTokens(t *testing.T) {
	rs := reportRunState()
	// git log order: newest first; the report lists oldest first.
	commits := []commitInfo{{shortSHA: "bbb2222", subject: "green"}, {shortSHA: "aaa1111", subject: "red"}}
	r := buildRunReport(42, rs, commits, nil)

	if r.Result != ResultDone || r.ExitCode() != 0 || r.Issue != 42 {
		t.Fatalf("result/exit/issue: %+v exit=%d", r, r.ExitCode())
	}
	if len(r.Commits) != 2 || r.Commits[0].SHA != "aaa1111" || r.Commits[1].Subject != "green" {
		t.Errorf("commits not oldest-first: %+v", r.Commits)
	}
	if len(r.Steps) != 2 || r.Steps[0].Step != "acceptance-test-writer" || r.Steps[1].Channel != "api" {
		t.Fatalf("steps: %+v", r.Steps)
	}
	s0 := r.Steps[0]
	if s0.InputTokens != 1000 || s0.OutputTokens != 200 || s0.CacheReadInputTokens != 5000 ||
		s0.CacheCreationInputTokens != 300 || s0.CostUSD != 0.5 || s0.Auth != "none" {
		t.Errorf("step 0 buckets: %+v", s0)
	}
	want := ReportTokens{InputTokens: 1010, OutputTokens: 220, CacheReadInputTokens: 5030, CacheCreationInputTokens: 340, CostUSD: 0.75}
	if r.Tokens != want {
		t.Errorf("total tokens = %+v, want %+v", r.Tokens, want)
	}
}

func TestBuildRunReport_Failed_NamesFailedStep(t *testing.T) {
	rs := reportRunState()
	rs.appendStep(stepRecord{name: "write-acceptance-tests", workflowStep: "write-acceptance-tests", kind: stepKindAgent})
	rs.appendStep(stepRecord{name: "implement-system", workflowStep: "implement-system", channel: "ui", kind: stepKindAgent, err: errors.New("boom")})
	r := buildRunReport(7, rs, nil, errors.New("fix loop exhausted"))

	if r.Result != ResultFailed || r.ExitCode() != 1 {
		t.Fatalf("result/exit: %+v exit=%d", r, r.ExitCode())
	}
	if r.FailedStep != "implement-system" || r.FailedChannel != "ui" || r.Error != "fix loop exhausted" {
		t.Errorf("failed step/error: %+v", r)
	}
}

func TestBuildRunReport_NeedsApproval_NamesGate(t *testing.T) {
	rs := reportRunState()
	err := fmt.Errorf("walk: %w", &PendingHumanError{Gate: "ASK_HUMAN", Question: "Do you approve?"})
	r := buildRunReport(7, rs, nil, err)

	if r.Result != ResultNeedsApproval || r.ExitCode() != ExitCodePendingHuman {
		t.Fatalf("result/exit: %+v exit=%d", r, r.ExitCode())
	}
	if r.Gate != "ASK_HUMAN" || r.Question != "Do you approve?" || r.FailedStep != "" {
		t.Errorf("gate: %+v", r)
	}
}

func TestExitCodesAreDistinct(t *testing.T) {
	seen := map[int]string{}
	for _, res := range []string{ResultDone, ResultFailed, ResultNeedsApproval} {
		c := RunReport{Result: res}.ExitCode()
		if prev, dup := seen[c]; dup {
			t.Errorf("exit code %d shared by %s and %s", c, prev, res)
		}
		seen[c] = res
	}
}

func TestRunReport_Write_OneJSONLine(t *testing.T) {
	var buf bytes.Buffer
	if err := (RunReport{Result: ResultDone}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("want exactly one line, got %q", out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if m["result"] != "done" {
		t.Errorf("result = %v", m["result"])
	}
	// commits and steps are always arrays, never null.
	if _, ok := m["commits"].([]any); !ok {
		t.Errorf("commits not an array: %v", m["commits"])
	}
	if _, ok := m["steps"].([]any); !ok {
		t.Errorf("steps not an array: %v", m["steps"])
	}
}

// #182: a headless run must never wait on stdin at an approve gate that needs a
// human; it ends with needs-approval naming the gate. A real TTY does not change
// that: headless means no human is driving.
func TestApproveDispatcher_Headless_EndsNeedsApproval(t *testing.T) {
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Headless = true
	opts.Stdin = &failOnRead{t: t}
	opts.Stdout = &bytes.Buffer{}
	fn := buildEngineFromApprove(t, opts)

	ctx := statemachine.NewContext()
	out := fn(ctx)
	if !errors.Is(out.Err, ErrPendingHuman) {
		t.Fatalf("expected ErrPendingHuman, got %v", out.Err)
	}
	var pending *PendingHumanError
	if !errors.As(out.Err, &pending) || pending.Gate != "ASK_HUMAN" || pending.Question != "Do you approve?" {
		t.Fatalf("gate not named: %+v (%v)", pending, out.Err)
	}
	if got := ctx.GetString("approval-outcome"); got != "" {
		t.Errorf("approval-outcome must stay unset, got %q", got)
	}
	r := buildRunReport(1, &runState{}, nil, out.Err)
	if r.Result != ResultNeedsApproval || r.Gate != "ASK_HUMAN" {
		t.Errorf("report: %+v", r)
	}
}

func TestHumanStopDispatcher_Headless_EndsNeedsApproval(t *testing.T) {
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{}).withDefaults()
	opts.Headless = true
	opts.Stdin = &failOnRead{t: t}
	fn := newHumanStopDispatcher(opts, statemachine.RawNode{Name: "Proceed?"}, "STOP")
	out := fn(statemachine.NewContext())
	var pending *PendingHumanError
	if !errors.As(out.Err, &pending) || pending.Gate != "STOP" {
		t.Fatalf("expected PendingHumanError for STOP, got %v", out.Err)
	}
}

// A gate the --auto policy approves is not stopped, headless or not; and
// without --headless the gate still prompts on a TTY.
func TestApproveDispatcher_Headless_AutoApprovedGateRuns(t *testing.T) {
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return false }
	defer func() { stdinIsTTYFn = prevTTY }()

	yaml := strings.Replace(approveYAML, "category: human", "category: test-commit", 1)
	opts := newDriverOpts(clauderun.Deps{})
	opts.Headless = true
	opts.Approval = approval.Resolved{Auto: true, ConfirmFloor: approval.CategoryHuman}
	opts.Stdin = &failOnRead{t: t}
	opts.Stdout = &bytes.Buffer{}
	fn := buildEngineFromApproveYAML(t, opts, yaml)

	ctx := statemachine.NewContext()
	if out := fn(ctx); out.Err != nil {
		t.Fatalf("auto-approved gate must not stop: %v", out.Err)
	}
	if got := ctx.GetString("approval-outcome"); got != "approved" {
		t.Errorf("approval-outcome = %q, want approved", got)
	}
}

func TestApproveDispatcher_Headless_WithoutAutoNeedsApprovalEvenBelowHumanTier(t *testing.T) {
	yaml := strings.Replace(approveYAML, "category: human", "category: test-commit", 1)
	opts := newDriverOpts(clauderun.Deps{})
	opts.Headless = true // no --auto: a test-commit gate would prompt
	opts.Stdin = &failOnRead{t: t}
	opts.Stdout = &bytes.Buffer{}
	fn := buildEngineFromApproveYAML(t, opts, yaml)

	out := fn(statemachine.NewContext())
	if !errors.Is(out.Err, ErrPendingHuman) {
		t.Fatalf("expected ErrPendingHuman, got %v", out.Err)
	}
}

// failOnRead fails the test when anything reads stdin: a headless run must not
// wait on it.
type failOnRead struct{ t *testing.T }

func (f *failOnRead) Read([]byte) (int, error) {
	f.t.Helper()
	f.t.Error("headless run read stdin")
	return 0, errors.New("stdin read in headless run")
}

// #182: the service tasks that ask a human (HUMAN_REVIEW, record-refinement-
// feedback) must end the headless run with needs-approval naming the node,
// never read stdin (EOF would read as "no issues").
func TestHeadlessPrompter_ServiceTasksEndNeedsApprovalNamingNode(t *testing.T) {
	const src = `
processes:
  main:
    name: "Main"
    start: HUMAN_REVIEW
    nodes:
      - id: HUMAN_REVIEW
        type: service-task
        action: record-human-review-issues
        name: "Human Review"
      - id: RECORD_REFINEMENT_FEEDBACK
        type: service-task
        action: record-refinement-feedback
        name: "Feedback"
      - id: END
        type: end-event
        name: "End"
    sequence-flows:
      - {from: HUMAN_REVIEW, to: RECORD_REFINEMENT_FEEDBACK}
      - {from: RECORD_REFINEMENT_FEEDBACK, to: END}
`
	eng, err := statemachine.LoadBytes([]byte(src))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	reg := actions.New()
	actions.RegisterAll(reg, actions.Deps{Prompter: headlessPrompter{}})
	eng.ActionFn = reg.Lookup
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	wrapHeadlessGateNames(eng)

	for _, id := range []string{"HUMAN_REVIEW", "RECORD_REFINEMENT_FEEDBACK"} {
		ctx := statemachine.NewContext()
		// The feedback is only asked for after a round that prepared.
		ctx.Set(actions.CtxKeyRefinementPrepared, true)
		out := eng.Processes["main"].Nodes[id].Fn(ctx)
		var pending *PendingHumanError
		if !errors.Is(out.Err, ErrPendingHuman) || !errors.As(out.Err, &pending) || pending.Gate != id || pending.Question == "" {
			t.Errorf("%s: want PendingHumanError naming the node with its question, got %v", id, out.Err)
		}
	}
}

// runCheckpoint answers the approve gate headless from opts.Checkpoint; stdin
// must never be read.
func runCheckpoint(t *testing.T, a *CheckpointAnswer, askForChanges bool) (*statemachine.Context, statemachine.Outcome) {
	t.Helper()
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return false }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Headless = true
	opts.Checkpoint = a
	opts.Stdin = &failOnRead{t: t}
	opts.Stdout = &bytes.Buffer{}
	fn := buildEngineFromApprove(t, opts)
	ctx := statemachine.NewContext()
	if askForChanges {
		ctx.Params[paramAskForChanges] = "true"
	}
	return ctx, fn(ctx)
}

// --approve answers the waiting checkpoint once; the next one ends headless
// with needs-approval again.
func TestApproveDispatcher_CheckpointApprove(t *testing.T) {
	a := &CheckpointAnswer{Approve: true}
	ctx, out := runCheckpoint(t, a, true)
	if out.Err != nil || ctx.GetString("approval-outcome") != "approved" {
		t.Fatalf("want approved, got outcome %q err %v", ctx.GetString("approval-outcome"), out.Err)
	}
	if a.Approve {
		t.Error("the approve answer must be used once")
	}
	if _, out := runCheckpoint(t, a, true); !errors.Is(out.Err, ErrPendingHuman) {
		t.Errorf("a second checkpoint must end with needs-approval, got %v", out.Err)
	}
}

// --feedback rejects the waiting checkpoint with the feedback, so the step is
// redone with it; an --approve given with it answers the next checkpoint.
func TestApproveDispatcher_CheckpointFeedback(t *testing.T) {
	a := &CheckpointAnswer{Approve: true, Feedback: "name the actor Customer"}
	ctx, out := runCheckpoint(t, a, true)
	if out.Err != nil || ctx.GetString("approval-outcome") != "rejected" {
		t.Fatalf("want rejected, got outcome %q err %v", ctx.GetString("approval-outcome"), out.Err)
	}
	if got := ctx.GetString(stateFeedback); got != "name the actor Customer" {
		t.Errorf("feedback = %q", got)
	}
	ctx, out = runCheckpoint(t, a, true)
	if out.Err != nil || ctx.GetString("approval-outcome") != "approved" {
		t.Fatalf("the next checkpoint must take --approve, got outcome %q err %v", ctx.GetString("approval-outcome"), out.Err)
	}
}

// --feedback at a checkpoint that does not ask for changes fails the run
// naming the node, and never falls through to --approve: approving would drop
// the feedback and approve content the user wanted changed.
func TestApproveDispatcher_CheckpointFeedbackNeedsRedoGate(t *testing.T) {
	a := &CheckpointAnswer{Approve: true, Feedback: "x"}
	ctx, out := runCheckpoint(t, a, false)
	if out.Err == nil || errors.Is(out.Err, ErrPendingHuman) || !strings.Contains(out.Err.Error(), "--feedback can't be applied at ASK_HUMAN") {
		t.Fatalf("want a --feedback error naming the node, got %v", out.Err)
	}
	if got := ctx.GetString("approval-outcome"); got != "" {
		t.Errorf("approval-outcome must stay unset, got %q", got)
	}
	if !a.Approve {
		t.Error("--approve must not be consumed at a gate the feedback could not answer")
	}
}

// A run that finishes with --feedback unused fails instead of dropping it.
func TestUnusedFeedbackError(t *testing.T) {
	if err := unusedFeedbackError(nil); err != nil {
		t.Errorf("no answers: %v", err)
	}
	if err := unusedFeedbackError(&CheckpointAnswer{Approve: true}); err != nil {
		t.Errorf("an unused --approve is not an error: %v", err)
	}
	err := unusedFeedbackError(&CheckpointAnswer{Feedback: "x"})
	if err == nil || !strings.Contains(err.Error(), "--feedback was not used") {
		t.Errorf("unused feedback: got %v", err)
	}
}

package process_test

// Scripted walks of the characterize (legacy bulk baseline) flow, plan
// 20261110-1130 Step 4. The real process-flow is loaded and unrolled as the
// driver unrolls it (one channel, one external system); every gate is the real
// binding; actions and agents are scripted.
//
// Loop-hazard audit (feedback_statemachine_test_loop_hazard): the reachable
// loops are (one use case per call, optivem/gh-optivem#306, so no use case
// loop)
// the spec unit's dependency loop (WRITE_DEPENDENCY_SPEC ->
// NEXT_UNSPECCED_DEPENDENCY, ends once each scripted dependency has had its
// spec writer dispatch, exactly like the real action), and
// the verify fix loops (one retry on characterize, optivem/gh-optivem#289),
// whose scripted test outcomes converge to the expected result on the second
// run, or end at the hand-off to a person. Every validate passes and every command
// succeeds, so the execute-agent / execute-command FIX loops are never taken.
// As a last guard, the harness fails the walk after charMaxEvents events.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/gates"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

const charMaxEvents = 5000

// charUseCase is one use case's scripted behaviour.
type charUseCase struct {
	escc      bool // the criteria file declares ESCC (ticket-has-escc)
	ctDSLPort bool // the contract test writer changes DSL ports
	// The spec flags behaviour that looks wrong (file-suspicious-behaviour
	// files a `human` ticket).
	suspicious bool
	// The spec finds these dependencies with no spec yet (the spec unit
	// specs each one in the same call).
	dependsOn []string
}

// charScenario scripts one characterize walk.
type charScenario struct {
	// baselineCheck, when set, is check-baseline-tests (the real action with
	// fakes, optivem/gh-optivem#385); nil: a no-op (every old test green).
	baselineCheck statemachine.NodeFn

	order []string // pick-next-use-case's pick order (priority, dependencies first)
	// Use cases already covered (their tests merged): the pick skips them.
	covered map[string]bool
	// redo: the pick's redo suffix per use case (a use case whose merged
	// tests were reverted, optivem/gh-optivem#352).
	redo     map[string]string
	useCases map[string]*charUseCase
	realKind string // baked real-kind of the one external system "erp"
	// Queued outcomes per contract suite; an empty queue reads "pass".
	contractOutcomes map[string][]string
	// The fix loop makes no progress: every check-fix-progress after the
	// first one stamps false (optivem/gh-optivem#289).
	fixStalls bool
	// Nth (1-based) check-system-unchanged / check-no-assertion-removed
	// that reports a violation; 0 = never.
	systemChangedAt    int
	assertionRemovedAt int
	// The diagram's review PR is open: open-review-pr ends the call
	// (waiting for review). False: the PR step goes on (its PR merged).
	diagramPROpen bool
	// The review PR with this title is open: open-review-pr ends the call
	// there; every other PR step goes on (its PR merged).
	openPR string
	// The characterization fixer edits a stand-in.
	fixerTouchesStandIns bool
	// External systems an earlier use case already stubbed
	// (resolve-external-system reuses them, optivem/gh-optivem#308).
	stubbed map[string]bool
	// check-tests-live finds this test still passing with its expected
	// value flipped (optivem/gh-optivem#310).
	notLiveTest string
	// check-weak-assertions finds this test weak, for the first weakChecks
	// runs (optivem/gh-optivem#358); 0 with weakTest set: every run.
	weakTest   string
	weakChecks int
	// check-tests-live finds notLiveTest for the first liveChecks runs; 0
	// with notLiveTest set: every run.
	liveChecks int
	// Use cases already specced before the call (an earlier spec PR specced
	// them as a dependency, optivem/gh-optivem#340).
	specced map[string]bool
	// Use cases whose acceptance criteria are in their files at the start
	// of the call although their tests PR deleted them: the revert of the
	// merged tests PR restored them (optivem/gh-optivem#357).
	// delete-use-case-criteria deletes them ("criteria-deleted:<id>").
	restoredCriteria map[string]bool
}

// charRun is the observable trail of one walk.
type charRun struct {
	messages []string // rendered commit messages, in order
	events   []string // "action:<n>", "agent:<n>", "cmd:<task-name>", "commit:<layer>", "approve:<question>", "pr:<title>", "ticket:human:<use case>"
	// commands is every run-command line, in order.
	commands []string
	// agentParams is the ctx.Params each agent dispatch saw, in dispatch order.
	agentParams []agentDispatch
	// testRuns is every `system-test run`: suite and test-names.
	testRuns []testRun
	// prParams is the ctx.Params each open-review-pr saw.
	prParams []map[string]string
	err      error
}

type agentDispatch struct {
	name     string
	params   map[string]string
	feedback string // State "feedback" at dispatch (the operator's redo feedback)
	useCase  string // State use-case-id at dispatch
}

type testRun struct{ suite, names string }

func (r *charRun) count(event string) int {
	n := 0
	for _, e := range r.events {
		if e == event {
			n++
		}
	}
	return n
}

func (r *charRun) countPrefix(prefix string) int {
	n := 0
	for _, e := range r.events {
		if strings.HasPrefix(e, prefix) {
			n++
		}
	}
	return n
}

func (r *charRun) index(event string) int { return slices.Index(r.events, event) }

func (r *charRun) commits() []string {
	var out []string
	for _, e := range r.events {
		if l, ok := strings.CutPrefix(e, "commit:"); ok {
			out = append(out, l)
		}
	}
	return out
}

// wantInOrder asserts that want is a subsequence of the trail.
func (r *charRun) wantInOrder(t *testing.T, want ...string) {
	t.Helper()
	i := 0
	for _, e := range r.events {
		if i < len(want) && e == want[i] {
			i++
		}
	}
	if i < len(want) {
		t.Errorf("event %q (step %d of %v) not found in order; trail:\n  %s", want[i], i+1, want, strings.Join(r.events, "\n  "))
	}
}

func newCharEngine(t *testing.T, realKind string) *statemachine.Engine {
	t.Helper()
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// As driver.unrollProjectTopology does for a one-channel project with one
	// external system.
	if err := eng.UnrollSystemChannels([]string{"api"}); err != nil {
		t.Fatalf("UnrollSystemChannels: %v", err)
	}
	if err := eng.UnrollSystemDriverAdapterChannels([]string{"api"}); err != nil {
		t.Fatalf("UnrollSystemDriverAdapterChannels: %v", err)
	}
	if err := eng.UnrollExternalSystems([]string{"erp"}, map[string]string{"erp": realKind}); err != nil {
		t.Fatalf("UnrollExternalSystems: %v", err)
	}
	return eng
}

// charBinder holds the scripted state shared by the actions, agents and gates
// bindChar wires onto an engine.
type charBinder struct {
	sc  *charScenario
	run *charRun
	// Use cases the spec writer was dispatched for (params use-case-id).
	specced map[string]bool

	systemChecks    int
	assertionChecks int
	progressChecks  int
	weakRuns        int
	liveRuns        int
	// The verify expectation of the last at-verify-expectation gate, consumed
	// by the next acceptance run (verify-tests-fail expects red).
	lastExpectation string
}

// charUnrecordedActions are the actions bindChar does not record as events
// (recorded elsewhere, or plumbing).
var charUnrecordedActions = map[string]bool{
	"snapshot-working-tree": true, "validate-outputs-and-scopes": true, "summarize-review": true, "run-command": true,
	"check-story-criteria-not-passing": true, "check-story-criteria-verified": true, "check-story-criteria-verified-all": true,
}

func (b *charBinder) record(e string) error {
	b.run.events = append(b.run.events, e)
	if len(b.run.events) > charMaxEvents {
		return fmt.Errorf("walk exceeded %d events (loop hazard); last %q", charMaxEvents, e)
	}
	return nil
}

func (b *charBinder) uc(id string) *charUseCase {
	u, ok := b.sc.useCases[id]
	if !ok {
		u = &charUseCase{}
		b.sc.useCases[id] = u
	}
	return u
}

// stamp mimics pick-next-use-case's per-use-case State re-derivation.
func (b *charBinder) stamp(ctx *statemachine.Context, id string) {
	u := b.uc(id)
	ctx.Set("use-case-id", id)
	ctx.Set("ticket-has-escc", u.escc)
	if u.escc {
		ctx.Set("escc-systems", []string{"erp"})
		ctx.Set("external-system-contract-criteria", "External System: erp ("+id+")")
	} else {
		ctx.Unset("external-system-contract-criteria")
	}
	ctx.Set("acceptance-criteria", "Scenario: "+id)
	ctx.Set("test-names", []string{"at_" + id})
}

// bindChar wires the scripted actions and agents and the real gates onto eng.
func bindChar(t *testing.T, eng *statemachine.Engine, sc *charScenario, run *charRun) {
	t.Helper()
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})

	b := &charBinder{sc: sc, run: run, specced: map[string]bool{}}
	for id, ok := range sc.specced {
		b.specced[id] = ok
	}
	eng.ActionFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome { return b.runAction(ctx, name) }
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome { return b.runAgent(ctx, name) }
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		fn := realGates.Lookup(name)
		if fn == nil {
			return nil
		}
		if name != "at-verify-expectation" {
			return fn
		}
		return func(ctx *statemachine.Context) statemachine.Outcome {
			out := fn(ctx)
			b.lastExpectation = out.Value
			return out
		}
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
}

func (b *charBinder) runAction(ctx *statemachine.Context, n string) statemachine.Outcome {
	if !charUnrecordedActions[n] {
		if err := b.record("action:" + n); err != nil {
			return statemachine.Outcome{Err: err}
		}
	}
	switch n {
	case "check-baseline-tests":
		if b.sc.baselineCheck != nil {
			return b.sc.baselineCheck(ctx)
		}
	case "delete-use-case-criteria":
		if id := ctx.GetString("use-case-id"); b.sc.restoredCriteria[id] {
			delete(b.sc.restoredCriteria, id)
			if err := b.record("criteria-deleted:" + id); err != nil {
				return statemachine.Outcome{Err: err}
			}
		}
	case "resolve-fix-system-start":
		// The characterization fixer fixes the test side, never the system.
		ctx.Set("fix-system-start", "none")
	case "record-start-commits",
		"validate-channels-registered", "validate-external-systems-registered",
		"snapshot-working-tree", "snapshot-stand-ins", "read-coverage-baseline",
		"check-existing-coverage-unchanged":
	case "find-coverage-gap":
		// A first run: the whole system is scanned (cover_legacy_gap_test.go
		// covers the real scan).
		if _, ok := ctx.State["coverage-gap-left"]; !ok {
			ctx.Set("coverage-gap-left", true)
		}
	case "check-weak-assertions":
		// As gateTestCheck on characterize: a finding stamps the gate false
		// and becomes the failure output, it does not fail the step.
		b.weakRuns++
		weak := b.sc.weakTest != "" && (b.sc.weakChecks == 0 || b.weakRuns <= b.sc.weakChecks)
		ctx.Set("weak-assertions-ok", !weak)
		if weak {
			ctx.Set("weak-assertion-tests", b.sc.weakTest)
			ctx.Set("verify_failure_output", "check-weak-assertions: 1 new acceptance test(s) pass for any behaviour: "+b.sc.weakTest)
		}
	case "pick-next-use-case":
		b.pickNextUseCase(ctx)
	case "open-review-pr":
		b.run.prParams = append(b.run.prParams, cloneParams(ctx.Params))
		title := ctx.Params["pr-title"]
		if err := b.record("pr:" + title); err != nil {
			return statemachine.Outcome{Err: err}
		}
		if (b.sc.diagramPROpen && strings.Contains(title, "use case diagram")) || (b.sc.openPR != "" && title == b.sc.openPR) {
			return statemachine.Outcome{Err: &statemachine.WaitingForReviewError{Unit: ctx.Unit, PR: "https://github.com/o/r/pull/7"}}
		}
	case "start-review-branch":
		ctx.Set("review-base", "main")
	case "check-tests-live":
		b.liveRuns++
		dead := b.sc.notLiveTest != "" && (b.sc.liveChecks == 0 || b.liveRuns <= b.sc.liveChecks)
		ctx.Set("tests-live", !dead)
		if dead {
			ctx.Set("not-live-tests", b.sc.notLiveTest)
			ctx.Set("verify_failure_output", "check-tests-live: 1 new test(s) pass whatever they expect: "+b.sc.notLiveTest)
		}
	case "open-use-case-ticket":
		id := ctx.GetString("use-case-id")
		ctx.Set("use-case-issue", "5")
		ctx.Set("use-case-issue-url", "https://github.com/o/r/issues/5-"+id)
		ctx.Set("use-case-issue-handle", "o/r#5")
		ctx.Set("human-ticket", "https://github.com/o/r/issues/5-"+id)
	case "file-suspicious-behaviour":
		id := ctx.GetString("use-case-id")
		ctx.Set("suspicious-behaviour-links", "None.")
		if b.uc(id).suspicious {
			if err := b.record("ticket:human:" + id); err != nil {
				return statemachine.Outcome{Err: err}
			}
			ctx.Set("suspicious-behaviour-links", "- https://github.com/o/r/issues/9: "+id+" looks wrong (keep it, or file a Bug?)")
		}
	case "next-unspecced-dependency":
		b.nextUnspeccedDependency(ctx)
	case "check-use-case-specced":
		ctx.Set("use-case-specced", b.specced[ctx.GetString("use-case-id")])
	case "restamp-current-use-case":
		b.stamp(ctx, ctx.GetString("use-case-id"))
		ctx.Set("use-case-left", true)
	case "check-system-unchanged":
		b.systemChecks++
		ctx.Set("system-unchanged", b.systemChecks != b.sc.systemChangedAt)
	case "check-no-assertion-removed":
		b.assertionChecks++
		ctx.Set("no-assertion-removed", b.assertionChecks != b.sc.assertionRemovedAt)
	case "resolve-external-system":
		ctx.Set("external-system-touched", !b.sc.stubbed[ctx.Params["external-system-name"]])
		ctx.Set("real-kind", ctx.Params["real-kind"])
	case "resolve-channel":
		ctx.Set("channel-touched", true)
	case "validate-outputs-and-scopes":
		ctx.Set("outputs-and-scopes-valid", true)
	case "check-story-criteria-not-passing", "check-story-criteria-verified", "check-story-criteria-verified-all":
		// spec gate (#176): a no-op here, the fixture has no spec report
	case "check-fix-progress":
		b.progressChecks++
		ctx.Set("fix-loop-progressing", !b.sc.fixStalls || b.progressChecks == 1)
	case "hand-to-human":
		if err := b.record("human:" + ctx.Params["gate"]); err != nil {
			return statemachine.Outcome{Err: err}
		}
		if t := ctx.GetString("human-ticket"); t != "" {
			return statemachine.Outcome{Err: &statemachine.HandedToHumanError{Ticket: t, Gate: ctx.Params["gate"]}}
		}
	case "check-stand-ins-changed":
		ctx.Set("stand-ins-changed", b.sc.fixerTouchesStandIns)
	case "summarize-review":
		ctx.Set("review-summary", "")
	case "run-command":
		return b.runCommand(ctx)
	default:
		return statemachine.Outcome{Err: fmt.Errorf("unscripted action %q", n)}
	}
	return statemachine.Outcome{}
}

// nextUnspeccedDependency is the real action's effect: the first dependency
// of the use case the spec writer has not been dispatched for yet.
func (b *charBinder) nextUnspeccedDependency(ctx *statemachine.Context) {
	for _, d := range b.uc(ctx.GetString("use-case-id")).dependsOn {
		if !b.specced[d] {
			ctx.Set("dependency-to-spec", d)
			ctx.Set("dependency-to-spec-left", true)
			return
		}
	}
	ctx.Set("dependency-to-spec-left", false)
}

// pickNextUseCase is the real action's effect: the first use case of the
// scripted order not covered yet, or none left.
func (b *charBinder) pickNextUseCase(ctx *statemachine.Context) {
	for _, id := range b.sc.order {
		if !b.sc.covered[id] {
			b.stamp(ctx, id)
			ctx.Set("use-case-redo", b.sc.redo[id])
			ctx.Set("use-case-left", true)
			return
		}
	}
	ctx.Set("use-case-left", false)
}

func (b *charBinder) runCommand(ctx *statemachine.Context) statemachine.Outcome {
	cmd := ctx.Params["command"]
	b.run.commands = append(b.run.commands, cmd)
	ctx.Set("command-succeeded", true)
	event := "cmd:" + ctx.Params["task-name"]
	if strings.HasPrefix(cmd, "gh optivem commit") {
		b.run.messages = append(b.run.messages, ctx.Params["message"])
		event = "commit:" + ctx.Params["layer"]
	}
	if err := b.record(event); err != nil {
		return statemachine.Outcome{Err: err}
	}
	if strings.HasPrefix(cmd, "gh optivem system-test run") {
		b.recordTestRun(ctx)
	}
	return statemachine.Outcome{}
}

func (b *charBinder) recordTestRun(ctx *statemachine.Context) {
	suite := ctx.Params["suite"]
	b.run.testRuns = append(b.run.testRuns, testRun{suite: suite, names: ctx.Params["test-names"]})
	outcome := "pass"
	if q := b.sc.contractOutcomes[suite]; len(q) > 0 {
		outcome = q[0]
		b.sc.contractOutcomes[suite] = q[1:]
	} else if strings.HasPrefix(suite, "acceptance") && b.lastExpectation == "failure" {
		outcome = "fail"
	}
	b.lastExpectation = ""
	ctx.Set("test-outcome", outcome)
}

func (b *charBinder) runAgent(ctx *statemachine.Context, n string) statemachine.Outcome {
	if n == "human" {
		return b.answerHuman(ctx)
	}
	if err := b.record("agent:" + n); err != nil {
		return statemachine.Outcome{Err: err}
	}
	b.run.agentParams = append(b.run.agentParams, agentDispatch{name: n, params: cloneParams(ctx.Params), feedback: ctx.GetString("feedback"), useCase: ctx.GetString("use-case-id")})
	id := ctx.GetString("use-case-id")
	switch n {
	case "legacy-use-case-spec-writer":
		b.specced[ctx.Params["use-case-id"]] = true
	case "legacy-acceptance-test-writer":
		ctx.Set("test-names", []string{"at_" + id})
	case "dsl-implementer":
		// The contract path's DSL: no system or external driver port change.
		ctx.Set("system-driver-port-changed", false)
		ctx.Set("external-driver-port-changed", false)
	case "contract-test-writer":
		ctx.Set("dsl-port-changed", b.uc(id).ctDSLPort)
		ctx.Set("test-names", []string{"ct_" + id})
	case "stub-fidelity-test-writer":
		ctx.Set("isolated-test-names", []string{})
	}
	return statemachine.Outcome{}
}

// answerHuman scripts the human approval gates, recording each ask.
func (b *charBinder) answerHuman(ctx *statemachine.Context) statemachine.Outcome {
	q := ctx.Params["question"]
	rejected, err := b.approvalDecision(ctx, q)
	if err != nil {
		return statemachine.Outcome{Err: err}
	}
	outcome := "approved"
	if rejected {
		outcome = "rejected"
	}
	// As the driver: a redo gate's "no" stores the feedback, its
	// "yes" clears it.
	if ctx.Params["ask-for-changes"] == "true" {
		if rejected {
			ctx.Set("feedback", "redo "+q)
		} else {
			ctx.Unset("feedback")
		}
	}
	ctx.Set("approval-outcome", outcome)
	return statemachine.Outcome{}
}

// approvalDecision records the approval ask for question q and reports whether
// the scenario rejects it (consuming one scripted rejection).
// Only a use case approval is recorded (characterize has none since
// optivem/gh-optivem#296; the per-agent and per-command asks of the shared
// sub-flows are not use case approvals); every ask is approved.
func (b *charBinder) approvalDecision(ctx *statemachine.Context, q string) (bool, error) {
	if !strings.HasPrefix(q, "Approve the acceptance tests of use case ") && !strings.HasPrefix(q, "Approve the spec of use case ") {
		return false, nil
	}
	return false, b.record("approve:" + q + ":" + ctx.GetString("use-case-id"))
}

func cloneParams(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// runChar runs process name on a fresh, unrolled engine.
func runChar(t *testing.T, name string, sc *charScenario, setup func(ctx *statemachine.Context)) *charRun {
	t.Helper()
	if sc.useCases == nil {
		sc.useCases = map[string]*charUseCase{}
	}
	if sc.contractOutcomes == nil {
		sc.contractOutcomes = map[string][]string{}
	}
	if sc.realKind == "" {
		sc.realKind = "simulator"
	}
	eng := newCharEngine(t, sc.realKind)
	run := &charRun{}
	bindChar(t, eng, sc, run)
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "1")
	ctx.Set("issue-title", "Characterize")
	if setup != nil {
		setup(ctx)
	}
	run.err = eng.RunProcess(name, ctx)
	return run
}

// happyScenario: the first use case by priority calls the external system;
// the second calls none.
func happyScenario() *charScenario {
	return &charScenario{
		order: []string{"UC-001", "UC-002"},
		useCases: map[string]*charUseCase{
			"UC-001": {escc: true, ctDSLPort: true},
			"UC-002": {},
		},
	}
}

// 1. The characterize happy path, end to end, as if every review PR were
// merged: the diagram confirmed in its PR, the use cases by priority, each
// one's spec in its spec PR, then its tests and criteria
// deletion committed on its review branch and offered in its tests PR, then
// the final safety gate and the system stop.
func TestCharacterize_HappyPath(t *testing.T) {
	run := runChar(t, "characterize", happyScenario(), nil)
	if run.err != nil {
		t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}

	run.wantInOrder(t,
		"action:record-start-commits",
		"cmd:start-system",
		"agent:legacy-use-case-diagram-writer",
		"action:check-system-unchanged",
		"action:open-review-pr",
		"action:pick-next-use-case",
		// First use case: one spec agent, its spec PR, no terminal approval.
		"agent:legacy-use-case-spec-writer",
		"action:next-unspecced-dependency",
		"action:check-system-unchanged",
		"pr:Characterize UC-001: spec",
		// Its tests, on their review branch, then the tests PR.
		"action:start-review-branch",
		"agent:contract-test-writer",
		// One acceptance test agent: tests, DSL and drivers, one commit.
		"agent:legacy-acceptance-test-writer", "cmd:run-tests", "action:check-weak-assertions", "commit:ACCEPTANCE TESTS (UC-001)",
		"action:validate-channels-registered",
		"action:file-suspicious-behaviour",
		"action:delete-use-case-criteria", "commit:CRITERIA DELETION (UC-001)",
		"pr:Characterize UC-001: tests",
		// Tail.
		"action:check-system-unchanged",
		"action:check-no-assertion-removed",
		"cmd:stop-system",
	)
	if last := run.events[len(run.events)-1]; last != "cmd:stop-system" {
		t.Errorf("the run must end with the system stop; trail ends %q", last)
	}

	// The spec is committed by the PR step on its review branch.
	wantCommits := []string{
		"DSL (external: erp)",
		"EXTERNAL SYSTEMS (UC-001)",
		"ACCEPTANCE TESTS (UC-001)",
		"CRITERIA DELETION (UC-001)",
	}
	if got := run.commits(); !slices.Equal(got, wantCommits) {
		t.Errorf("commits = %q, want %q", got, wantCommits)
	}

	// No terminal approval at all: the diagram, each spec and each use
	// case's tests go to PRs (optivem/gh-optivem#305, #296).
	if approvals := eventsWithPrefix(run.events, "approve:"); len(approvals) != 0 {
		t.Errorf("approvals = %q, want none", approvals)
	}
	wantPRs := []string{"pr:Characterize: use case diagram and priorities",
		"pr:Characterize UC-001: spec", "pr:Characterize UC-001: tests"}
	if prs := eventsWithPrefix(run.events, "pr:"); !slices.Equal(prs, wantPRs) {
		t.Errorf("review PRs = %q, want %q", prs, wantPRs)
	}
	// One use case per call (optivem/gh-optivem#306): one spec dispatch, and
	// no separate narrative or criteria writer.
	if got := run.count("agent:legacy-use-case-spec-writer"); got != 1 {
		t.Errorf("legacy-use-case-spec-writer dispatched %d times, want 1 (one use case per call)", got)
	}
	for _, d := range run.agentParams {
		if d.useCase == "UC-002" {
			t.Errorf("%s ran for UC-002; a call works on one use case", d.name)
		}
	}
	// One acceptance test agent per use case (optivem/gh-optivem#309): no
	// separate test, DSL or system driver adapter dispatch.
	if got := run.count("agent:legacy-acceptance-test-writer"); got != 1 {
		t.Errorf("legacy-acceptance-test-writer dispatched %d times, want 1", got)
	}
	for _, a := range []string{"agent:acceptance-test-writer", "agent:system-driver-adapter-implementer"} {
		if got := run.count(a); got != 0 {
			t.Errorf("%s dispatched %d times on characterize, want 0 (one acceptance test agent)", a, got)
		}
	}
	for _, d := range run.agentParams {
		if d.name == "dsl-implementer" && d.params["suite"] == "acceptance" {
			t.Errorf("an acceptance-side dsl-implementer ran on characterize; the acceptance test agent writes the DSL")
		}
	}
	// No AI reviewer on characterize (optivem/gh-optivem#311).
	for _, a := range []string{"agent:acceptance-test-reviewer", "agent:dsl-reviewer", "agent:system-driver-adapter-reviewer"} {
		if got := run.count(a); got != 0 {
			t.Errorf("%s dispatched %d times on characterize, want 0", a, got)
		}
	}
	// Safety gate after the diagram, after the use case's spec and its 2 test
	// layers, and the final one.
	if got := run.count("action:check-system-unchanged"); got != 5 {
		t.Errorf("check-system-unchanged ran %d times, want 5", got)
	}
	// Characterization tests pass against the unchanged system: nothing is
	// listed as expected to fail, so nothing is removed (optivem/gh-optivem#288).
	for _, a := range []string{"action:list-pending-tests", "action:remove-pending-tests"} {
		if got := run.count(a); got != 0 {
			t.Errorf("%s ran %d times on characterize, want 0", a, got)
		}
	}
	if got := run.count("agent:contract-test-writer"); got != 1 {
		t.Errorf("contract-test-writer dispatched %d times, want 1", got)
	}
	assertNoFeedbackNoPerTicketFixer(t, run)
}

// optivem/gh-optivem#306: the next call, with UC-001 covered, picks UC-002 and
// works on it alone; it has no ESCC (no contract cycle).
func TestCharacterize_NextCallPicksNextUseCase(t *testing.T) {
	sc := happyScenario()
	sc.covered = map[string]bool{"UC-001": true}
	run := runChar(t, "characterize", sc, nil)
	if run.err != nil {
		t.Fatalf("characterize: %v", run.err)
	}
	wantPRs := []string{"pr:Characterize: use case diagram and priorities", "pr:Characterize UC-002: spec", "pr:Characterize UC-002: tests"}
	if prs := eventsWithPrefix(run.events, "pr:"); !slices.Equal(prs, wantPRs) {
		t.Errorf("review PRs = %q, want %q", prs, wantPRs)
	}
	for _, d := range run.agentParams {
		if d.useCase == "UC-001" {
			t.Errorf("%s ran for the covered UC-001", d.name)
		}
	}
	for _, a := range []string{"agent:system-driver-adapter-implementer", "agent:contract-test-writer"} {
		if got := run.count(a); got != 0 {
			t.Errorf("%s dispatched %d times for UC-002, want 0", a, got)
		}
	}
}

// eventsWithPrefix returns the events that start with prefix, in order.
func eventsWithPrefix(events []string, prefix string) []string {
	var out []string
	for _, e := range events {
		if strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return out
}

// assertNoFeedbackNoPerTicketFixer checks that nothing was rejected (no agent
// saw feedback) and no per-ticket fixer was dispatched.
func assertNoFeedbackNoPerTicketFixer(t *testing.T, run *charRun) {
	t.Helper()
	for _, d := range run.agentParams {
		if d.feedback != "" {
			t.Errorf("%s saw feedback %q on an all-approved run", d.name, d.feedback)
		}
	}
	for _, a := range []string{"agent:unexpected-failing-tests-fixer", "agent:unexpected-passing-tests-fixer"} {
		if run.count(a) != 0 {
			t.Errorf("%s dispatched during characterize", a)
		}
	}
}

// 2. "System started once": one cold start before any agent, no rebuild, no
// full restart; stand-ins are recreated only by the external-only restart.
//
// The harness cannot tell the cold start from the inner start-system probes
// (characterize-acceptance-tests, START_SYSTEM_BEFORE_STUB_PROBE): all dispatch the same idempotent
// `gh optivem system start`. So it asserts: exactly one start-system before
// the first agent, every start-system is that exact command (no --restart),
// and no build-system / start-system-restart at all.
func TestCharacterize_SystemStartedOnce(t *testing.T) {
	scenarios := map[string]*charScenario{
		"happy path": happyScenario(),
		// Reds that drive every reconcile refresh site and the fixer's
		// stand-in restart.
		"simulator and stub reds, fixer touches stand-ins": func() *charScenario {
			sc := happyScenario()
			sc.contractOutcomes = map[string][]string{
				"contract-real": {"fail", "fail"}, // probe red, then a verify red for the fixer
				"contract-stub": {"fail"},
			}
			sc.fixerTouchesStandIns = true
			return sc
		}(),
		"test-instance red": func() *charScenario {
			sc := happyScenario()
			sc.realKind = "test-instance"
			sc.contractOutcomes = map[string][]string{"contract-real": {"fail", "fail"}}
			sc.fixerTouchesStandIns = true
			return sc
		}(),
	}
	for name, sc := range scenarios {
		t.Run(name, func(t *testing.T) {
			run := runChar(t, "characterize", sc, nil)
			if run.err != nil {
				t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
			}
			assertSystemStartedOnce(t, run)
		})
	}
}

// assertSystemStartedOnce checks a characterize run started the system once,
// never rebuilt or fully restarted it, refreshed the stand-ins and stopped once.
func assertSystemStartedOnce(t *testing.T, run *charRun) {
	t.Helper()
	assertStartedOnceBeforeFirstAgent(t, run)
	for _, e := range []string{"cmd:build-system", "cmd:start-system-restart"} {
		if c := run.count(e); c != 0 {
			t.Errorf("%s dispatched %d time(s) during characterize, want 0", e, c)
		}
	}
	for _, c := range run.commands {
		assertStartCommandAllowed(t, c)
	}
	if run.count("cmd:restart-external-systems") == 0 {
		t.Error("restart-external-systems never dispatched; the external layer should refresh the stand-ins")
	}
	if run.count("cmd:stop-system") != 1 {
		t.Errorf("stop-system dispatched %d times, want 1", run.count("cmd:stop-system"))
	}
}

func assertStartedOnceBeforeFirstAgent(t *testing.T, run *charRun) {
	t.Helper()
	firstAgent := slices.IndexFunc(run.events, func(e string) bool { return strings.HasPrefix(e, "agent:") })
	if run.count("cmd:start-system") == 0 || run.index("cmd:start-system") > firstAgent {
		t.Fatalf("no start-system before the first agent; trail:\n  %s", strings.Join(run.events, "\n  "))
	}
	if slices.Contains(run.events[run.index("cmd:start-system")+1:firstAgent], "cmd:start-system") {
		t.Error("more than one start-system before the first agent")
	}
}

func assertStartCommandAllowed(t *testing.T, c string) {
	t.Helper()
	if strings.Contains(c, "--restart") && c != "gh optivem system start --restart --external-only" {
		t.Errorf("command %q restarts more than the stand-ins", c)
	}
	if strings.HasPrefix(c, "gh optivem system start") && c != "gh optivem system start" && c != "gh optivem system start --restart --external-only" {
		t.Errorf("unexpected system start variant %q", c)
	}
	if strings.HasPrefix(c, "gh optivem system build") {
		t.Errorf("system build %q dispatched during characterize", c)
	}
}

// The stand-in restart counts: one per reconcile refresh site reached, plus one
// per characterization-fixer pass that touched a stand-in.
func TestCharacterize_StandInRestartPerRefreshSite(t *testing.T) {
	sc := happyScenario()
	sc.contractOutcomes = map[string][]string{
		"contract-real": {"fail", "fail"}, // probe red (simulator), verify red once (fixer)
		"contract-stub": {"fail"},         // probe red → stubs
	}
	sc.fixerTouchesStandIns = true
	run := runChar(t, "characterize", sc, nil)
	if run.err != nil {
		t.Fatalf("characterize: %v", run.err)
	}
	// Refresh sites: after driver, after simulator, after stubs = 3; plus the
	// fixer pass in the contract-real verify = 1.
	if got := run.count("cmd:restart-external-systems"); got != 4 {
		t.Errorf("restart-external-systems = %d, want 4 (3 refresh sites + 1 fixer pass)\ntrail:\n  %s", got, strings.Join(run.events, "\n  "))
	}
	if got := run.count("agent:characterization-test-fixer"); got != 1 {
		t.Errorf("characterization-test-fixer = %d, want 1", got)
	}
}

// 3. Both refresh-external-producer branches.
func TestRefreshExternalProducer_Branches(t *testing.T) {
	cases := []struct {
		characterize *bool
		want         []string
	}{
		{characterize: ptr(true), want: []string{"cmd:restart-external-systems"}},
		{characterize: ptr(false), want: []string{"cmd:build-system", "cmd:start-system-restart"}},
		// Entry points with no preset (refine-ticket, refactor, a --target
		// slice) read unset as false: the per-ticket behaviour.
		{characterize: nil, want: []string{"cmd:build-system", "cmd:start-system-restart"}},
	}
	for _, c := range cases {
		name := "unset"
		if c.characterize != nil {
			name = fmt.Sprint(*c.characterize)
		}
		t.Run("characterize="+name, func(t *testing.T) {
			run := runChar(t, "refresh-external-producer", &charScenario{}, func(ctx *statemachine.Context) {
				if c.characterize != nil {
					ctx.Set("characterize", *c.characterize)
				}
			})
			if run.err != nil {
				t.Fatalf("refresh-external-producer: %v", run.err)
			}
			if !slices.Equal(run.events, c.want) {
				t.Errorf("trail = %q, want %q", run.events, c.want)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// 4. The characterize branch in both verify processes.
func TestVerifyTests_CharacterizeBranchPicksFixer(t *testing.T) {
	cases := []struct {
		proc         string
		firstOutcome string // routes into the fixer
		characterize bool
		wantAgent    string
		wantTask     string
	}{
		{"verify-tests-pass", "fail", true, "characterization-test-fixer", "fix-characterization-failing-tests"},
		{"verify-tests-pass", "fail", false, "unexpected-failing-tests-fixer", "fix-unexpected-failing-tests"},
		{"verify-tests-fail", "pass", true, "characterization-test-fixer", "fix-characterization-passing-tests"},
		{"verify-tests-fail", "pass", false, "unexpected-passing-tests-fixer", "fix-unexpected-passing-tests"},
	}
	for _, c := range cases {
		for _, standIns := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/characterize=%v/stand-ins-changed=%v", c.proc, c.characterize, standIns), func(t *testing.T) {
				checkVerifyBranch(t, c.proc, c.firstOutcome, c.characterize, c.wantAgent, c.wantTask, standIns)
			})
		}
	}
}

func checkVerifyBranch(t *testing.T, proc, firstOutcome string, characterize bool, wantAgent, wantTask string, standIns bool) {
	t.Helper()
	converged := "pass"
	if firstOutcome == "pass" {
		converged = "fail"
	}
	sc := &charScenario{
		contractOutcomes:     map[string][]string{"acceptance": {firstOutcome, converged}},
		fixerTouchesStandIns: standIns,
	}
	run := runChar(t, proc, sc, func(ctx *statemachine.Context) {
		ctx.Set("characterize", characterize)
		ctx.Params["suite"] = "acceptance"
		ctx.Params["test-names"] = "at_UC-001"
	})
	if run.err != nil {
		t.Fatalf("%s: %v\ntrail: %q", proc, run.err, run.events)
	}
	var agents []string
	for _, d := range run.agentParams {
		agents = append(agents, d.name)
	}
	if !slices.Equal(agents, []string{wantAgent}) {
		t.Fatalf("agents = %q, want [%s]", agents, wantAgent)
	}
	if got := run.agentParams[0].params["task-name"]; got != wantTask {
		t.Errorf("task-name = %q, want %q", got, wantTask)
	}
	if wantAgent == "characterization-test-fixer" {
		checkCharacterizationFixerRun(t, run, proc, standIns)
	} else if run.count("cmd:restart-external-systems") != 0 {
		t.Error("per-ticket fixer must not restart the stand-ins")
	}
	if got := run.count("cmd:run-tests"); got != 2 {
		t.Errorf("run-tests = %d, want 2 (red, fix, re-run)", got)
	}
}

func checkCharacterizationFixerRun(t *testing.T, run *charRun, proc string, standIns bool) {
	t.Helper()
	if proc == "verify-tests-fail" && run.agentParams[0].params["verify-failure-output"] == "" {
		t.Error("the passing-tests fixer gets no verify-failure-output (a passing run leaves none in State)")
	}
	wantRestart := 0
	if standIns {
		wantRestart = 1
	}
	if got := run.count("cmd:restart-external-systems"); got != wantRestart {
		t.Errorf("restart-external-systems = %d, want %d", got, wantRestart)
	}
	run.wantInOrder(t, "action:snapshot-stand-ins", "agent:characterization-test-fixer", "action:check-stand-ins-changed")
}

// 5. GATE_CONTRACT_REAL_RED_KIND's test-instance edge.
func TestReconcile_TestInstanceRedRoutesOnCharacterize(t *testing.T) {
	for _, characterize := range []bool{true, false} {
		t.Run(fmt.Sprintf("characterize=%v", characterize), func(t *testing.T) {
			sc := &charScenario{
				realKind: "test-instance",
				// Probe red; while characterizing, the verify is red once more
				// (the fixer runs) and then green.
				contractOutcomes: map[string][]string{"contract-real": {"fail", "fail"}},
			}
			run := runChar(t, "reconcile-external-contract-producer", sc, func(ctx *statemachine.Context) {
				ctx.Set("characterize", characterize)
				ctx.Set("real-kind", "test-instance")
				ctx.Set("test-names", []string{"ct_UC-001"})
			})
			if !characterize {
				checkUpstreamGapHalt(t, run)
				return
			}
			checkTestInstanceFixerRoute(t, run)
		})
	}
	eng := loadSnapshot(t)
	rec := eng.Processes["reconcile-external-contract-producer"]
	wantEdge(t, rec, "GATE_CONTRACT_REAL_RED_KIND", "GATE_CHARACTERIZE", "real-kind == test-instance")
	wantEdge(t, rec, "GATE_CHARACTERIZE", "CONTRACT_REAL_UPSTREAM_GAP_HALT", "characterize == false")
	wantEdge(t, rec, "GATE_CHARACTERIZE", "VERIFY_TESTS_PASS_CONTRACT_REAL_TEST_INSTANCE", "characterize == true")
	if p := rec.Nodes["VERIFY_TESTS_PASS_CONTRACT_REAL_TEST_INSTANCE"].Raw.Params["suite"]; p != "contract-real" {
		t.Errorf("test-instance verify suite = %q, want contract-real", p)
	}
}

func checkUpstreamGapHalt(t *testing.T, run *charRun) {
	t.Helper()
	if run.err == nil || !strings.Contains(run.err.Error(), "CONTRACT_REAL_UPSTREAM_GAP_HALT") {
		t.Fatalf("err = %v, want CONTRACT_REAL_UPSTREAM_GAP_HALT", run.err)
	}
	if n := len(run.agentParams); n != 0 {
		t.Errorf("%d agent(s) dispatched before the upstream-gap halt, want 0", n)
	}
}

func checkTestInstanceFixerRoute(t *testing.T, run *charRun) {
	t.Helper()
	if run.err != nil {
		t.Fatalf("reconcile: %v\ntrail: %q", run.err, run.events)
	}
	var realRuns int
	for _, r := range run.testRuns {
		if r.suite == "contract-real" {
			realRuns++
		}
	}
	// probe + verify red + verify green
	if realRuns != 3 {
		t.Errorf("contract-real runs = %d, want 3 (probe, red verify, green verify)", realRuns)
	}
	if run.count("agent:characterization-test-fixer") != 1 {
		t.Errorf("characterization-test-fixer = %d, want 1", run.count("agent:characterization-test-fixer"))
	}
	if run.count("agent:external-system-real-simulator-implementer") != 0 {
		t.Error("a test instance is not ours: no simulator implementer")
	}
}

// 6. The acceptance test layer (optivem/gh-optivem#309): one dispatch writes
// the use case's tests, DSL and system driver adapters; its scope reads the
// criteria and the test layers, never the system implementation; the old
// separate test, DSL and driver adapter layers are gone.
func TestCharacterizeAcceptanceTests_OneAgent(t *testing.T) {
	eng := loadSnapshot(t)
	at := eng.Processes["characterize-acceptance-tests"]
	wantEdge(t, at, "WRITE_LEGACY_ACCEPTANCE_TESTS", "COMPILE_TESTS", "")
	wantEdge(t, at, "COMPILE_TESTS", "START_SYSTEM", "")
	wantEdge(t, at, "START_SYSTEM", "VERIFY_TESTS_PASS_ACCEPTANCE", "")
	wantEdge(t, at, "VERIFY_TESTS_PASS_ACCEPTANCE", "CHECK_WEAK_ASSERTIONS", "")
	wantEdge(t, at, "CHECK_WEAK_ASSERTIONS", "GATE_WEAK_ASSERTIONS_OK", "")
	wantEdge(t, at, "GATE_WEAK_ASSERTIONS_OK", "CHECK_TESTS_LIVE", "weak-assertions-ok == true")
	wantEdge(t, at, "GATE_WEAK_ASSERTIONS_OK", "FIX_WEAK_ASSERTIONS", "weak-assertions-ok == false")
	wantEdge(t, at, "FIX_WEAK_ASSERTIONS", "VERIFY_TESTS_PASS_ACCEPTANCE", "")
	wantEdge(t, at, "CHECK_TESTS_LIVE", "GATE_TESTS_LIVE", "")
	wantEdge(t, at, "GATE_TESTS_LIVE", "COMMIT_ACCEPTANCE_TESTS", "tests-live == true")
	wantEdge(t, at, "GATE_TESTS_LIVE", "FIX_TESTS_NOT_LIVE", "tests-live == false")
	wantEdge(t, at, "FIX_TESTS_NOT_LIVE", "VERIFY_TESTS_PASS_ACCEPTANCE", "")
	// One retry each, then a person (optivem/gh-optivem#358).
	for fix, hand := range map[string]string{"FIX_WEAK_ASSERTIONS": "HAND_WEAK_ASSERTIONS_TO_HUMAN", "FIX_TESTS_NOT_LIVE": "HAND_TESTS_NOT_LIVE_TO_HUMAN"} {
		raw := at.Nodes[fix].Raw
		if raw.MaxVisits != 1 || raw.OnMaxVisits != hand {
			t.Errorf("%s cap = (%d, %q), want (1, %s)", fix, raw.MaxVisits, raw.OnMaxVisits, hand)
		}
		if p := at.Nodes[hand].Raw.Process; p != "hand-to-human" {
			t.Errorf("%s calls %q, want hand-to-human", hand, p)
		}
	}
	for _, mid := range []string{"fix-weak-assertions", "fix-tests-not-live"} {
		_, w, _ := eng.Scope(mid)
		for _, k := range atdd.SystemImplementationPathKeys {
			if slices.Contains(w, k) {
				t.Errorf("%s may write %s; the fixer strengthens the assertion only, never the system code", mid, k)
			}
		}
	}
	wantEdge(t, at, "COMMIT_ACCEPTANCE_TESTS", "VALIDATE_CHANNELS_REGISTERED", "")
	if p := at.Nodes["WRITE_LEGACY_ACCEPTANCE_TESTS"].Raw.Process; p != "write-legacy-acceptance-tests" {
		t.Errorf("WRITE_LEGACY_ACCEPTANCE_TESTS calls %q", p)
	}
	layers := eng.Processes["characterize-test-layers"]
	wantEdge(t, layers, "RESTAMP_BEFORE_ACCEPTANCE_TESTS", "ACCEPTANCE_TEST_LAYER", "")
	wantEdge(t, layers, "ACCEPTANCE_TEST_LAYER", "SAFETY_GATE_ACCEPTANCE_TESTS", "")
	wantEdge(t, layers, "SAFETY_GATE_ACCEPTANCE_TESTS", "RESTAMP_AFTER_TEST_LAYERS", "")
	if p := layers.Nodes["ACCEPTANCE_TEST_LAYER"].Raw.Process; p != "characterize-acceptance-tests" {
		t.Errorf("ACCEPTANCE_TEST_LAYER calls %q", p)
	}
	for _, gone := range []string{"characterize-at-layer", "characterize-dsl-layer", "characterize-adapter-layer",
		"write-use-case-criteria", "write-legacy-use-case-narrative", "write-legacy-use-case-criteria"} {
		if _, ok := eng.Processes[gone]; ok {
			t.Errorf("process %s still exists; one acceptance test agent writes the tests, DSL and drivers", gone)
		}
	}
	for _, proc := range []string{"characterize-test-layers", "characterize-acceptance-tests"} {
		for id, n := range eng.Processes[proc].Nodes {
			switch n.Raw.Process {
			case "write-and-verify-acceptance-test-code", "implement-and-verify-dsl", "implement-and-verify-system-driver-adapters":
				t.Errorf("%s/%s still calls %s", proc, id, n.Raw.Process)
			}
		}
	}
	checkAcceptanceTestAgentScope(t, eng)
}

// checkAcceptanceTestAgentScope pins the agent's read: scope to the criteria
// and the test layers (no system implementation key: the path hook then lets
// it read only the system's outside surface), its write: scope to test code,
// and the characterization fixers' write: scope to test code too.
func checkAcceptanceTestAgentScope(t *testing.T, eng *statemachine.Engine) {
	t.Helper()
	read, write, ok := eng.Scope("write-legacy-acceptance-tests")
	if !ok {
		t.Fatal("write-legacy-acceptance-tests declares no scope")
	}
	for _, k := range []string{"use-cases-path", "at-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter"} {
		if !slices.Contains(read, k) {
			t.Errorf("read: %v lacks %s", read, k)
		}
	}
	for _, k := range []string{"at-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter"} {
		if !slices.Contains(write, k) {
			t.Errorf("write: %v lacks %s (one agent writes the tests, DSL and drivers)", write, k)
		}
	}
	for _, k := range atdd.SystemImplementationPathKeys {
		if slices.Contains(read, k) || slices.Contains(write, k) {
			t.Errorf("the acceptance test agent's scope names %s; it may read only the system's outside surface", k)
		}
	}
	for _, k := range []string{"use-cases-path", "external-system-driver-port", "external-system-driver-adapter", "external-system-stub", "external-system-simulator"} {
		if slices.Contains(write, k) {
			t.Errorf("write: %v has %s; the criteria and the external systems are inputs", write, k)
		}
	}
	for _, mid := range []string{"fix-characterization-failing-tests", "fix-characterization-passing-tests"} {
		_, w, _ := eng.Scope(mid)
		for _, k := range atdd.SystemImplementationPathKeys {
			if slices.Contains(w, k) {
				t.Errorf("%s may write %s; a failing characterization test changes only test code", mid, k)
			}
		}
	}
}

// optivem/gh-optivem#310: once a use case's tests pass, the liveness check
// runs before their commit. Without a ticket in State, a test that passes
// whatever it expects gets one fixer retry, then the loop's halt names the
// check (nothing is committed, optivem/gh-optivem#358).
func TestCharacterizeAcceptanceTests_LivenessCheck(t *testing.T) {
	setup := func(ctx *statemachine.Context) {
		ctx.Set("characterize", true)
		ctx.Set("use-case-id", "UC-001")
		ctx.Set("acceptance-criteria", "Scenario: UC-001")
		ctx.Params["task-name"] = "write-legacy-acceptance-tests"
	}
	run := runChar(t, "characterize-acceptance-tests", &charScenario{}, setup)
	if run.err != nil {
		t.Fatalf("characterize-acceptance-tests: %v", run.err)
	}
	run.wantInOrder(t, "cmd:run-tests", "action:check-tests-live", "commit:ACCEPTANCE TESTS (UC-001)")

	run = runChar(t, "characterize-acceptance-tests", &charScenario{notLiveTest: "at_UC-001"}, setup)
	if run.err == nil || !strings.Contains(run.err.Error(), "TESTS_NOT_LIVE_EXHAUSTED") {
		t.Fatalf("err = %v, want the TESTS_NOT_LIVE_EXHAUSTED halt", run.err)
	}
	if n := len(run.commits()); n != 0 {
		t.Errorf("commits = %q, want none after a test that is not live", run.commits())
	}
}

// optivem/gh-optivem#358: a weak-assertion or not-live finding dispatches the
// characterization test fixer once (with the finding as its failure output),
// then the verify and the checks re-run: a fixed test goes on to the commit;
// a second finding hands the use case ticket to a person (the call ends,
// nothing committed, no error halt).
func TestCharacterize_TestChecksRetryOnceThenHuman(t *testing.T) {
	for _, tc := range []struct {
		name, check, task, gate string
		sc                      func() *charScenario
	}{
		{"weak assertions", "action:check-weak-assertions", "fix-weak-assertions",
			"human:Check new tests assert an outcome (the fixer's retry)",
			func() *charScenario { return &charScenario{weakTest: "at_UC-001"} }},
		{"not live", "action:check-tests-live", "fix-tests-not-live",
			"human:Check new tests fail with their expectation flipped (the fixer's retry)",
			func() *charScenario { return &charScenario{notLiveTest: "at_UC-001"} }},
	} {
		t.Run(tc.name+": pass after the fix", func(t *testing.T) {
			sc := tc.sc()
			sc.weakChecks, sc.liveChecks = 1, 1
			sc.order = []string{"UC-001"}
			sc.useCases = map[string]*charUseCase{"UC-001": {}}
			run := runChar(t, "characterize", sc, nil)
			if run.err != nil {
				t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
			}
			run.wantInOrder(t, tc.check, "agent:characterization-test-fixer", "cmd:run-tests", tc.check, "commit:ACCEPTANCE TESTS (UC-001)")
			if n := run.count("agent:characterization-test-fixer"); n != 1 {
				t.Errorf("fixer ran %d times, want 1", n)
			}
			fixer := fixerDispatch(run)
			if got := fixer.params["task-name"]; got != tc.task {
				t.Errorf("fixer task-name = %q, want %s", got, tc.task)
			}
		})
		t.Run(tc.name+": hand-off", func(t *testing.T) {
			sc := tc.sc()
			sc.order = []string{"UC-001", "UC-002"}
			sc.useCases = map[string]*charUseCase{"UC-001": {}, "UC-002": {}}
			run := runChar(t, "characterize", sc, nil)
			var handed *statemachine.HandedToHumanError
			if !errors.As(run.err, &handed) {
				t.Fatalf("err = %v, want HandedToHumanError\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
			}
			if handed.Ticket != "https://github.com/o/r/issues/5-UC-001" {
				t.Errorf("handed ticket %q, want UC-001's", handed.Ticket)
			}
			if n := run.count("agent:characterization-test-fixer"); n != 1 {
				t.Errorf("fixer ran %d times, want 1 (one retry)", n)
			}
			if n := run.count(tc.check); n != 2 {
				t.Errorf("%s ran %d times, want 2 (the check, then its re-run)", tc.check, n)
			}
			if last := run.events[len(run.events)-1]; last != tc.gate {
				t.Errorf("the call must end at the hand-off %q; trail ends %q", tc.gate, last)
			}
			if n := run.count("commit:ACCEPTANCE TESTS (UC-001)"); n != 0 {
				t.Errorf("tests committed %d times after the hand-off", n)
			}
		})
	}
}

// fixerDispatch is the characterization test fixer's first dispatch.
func fixerDispatch(run *charRun) agentDispatch {
	for _, d := range run.agentParams {
		if d.name == "characterization-test-fixer" {
			return d
		}
	}
	return agentDispatch{}
}

// A red acceptance run goes to the characterization test fixer (test code
// only), then the verify re-runs; one writer dispatch, one commit.
func TestCharacterizeAcceptanceTests_RedGoesToTestSideFixer(t *testing.T) {
	sc := &charScenario{contractOutcomes: map[string][]string{"acceptance": {"fail", "pass"}}}
	run := runChar(t, "characterize-acceptance-tests", sc, func(ctx *statemachine.Context) {
		ctx.Set("characterize", true)
		ctx.Set("use-case-id", "UC-001")
		ctx.Set("acceptance-criteria", "Scenario: UC-001")
		ctx.Params["task-name"] = "write-legacy-acceptance-tests"
	})
	if run.err != nil {
		t.Fatalf("characterize-acceptance-tests: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	run.wantInOrder(t,
		"agent:legacy-acceptance-test-writer",
		"cmd:run-tests",
		"agent:characterization-test-fixer",
		"cmd:run-tests",
		"action:check-weak-assertions",
		"commit:ACCEPTANCE TESTS (UC-001)",
		"action:validate-channels-registered",
	)
	if got := run.count("agent:legacy-acceptance-test-writer"); got != 1 {
		t.Errorf("legacy-acceptance-test-writer dispatched %d times, want 1", got)
	}
	if got := run.agentParams[0].params["acceptance-criteria"]; got != "Scenario: UC-001" {
		t.Errorf("the writer's acceptance-criteria = %q, want the use case's criteria", got)
	}
	for _, r := range run.testRuns {
		if r.suite != "acceptance" || r.names != "at_UC-001" {
			t.Errorf("test run = suite %q names %q, want acceptance / at_UC-001", r.suite, r.names)
		}
	}
}

// optivem/gh-optivem#308: before the acceptance test agent runs, an external
// system with no stub yet gets its stub and contract test (the external
// driver cycle); one an earlier use case stubbed is reused, not rebuilt.
func TestCharacterize_ExternalSystemStubBuiltOnceAndShared(t *testing.T) {
	t.Run("new external system", func(t *testing.T) {
		run := runChar(t, "characterize", happyScenario(), nil)
		if run.err != nil {
			t.Fatalf("characterize: %v", run.err)
		}
		run.wantInOrder(t, "action:resolve-external-system", "agent:contract-test-writer",
			"commit:EXTERNAL SYSTEMS (UC-001)", "agent:legacy-acceptance-test-writer")
		if got := run.count("agent:contract-test-writer"); got != 1 {
			t.Errorf("contract-test-writer = %d, want 1 (one contract test for the new system)", got)
		}
	})
	t.Run("shared external system", func(t *testing.T) {
		sc := happyScenario()
		sc.stubbed = map[string]bool{"erp": true}
		run := runChar(t, "characterize", sc, nil)
		if run.err != nil {
			t.Fatalf("characterize: %v", run.err)
		}
		for _, a := range []string{"agent:contract-test-writer", "agent:stub-fidelity-test-writer", "agent:external-system-driver-adapter-implementer", "agent:external-system-stub-implementer"} {
			if got := run.count(a); got != 0 {
				t.Errorf("%s dispatched %d times for an already stubbed system, want 0 (reused)", a, got)
			}
		}
		run.wantInOrder(t, "action:resolve-external-system", "agent:legacy-acceptance-test-writer", "commit:ACCEPTANCE TESTS (UC-001)")
	})
}

// 7. Safety gate halts, with no fix agent.
func TestVerifySystemUnchanged_Halts(t *testing.T) {
	cases := []struct {
		name               string
		systemChangedAt    int
		assertionRemovedAt int
		wantHalt           string
		wantAssertionCheck bool
	}{
		{"system changed", 1, 0, "SYSTEM_CHANGED_HALT", false},
		{"assertion removed", 0, 1, "ASSERTION_REMOVED_HALT", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sc := &charScenario{systemChangedAt: c.systemChangedAt, assertionRemovedAt: c.assertionRemovedAt}
			run := runChar(t, "verify-system-unchanged", sc, nil)
			if run.err == nil || !strings.Contains(run.err.Error(), c.wantHalt) {
				t.Fatalf("err = %v, want %s", run.err, c.wantHalt)
			}
			if got := run.count("action:check-no-assertion-removed") == 1; got != c.wantAssertionCheck {
				t.Errorf("check-no-assertion-removed ran = %v, want %v", got, c.wantAssertionCheck)
			}
			if len(run.agentParams) != 0 || len(run.commands) != 0 {
				t.Errorf("safety gate dispatched agents %v / commands %q, want none", run.agentParams, run.commands)
			}
		})
	}
	t.Run("clean", func(t *testing.T) {
		run := runChar(t, "verify-system-unchanged", &charScenario{}, nil)
		if run.err != nil {
			t.Fatalf("verify-system-unchanged: %v", run.err)
		}
	})
}

// Inside the full walk, a safety-gate halt stops the run where it fires: no fix
// agent, no further layer, and no STOP_SYSTEM in the walk. The driver's end
// handling then saves the system's container logs and stops it
// (optivem/gh-optivem#359, driver TestTearDownEarlyEnd).
func TestCharacterize_SafetyGateHaltStopsRun(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(sc *charScenario)
		wantHalt string
	}{
		// 2nd check = after the pilot use case's spec commit.
		{"system changed", func(sc *charScenario) { sc.systemChangedAt = 2 }, "SYSTEM_CHANGED_HALT"},
		{"assertion removed", func(sc *charScenario) { sc.assertionRemovedAt = 2 }, "ASSERTION_REMOVED_HALT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sc := happyScenario()
			c.mutate(sc)
			run := runChar(t, "characterize", sc, nil)
			if run.err == nil || !strings.Contains(run.err.Error(), c.wantHalt) {
				t.Fatalf("err = %v, want %s", run.err, c.wantHalt)
			}
			assertHaltedAtSafetyGate(t, run)
		})
	}
}

func assertHaltedAtSafetyGate(t *testing.T, run *charRun) {
	t.Helper()
	last := run.events[len(run.events)-1]
	if last != "action:check-system-unchanged" && last != "action:check-no-assertion-removed" {
		t.Errorf("run continued after the safety gate; trail ends %q", last)
	}
	for _, a := range []string{"agent:characterization-test-fixer", "agent:unexpected-failing-tests-fixer", "agent:legacy-acceptance-test-writer"} {
		if run.count(a) != 0 {
			t.Errorf("%s dispatched; the halt must come before any further agent", a)
		}
	}
	if run.count("cmd:stop-system") != 0 {
		t.Error("stop-system ran in the walk after a halt; the driver's end handling stops the system, after saving its logs")
	}
}

// optivem/gh-optivem#307: a spec that finds dependencies with no spec yet
// gets them specced in the same call, before the safety gate, in the same
// spec PR; then the use case's own tests follow. (Without dependencies the
// spec writer runs once: TestCharacterize_HappyPath.)
func TestCharacterize_SpecsDependenciesInTheSameSpecPR(t *testing.T) {
	sc := &charScenario{
		order: []string{"UC-002", "UC-004"},
		useCases: map[string]*charUseCase{
			"UC-002": {dependsOn: []string{"UC-003", "UC-005"}},
			"UC-004": {},
		},
	}
	run := runChar(t, "characterize", sc, nil)
	if run.err != nil {
		t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	var specced []string
	for _, d := range run.agentParams {
		if d.name == "legacy-use-case-spec-writer" {
			specced = append(specced, d.params["use-case-id"])
		}
	}
	if want := []string{"UC-002", "UC-003", "UC-005"}; !slices.Equal(specced, want) {
		t.Errorf("specs written = %q, want %q (the use case, then each dependency)", specced, want)
	}
	wantPRs := []string{"pr:Characterize: use case diagram and priorities", "pr:Characterize UC-002: spec", "pr:Characterize UC-002: tests"}
	if prs := eventsWithPrefix(run.events, "pr:"); !slices.Equal(prs, wantPRs) {
		t.Errorf("review PRs = %q, want %q (one spec PR with the dependencies' specs)", prs, wantPRs)
	}
	run.wantInOrder(t,
		"agent:legacy-use-case-spec-writer", "action:next-unspecced-dependency",
		"agent:legacy-use-case-spec-writer", "action:next-unspecced-dependency",
		"agent:legacy-use-case-spec-writer", "action:next-unspecced-dependency",
		"action:check-system-unchanged", "pr:Characterize UC-002: spec",
		"commit:ACCEPTANCE TESTS (UC-002)")
	if n := run.count("action:reorder-use-cases"); n != 0 {
		t.Errorf("reorder-use-cases ran %d times; the reorder step is gone", n)
	}
}

// optivem/gh-optivem#340: a use case specced as an earlier use case's
// dependency is not specced again when it is picked: no spec writer, no
// second spec PR; its call goes on to its tests.
func TestCharacterize_SpeccedDependencyIsNotSpeccedAgain(t *testing.T) {
	sc := &charScenario{
		order:    []string{"UC-002", "UC-003"},
		covered:  map[string]bool{"UC-002": true},
		specced:  map[string]bool{"UC-003": true},
		useCases: map[string]*charUseCase{"UC-002": {dependsOn: []string{"UC-003"}}, "UC-003": {}},
	}
	run := runChar(t, "characterize", sc, nil)
	if run.err != nil {
		t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	if n := run.count("agent:legacy-use-case-spec-writer"); n != 0 {
		t.Errorf("spec writer ran %d times for the already-specced UC-003, want 0", n)
	}
	wantPRs := []string{"pr:Characterize: use case diagram and priorities", "pr:Characterize UC-003: tests"}
	if prs := eventsWithPrefix(run.events, "pr:"); !slices.Equal(prs, wantPRs) {
		t.Errorf("review PRs = %q, want %q (no second spec PR for UC-003)", prs, wantPRs)
	}
	run.wantInOrder(t, "action:check-use-case-specced", "action:start-review-branch", "commit:ACCEPTANCE TESTS (UC-003)")
}

// Every use case is covered: the call says so (no use case picked) and still
// ends with the final safety gate and the stop, with no error (exit 0).
func TestCharacterize_AllCoveredCall(t *testing.T) {
	sc := happyScenario()
	sc.covered = map[string]bool{"UC-001": true, "UC-002": true}
	run := runChar(t, "characterize", sc, nil)
	if run.err != nil {
		t.Fatalf("characterize: %v", run.err)
	}
	if n := run.countPrefix("agent:legacy-use-case-spec"); n != 0 {
		t.Errorf("spec writer = %d, want 0", n)
	}
	run.wantInOrder(t, "action:pick-next-use-case", "action:check-system-unchanged", "cmd:stop-system")
}

// The wiring the walks rely on, pinned on the graph.
func TestCharacterize_Wiring(t *testing.T) {
	eng := loadSnapshot(t)
	ch := eng.Processes["characterize"]
	wantEdge(t, ch, "START_SYSTEM", "CHECK_BASELINE_TESTS", "")
	wantEdge(t, ch, "CHECK_BASELINE_TESTS", "FIND_COVERAGE_GAP", "")
	wantEdge(t, ch, "GATE_COVERAGE_GAP_LEFT", "USE_CASE_DIAGRAM", "coverage-gap-left == true")
	wantEdge(t, ch, "GATE_COVERAGE_GAP_LEFT", "PICK_USE_CASE", "coverage-gap-left == false")
	// One use case per call, picked in code (optivem/gh-optivem#306).
	wantEdge(t, ch, "USE_CASE_DIAGRAM", "PICK_USE_CASE", "")
	wantEdge(t, ch, "PICK_USE_CASE", "GATE_USE_CASE_LEFT", "")
	wantEdge(t, ch, "GATE_USE_CASE_LEFT", "CHARACTERIZE_USE_CASE", "use-case-left == true")
	wantEdge(t, ch, "GATE_USE_CASE_LEFT", "FINAL_SAFETY_GATE", "use-case-left == false")
	wantEdge(t, ch, "CHARACTERIZE_USE_CASE", "FINAL_SAFETY_GATE", "")
	if a := ch.Nodes["PICK_USE_CASE"].Raw.Action; a != "pick-next-use-case" {
		t.Errorf("PICK_USE_CASE action = %q, want pick-next-use-case", a)
	}
	for _, gone := range []string{"characterize-use-cases", "select-next-use-case-in-order"} {
		if _, ok := eng.Processes[gone]; ok {
			t.Errorf("process %s still exists; the use case loop is gone", gone)
		}
	}
	wantEdge(t, ch, "FINAL_SAFETY_GATE", "STOP_SYSTEM", "")
	wantEdge(t, ch, "STOP_SYSTEM", "CHARACTERIZE_END", "")
	// No terminal prompt anywhere in characterize itself
	// (optivem/gh-optivem#305: the diagram is confirmed in a PR).
	for id, n := range ch.Nodes {
		if n.Raw.Process == "approve" {
			t.Errorf("characterize has a terminal approval %s", id)
		}
	}
	diag := eng.Processes["write-and-review-legacy-use-case-diagram"]
	wantEdge(t, diag, "WRITE_USE_CASE_DIAGRAM", "CHECK_EXISTING_COVERAGE_UNCHANGED", "")
	wantEdge(t, diag, "CHECK_EXISTING_COVERAGE_UNCHANGED", "SAFETY_GATE_USE_CASE_DIAGRAM", "")
	wantEdge(t, diag, "SAFETY_GATE_USE_CASE_DIAGRAM", "OPEN_REVIEW_PR", "")
	if a := diag.Nodes["OPEN_REVIEW_PR"].Raw.Action; a != "open-review-pr" {
		t.Errorf("OPEN_REVIEW_PR action = %q, want open-review-pr", a)
	}
	if ch.Nodes["USE_CASE_DIAGRAM"].Raw.Params["pr-title"] == "" {
		t.Error("USE_CASE_DIAGRAM has no pr-title for the PR step")
	}
	uc := eng.Processes["characterize-use-case"]
	wantEdge(t, uc, "USE_CASE_SPEC", "USE_CASE_TESTS", "")
	for _, gone := range []string{"REORDER_USE_CASES", "GATE_USE_CASE_DEFERRED", "USE_CASE_DEFERRED_END"} {
		if _, ok := uc.Nodes[gone]; ok {
			t.Errorf("characterize-use-case still has %s; the reorder step is gone (optivem/gh-optivem#307)", gone)
		}
	}
	checkUseCaseReviewWiring(t, eng)
	checkReviewerWiring(t, eng)
}

// checkUseCaseReviewWiring pins a use case's spec PR and tests PR
// (optivem/gh-optivem#296): two review units, the spec's PR step after its
// safety gate, the tests on their review branch with the suspicious
// behaviour filed before the tests PR, and no terminal approval anywhere in
// a use case.
func checkUseCaseReviewWiring(t *testing.T, eng *statemachine.Engine) {
	t.Helper()
	uc := eng.Processes["characterize-use-case"]
	// The use case's ticket comes first (optivem/gh-optivem#312).
	if uc.Start != "OPEN_USE_CASE_TICKET" {
		t.Errorf("characterize-use-case starts at %q, want OPEN_USE_CASE_TICKET", uc.Start)
	}
	if n := uc.Nodes["OPEN_USE_CASE_TICKET"]; n.Raw.Action != "open-use-case-ticket" {
		t.Errorf("OPEN_USE_CASE_TICKET runs %q, want open-use-case-ticket", n.Raw.Action)
	}
	wantEdge(t, uc, "OPEN_USE_CASE_TICKET", "USE_CASE_SPEC", "")
	if p := uc.Nodes["USE_CASE_SPEC"].Raw.Process; p != "write-and-review-legacy-use-case-spec" {
		t.Errorf("USE_CASE_SPEC calls %q", p)
	}
	if p := uc.Nodes["USE_CASE_TESTS"].Raw.Process; p != "characterize-and-review-use-case-tests" {
		t.Errorf("USE_CASE_TESTS calls %q", p)
	}
	if title := uc.Nodes["USE_CASE_SPEC"].Raw.Params["pr-title"]; !strings.Contains(title, "${use-case-id}") {
		t.Errorf("the spec PR title %q must name the use case", title)
	}
	spec := eng.Processes["write-and-review-legacy-use-case-spec"]
	if p := spec.Nodes["WRITE_SPEC"].Raw.Process; p != "write-legacy-use-case-spec" {
		t.Errorf("WRITE_SPEC calls %q, want write-legacy-use-case-spec", p)
	}
	// An already-specced use case skips the spec writer and the spec PR
	// (optivem/gh-optivem#340).
	if spec.Start != "CHECK_USE_CASE_SPECCED" {
		t.Errorf("the spec unit starts at %q, want CHECK_USE_CASE_SPECCED", spec.Start)
	}
	wantEdge(t, spec, "GATE_USE_CASE_SPECCED", "WRITE_AND_REVIEW_LEGACY_USE_CASE_SPEC_END", "use-case-specced == true")
	wantEdge(t, spec, "GATE_USE_CASE_SPECCED", "WRITE_SPEC", "use-case-specced == false")
	// The dependencies with no spec yet are specced in the same unit
	// (optivem/gh-optivem#307).
	wantEdge(t, spec, "WRITE_SPEC", "NEXT_UNSPECCED_DEPENDENCY", "")
	wantEdge(t, spec, "NEXT_UNSPECCED_DEPENDENCY", "GATE_DEPENDENCY_TO_SPEC", "")
	wantEdge(t, spec, "GATE_DEPENDENCY_TO_SPEC", "WRITE_DEPENDENCY_SPEC", "dependency-to-spec-left == true")
	wantEdge(t, spec, "GATE_DEPENDENCY_TO_SPEC", "CHECK_EXISTING_COVERAGE_UNCHANGED", "dependency-to-spec-left == false")
	wantEdge(t, spec, "CHECK_EXISTING_COVERAGE_UNCHANGED", "SAFETY_GATE_SPEC", "")
	wantEdge(t, spec, "WRITE_DEPENDENCY_SPEC", "NEXT_UNSPECCED_DEPENDENCY", "")
	if p := spec.Nodes["WRITE_DEPENDENCY_SPEC"].Raw.Params["use-case-id"]; p != "${dependency-to-spec}" {
		t.Errorf("WRITE_DEPENDENCY_SPEC use-case-id = %q, want ${dependency-to-spec}", p)
	}
	wantEdge(t, spec, "SAFETY_GATE_SPEC", "OPEN_REVIEW_PR", "")
	tests := eng.Processes["characterize-and-review-use-case-tests"]
	if tests.Start != "START_REVIEW_BRANCH" {
		t.Errorf("the tests unit starts at %q, want START_REVIEW_BRANCH", tests.Start)
	}
	wantEdge(t, tests, "CHARACTERIZE_TEST_LAYERS", "FILE_SUSPICIOUS_BEHAVIOUR", "")
	wantEdge(t, tests, "COMMIT_CRITERIA_DELETION", "OPEN_TESTS_PR", "")
	open := tests.Nodes["OPEN_TESTS_PR"].Raw
	if !strings.Contains(open.Params["pr-title"], "${use-case-id}") || !strings.Contains(open.Params["pr-body"], "${suspicious-behaviour-links}") || open.Params["pr-base"] != "${review-base}" {
		t.Errorf("OPEN_TESTS_PR params = %v, want the use case in the title, the tickets in the body and the review branch's base", open.Params)
	}
	for _, proc := range []string{"characterize-use-case", "write-and-review-legacy-use-case-spec", "characterize-and-review-use-case-tests", "characterize-test-layers"} {
		for id, n := range eng.Processes[proc].Nodes {
			if n.Raw.Process == "approve" {
				t.Errorf("%s has a terminal approval %s; the use case's PRs are the approval", proc, id)
			}
		}
	}
}

// checkReviewerWiring pins the AI reviewers off on characterize
// (optivem/gh-optivem#311) and on the story path's writers
// (optivem/gh-optivem#284).
func checkReviewerWiring(t *testing.T, eng *statemachine.Engine) {
	t.Helper()
	for _, proc := range []string{"write-legacy-acceptance-tests", "write-story-tests", "write-acceptance-tests", "implement-dsl", "implement-system-driver-adapters"} {
		v, ok := eng.Processes[proc].Nodes["EXECUTE_AGENT"].Raw.Params["reviewer"]
		if !ok || v != "" {
			t.Errorf("%s/EXECUTE_AGENT reviewer = %q (set: %v), want \"\"", proc, v, ok)
		}
	}
}

// TestCharacterize_CommitMessages: without a ticket, the preset ticket-id /
// issue-title render every commit as "#characterize Characterize legacy system
// - <layer>", so use_case_state.go's " - <label> (<use case id>)" grep finds
// the use case's acceptance-test commit.
func TestCharacterize_CommitMessages(t *testing.T) {
	run := runChar(t, "characterize", happyScenario(), nil)
	if run.err != nil {
		t.Fatalf("characterize: %v", run.err)
	}
	layers := run.commits()
	if len(layers) == 0 || len(layers) != len(run.messages) {
		t.Fatalf("commits = %q, messages = %q", layers, run.messages)
	}
	for i, layer := range layers {
		if want := "#characterize Characterize legacy system - " + layer; run.messages[i] != want {
			t.Errorf("commit %d message = %q, want %q", i, run.messages[i], want)
		}
	}
	for _, grep := range []string{" - ACCEPTANCE TESTS (UC-001)"} {
		n := 0
		for _, m := range run.messages {
			if strings.Contains(m, grep) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%q matches %d commit messages, want 1 (messages %q)", grep, n, run.messages)
		}
	}
}

// First call (optivem/gh-optivem#305): the diagram writer writes the use
// cases with their priorities, the diagram lands in a PR and the call ends
// waiting for its review; no terminal prompt, no use case before the merge.
func TestCharacterize_FirstCallOpensDiagramPR(t *testing.T) {
	sc := happyScenario()
	sc.diagramPROpen = true
	run := runChar(t, "characterize", sc, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(run.err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", run.err)
	}
	run.wantInOrder(t, "cmd:start-system", "agent:legacy-use-case-diagram-writer", "action:check-system-unchanged", "action:open-review-pr")
	if last := run.events[len(run.events)-1]; last != "pr:Characterize: use case diagram and priorities" {
		t.Errorf("the first call must end at the PR step; trail ends %q", last)
	}
	if n := run.countPrefix("approve:"); n != 0 {
		t.Errorf("approvals = %d, want 0 (the PR is the request)", n)
	}
	if n := len(run.commits()); n != 0 {
		t.Errorf("commits = %q, want none (the PR step commits the diagram on its branch)", run.commits())
	}
	if len(run.prParams) != 1 || run.prParams[0]["pr-title"] == "" {
		t.Errorf("open-review-pr params = %v, want one call with a pr-title", run.prParams)
	}
}

// fakeReviews is the driver's review probe and resume probe for a later call:
// each unit's review PR has the status in prs (none when absent). Once merged,
// the diagram unit's commit (with the unit trailers) is on the branch; the use
// case units have none (their merged PR alone proves them done).
type fakeReviews struct {
	prs    map[string]statemachine.ReviewStatus
	merged []string
}

const diagramUnit = "characterize@USE_CASE_DIAGRAM"

func (f *fakeReviews) UnitReview(_, unit string) (statemachine.Review, error) {
	return statemachine.Review{Status: f.prs[unit], URL: "https://github.com/o/r/pull/7"}, nil
}

func (f *fakeReviews) Merged(_ string, r statemachine.Review) error {
	f.merged = append(f.merged, r.URL)
	return nil
}

func (f *fakeReviews) ClosedUnmerged(string, statemachine.Review) error { return nil }

func (f *fakeReviews) FindUnitCommit(_, unit string) (statemachine.UnitCommit, bool, error) {
	if unit == diagramUnit && f.prs[unit] == statemachine.ReviewMerged {
		return statemachine.UnitCommit{SHA: "abc123", State: "{}"}, true, nil
	}
	return statemachine.UnitCommit{}, false, nil
}

func (f *fakeReviews) WorkingTreeClean() (bool, error) { return true, nil }

// runCharLater runs characterize as a later call: resume on as the driver
// configures it (the review units resumable, unit ids per use case), with the
// review PRs in prs.
func runCharLater(t *testing.T, sc *charScenario, prs map[string]statemachine.ReviewStatus) (*charRun, *fakeReviews) {
	t.Helper()
	if sc == nil {
		sc = happyScenario()
		sc.useCases = map[string]*charUseCase{"UC-001": {}, "UC-002": {}}
	}
	sc.contractOutcomes = map[string][]string{}
	sc.realKind = "simulator"
	eng := newCharEngine(t, sc.realKind)
	run := &charRun{}
	bindChar(t, eng, sc, run)
	f := &fakeReviews{prs: prs}
	eng.Resume = &statemachine.ResumeConfig{
		Units: map[string]bool{
			"write-and-review-legacy-use-case-diagram": true,
			"write-and-review-legacy-use-case-spec":    true,
			"characterize-and-review-use-case-tests":   true,
		},
		UnitKeyState: []string{"use-case-id", "use-case-redo"},
		Probe:        f,
		Review:       f,
	}
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "1")
	ctx.Set("issue-title", "Characterize")
	run.err = eng.RunProcess("characterize", ctx)
	return run, f
}

const (
	specUnit1  = "characterize-use-case@USE_CASE_SPEC@UC-001"
	testsUnit1 = "characterize-use-case@USE_CASE_TESTS@UC-001"
)

// A later call (optivem/gh-optivem#305): once the diagram PR is merged the
// diagram step does not run again and characterize goes on with the first use
// case; while the PR is open the call waits without writing the diagram again.
func TestCharacterize_LaterCallSkipsDiagram(t *testing.T) {
	t.Run("merged", func(t *testing.T) {
		run, f := runCharLater(t, nil, map[string]statemachine.ReviewStatus{diagramUnit: statemachine.ReviewMerged})
		if run.err != nil {
			t.Fatalf("characterize: %v\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
		}
		if len(f.merged) != 1 {
			t.Errorf("merged PRs brought in %d times, want 1", len(f.merged))
		}
		if n := run.count("agent:legacy-use-case-diagram-writer"); n != 0 {
			t.Errorf("diagram writer ran %d times on a later call, want 0", n)
		}
		run.wantInOrder(t, "cmd:start-system", "action:pick-next-use-case", "agent:legacy-use-case-spec-writer", "pr:Characterize UC-001: spec", "cmd:stop-system")
	})
	t.Run("open", func(t *testing.T) {
		run, _ := runCharLater(t, nil, map[string]statemachine.ReviewStatus{diagramUnit: statemachine.ReviewOpen})
		var waiting *statemachine.WaitingForReviewError
		if !errors.As(run.err, &waiting) {
			t.Fatalf("err = %v, want WaitingForReviewError", run.err)
		}
		if n := run.count("agent:legacy-use-case-diagram-writer"); n != 0 {
			t.Errorf("diagram writer ran %d times while its PR is open, want 0", n)
		}
		if n := run.count("action:pick-next-use-case"); n != 0 {
			t.Error("a use case was ordered before the diagram PR merged")
		}
	})
}

// optivem/gh-optivem#296: a use case run opens its spec PR and ends there; no
// test is written before the spec is merged.
func TestCharacterize_UseCaseOpensSpecPR(t *testing.T) {
	sc := happyScenario()
	sc.openPR = "Characterize UC-001: spec"
	run := runChar(t, "characterize", sc, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(run.err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError", run.err)
	}
	if last := run.events[len(run.events)-1]; last != "pr:Characterize UC-001: spec" {
		t.Errorf("the call must end at the spec PR; trail ends %q", last)
	}
	run.wantInOrder(t, "agent:legacy-use-case-spec-writer", "action:check-system-unchanged", "action:open-review-pr")
	for _, e := range []string{"agent:legacy-acceptance-test-writer", "action:start-review-branch", "agent:contract-test-writer"} {
		if n := run.count(e); n != 0 {
			t.Errorf("%s ran %d times before the spec PR merged, want 0", e, n)
		}
	}
	if n := len(run.commits()); n != 0 {
		t.Errorf("commits = %q, want none (the PR step commits the spec on its review branch)", run.commits())
	}
	p := run.prParams[len(run.prParams)-1]
	if p["message"] != "#characterize Characterize legacy system - USE CASE SPEC (UC-001)" && !strings.Contains(p["message"], "USE CASE SPEC (UC-001)") {
		t.Errorf("spec PR commit message = %q, want the use case's spec label", p["message"])
	}
	// optivem/gh-optivem#312: the use case's ticket is opened first and the
	// spec PR links it.
	run.wantInOrder(t, "action:pick-next-use-case", "action:open-use-case-ticket", "agent:legacy-use-case-spec-writer")
	if !strings.Contains(p["pr-body"], "Ticket: https://github.com/o/r/issues/5-UC-001") {
		t.Errorf("spec PR body = %q, want the use case ticket linked", p["pr-body"])
	}
}

// optivem/gh-optivem#296: once the spec PR is merged, a later call skips the
// spec (its merged PR proves it done, trailers or not), writes the tests on
// their review branch (every layer and the criteria
// deletion committed there, each through the safety gate) and opens the tests
// PR against the branch it started from, then ends.
func TestCharacterize_MergedSpecOpensTestsPR(t *testing.T) {
	sc := happyScenario()
	sc.openPR = "Characterize UC-001: tests"
	run, f := runCharLater(t, sc, map[string]statemachine.ReviewStatus{
		diagramUnit: statemachine.ReviewMerged,
		specUnit1:   statemachine.ReviewMerged,
	})
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(run.err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	if len(f.merged) != 2 {
		t.Errorf("merged PRs brought in = %d, want 2 (diagram, spec)", len(f.merged))
	}
	if n := run.count("agent:legacy-use-case-spec-writer"); n != 0 {
		t.Errorf("spec writer ran %d times after its PR merged, want 0", n)
	}
	run.wantInOrder(t,
		"action:start-review-branch",
		"commit:ACCEPTANCE TESTS (UC-001)",
		"action:file-suspicious-behaviour",
		"commit:CRITERIA DELETION (UC-001)",
		"pr:Characterize UC-001: tests")
	if last := run.events[len(run.events)-1]; last != "pr:Characterize UC-001: tests" {
		t.Errorf("the call must end at the tests PR; trail ends %q", last)
	}
	// The safety gate runs after each test layer of the use case (2).
	if got := run.count("action:check-system-unchanged"); got != 2 {
		t.Errorf("check-system-unchanged ran %d times, want 2 (one per test layer)", got)
	}
	p := run.prParams[len(run.prParams)-1]
	if p["pr-base"] != "main" || !strings.Contains(p["pr-title"], "UC-001") {
		t.Errorf("tests PR params = %v, want base main and the use case in the title", p)
	}
	if !strings.Contains(p["pr-body"], "Ticket: https://github.com/o/r/issues/5-UC-001") {
		t.Errorf("tests PR body = %q, want the use case ticket linked (optivem/gh-optivem#312)", p["pr-body"])
	}
	run.wantInOrder(t, "action:open-use-case-ticket", "action:start-review-branch")
}

// optivem/gh-optivem#296, resume from merged PRs and open branches: while the
// tests PR is open a call waits without running any agent; once it is merged
// the use case is skipped and the next one starts with its spec.
func TestCharacterize_ResumeFromReviewPRs(t *testing.T) {
	t.Run("tests PR open", func(t *testing.T) {
		run, _ := runCharLater(t, nil, map[string]statemachine.ReviewStatus{
			diagramUnit: statemachine.ReviewMerged, specUnit1: statemachine.ReviewMerged, testsUnit1: statemachine.ReviewOpen,
		})
		var waiting *statemachine.WaitingForReviewError
		if !errors.As(run.err, &waiting) || waiting.Unit != testsUnit1 {
			t.Fatalf("err = %v, want waiting on %s", run.err, testsUnit1)
		}
		if n := run.countPrefix("agent:"); n != 0 {
			t.Errorf("agents ran while the tests PR is open: %q", eventsWithPrefix(run.events, "agent:"))
		}
	})
	t.Run("tests PR merged", func(t *testing.T) {
		// The real pick brings the merged tests PR in and counts the use
		// case covered (TestPickNextUseCase_MergedTestsPRIsCovered).
		sc := happyScenario()
		sc.useCases = map[string]*charUseCase{"UC-001": {}, "UC-002": {}}
		sc.covered = map[string]bool{"UC-001": true}
		run, _ := runCharLater(t, sc, map[string]statemachine.ReviewStatus{
			diagramUnit: statemachine.ReviewMerged, specUnit1: statemachine.ReviewMerged, testsUnit1: statemachine.ReviewMerged,
		})
		if run.err != nil {
			t.Fatalf("characterize: %v", run.err)
		}
		for _, d := range run.agentParams {
			if d.useCase == "UC-001" {
				t.Errorf("%s ran for UC-001 after its tests PR merged", d.name)
			}
		}
		run.wantInOrder(t, "agent:legacy-use-case-spec-writer", "pr:Characterize UC-002: spec", "pr:Characterize UC-002: tests")
	})
}

// optivem/gh-optivem#352: a use case whose merged tests PR's tests were
// reverted is characterized again under its redo suffix: its spec is still on
// the branch (no spec writer, no spec PR), its tests are written again and go
// to a fresh tests PR from the redo unit's own branch, past the stale merged
// PR of its first pass.
func TestCharacterize_RevertedUseCaseIsCharacterizedAgain(t *testing.T) {
	sc := happyScenario()
	sc.specced = map[string]bool{"UC-001": true}
	sc.redo = map[string]string{"UC-001": "redo-2"}
	sc.openPR = "Characterize UC-001: tests"
	run, _ := runCharLater(t, sc, map[string]statemachine.ReviewStatus{
		diagramUnit: statemachine.ReviewMerged, specUnit1: statemachine.ReviewMerged, testsUnit1: statemachine.ReviewMerged,
	})
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(run.err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	if want := testsUnit1 + "@redo-2"; waiting.Unit != want {
		t.Errorf("waiting on unit %q, want the redo's tests unit %q (a new review branch)", waiting.Unit, want)
	}
	if n := run.count("agent:legacy-use-case-spec-writer"); n != 0 {
		t.Errorf("spec writer ran %d times; the spec is still on the branch", n)
	}
	run.wantInOrder(t,
		"action:pick-next-use-case",
		"action:check-use-case-specced",
		"action:start-review-branch",
		"agent:legacy-acceptance-test-writer",
		"commit:ACCEPTANCE TESTS (UC-001)",
		"pr:Characterize UC-001: tests")
}

// optivem/gh-optivem#357: the revert of the merged tests PR also restored the
// use case's acceptance criteria, and its spec stayed. The redo keeps the
// spec (the spec check passes: no spec writer, no spec PR) and deletes the
// restored criteria in its tests unit, committed before the redo's tests PR.
func TestCharacterize_RedoDeletesRestoredCriteriaAndKeepsSpec(t *testing.T) {
	sc := happyScenario()
	sc.specced = map[string]bool{"UC-001": true}
	sc.redo = map[string]string{"UC-001": "redo-2"}
	sc.restoredCriteria = map[string]bool{"UC-001": true}
	sc.openPR = "Characterize UC-001: tests"
	run, _ := runCharLater(t, sc, map[string]statemachine.ReviewStatus{
		diagramUnit: statemachine.ReviewMerged, specUnit1: statemachine.ReviewMerged, testsUnit1: statemachine.ReviewMerged,
	})
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(run.err, &waiting) {
		t.Fatalf("err = %v, want WaitingForReviewError\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	if want := testsUnit1 + "@redo-2"; waiting.Unit != want {
		t.Errorf("waiting on unit %q, want the redo's tests unit %q", waiting.Unit, want)
	}
	// The spec is kept: the check passes, nothing writes or reviews it again.
	if n := run.count("agent:legacy-use-case-spec-writer"); n != 0 {
		t.Errorf("spec writer ran %d times; the existing spec is kept", n)
	}
	if n := run.count("pr:Characterize UC-001: spec"); n != 0 {
		t.Errorf("spec PR opened %d times; the existing spec is kept", n)
	}
	// The restored criteria are deleted once, in the redo's tests unit.
	if n := run.count("criteria-deleted:UC-001"); n != 1 {
		t.Errorf("restored criteria deleted %d times, want 1\ntrail:\n  %s", n, strings.Join(run.events, "\n  "))
	}
	if len(sc.restoredCriteria) != 0 {
		t.Errorf("criteria left after the redo: %v", sc.restoredCriteria)
	}
	run.wantInOrder(t,
		"action:pick-next-use-case",
		"action:check-use-case-specced",
		"action:start-review-branch",
		"agent:legacy-acceptance-test-writer",
		"commit:ACCEPTANCE TESTS (UC-001)",
		"criteria-deleted:UC-001",
		"commit:CRITERIA DELETION (UC-001)",
		"pr:Characterize UC-001: tests")
}

// optivem/gh-optivem#296: behaviour the spec flagged as looking wrong is still
// pinned by the tests; the run files a `human` ticket for it before the tests
// PR, whose body links it. Nothing is labelled bug.
func TestCharacterize_SuspiciousBehaviourTicket(t *testing.T) {
	sc := happyScenario()
	sc.useCases["UC-001"].suspicious = true
	run := runChar(t, "characterize", sc, nil)
	if run.err != nil {
		t.Fatalf("characterize: %v", run.err)
	}
	run.wantInOrder(t, "commit:ACCEPTANCE TESTS (UC-001)", "ticket:human:UC-001", "pr:Characterize UC-001: tests")
	if n := run.countPrefix("ticket:human:"); n != 1 {
		t.Errorf("human tickets = %d, want 1 (UC-002 flags nothing)", n)
	}
	var body string
	for _, p := range run.prParams {
		if p["pr-title"] == "Characterize UC-001: tests" {
			body = p["pr-body"]
		}
	}
	if !strings.Contains(body, "https://github.com/o/r/issues/9") || !strings.Contains(body, "keep it, or file a Bug?") {
		t.Errorf("tests PR body does not link the ticket:\n%s", body)
	}
	for _, p := range run.prParams {
		if strings.Contains(strings.ToLower(p["pr-label"]), "bug") {
			t.Errorf("PR %q labelled %q; the run never labels anything bug", p["pr-title"], p["pr-label"])
		}
	}
	// The suspicious use case's tests still pass and are committed (pinned).
	if run.count("commit:ACCEPTANCE TESTS (UC-001)") != 1 {
		t.Error("the suspicious behaviour must still be pinned by the use case's tests")
	}
}

// optivem/gh-optivem#289: every fix loop of characterize retries once; when
// the retry fails too (or the loop makes no progress), the use case's ticket
// is handed to a person (hand-to-human: label human and a comment) and the
// call ends cleanly (HandedToHumanError, exit 0 in the driver): no commit of
// the failing layer, no tests PR. A retry that succeeds goes on
// (TestCharacterizeAcceptanceTests_RedGoesToTestSideFixer).
func TestCharacterize_RetryOnceThenHuman(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sc     *charScenario
		fixers int
		gate   string
	}{
		{"red tests after the retry", &charScenario{contractOutcomes: map[string][]string{"acceptance": {"fail", "fail", "pass"}}}, 1, "human:Verify tests pass (the characterization fixer's retry)"},
		{"no progress", &charScenario{contractOutcomes: map[string][]string{"acceptance": {"fail", "fail", "pass"}}, fixStalls: true}, 1, "human:Verify tests pass (the fix loop made no progress)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := tc.sc
			sc.order = []string{"UC-001", "UC-002"}
			sc.useCases = map[string]*charUseCase{"UC-001": {}, "UC-002": {}}
			run := runChar(t, "characterize", sc, nil)
			var handed *statemachine.HandedToHumanError
			if !errors.As(run.err, &handed) {
				t.Fatalf("err = %v, want HandedToHumanError\ntrail:\n  %s", run.err, strings.Join(run.events, "\n  "))
			}
			if handed.Ticket != "https://github.com/o/r/issues/5-UC-001" {
				t.Errorf("handed ticket %q, want UC-001's", handed.Ticket)
			}
			if n := run.count("agent:characterization-test-fixer"); n != tc.fixers {
				t.Errorf("fixer ran %d times, want %d (one retry)", n, tc.fixers)
			}
			if last := run.events[len(run.events)-1]; last != tc.gate {
				t.Errorf("the call must end at the hand-off %q; trail ends %q", tc.gate, last)
			}
			for _, e := range []string{"commit:ACCEPTANCE TESTS (UC-001)", "cmd:stop-system"} {
				if run.count(e) != 0 {
					t.Errorf("%s after the hand-off, want none", e)
				}
			}
		})
	}

	// Without a ticket in State (the story flows today) the hand-off does
	// nothing and the loop's halt fires as before.
	sc := &charScenario{contractOutcomes: map[string][]string{"acceptance": {"fail", "fail", "pass"}}}
	run := runChar(t, "characterize-acceptance-tests", sc, func(ctx *statemachine.Context) {
		ctx.Set("characterize", true)
		ctx.Set("use-case-id", "UC-001")
		ctx.Set("acceptance-criteria", "Scenario: UC-001")
		ctx.Params["task-name"] = "write-legacy-acceptance-tests"
	})
	if run.err == nil || !strings.Contains(run.err.Error(), "FIX_LOOP_EXHAUSTED") {
		t.Errorf("no ticket: err = %v, want the FIX_LOOP_EXHAUSTED halt", run.err)
	}
	if n := run.count("agent:characterization-test-fixer"); n != 1 {
		t.Errorf("no ticket: fixer ran %d times, want 1 (one retry)", n)
	}
}

// The shared fix loops keep their cap of 2 outside characterize and stories
// and take fix-retries (1) inside them (optivem/gh-optivem#322); the characterization fixers retry
// once (optivem/gh-optivem#289). Each cap goes to a hand-to-human call.
func TestFixLoopCaps(t *testing.T) {
	eng := newCharEngine(t, "simulator")
	for proc, node := range map[string]string{"execute-agent": "FIX", "execute-command": "FIX"} {
		raw := eng.Processes[proc].Nodes[node].Raw
		if raw.MaxVisits != 2 || raw.MaxVisitsState != "fix-retries" {
			t.Errorf("%s %s: max-visits %d, max-visits-state %q; want 2 and fix-retries", proc, node, raw.MaxVisits, raw.MaxVisitsState)
		}
	}
	for proc, node := range map[string]string{"verify-tests-pass": "FIX_UNEXPECTED_FAILING_TESTS", "verify-tests-fail": "FIX_UNEXPECTED_PASSING_TESTS"} {
		// A story's fix-retries (1, optivem/gh-optivem#322), else 2; the cap
		// goes to a hand-to-human call, then the loop's halt.
		raw := eng.Processes[proc].Nodes[node].Raw
		if raw.MaxVisits != 2 || raw.MaxVisitsState != "fix-retries" {
			t.Errorf("%s %s: max-visits %d, max-visits-state %q; want 2 and fix-retries", proc, node, raw.MaxVisits, raw.MaxVisitsState)
		}
		if p := eng.Processes[proc].Nodes[raw.OnMaxVisits].Raw.Process; p != "hand-to-human" {
			t.Errorf("%s %s: on-max-visits %s calls %q, want hand-to-human", proc, node, raw.OnMaxVisits, p)
		}
	}
	for proc, node := range map[string]string{"verify-tests-pass": "FIX_CHARACTERIZATION_FAILING_TESTS", "verify-tests-fail": "FIX_CHARACTERIZATION_PASSING_TESTS"} {
		raw := eng.Processes[proc].Nodes[node].Raw
		if raw.MaxVisits != 1 {
			t.Errorf("%s %s: max-visits %d, want 1 (one retry)", proc, node, raw.MaxVisits)
		}
		if p := eng.Processes[proc].Nodes[raw.OnMaxVisits].Raw.Process; p != "hand-to-human" {
			t.Errorf("%s %s: on-max-visits %s calls %q, want hand-to-human", proc, node, raw.OnMaxVisits, p)
		}
	}
	if got := eng.Processes["characterize"].PresetState["fix-retries"]; got != 1 {
		t.Errorf("characterize preset fix-retries = %v, want 1", got)
	}
}

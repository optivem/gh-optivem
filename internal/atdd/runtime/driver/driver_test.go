// Integration tests for the driver's agent-dispatch wiring.
//
// Strategy: drive wrapAgentDispatchers through fakeClaude / fakeGit so the
// suite is hermetic — no real `claude`, `git`, or YAML file required. We
// build a minimal Engine in-memory via statemachine.LoadBytes, register
// the no-op base dispatchers, bind, then exercise the wrapped NodeFn
// directly. This mirrors the production flow inside Run() while skipping
// the parts that depend on the consumer repo (YAML on disk, real shell
// outs, an actual project board).
package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/agents"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/override"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// ---------------------------------------------------------------------------
// Fakes
// ---------------------------------------------------------------------------

// fakeClaude records each RunOpts so tests can assert prompt content and
// returns a canned error. `result`, when set, is returned to the caller so
// summary-table tests can exercise the usage-capture path; default zero
// value matches the old "no envelope" shape every existing test relied on.
type fakeClaude struct {
	calls  []clauderun.RunOpts
	result clauderun.RunResult
	err    error
}

func (f *fakeClaude) Run(_ context.Context, opts clauderun.RunOpts) (clauderun.RunResult, error) {
	f.calls = append(f.calls, opts)
	return f.result, f.err
}

// fakeGit serves canned outputs. The HEAD rev-parse and log calls
// consume the `out` FIFO. Snapshot calls (rev-parse --abbrev-ref HEAD,
// status --porcelain) get sensible defaults so existing tests don't
// have to enumerate them — the dispatcher's branch-switch /
// stranded-untracked detection (clauderun item 2) is exercised in
// clauderun's own test suite, not here.
type fakeGit struct {
	out [][]byte
	err error
}

func (f *fakeGit) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	if len(args) >= 3 && args[0] == "rev-parse" && args[1] == "--abbrev-ref" {
		return []byte("main\n"), nil
	}
	if len(args) >= 2 && args[0] == "status" && args[1] == "--porcelain" {
		return []byte(""), nil
	}
	if len(f.out) == 0 {
		return nil, errors.New("fakeGit: no canned output left")
	}
	v := f.out[0]
	f.out = f.out[1:]
	return v, nil
}

// minimalYAML is the smallest flow that exercises the agent-dispatch path:
// START → user-task → END. Nothing in the engine cares about the surrounding
// edges or descriptions, but they're spelled out so the YAML parses cleanly.
//
// Post-plan-1701 split: the user-task's agent is the noun
// (acceptance-test-writer); the MID scope-defining process keeps the verb
// (write-acceptance-tests) as its process ID since engine.Scope is indexed
// by task-name.
const minimalYAML = `
processes:
  main:
    name: "Main"
    start: START
    nodes:
      - id: START
        type: start-event
        name: "Synthetic Test Event"
      - id: AT_RED_TEST
        type: user-task
        agent: acceptance-test-writer
        name: Write the AT-RED scenario
      - id: END
        type: end-event
        name: "Synthetic Test Event"
    sequence-flows:
      - { from: START, to: AT_RED_TEST }
      - { from: AT_RED_TEST, to: END }

  # MID-style scope-defining processes for the dispatcher's engine.Scope
  # lookup (plan 20260526-1448 Item 4 — the dispatcher keys off the
  # task-name to find per-phase read:/write: lists). Mirrors the
  # writing-agent MID convention from production process-flow.yaml. The
  # two below cover the two agents driver_test.go's fixtures dispatch
  # (acceptance-test-writer via the as-shipped minimalYAML, and
  # system-implementer via the agent-replacement in TestEndToEnd_*).
  write-acceptance-tests:
    name: "Write Acceptance Tests"
    start: EXECUTE_AGENT
    nodes:
      - id: EXECUTE_AGENT
        type: sub-flow
        process: execute-agent
        name: "Dispatch the Agent"
        params:
          task-name: write-acceptance-tests
          agent: acceptance-test-writer
          category: test-agent
        read:  [at-test, dsl-port]
        write: [at-test, dsl-port, dsl-core]
      - id: END
        type: end-event
        name: "Synthetic Test End"
    sequence-flows:
      - { from: EXECUTE_AGENT, to: END }

  implement-system:
    name: "Implement System"
    start: EXECUTE_AGENT
    nodes:
      - id: EXECUTE_AGENT
        type: sub-flow
        process: execute-agent
        name: "Dispatch the Agent"
        params:
          task-name: implement-system
          agent: system-implementer
          category: system-agent
        read:  [at-test, ct-test, dsl-port, dsl-core, system-driver-port, system-driver-adapter, external-system-driver-port, external-system-driver-adapter, system-path]
        write: [system-path]
      - id: END
        type: end-event
        name: "Synthetic Test End"
    sequence-flows:
      - { from: EXECUTE_AGENT, to: END }

  # scope: none MID — the doctrinal exemption from inline read/write (see
  # runtime/shared/scope.md and Engine.IsScopeNone). Mirrors production
  # refine-acceptance-criteria; the envelope-seeding gate keys off this so
  # scope: none dispatches stay exempt from the scope-exception channel.
  refine-acceptance-criteria:
    name: "Refine Acceptance Criteria"
    start: EXECUTE_AGENT
    nodes:
      - id: EXECUTE_AGENT
        type: sub-flow
        process: execute-agent
        name: "Dispatch the Agent"
        params:
          task-name: refine-acceptance-criteria
          agent: acceptance-criteria-preparer
          category: human
        scope: none
      - id: END
        type: end-event
        name: "Synthetic Test End"
    sequence-flows:
      - { from: EXECUTE_AGENT, to: END }
`

// templatedYAML mirrors the structural_cycle's parameterised user-task: the
// agent / description fields carry ${…} placeholders that only resolve once
// Context.Params is populated by the calling sub-flow. The dispatcher
// must expand these before printing them or passing them to clauderun.
const templatedYAML = `
processes:
  main:
    name: "Main"
    start: START
    nodes:
      - id: START
        type: start-event
        name: "Synthetic Test Event"
      - id: WRITE
        type: user-task
        agent: ${agent}
        name: ${change_type} - WRITE
      - id: END
        type: end-event
        name: "Synthetic Test Event"
    sequence-flows:
      - { from: START, to: WRITE }
      - { from: WRITE, to: END }

  # MID-style scope-defining process for implement-system, looked up by
  # the dispatcher at runtime via engine.Scope(task-name). Mirrors the
  # production writing-agent MID convention. Used by tests that set
  # ctx.Params["agent"]     = "system-implementer" (noun, dispatch identity)
  # and ctx.Params["task-name"] = "implement-system" (verb, scope key) on
  # the main user-task. The plan-1701 split separated the two; the MID
  # process ID stays the task-name (verb) since that is what indexes Scope.
  implement-system:
    name: "Implement System"
    start: EXECUTE_AGENT
    nodes:
      - id: EXECUTE_AGENT
        type: sub-flow
        process: execute-agent
        name: "Dispatch the Agent"
        params:
          task-name: implement-system
          agent: system-implementer
          category: system-agent
        read:  [at-test, ct-test, dsl-port, dsl-core, system-driver-port, system-driver-adapter, external-system-driver-port, external-system-driver-adapter, system-path]
        write: [system-path]
      - id: END
        type: end-event
        name: "Synthetic Test End"
    sequence-flows:
      - { from: EXECUTE_AGENT, to: END }
`

// buildEngine returns a freshly-bound engine + the wrapped NodeFn for
// AT_RED_TEST. Callers supply fakes via opts.ClaudeRunDeps. Verification /
// override decorators are intentionally NOT applied — those layers have
// their own tests; this fixture targets the agent-dispatch wiring alone.
//
// A default monolith-java shop-shaped cfg is threaded through so
// ${scope-block} and inlined Family B / system-path placeholders (added
// to every prompt body by plan 20260526-1448 Item 4) resolve cleanly.
// Tests that need to exercise the nil-cfg path call buildEngineFrom
// directly with cfg=nil.
func buildEngine(t *testing.T, opts Options) statemachine.NodeFn {
	t.Helper()
	return buildEngineFrom(t, opts, minimalYAML, "AT_RED_TEST", defaultTestConfig())
}

// defaultTestConfig is the monolith-java shop-shaped projectconfig.Config
// the driver tests use to populate cfg.PlaceholderMap() with Family B path
// keys (at-test, dsl-port, …) + system-path. Production builds an
// equivalent cfg from gh-optivem.yaml; here we synthesise it inline so
// the test fixtures don't have to thread a real config through.
func defaultTestConfig() *projectconfig.Config {
	return &projectconfig.Config{
		RepoStrategy: projectconfig.RepoStrategyMonoRepo,
		System: projectconfig.System{
			Architecture:    projectconfig.ArchMonolith,
			Path:            "system",
			Repo:            "optivem/shop",
			Lang:            projectconfig.LangJava,
			DbMigrationPath: projectconfig.DefaultDbMigrationPath,
		},
		SystemTest: projectconfig.TierSpec{
			Path:  "system-test",
			Repo:  "optivem/shop",
			Lang:  projectconfig.LangJava,
			Paths: projectconfig.DefaultPaths(projectconfig.LangJava, "system-test", "shop"),
		},
	}
}

// buildEngineFrom is the parameterisable form: it loads the supplied YAML
// and returns the wrapped NodeFn for the named node. Used by the templated
// regression cases that need a node whose agent: is a ${…} placeholder.
// cfg, when non-nil, is threaded into wrapAgentDispatchers so the
// clauderun dispatcher receives a real PlaceholderMap — required by tests
// whose prompt body references Family B path placeholders.
func buildEngineFrom(t *testing.T, opts Options, yamlSrc, nodeID string, cfg *projectconfig.Config) statemachine.NodeFn {
	t.Helper()
	eng, err := statemachine.LoadBytes([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	agentReg := agents.New()
	registerAgentDispatchers(agentReg, nil)
	eng.AgentFn = agentReg.Lookup
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	wrapAgentDispatchers(eng, opts, cfg, nil)
	return eng.Processes["main"].Nodes[nodeID].Fn
}

func newDriverOpts(deps clauderun.Deps) Options {
	return Options{
		ClaudeRunDeps: deps,
		Stdout:        io.Discard,
		Stderr:        io.Discard,
		Stdin:         strings.NewReader(""),
	}
}

func newCtxWithIssue() *statemachine.Context {
	c := statemachine.NewContext()
	c.Set("issue-num", "42")
	c.Set("issue-url", "https://github.com/optivem/shop/issues/42")
	c.Set("issue-title", "Add PUT /carts/{id}/items endpoint")
	// Post-plan-1701 split: the dispatcher's scopeKey precedence is
	// originating-task-name → task-name → agent. minimalYAML's user-task
	// dispatches the acceptance-test-writer agent (noun) but the
	// MID-scope process is keyed by write-acceptance-tests (verb).
	// Seed task-name here so eng.Scope finds the read/write lists; tests
	// dispatching a different agent override task-name in their own ctx.
	c.Params["task-name"] = "write-acceptance-tests"
	// Tests using atdd-{test,dsl,driver}-{at,ct} reference ${language} in
	// the language-equivalents pointer; seedScopeState would set it from
	// cfg in production. Seed a default here so test fixtures don't have
	// to thread the config through.
	c.Set("language", "java")
	// write-acceptance-tests references ${acceptance-criteria}; parse-ticket would
	// set it from intake.Result.AcceptanceCriteria.Body in production. Seed
	// a default here so dispatch fixtures don't have to thread a parsed
	// ticket body through.
	c.Set("acceptance-criteria", "Scenario: placeholder\n  Given x\n  When y\n  Then z")
	// implement-system / refactor-system / refactor-tests / implement-system-driver-adapters
	// reference ${checklist} (load-bearing). parse-ticket would set this in
	// production; seed a default so structural-task dispatch fixtures don't
	// have to thread a parsed Checklist through.
	c.Set("checklist", "- [ ] Placeholder checklist item")
	return c
}

// ---------------------------------------------------------------------------
// Default (clauderun) dispatch — happy path
// ---------------------------------------------------------------------------

func TestClaudeRunDispatch_AdvancesOnCleanExit(t *testing.T) {
	// Subprocess exits zero. clauderun no longer commits, so HEAD is
	// unchanged and the dispatcher just hands control back to the engine.
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"), // pre rev-parse HEAD
			[]byte("aaaaaaa1\n"), // post rev-parse HEAD (same)
		},
	}
	claudeFake := &fakeClaude{}
	fn := buildEngine(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}))

	out := fn(newCtxWithIssue())
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if len(claudeFake.calls) != 1 {
		t.Fatalf("expected 1 claude call, got %d", len(claudeFake.calls))
	}
	got := claudeFake.calls[0].Prompt
	// Prompt should be the embedded agent's body with ${name} placeholders
	// substituted from ticket context; v2 has no parent-claude wrapper.
	if !strings.Contains(got, "The Acceptance Criteria below were parsed") {
		t.Errorf("prompt missing expected write-acceptance-tests body marker")
	}
	if !strings.Contains(got, "#42") || !strings.Contains(got, "Add PUT") {
		t.Errorf("prompt missing ticket context")
	}
	if strings.Contains(got, "Phase doc:") {
		t.Errorf("prompt still carries a `Phase doc:` line; the field was dropped")
	}
	if strings.Contains(got, "${") {
		t.Errorf("prompt still contains ${...} placeholder")
	}
}

// ---------------------------------------------------------------------------
// Default dispatch — failure paths
// ---------------------------------------------------------------------------

func TestClaudeRunDispatch_HaltsWhenSubprocessFails(t *testing.T) {
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaa\n"), // only the "before" rev-parse should run
		},
	}
	claudeFake := &fakeClaude{err: errors.New("exit status 1")}
	fn := buildEngine(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}))

	out := fn(newCtxWithIssue())
	if out.Err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(out.Err.Error(), "exited non-zero") {
		t.Errorf("error wording: got %q", out.Err.Error())
	}
}

// ---------------------------------------------------------------------------
// Override hint flow
// ---------------------------------------------------------------------------

func TestClaudeRunDispatch_AppendsOverrideExtraToPrompt(t *testing.T) {
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaa\n"),
			[]byte("aaaa\n"),
		},
	}
	claudeFake := &fakeClaude{}
	fn := buildEngine(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}))

	ctx := newCtxWithIssue()
	// Simulates override.Wrap publishing the per-node extra hint before
	// the dispatcher runs (production: this happens in the outermost
	// decorator layer applied by wrapOverride).
	ctx.Set(override.KeyExtra, "prefer record types")

	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if !strings.Contains(claudeFake.calls[0].Prompt, "prefer record types") {
		t.Errorf("prompt missing override extra:\n%s", claudeFake.calls[0].Prompt)
	}
}

func TestClaudeRunDispatch_ReplaceOverrideShortCircuitsTemplate(t *testing.T) {
	// node_replacements swap: the entire prompt is replaced. The embedded
	// agent body must be absent and only the operator-supplied text
	// (sourced from gh-optivem.yaml's node_replacements: file body via
	// override.Hooks.Replace) reaches the runner.
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaa\n"),
			[]byte("aaaa\n"),
		},
	}
	claudeFake := &fakeClaude{}
	fn := buildEngine(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}))

	ctx := newCtxWithIssue()
	custom := "do something completely different"
	ctx.Set(override.KeyReplace, custom)

	if out := fn(ctx); out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	got := claudeFake.calls[0].Prompt
	if got != custom {
		t.Errorf("prompt: got %q, want %q", got, custom)
	}
	if strings.Contains(got, "You are the Test Agent") {
		t.Errorf("embedded agent body leaked through --replace")
	}
}

// ---------------------------------------------------------------------------
// Headless inheritance — human tier forces interactive
// ---------------------------------------------------------------------------

func TestClaudeRunDispatch_HumanCategoryForcesInteractive(t *testing.T) {
	// Even when --headless is set on the parent `gh optivem implement` run,
	// a category=human dispatch (fix-* agents, refine-acceptance-criteria)
	// must launch interactively so the operator can drive the conversation.
	// `go test` has no TTY, so force the interactive branch (plan
	// 20260615-1845 Step 1 yields to pending-human only when stdin is NOT a
	// terminal — the no-TTY yield is covered by the sibling test below).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	driverOpts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	driverOpts.Headless = false // headless now yields (test below)
	fn := buildEngine(t, driverOpts)

	ctx := newCtxWithIssue()
	// In production, this is propagated from the outer execute-agent
	// sub-flow's `params: { category: human }` via wrapSubFlow.
	// The test fixture's user-task has no surrounding sub-flow layer,
	// so we seed ctx.Params directly to mirror that state at dispatch time.
	ctx.Params["category"] = "human"

	if out := fn(ctx); out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if len(claudeFake.calls) != 1 {
		t.Fatalf("expected 1 claude call, got %d", len(claudeFake.calls))
	}
	if claudeFake.calls[0].Headless {
		t.Errorf("category=human dispatch must launch interactively, got Headless=true even though parent --headless was set")
	}
}

func TestClaudeRunDispatch_HumanCategoryYieldsWhenNoTTY(t *testing.T) {
	// Unattended run (rehearsal / CI / cron / piped — no operator TTY): a
	// category=human dispatch must NOT block the interactive TUI. It yields
	// the ErrPendingHuman sentinel WITHOUT shelling out to claude, so the
	// machine is freed immediately (plan 20260615-1845 Step 1). The
	// uncommitted-edit discard happens in Run, not the dispatcher, so this
	// dispatcher-level test asserts only the yield + the no-dispatch.
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return false }
	defer func() { stdinIsTTYFn = prevTTY }()

	claudeFake := &fakeClaude{}
	gitFake := &fakeGit{}
	driverOpts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	driverOpts.Headless = true
	fn := buildEngine(t, driverOpts)

	ctx := newCtxWithIssue()
	ctx.Params["category"] = "human"

	out := fn(ctx)
	if !errors.Is(out.Err, ErrPendingHuman) {
		t.Fatalf("expected ErrPendingHuman sentinel, got %v", out.Err)
	}
	if len(claudeFake.calls) != 0 {
		t.Fatalf("expected no claude dispatch on pending-human yield, got %d", len(claudeFake.calls))
	}
}

func TestClaudeRunDispatch_NonHumanCategoryHonorsHeadless(t *testing.T) {
	// Sanity check the other side of the gate: non-human categories inherit
	// the parent's --headless flag unchanged.
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	driverOpts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	driverOpts.Headless = true
	fn := buildEngine(t, driverOpts)

	ctx := newCtxWithIssue()
	ctx.Params["category"] = "test-agent"

	if out := fn(ctx); out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if !claudeFake.calls[0].Headless {
		t.Errorf("category=test-agent dispatch must honour parent --headless, got Headless=false")
	}
}

// ---------------------------------------------------------------------------
// Manual fallback
// ---------------------------------------------------------------------------

func TestManualAgents_PausesAndAdvancesOnYes(t *testing.T) {
	// In manual mode the dispatcher must NOT shell out to clauderun.
	// We verify by giving it a fake that fails if called.
	claudeFake := &fakeClaude{err: errors.New("clauderun must not run in manual mode")}
	gitFake := &fakeGit{}

	opts := Options{
		ManualAgents:  true,
		ClaudeRunDeps: clauderun.Deps{Claude: claudeFake, Git: gitFake},
		Stdout:        io.Discard,
		Stderr:        io.Discard,
		Stdin:         strings.NewReader("y\n"), // operator approves
	}
	fn := buildEngine(t, opts)

	if out := fn(newCtxWithIssue()); out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if len(claudeFake.calls) != 0 {
		t.Errorf("--manual-agents must not invoke clauderun, got %d calls", len(claudeFake.calls))
	}
}

func TestManualAgents_NoHaltsRun(t *testing.T) {
	// Operator declines the dispatch prompt → driver returns "aborted" error.
	// The legacy `abort` verb is gone; explicit `n` is the halt signal now,
	// matching every other y/n prompt in the CLI.
	opts := Options{
		ManualAgents: true,
		Stdout:       io.Discard,
		Stderr:       io.Discard,
		Stdin:        strings.NewReader("n\n"),
	}
	fn := buildEngine(t, opts)

	out := fn(newCtxWithIssue())
	if out.Err == nil {
		t.Fatalf("expected abort to halt, got nil error")
	}
	if !strings.Contains(out.Err.Error(), "aborted") {
		t.Errorf("error wording: got %q", out.Err.Error())
	}
}

// ---------------------------------------------------------------------------
// Templated dispatch — ${agent} / ${change_type} expansion
// ---------------------------------------------------------------------------

func TestClaudeRunDispatch_ExpandsTemplatedNodeFields(t *testing.T) {
	// The structural_cycle reuses one set of YAML nodes across
	// SYSTEM_INTERFACE_REDESIGN_CYCLE / SYSTEM_IMPLEMENTATION_REFACTORING_CYCLE by injecting
	// ${agent} / ${change_type} via sub-flow params. The dispatcher
	// must resolve raw.Agent before looking up the embedded prompt —
	// otherwise it would try to load a prompt named "${agent}", which
	// doesn't exist.
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	// implement-system's prompt now inlines phase-doc
	// placeholders (${sut-namespace}, ${system-driver-adapter}, ${system-driver-port},
	// ${system-test-path}); a cfg with populated Paths is required so
	// the dispatcher's PlaceholderMap fills them.
	cfg := &projectconfig.Config{
		System: projectconfig.System{
			Architecture:    projectconfig.ArchMonolith,
			Path:            "system/monolith/typescript",
			Repo:            "optivem/shop",
			Lang:            projectconfig.LangTypescript,
			DbMigrationPath: projectconfig.DefaultDbMigrationPath,
		},
		SystemTest: projectconfig.TierSpec{
			Path:  "system-test/typescript",
			Repo:  "optivem/shop",
			Lang:  projectconfig.LangTypescript,
			Paths: projectconfig.DefaultPaths(projectconfig.LangTypescript, "system-test", "shop"),
		},
	}
	fn := buildEngineFrom(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}),
		templatedYAML, "WRITE", cfg)

	ctx := newCtxWithIssue()
	ctx.Params = map[string]string{
		"agent":       "system-implementer",
		"task-name":   "implement-system",
		"change_type": "SYSTEM UI REDESIGN",
		// channel/common are bound per channel by the UnrollSystemChannels
		// caller in production; seed them so the channel-aware prompt renders.
		"channel": "api",
		"common":  "true",
		// test-names is bound by the implement-system caller (the story's
		// new tests); the prompt's acceptance run filters on it.
		"test-names": "shouldDoX",
	}

	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if len(claudeFake.calls) != 1 {
		t.Fatalf("expected 1 claude call, got %d", len(claudeFake.calls))
	}
	prompt := claudeFake.calls[0].Prompt
	if strings.Contains(prompt, "${") {
		t.Errorf("prompt still contains ${...} placeholder")
	}
	if !strings.Contains(prompt, "implement-system task writes production code under the system surface") {
		t.Errorf("prompt missing expected implement-system body marker")
	}
	if !strings.Contains(prompt, "SYSTEM UI REDESIGN - WRITE") {
		t.Errorf("prompt missing expanded phase description")
	}
}

func TestManualAgents_BannerSubstitutesTemplatedFields(t *testing.T) {
	// The v1/manual fallback prints a "DISPATCH: <agent>" banner directly to
	// stdout. The templated structural_cycle exposed the same leak: operator
	// saw "DISPATCH: ${agent}" instead of the substituted name.
	var buf bytes.Buffer
	opts := Options{
		ManualAgents: true,
		Stdout:       &buf,
		Stderr:       io.Discard,
		Stdin:        strings.NewReader("y\n"),
	}
	// Manual mode short-circuits clauderun.Dispatch — no PlaceholderMap
	// pull-through, so the cfg arg stays nil.
	fn := buildEngineFrom(t, opts, templatedYAML, "WRITE", nil)

	ctx := newCtxWithIssue()
	ctx.Params = map[string]string{
		"agent":       "system-implementer",
		"task-name":   "implement-system",
		"change_type": "SYSTEM UI REDESIGN",
	}

	if out := fn(ctx); out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	got := buf.String()
	if strings.Contains(got, "${") {
		t.Errorf("banner still contains ${...} placeholder:\n%s", got)
	}
	if !strings.Contains(got, "DISPATCH: system-implementer") {
		t.Errorf("banner missing expanded DISPATCH line:\n%s", got)
	}
	if !strings.Contains(got, "Launch the system-implementer agent") {
		t.Errorf("banner missing expanded launch line:\n%s", got)
	}
	if strings.Contains(got, "Phase doc:") {
		t.Errorf("banner still carries a `Phase doc:` line; the field was dropped:\n%s", got)
	}
}

// ---------------------------------------------------------------------------
// --log-file mirroring (installLogFileMirror)
// ---------------------------------------------------------------------------

func TestInstallLogFileMirror_TeesStdoutAndStderrToFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.log")

	var stdout, stderr bytes.Buffer
	opts := Options{
		Stdout:        &stdout,
		Stderr:        &stderr,
		LogFile:       path,
		TerminalLevel: outlog.Phase,
		LogFileLevel:  outlog.Detail,
	}
	closeFn, err := installLogFileMirror(&opts)
	if err != nil {
		t.Fatalf("installLogFileMirror: %v", err)
	}
	defer closeFn()

	io.WriteString(opts.Out.Phase, "phase-line\n")
	io.WriteString(opts.Out.Detail, "detail-line\n")
	io.WriteString(opts.Stderr, "stderr-line\n")

	// Close the file before reading so the buffered bytes flush.
	closeFn()

	// Terminal sink got only Phase-level (TerminalLevel=Phase); Detail
	// landed only in the log file.
	if got := stdout.String(); got != "phase-line\n" {
		t.Errorf("stdout buffer = %q, want %q (phase only)", got, "phase-line\n")
	}
	if got := stderr.String(); got != "stderr-line\n" {
		t.Errorf("stderr buffer = %q, want %q", got, "stderr-line\n")
	}

	// File got both Phase and Detail (LogFileLevel=Detail) plus stderr in
	// source order.
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	want := "phase-line\ndetail-line\nstderr-line\n"
	if got := string(body); got != want {
		t.Errorf("log file body = %q, want %q", got, want)
	}
}

func TestInstallLogFileMirror_EmptyPathIsNoOp(t *testing.T) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	origStdout := stdout
	origStderr := stderr
	opts := Options{
		Stdout:        stdout,
		Stderr:        stderr,
		LogFile:       "",
		TerminalLevel: outlog.Phase,
	}
	closeFn, err := installLogFileMirror(&opts)
	if err != nil {
		t.Fatalf("installLogFileMirror: %v", err)
	}
	defer closeFn()

	if opts.Stdout != origStdout {
		t.Errorf("Stdout was wrapped despite empty LogFile")
	}
	if opts.Stderr != origStderr {
		t.Errorf("Stderr was wrapped despite empty LogFile")
	}
	if opts.Out == nil {
		t.Errorf("Out should be populated even with empty LogFile (terminal sink only)")
	}
}

func TestInstallLogFileMirror_OpenFailureReturnsError(t *testing.T) {
	// A path inside a non-existent parent dir is the typo case --log-file
	// is supposed to surface up-front.
	opts := Options{
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		LogFile: filepath.Join(t.TempDir(), "no", "such", "dir", "run.log"),
	}
	closeFn, err := installLogFileMirror(&opts)
	defer closeFn()
	if err == nil {
		t.Fatal("expected error for unreachable log path, got nil")
	}
}

// ---------------------------------------------------------------------------
// End-to-end prompt substitution regression (item 6)
// ---------------------------------------------------------------------------

// TestEndToEnd_SubstitutionAndPromptLog drives a fake clauderun.Options
// build through the same seedScopeState + newClaudeRunDispatcher path
// production uses, with a fake runner that captures the prompt argument.
// Asserts the captured prompt contains the substituted ${architecture}
// value AND the rendered ${scope-block} from the workflow node's read:/write:
// lists (plan 20260526-1448 Item 4), and that the per-dispatch prompt log
// file was written byte-for-byte. A regression that broke either piece
// (the substitution fix or the engine.Scope lookup) would surface as an
// unsubstituted `${architecture}` / `${scope-block}` placeholder instead
// of the literal contents.
func TestEndToEnd_SubstitutionAndPromptLog(t *testing.T) {
	tmpRepo := t.TempDir()

	cfg := &projectconfig.Config{
		RepoStrategy: projectconfig.RepoStrategyMonoRepo,
		System: projectconfig.System{
			Architecture:    projectconfig.ArchMonolith,
			Path:            "system/monolith/typescript",
			Repo:            "optivem/shop",
			Lang:            projectconfig.LangTypescript,
			DbMigrationPath: projectconfig.DefaultDbMigrationPath,
		},
		SystemTest: projectconfig.TierSpec{
			Path: "system-test/typescript",
			Repo: "optivem/shop",
			Lang: projectconfig.LangTypescript,
			// Family B paths feed the dispatcher's PlaceholderMap so inlined
			// phase-doc references in implement-system's body
			// (${system-driver-port}, ${system-driver-adapter}, …) resolve at render time.
			Paths: projectconfig.DefaultPaths(projectconfig.LangTypescript, "system-test", "shop"),
		},
		ExternalSystems: projectconfig.ExternalSystems{
			"warehouse": {
				RealKind:  projectconfig.RealKindSimulator,
				Stub:      projectconfig.ExternalSpec{Path: "external-systems/stubs", Repo: "optivem/shop"},
				Simulator: projectconfig.ExternalSpec{Path: "external-systems/simulators", Repo: "optivem/shop"},
			},
		},
	}

	sCtx := newCtxWithIssue()
	// Override the default newCtxWithIssue task-name (verb) to match the
	// MID this test dispatches (implement-system, via the agent-replacement
	// below). The dispatcher's scopeKey precedence resolves to task-name
	// post-1701 split.
	sCtx.Params["task-name"] = "implement-system"
	// channel/common are bound per channel by the UnrollSystemChannels caller
	// in production; seed them so the channel-aware implement-system prompt
	// renders without an unfilled ${channel} / ${common}.
	sCtx.Params["channel"] = "api"
	sCtx.Params["common"] = "true"
	sCtx.Params["test-names"] = "shouldDoX"
	seedScopeState(sCtx, cfg)

	rs := &runState{runTimestamp: "20260505-150000", repoPath: tmpRepo}

	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	opts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	opts.RepoPath = tmpRepo

	// minimalYAML's user-task uses agent: acceptance-test-writer, but the
	// prompt-substitution failure mode is most visible on agents whose
	// prompt body references ${architecture} / ${scope-block}
	// (system-implementer). Use a YAML variant with the system implement
	// agent so wrapAgentDispatchers picks the right closure on
	// first walk.
	yamlSrc := strings.Replace(minimalYAML, "agent: acceptance-test-writer", "agent: system-implementer", 1)

	eng, err := statemachine.LoadBytes([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	agentReg := agents.New()
	registerAgentDispatchers(agentReg, nil)
	eng.AgentFn = agentReg.Lookup
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	wrapAgentDispatchers(eng, opts, cfg, rs)
	fn := eng.Processes["main"].Nodes["AT_RED_TEST"].Fn

	out := fn(sCtx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if len(claudeFake.calls) != 1 {
		t.Fatalf("expected 1 claude call, got %d", len(claudeFake.calls))
	}
	prompt := claudeFake.calls[0].Prompt

	// Substitution assertions — these would fail if scope params were
	// being written to Context.Params (the original bug) instead of
	// Context.State (the fix). Empty Architecture would render as
	// "Architecture: " and the scope block would be absent.
	mustContainHere(t, prompt, "Architecture: monolith")
	// The ${scope-block} placeholder is rendered from minimalYAML's
	// EXECUTE_AGENT read:/write: list (system-path on both sides — the
	// implement-system MID node's scope). The renderer joins each key
	// against cfg.PlaceholderMap(), so the resolved path appears.
	mustContainHere(t, prompt, "You may **read** files under these paths:")
	mustContainHere(t, prompt, "You may **modify** files under these paths:")
	mustContainHere(t, prompt, "- `system-path`: system/monolith/typescript")
	mustContainHere(t, prompt, "`scope_exception`")
	if strings.Contains(prompt, "${") {
		t.Errorf("prompt still contains ${...} placeholder:\n%s", prompt)
	}

	// Bonus: the log file path is composed deterministically from
	// runState. Read it back and compare byte-for-byte against the
	// captured prompt — this pins down item 2 (PromptLogPath plumbing)
	// alongside item 1 (the substitution fix).
	logPath := filepath.Join(tmpRepo, ".gh-optivem", "runs", "20260505-150000", "001-system-implementer.prompt.md")
	body, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read prompt log: %v", err)
	}
	if string(body) != prompt {
		t.Errorf("log file does not match captured prompt byte-for-byte:\n got %d bytes\nwant %d bytes", len(body), len(prompt))
	}
}

func mustContainHere(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Errorf("missing %q in:\n%s", needle, haystack)
	}
}

// ---------------------------------------------------------------------------
// pruneOldRuns (item 2)
// ---------------------------------------------------------------------------

func TestPruneOldRuns_KeepsMostRecent(t *testing.T) {
	dir := t.TempDir()
	// Make 5 dirs with explicit increasing mtimes (oldest first).
	names := []string{"run-a", "run-b", "run-c", "run-d", "run-e"}
	for i, n := range names {
		p := filepath.Join(dir, n)
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		// Time deltas large enough not to collide on any FS — 1 day apart.
		ts := time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}

	if err := pruneOldRuns(dir, 3); err != nil {
		t.Fatalf("pruneOldRuns: %v", err)
	}

	entries, _ := os.ReadDir(dir)
	gotNames := make(map[string]bool)
	for _, e := range entries {
		gotNames[e.Name()] = true
	}
	// Keep N=3 means keep N-1=2 entries (room for the run we're about
	// to create). Two newest are run-d and run-e.
	want := map[string]bool{"run-d": true, "run-e": true}
	if len(gotNames) != len(want) {
		t.Fatalf("expected %d dirs after prune, got %d: %v", len(want), len(gotNames), gotNames)
	}
	for n := range want {
		if !gotNames[n] {
			t.Errorf("expected %q to remain, missing", n)
		}
	}
}

func TestPruneOldRuns_NoOpOnMissingDir(t *testing.T) {
	if err := pruneOldRuns(filepath.Join(t.TempDir(), "no", "such", "runs"), 5); err != nil {
		t.Errorf("missing runs/ should be a no-op, got %v", err)
	}
}

func TestPruneOldRuns_ZeroKeepIsNoOp(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := pruneOldRuns(dir, 0); err != nil {
		t.Fatalf("pruneOldRuns: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old")); err != nil {
		t.Errorf("KeepRuns=0 must skip pruning, but old/ was removed: %v", err)
	}
}

// ---------------------------------------------------------------------------
// runState.promptLogPath
// ---------------------------------------------------------------------------

func TestRunState_PromptLogPathSequencesPerDispatch(t *testing.T) {
	rs := &runState{runTimestamp: "20260505-150000", repoPath: "/tmp/repo"}
	got := []string{
		rs.promptLogPath("task"),
		rs.promptLogPath("acceptance-test-writer"),
		rs.promptLogPath("task"),
	}
	want := []string{
		filepath.Join("/tmp/repo", ".gh-optivem", "runs", "20260505-150000", "001-task.prompt.md"),
		filepath.Join("/tmp/repo", ".gh-optivem", "runs", "20260505-150000", "002-acceptance-test-writer.prompt.md"),
		filepath.Join("/tmp/repo", ".gh-optivem", "runs", "20260505-150000", "003-task.prompt.md"),
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("got[%d] = %q, want %q", i, got[i], w)
		}
	}
}

func TestRunState_PromptLogPathNilIsEmpty(t *testing.T) {
	var rs *runState
	if got := rs.promptLogPath("task"); got != "" {
		t.Errorf("nil runState should return empty path, got %q", got)
	}
}

// ---------------------------------------------------------------------------
// Agent outputs flow through the per-dispatch JSONL channel since plan
// 20260526-2118 (GH_OPTIVEM_OUTPUT_FILE). Tests for the read/flatten side
// live in actions/bindings_test.go::TestValidateOutputsAndScopes_JSONL_*,
// not here — the dispatcher's job is just to set the env var and stash
// the path on ctx.State (the action does the parsing).

// ---------------------------------------------------------------------------
// approve dispatcher (workflow Phase D Item 6, Q-D2)
// ---------------------------------------------------------------------------

// approveYAML is a stripped-down `approve` process — just the
// ASK_HUMAN user-task + an end event — used to verify
// wrapAgentDispatchers installs the approve-specific dispatcher (not
// the hard-halting human-stop one) for the ASK_HUMAN node. We omit
// the branch here because Bind() requires a GateFn registry, which
// is out of scope for these tests — the dispatcher writes the state
// key directly, and the branch is exercised by the gates package
// tests.
const approveYAML = `
processes:
  approve:
    name: "Approve"
    start: ASK_HUMAN
    nodes:
      - id: ASK_HUMAN
        type: user-task
        agent: human
        category: human
        name: "Do you approve?"
      - id: APPROVE_END
        type: end-event
        name: "Synthetic Test Event"
    sequence-flows:
      - {from: ASK_HUMAN, to: APPROVE_END}
`

func TestApproveDispatcher_YesWritesApproved(t *testing.T) {
	// Force a TTY: the category:human approve gate yields to pending-human
	// when stdin is not a terminal (the no-TTY yield has its own test below),
	// and `go test` has no TTY. This case exercises the interactive y/n path.
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Stdin = strings.NewReader("y\n")
	var stdout bytes.Buffer
	opts.Stdout = &stdout
	fn := buildEngineFromApprove(t, opts)

	ctx := statemachine.NewContext()
	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("approve YES should not surface err: %v", out.Err)
	}
	if got := ctx.GetString("approval-outcome"); got != "approved" {
		t.Fatalf("approval-outcome: got %q, want %q", got, "approved")
	}
}

func TestApproveDispatcher_NoWritesRejected_NoErr(t *testing.T) {
	// CRITICAL: this is the asymmetry from newHumanStopDispatcher.
	// approve's NO must NOT halt — the branch routes the reject branch.
	// Force a TTY so the interactive reject path runs rather than the
	// no-TTY pending-human yield (covered separately below).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Stdin = strings.NewReader("n\n")
	opts.Stdout = &bytes.Buffer{}
	fn := buildEngineFromApprove(t, opts)

	ctx := statemachine.NewContext()
	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("approve NO must route (not halt): %v", out.Err)
	}
	if got := ctx.GetString("approval-outcome"); got != "rejected" {
		t.Fatalf("approval-outcome: got %q, want %q", got, "rejected")
	}
}

func TestApproveDispatcher_QuestionExpandsParams(t *testing.T) {
	// The YAML's ${task-name} placeholder in the documentation field
	// must be resolved against ctx.Params before the prompt is printed.
	// Force a TTY so the interactive path runs (no-TTY would yield before
	// printing the prompt).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Stdin = strings.NewReader("y\n")
	var stdout bytes.Buffer
	opts.Stdout = &stdout
	yaml := strings.Replace(approveYAML, `"Do you approve?"`, `"Do you approve agent ${task-name} to execute?"`, 1)
	fn := buildEngineFromApproveYAML(t, opts, yaml)

	ctx := statemachine.NewContext()
	ctx.Params["task-name"] = "write-acceptance-tests"
	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("unexpected err: %v", out.Err)
	}
	if !strings.Contains(stdout.String(), "agent write-acceptance-tests") {
		t.Fatalf("stdout missing expanded task-name: %q", stdout.String())
	}
}

// runApproveWithFeedback answers the approve gate from stdin and returns the
// context; askForChanges sets the call site's ask-for-changes param, and
// prior seeds State["feedback"] when non-empty.
func runApproveWithFeedback(t *testing.T, stdin string, askForChanges bool, prior string) (*statemachine.Context, string) {
	t.Helper()
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Stdin = strings.NewReader(stdin)
	var stdout bytes.Buffer
	opts.Stdout = &stdout
	fn := buildEngineFromApprove(t, opts)

	ctx := statemachine.NewContext()
	if askForChanges {
		ctx.Params[paramAskForChanges] = "true"
	}
	if prior != "" {
		ctx.Set(stateFeedback, prior)
	}
	if out := fn(ctx); out.Err != nil {
		t.Fatalf("approve: unexpected err: %v", out.Err)
	}
	return ctx, stdout.String()
}

// A "no" at a redo gate asks what should change (a blank answer re-asks) and
// stores the answer as State["feedback"] for the redone agent.
func TestApproveDispatcher_NoAtRedoGateStoresFeedback(t *testing.T) {
	ctx, out := runApproveWithFeedback(t, "n\n\n  name the actor Customer, not User  \n", true, "")
	if got := ctx.GetString("approval-outcome"); got != "rejected" {
		t.Fatalf("approval-outcome = %q, want rejected", got)
	}
	if got := ctx.GetString(stateFeedback); got != "name the actor Customer, not User" {
		t.Errorf("feedback = %q", got)
	}
	if strings.Count(out, "What should change?") != 2 || !strings.Contains(out, "Please say what should change.") {
		t.Errorf("a blank answer must re-ask; output:\n%s", out)
	}
}

// A "yes" at a redo gate clears the feedback, so a later step does not get
// a stale value.
func TestApproveDispatcher_YesAtRedoGateClearsFeedback(t *testing.T) {
	ctx, out := runApproveWithFeedback(t, "y\n", true, "earlier feedback")
	if got := ctx.GetString("approval-outcome"); got != "approved" {
		t.Fatalf("approval-outcome = %q, want approved", got)
	}
	if _, ok := ctx.State[stateFeedback]; ok {
		t.Errorf("feedback must be cleared on approval; got %q", ctx.GetString(stateFeedback))
	}
	if strings.Contains(out, "What should change?") {
		t.Errorf("a yes must not ask for feedback; output:\n%s", out)
	}
}

// Approve sites without ask-for-changes (the approvals nested inside a redo:
// execute-agent, execute-command, fix) neither ask nor touch the feedback,
// so the redone agent still reads it.
func TestApproveDispatcher_OtherSitesLeaveFeedback(t *testing.T) {
	for _, answer := range []string{"y\n", "n\n"} {
		ctx, out := runApproveWithFeedback(t, answer, false, "keep me")
		if got := ctx.GetString(stateFeedback); got != "keep me" {
			t.Errorf("answer %q: feedback = %q, want it untouched", strings.TrimSpace(answer), got)
		}
		if strings.Contains(out, "What should change?") {
			t.Errorf("answer %q: a site without ask-for-changes must not ask; output:\n%s", strings.TrimSpace(answer), out)
		}
	}
}

// End of input after a "no" (no operator left) stores empty feedback rather
// than failing the run.
func TestApproveDispatcher_NoAtRedoGateEOFStoresEmpty(t *testing.T) {
	ctx, _ := runApproveWithFeedback(t, "n\n", true, "stale")
	if got := ctx.GetString("approval-outcome"); got != "rejected" {
		t.Fatalf("approval-outcome = %q, want rejected", got)
	}
	if v, ok := ctx.State[stateFeedback]; !ok || v != "" {
		t.Errorf("feedback = %v (set %v), want empty", v, ok)
	}
}

func TestApproveDispatcher_YieldsWhenNoTTY(t *testing.T) {
	// Regression for plan 20260620-1624: the root cause was
	// newApproveDispatcher lacking the non-TTY guard newClaudeRunDispatcher
	// already carried. An unattended category:human approve gate must yield
	// ErrPendingHuman via the shared guard — NOT read stdin EOF and silently
	// record approval-outcome=rejected (the bug that misfired FIX_LOOP_EXHAUSTED).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return false }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{})
	opts.Stdin = strings.NewReader("") // unattended: no operator input
	opts.Stdout = &bytes.Buffer{}
	fn := buildEngineFromApprove(t, opts)

	ctx := statemachine.NewContext()
	out := fn(ctx)
	if !errors.Is(out.Err, ErrPendingHuman) {
		t.Fatalf("expected ErrPendingHuman, got %v", out.Err)
	}
	// The whole point: the gate must not have been answered. approval-outcome
	// must be unset (certainly not "rejected").
	if got := ctx.GetString("approval-outcome"); got == "rejected" {
		t.Fatalf("approval-outcome must NOT be rejected on a no-TTY yield; got %q", got)
	}
}

func TestHumanStopDispatcher_YieldsWhenNoTTY(t *testing.T) {
	// A human-STOP gate is unconditionally human-tier; unattended (no TTY) it
	// must yield ErrPendingHuman through the SAME shared guard rather than
	// reading stdin EOF and hard-aborting the run as "user aborted". Covers
	// the human-STOP path alongside the approve and clauderun paths so all
	// three route through one guard (plan 20260620-1624).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return false }
	defer func() { stdinIsTTYFn = prevTTY }()

	opts := newDriverOpts(clauderun.Deps{}).withDefaults() // populate opts.Out
	opts.Stdin = strings.NewReader("")

	fn := newHumanStopDispatcher(opts, statemachine.RawNode{Name: "Proceed?"}, "STOP")
	out := fn(statemachine.NewContext())
	if !errors.Is(out.Err, ErrPendingHuman) {
		t.Fatalf("expected ErrPendingHuman, got %v", out.Err)
	}
}

// A story skips the per-step approve gates below the human tier (the tests PR
// and the code PR are its gates), with no --auto and no input; a human-tier
// gate still prompts, and a non-story ticket keeps its prompt
// (optivem/gh-optivem#319).
func TestApproveDispatcher_StorySkipsBelowHumanTier(t *testing.T) {
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	cases := []struct {
		kind, category, input, want string
	}{
		{"story", "test-agent", "", "approved"},
		{"story", "command", "", "approved"},
		{"story", "system-commit", "", "approved"},
		{"story", "human", "n\n", "rejected"},
		{"bug", "test-agent", "n\n", "rejected"},
		{"", "command", "n\n", "rejected"},
	}
	for _, c := range cases {
		opts := newDriverOpts(clauderun.Deps{})
		opts.Stdin = strings.NewReader(c.input)
		fn := buildEngineFromApprove(t, opts)
		ctx := statemachine.NewContext()
		if c.kind != "" {
			ctx.Set("ticket-kind", c.kind)
		}
		ctx.Params["category"] = c.category
		if out := fn(ctx); out.Err != nil {
			t.Fatalf("%s/%s: %v", c.kind, c.category, out.Err)
		}
		if got := ctx.GetString("approval-outcome"); got != c.want {
			t.Errorf("%s/%s: approval-outcome = %q, want %q", c.kind, c.category, got, c.want)
		}
	}
}

// buildEngineFromApprove loads approveYAML, binds, wraps dispatchers,
// and returns the wrapped NodeFn for ASK_HUMAN — which must be the
// approve dispatcher (not the human-stop one), per the case ordering
// in wrapAgentDispatchers.
func buildEngineFromApprove(t *testing.T, opts Options) statemachine.NodeFn {
	t.Helper()
	return buildEngineFromApproveYAML(t, opts, approveYAML)
}

func buildEngineFromApproveYAML(t *testing.T, opts Options, yamlSrc string) statemachine.NodeFn {
	t.Helper()
	eng, err := statemachine.LoadBytes([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	agentReg := agents.New()
	registerAgentDispatchers(agentReg, nil)
	eng.AgentFn = agentReg.Lookup
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	wrapAgentDispatchers(eng, opts, nil, nil)
	return eng.Processes["approve"].Nodes["ASK_HUMAN"].Fn
}

func TestClaudeRunDispatch_NoStructuredOutputIsNoOp(t *testing.T) {
	// Agents that emit no structured output via the JSONL channel must
	// still complete cleanly at the dispatcher level — downstream
	// validate-outputs-and-scopes is what fires missing-output (with
	// proper diagnostics) if required keys are absent.
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	fn := buildEngine(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}))

	ctx := newCtxWithIssue()
	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if v := ctx.Get("test-names"); v != nil {
		t.Errorf("test-names should be unset, got %v", v)
	}
}

// ---------------------------------------------------------------------------
// fixChangedFiles precedence (plan 20260527-1536)
// ---------------------------------------------------------------------------

func TestFixChangedFiles_SnapshotStashAgents_PreferStash(t *testing.T) {
	// For fix-scope-diff, fix-unexpected-failing-tests, and
	// fix-unexpected-passing-tests, validateOutputsAndScopes has already
	// stashed the per-phase snapshot delta at ctx.State["phase-changed-files"].
	// fixChangedFiles must read the stash without shelling out to
	// `git status --porcelain` (so the rendered ${changed-files} block
	// reflects this phase's edits, not the working-tree state at
	// dispatch time).
	const stash = "in/scope/Edit.go\nin/scope/Other.go"
	// Point repoPath at a non-existent directory so any accidental
	// fallthrough to the live `git status` shell-out would fail with err
	// != nil and return "" — which the assertion below catches.
	bogus := filepath.Join(t.TempDir(), "not-a-repo")
	for _, agent := range []string{
		"fix-scope-diff",
		"fix-unexpected-failing-tests",
		"fix-unexpected-passing-tests",
		"characterization-test-fixer",
	} {
		t.Run(agent, func(t *testing.T) {
			ctx := statemachine.NewContext()
			ctx.Set("phase-changed-files", stash)
			got := fixChangedFiles(ctx, agent, bogus)
			if got != stash {
				t.Errorf("fixChangedFiles(%q): got %q, want stash %q", agent, got, stash)
			}
		})
	}
}

func TestFixChangedFiles_SnapshotStashAgents_FallBackWhenStashEmpty(t *testing.T) {
	// When the stash is absent (e.g. a test seam that bypassed
	// validateOutputsAndScopes), the three snapshot-stash agents fall
	// back to the live `git status --porcelain` shell-out. Pointing
	// repoPath at a non-repo directory forces the shell-out to fail,
	// which exercises the defensive empty-string return path. The
	// production stash should always be present after Item 3 lands.
	bogus := filepath.Join(t.TempDir(), "not-a-repo")
	for _, agent := range []string{
		"fix-scope-diff",
		"fix-unexpected-failing-tests",
		"fix-unexpected-passing-tests",
	} {
		t.Run(agent, func(t *testing.T) {
			ctx := statemachine.NewContext()
			// Deliberately do NOT set phase-changed-files.
			got := fixChangedFiles(ctx, agent, bogus)
			if got != "" {
				t.Errorf("fixChangedFiles(%q) with no stash + bogus repo: got %q, want %q", agent, got, "")
			}
		})
	}
}

func TestFixChangedFiles_CommandFailureAgents_IgnoreStash(t *testing.T) {
	// fix-command-failed and fix-missing-output have no pre-WRITE
	// snapshot — runCommand IS the executor for command-failed, and
	// fix-missing-output may fire before any working-tree change exists.
	// They must always take the live shell-out path even when an
	// upstream agent happens to have left phase-changed-files in
	// state (e.g. a re-wiring that interleaves dispatches).
	bogus := filepath.Join(t.TempDir(), "not-a-repo")
	for _, agent := range []string{"fix-command-failed", "fix-missing-output"} {
		t.Run(agent, func(t *testing.T) {
			ctx := statemachine.NewContext()
			ctx.Set("phase-changed-files", "leftover/from/upstream.go")
			got := fixChangedFiles(ctx, agent, bogus)
			// Live shell-out against a non-repo returns "" — the stash
			// must NOT be read on this branch.
			if got != "" {
				t.Errorf("fixChangedFiles(%q): expected stash to be ignored (live shell-out only), got %q", agent, got)
			}
		})
	}
}

func TestFixChangedFiles_UnknownAgent_ReturnsEmpty(t *testing.T) {
	// fixChangedFiles is only consulted for the five fix-* agents whose
	// prompts reference ${changed-files}. Every other agent name —
	// including writing-agent MID names that legitimately reach the
	// dispatcher — must return "" without consulting the stash or
	// shelling out.
	ctx := statemachine.NewContext()
	ctx.Set("phase-changed-files", "should/be/ignored.go")
	if got := fixChangedFiles(ctx, "write-acceptance-tests", t.TempDir()); got != "" {
		t.Errorf("fixChangedFiles(write-acceptance-tests): got %q, want %q", got, "")
	}
}

func TestClaudeRunDispatch_NoDeclaredOutputs_ClearsStaleOutputFilePath(t *testing.T) {
	// Regression: each agent dispatch must own the output-file-path
	// stash. Previously the dispatcher only set the key when the MID
	// declared outputs; the no-outputs branch left whatever the prior
	// agent stashed. The next validate-outputs-and-scopes would re-read
	// that stale JSONL with this MID's empty declared list, fall through
	// coerceJSONOutputValue's default branch, and clobber typed state
	// keys ([]string → []any). Symptom in the wild: --test='[A B]' on
	// the second verify-tests call because []string{"A","B"} got
	// re-decoded as []any{"A","B"} and rendered via fmt.Sprint.
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	fn := buildEngine(t, newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake}))

	ctx := newCtxWithIssue()
	ctx.Set("output-file-path", "/tmp/prior-agent.outputs.jsonl")
	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if got, _ := ctx.Get("output-file-path").(string); got != "" {
		t.Errorf("output-file-path: got %q, want \"\" (dispatcher must clear stale stash when MID declares no outputs)", got)
	}
}

func TestClaudeRunDispatch_ScopedAgentWithoutDeclaredOutputs_SeedsEnvelopeChannel(t *testing.T) {
	// Plan 20260606-1539: the scope-exception envelope is seeded for every
	// dispatch with a non-`none` scope, regardless of category — so
	// refactor-tests (test-agent) and the two fix-unexpected-*-tests agents
	// (human) raise the clean STOP_SCOPE_VIOLATION halt, not just the
	// system-agent MIDs. write-acceptance-tests in minimalYAML has a real
	// write: scope and declares no flag outputs, so it stands in for any
	// such MID; the category param must not change the outcome. The
	// dispatcher seeds the per-dispatch JSONL path AND a write-time
	// allow-list spec with the envelope keys; without it, `gh optivem
	// output write scope-exception-files=...` refuses with "no outputs
	// declared for this agent".
	//
	// Force a TTY so the "human" category dispatches (interactive) rather than
	// yielding to pending-human — this test is about envelope seeding, not the
	// no-TTY yield (plan 20260615-1845 Step 1, covered by its own test).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	for _, category := range []string{"test-agent", "system-agent", "human"} {
		t.Run(category, func(t *testing.T) {
			testScopedEnvelopeSeeding(t, category)
		})
	}
}

func testScopedEnvelopeSeeding(t *testing.T, category string) {
	t.Helper()
	tmpRepo := t.TempDir()
	rs := &runState{runTimestamp: "20260528-150000", repoPath: tmpRepo}
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	opts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	opts.RepoPath = tmpRepo
	fn := buildEngineWithRunState(t, opts, defaultTestConfig(), rs)

	ctx := newCtxWithIssue()
	// category no longer gates the envelope — only the non-`none`
	// scope does. Vary it to prove category-independence.
	ctx.Params["category"] = category

	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if len(claudeFake.calls) != 1 {
		t.Fatalf("want 1 runner call, got %d", len(claudeFake.calls))
	}
	gotFile := claudeFake.calls[0].OutputFilePath
	wantFile := filepath.Join(tmpRepo, ".gh-optivem", "runs", "20260528-150000", "001-acceptance-test-writer.outputs.jsonl")
	if gotFile != wantFile {
		t.Errorf("OutputFilePath: got %q, want %q", gotFile, wantFile)
	}
	gotKeys := claudeFake.calls[0].OutputKeysSpec
	wantKeys := "scope-exception-files:string-list,scope-exception-reason:string"
	if gotKeys != wantKeys {
		t.Errorf("OutputKeysSpec: got %q, want %q", gotKeys, wantKeys)
	}
	if got, _ := ctx.Get("output-file-path").(string); got != gotFile {
		t.Errorf("output-file-path stash: got %q, want %q (validate-outputs-and-scopes must read the same path)", got, gotFile)
	}
}

func TestClaudeRunDispatch_ScopeNoneDispatch_DoesNotSeedEnvelope(t *testing.T) {
	// Plan 20260606-1539: a `scope: none` dispatch (refine-acceptance-criteria)
	// declares no read/write contract, so it has nothing to violate and stays
	// exempt — the envelope channel is NOT wired and GH_OPTIVEM_OUTPUT_* stay
	// unset. This is the one tier the scope-based gate still excludes.
	//
	// Force a TTY so the category:human dispatch is interactive rather than
	// yielding to pending-human (plan 20260615-1845 Step 1, tested separately).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	tmpRepo := t.TempDir()
	rs := &runState{runTimestamp: "20260528-150000", repoPath: tmpRepo}
	gitFake := &fakeGit{
		out: [][]byte{
			[]byte("aaaaaaa1\n"),
			[]byte("aaaaaaa1\n"),
		},
	}
	claudeFake := &fakeClaude{}
	opts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	opts.RepoPath = tmpRepo
	// Dispatch the real scope: none agent (acceptance-criteria-preparer) so the
	// rendered prompt omits the load-bearing ${scope-block} the writer body
	// carries; the MID-scope lookup (task-name) is repointed to match below.
	yamlSrc := strings.Replace(minimalYAML, "agent: acceptance-test-writer", "agent: acceptance-criteria-preparer", 1)
	fn := buildEngineWithRunStateYAML(t, opts, defaultTestConfig(), rs, yamlSrc)

	ctx := newCtxWithIssue()
	// Point the scope lookup (scopeKey = task-name) at the scope: none MID.
	ctx.Params["task-name"] = "refine-acceptance-criteria"
	ctx.Params["category"] = "human"
	// acceptance-criteria-preparer's body references ${parsed-concepts}
	// (load-bearing); parse-ticket seeds it in production.
	ctx.Set("parsed_concepts", "- placeholder concept")

	out := fn(ctx)
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}
	if got := claudeFake.calls[0].OutputFilePath; got != "" {
		t.Errorf("OutputFilePath: got %q, want \"\" (scope: none → channel unwired)", got)
	}
	if got := claudeFake.calls[0].OutputKeysSpec; got != "" {
		t.Errorf("OutputKeysSpec: got %q, want \"\"", got)
	}
}

// A process file that names a renamed agent's old name still binds
// (optivem/gh-optivem#569).
func TestRegisterAgentDispatchers_RenamedAgents(t *testing.T) {
	reg := agents.New()
	registerAgentDispatchers(reg, nil)
	for old := range agents.RenamedAgents {
		if reg.Lookup(old) == nil {
			t.Errorf("the old name %q is not registered", old)
		}
	}
}

// buildEngineWithRunState is buildEngine + a real runState so dispatchPaths
// emits non-empty per-dispatch paths. Used by tests that exercise the
// outputs-channel wiring (plan 20260528-1150).
func buildEngineWithRunState(t *testing.T, opts Options, cfg *projectconfig.Config, rs *runState) statemachine.NodeFn {
	t.Helper()
	return buildEngineWithRunStateYAML(t, opts, cfg, rs, minimalYAML)
}

// buildEngineWithRunStateYAML is buildEngineWithRunState over a caller-supplied
// YAML, for tests that need the main user-task to dispatch a different agent
// (e.g. the scope: none acceptance-criteria-preparer, whose prompt body omits
// the load-bearing ${scope-block}).
func buildEngineWithRunStateYAML(t *testing.T, opts Options, cfg *projectconfig.Config, rs *runState, yamlSrc string) statemachine.NodeFn {
	t.Helper()
	eng, err := statemachine.LoadBytes([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("LoadBytes: %v", err)
	}
	agentReg := agents.New()
	registerAgentDispatchers(agentReg, nil)
	eng.AgentFn = agentReg.Lookup
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	wrapAgentDispatchers(eng, opts, cfg, rs)
	return eng.Processes["main"].Nodes["AT_RED_TEST"].Fn
}

// ---------------------------------------------------------------------------
// runState.printAgentSummary + dispatchRecord capture
// ---------------------------------------------------------------------------

// TestPrintAgentSummary_EmptyRecordsIsNoOp confirms the summary doesn't
// emit a stray header / table when no agents ran. nil rs is also a no-op
// (mirrors the dispatchPaths nil contract).
func TestPrintAgentSummary_EmptyRecordsIsNoOp(t *testing.T) {
	var buf bytes.Buffer
	rs := &runState{}
	rs.printAgentSummary(&buf)
	if buf.Len() != 0 {
		t.Errorf("empty records must produce no output, got:\n%s", buf.String())
	}

	var nilRS *runState
	var buf2 bytes.Buffer
	nilRS.printAgentSummary(&buf2)
	if buf2.Len() != 0 {
		t.Errorf("nil runState must produce no output, got:\n%s", buf2.String())
	}
}

// TestPrintAgentSummary_WithUsage_RendersTotals seeds two synthetic
// records with populated *TokenUsage and asserts each row shows input,
// cache-read, cache-write and output tokens separately, the totals row sums
// them and the cost, and the cost column is labelled as the notional API
// price (optivem/gh-optivem#125).
func TestPrintAgentSummary_WithUsage_RendersTotals(t *testing.T) {
	rs := &runState{}
	rs.appendRecord(dispatchRecord{
		agent:   "classify-ticket-subtype",
		model:   "sonnet",
		effort:  "medium",
		elapsed: 12 * time.Second,
		usage: &clauderun.TokenUsage{
			// input 2.0k, cache-rd 100.0k, cache-wr 500, out 300.
			InputTokens: 2000, CacheCreationInputTokens: 500,
			CacheReadInputTokens: 100000, OutputTokens: 300, TotalCostUSD: 0.04,
		},
	})
	rs.appendRecord(dispatchRecord{
		agent:   "write-acceptance-tests",
		model:   "opus",
		effort:  "high",
		elapsed: 2*time.Minute + 31*time.Second,
		usage: &clauderun.TokenUsage{
			// input 28.0k, no cache (renders "0").
			InputTokens: 28000, OutputTokens: 4100, TotalCostUSD: 0.71,
		},
	})

	var buf bytes.Buffer
	rs.printAgentSummary(&buf)
	got := buf.String()

	wantSubstrings := []string{
		"=== Agent summary ===",
		"classify-ticket-subtype",
		"write-acceptance-tests",
		"sonnet",
		"opus",
		"medium",
		"high",
		"12s",
		"2m31s",
		// per-row buckets.
		"12s      2.0k    100.0k       500       300     $0.04",
		"2m31s     28.0k         0         0      4.1k     $0.71",
		// totals: 12s + 2m31s = 2m43s; input 30.0k; cache-rd 100.0k;
		// cache-wr 500; out 4.4k; cost 0.04+0.71 = $0.75.
		"totals     2m43s     30.0k    100.0k       500      4.4k     $0.75",
		"notional Anthropic API price",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q; got:\n%s", want, got)
		}
	}
	// Header columns must be present so the operator can tell what each
	// number means.
	for _, want := range []string{"agent", "model", "effort", "elapsed", "input", "cache-rd", "cache-wr", "out", "api-cost"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing header %q; got:\n%s", want, got)
		}
	}
}

// TestPrintAgentSummary_AttemptSuffix pins the loop-attempt labelling
// (plan 20260616-0649): a looped dispatch (attemptMax > 0) gets an
// ` (attempt N/M)` suffix on the agent column so two passes of one fix
// loop read as one loop, not two strangers — while a single-pass
// dispatch (attemptMax == 0) renders the bare agent name with no suffix.
func TestPrintAgentSummary_AttemptSuffix(t *testing.T) {
	rs := &runState{}
	// Two passes of one fixer loop.
	rs.appendRecord(dispatchRecord{
		agent: "command-failed-fixer", model: "opus", effort: "high",
		elapsed: 30 * time.Second, attemptNumber: 1, attemptMax: 2,
	})
	rs.appendRecord(dispatchRecord{
		agent: "command-failed-fixer", model: "opus", effort: "high",
		elapsed: 25 * time.Second, attemptNumber: 2, attemptMax: 2,
	})
	// A single-pass, non-looped dispatch.
	rs.appendRecord(dispatchRecord{
		agent: "acceptance-test-writer", model: "opus", effort: "high",
		elapsed: 1 * time.Minute,
	})

	var buf bytes.Buffer
	rs.printAgentSummary(&buf)
	got := buf.String()

	for _, want := range []string{
		"command-failed-fixer (attempt 1/2)",
		"command-failed-fixer (attempt 2/2)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing looped label %q; got:\n%s", want, got)
		}
	}
	// The single-pass row must NOT acquire a suffix.
	if strings.Contains(got, "acceptance-test-writer (attempt") {
		t.Errorf("single-pass dispatch wrongly got an attempt suffix; got:\n%s", got)
	}
}

// TestPrintAgentSummary_NoUsage_RendersDashesAndFootnote covers the
// interactive-mode path: usage is nil for every dispatch, so fresh /
// cached / out / cost render as "—" and the footnote explains why.
// Elapsed totals still sum normally — wall-time is available in both modes.
func TestPrintAgentSummary_NoUsage_RendersDashesAndFootnote(t *testing.T) {
	rs := &runState{}
	rs.appendRecord(dispatchRecord{
		agent: "a", model: "sonnet", effort: "low", elapsed: 5 * time.Second,
	})
	rs.appendRecord(dispatchRecord{
		agent: "b", model: "opus", effort: "high", elapsed: 10 * time.Second,
	})

	var buf bytes.Buffer
	rs.printAgentSummary(&buf)
	got := buf.String()

	if !strings.Contains(got, "—") {
		t.Errorf("no-usage rows must render fresh/cached/out/cost as em-dash; got:\n%s", got)
	}
	if !strings.Contains(got, "headless-only") {
		t.Errorf("no-usage path must surface footnote explaining headless-only capture; got:\n%s", got)
	}
	if !strings.Contains(got, "15s") {
		t.Errorf("totals row must still sum wall time (5s+10s=15s); got:\n%s", got)
	}
}

// TestPrintAgentSummary_FailedDispatch_HasMarker confirms failed rows
// get a "✗" prefix so the operator can spot which dispatch burned
// tokens without producing work.
func TestPrintAgentSummary_FailedDispatch_HasMarker(t *testing.T) {
	rs := &runState{}
	rs.appendRecord(dispatchRecord{
		agent: "system-implementer", model: "opus", effort: "max",
		elapsed: 30 * time.Second,
		err:     errors.New("rate limit"),
	})
	var buf bytes.Buffer
	rs.printAgentSummary(&buf)
	got := buf.String()

	if !strings.Contains(got, "✗ system-implementer") {
		t.Errorf("failed row must carry ✗ marker; got:\n%s", got)
	}
}

// TestClaudeRunDispatch_AppendsRecordWithRunResult is the wiring test:
// drive the real dispatcher with a fakeClaude that returns a populated
// RunResult, then assert the runState recorded the agent / model / effort
// / elapsed / usage tuple. Failure of this test means the dispatcher
// reverted to discarding the result.
func TestClaudeRunDispatch_AppendsRecordWithRunResult(t *testing.T) {
	oldNow := nowFn
	defer func() { nowFn = oldNow }()
	calls := 0
	nowFn = func() time.Time {
		calls++
		if calls == 1 {
			return time.Unix(1_700_000_000, 0)
		}
		return time.Unix(1_700_000_017, 0) // +17s
	}

	usage := &clauderun.TokenUsage{
		InputTokens:  12000,
		OutputTokens: 1800,
		TotalCostUSD: 0.18,
	}
	claudeFake := &fakeClaude{result: clauderun.RunResult{Usage: usage}}
	gitFake := &fakeGit{out: [][]byte{[]byte("aaaa\n"), []byte("aaaa\n")}}
	opts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	opts.Stdout = io.Discard

	rs := &runState{runTimestamp: "20260528-150000", repoPath: t.TempDir()}
	fn := buildEngineWithRunState(t, opts, defaultTestConfig(), rs)

	out := fn(newCtxWithIssue())
	if out.Err != nil {
		t.Fatalf("dispatch: %v", out.Err)
	}

	records := rs.snapshotRecords()
	if len(records) != 1 {
		t.Fatalf("want 1 recorded dispatch, got %d", len(records))
	}
	r := records[0]
	if r.agent != "acceptance-test-writer" {
		t.Errorf("agent: got %q, want %q", r.agent, "acceptance-test-writer")
	}
	if r.elapsed != 17*time.Second {
		t.Errorf("elapsed: got %v, want 17s", r.elapsed)
	}
	if r.usage == nil || r.usage.InputTokens != 12000 || r.usage.OutputTokens != 1800 {
		t.Errorf("usage not captured: got %+v", r.usage)
	}
	if r.err != nil {
		t.Errorf("err on clean dispatch: got %v, want nil", r.err)
	}
}

// TestClaudeRunDispatch_AppendsRecordOnFailure confirms the dispatcher
// still records the row when clauderun returns an error — partial runs
// during fix-loop debugging are exactly when the operator needs to see
// what ran. Mirrors the per-dispatch banner's "always print" policy.
func TestClaudeRunDispatch_AppendsRecordOnFailure(t *testing.T) {
	oldNow := nowFn
	defer func() { nowFn = oldNow }()
	calls := 0
	nowFn = func() time.Time {
		calls++
		if calls == 1 {
			return time.Unix(1_700_000_000, 0)
		}
		return time.Unix(1_700_000_003, 0)
	}

	bustErr := errors.New("subprocess exited 1")
	claudeFake := &fakeClaude{err: bustErr}
	gitFake := &fakeGit{out: [][]byte{[]byte("aaaa\n")}}
	opts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: gitFake})
	opts.Stdout = io.Discard

	rs := &runState{runTimestamp: "20260528-150000", repoPath: t.TempDir()}
	fn := buildEngineWithRunState(t, opts, defaultTestConfig(), rs)

	out := fn(newCtxWithIssue())
	if out.Err == nil {
		t.Fatalf("want dispatch err to surface, got nil")
	}

	records := rs.snapshotRecords()
	if len(records) != 1 {
		t.Fatalf("want 1 recorded dispatch on failure, got %d", len(records))
	}
	if records[0].err == nil {
		t.Errorf("recorded row must carry the dispatch err for summary marker; got nil")
	}
}

// ---------------------------------------------------------------------------
// Run digest verdict capture + summary.md emission (items 1 + 3)
// ---------------------------------------------------------------------------

// TestRunState_SetResult covers the verdict-capture primitive: setResult
// stamps the run error, and a nil runState is a safe no-op.
func TestRunState_SetResult(t *testing.T) {
	rs := &runState{}
	if rs.result != nil {
		t.Fatalf("fresh runState must have nil result, got %v", rs.result)
	}
	bust := errors.New("run busted")
	rs.setResult(bust)
	if rs.result != bust {
		t.Errorf("setResult: got %v, want %v", rs.result, bust)
	}

	var nilRS *runState
	nilRS.setResult(bust) // must not panic
}

// manualSmokeYAML is a single-node manual-agents flow (human user-task):
// no clauderun call, no board call. Stdin "y\n" approves the STOP and the
// walk succeeds; "n\n" aborts and RunProcess returns an "aborted" error —
// the two verdicts the digest must stamp.
const manualSmokeYAML = `
processes:
  main:
    name: "Main"
    start: STOP
    nodes:
      - id: STOP
        type: user-task
        agent: human
        name: smoke
    sequence-flows: []
`

// runDigestForSmoke drives Run end-to-end over manualSmokeYAML in a temp
// repo and returns the rendered summary.md plus the error Run returned.
func runDigestForSmoke(t *testing.T, stdin string) (digest string, runErr error) {
	t.Helper()
	// The smoke flow's STOP node is a human user-task; force a TTY so it runs
	// the interactive y/n path rather than yielding to pending-human (the
	// no-TTY yield is covered by TestEmbeddedDriver / the dispatcher tests).
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	oldNow := nowFn
	defer func() { nowFn = oldNow }()
	nowFn = func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }

	repo := t.TempDir()
	yamlPath := filepath.Join(repo, "smoke-flow.yaml")
	if err := os.WriteFile(yamlPath, []byte(manualSmokeYAML), 0o644); err != nil {
		t.Fatalf("write smoke YAML: %v", err)
	}

	runErr = Run(context.Background(), Options{
		YAMLPath:     yamlPath,
		RepoPath:     repo,
		ManualAgents: true,
		Stdout:       io.Discard,
		Stderr:       io.Discard,
		Stdin:        strings.NewReader(stdin),
	})

	runTs := time.Unix(1_700_000_000, 0).UTC().Format("20060102-150405")
	digestPath := filepath.Join(repo, ".gh-optivem", "runs", runTs, "summary.md")
	body, err := os.ReadFile(digestPath)
	if err != nil {
		t.Fatalf("expected summary.md at %s: %v", digestPath, err)
	}
	return string(body), runErr
}

// TestRun_WritesRunDigest_Succeeded asserts a clean run emits summary.md
// with the ✅ verdict line.
func TestRun_WritesRunDigest_Succeeded(t *testing.T) {
	digest, err := runDigestForSmoke(t, "y\n")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(digest, "**Result:** ✅ succeeded") {
		t.Errorf("succeeded run digest missing verdict line; got:\n%s", digest)
	}
}

// TestRun_WritesRunDigest_Failed asserts an aborted run still emits
// summary.md and stamps the ❌ verdict carrying the engine error.
func TestRun_WritesRunDigest_Failed(t *testing.T) {
	digest, err := runDigestForSmoke(t, "n\n")
	if err == nil {
		t.Fatalf("expected aborted run to return an error")
	}
	if !strings.Contains(digest, "**Result:** ❌ failed:") {
		t.Errorf("failed run digest missing ❌ verdict line; got:\n%s", digest)
	}
	if !strings.Contains(digest, err.Error()) {
		t.Errorf("failed verdict must carry the run error %q; got:\n%s", err.Error(), digest)
	}
}

// ---------------------------------------------------------------------------
// Durable run-history archive (KeepRunHistory)
// ---------------------------------------------------------------------------

// isolateUserState points userstate.Dir at a temp dir on every OS and
// returns the per-run history dir Run will use for the smoke timestamp.
func isolateUserState(t *testing.T) (historyRoot, historyRunDir string) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("XDG_STATE_HOME", base)
	historyRoot = filepath.Join(base, "gh-optivem", "runs")
	runTs := time.Unix(1_700_000_000, 0).UTC().Format("20060102-150405")
	return historyRoot, filepath.Join(historyRoot, fmt.Sprintf("%s-%d", runTs, os.Getpid()))
}

// runSmokeWithHistory drives Run over manualSmokeYAML with the durable
// archive enabled and returns the repo-local run dir plus captured stderr.
func runSmokeWithHistory(t *testing.T, keep int) (repoRunDir string, stderr string, runErr error) {
	t.Helper()
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()
	oldNow := nowFn
	defer func() { nowFn = oldNow }()
	nowFn = func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }

	repo := t.TempDir()
	yamlPath := filepath.Join(repo, "smoke-flow.yaml")
	if err := os.WriteFile(yamlPath, []byte(manualSmokeYAML), 0o644); err != nil {
		t.Fatalf("write smoke YAML: %v", err)
	}
	var errBuf bytes.Buffer
	runErr = Run(context.Background(), Options{
		YAMLPath:       yamlPath,
		RepoPath:       repo,
		ManualAgents:   true,
		KeepRunHistory: keep,
		Stdout:         io.Discard,
		Stderr:         &errBuf,
		Stdin:          strings.NewReader("y\n"),
	})
	runTs := time.Unix(1_700_000_000, 0).UTC().Format("20060102-150405")
	return filepath.Join(repo, ".gh-optivem", "runs", runTs), errBuf.String(), runErr
}

// TestRun_MirrorsRunArtifactsToHistory asserts the aggregate artifacts land
// in BOTH the repo-local run dir and the durable history dir, byte-equal,
// and that per-agent files are not mirrored.
func TestRun_MirrorsRunArtifactsToHistory(t *testing.T) {
	_, historyRunDir := isolateUserState(t)
	repoRunDir, _, err := runSmokeWithHistory(t, 100)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, name := range []string{"summary.md", "flow.txt"} {
		local, err := os.ReadFile(filepath.Join(repoRunDir, name))
		if err != nil {
			t.Fatalf("repo-local %s missing: %v", name, err)
		}
		durable, err := os.ReadFile(filepath.Join(historyRunDir, name))
		if err != nil {
			t.Fatalf("durable %s missing: %v", name, err)
		}
		if !bytes.Equal(local, durable) {
			t.Errorf("%s: durable copy differs from repo-local copy", name)
		}
	}
	entries, _ := os.ReadDir(historyRunDir)
	allowed := map[string]bool{}
	for _, n := range durableRunArtifacts {
		allowed[n] = true
	}
	for _, e := range entries {
		if !allowed[e.Name()] {
			t.Errorf("unexpected file mirrored to history: %s", e.Name())
		}
	}
}

// TestRun_HistoryDisabledByDefault asserts KeepRunHistory=0 writes nothing
// to the user state dir.
func TestRun_HistoryDisabledByDefault(t *testing.T) {
	historyRoot, _ := isolateUserState(t)
	if _, _, err := runSmokeWithHistory(t, 0); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(historyRoot); !os.IsNotExist(err) {
		t.Errorf("KeepRunHistory=0 must not create %s (stat err: %v)", historyRoot, err)
	}
}

// TestRun_HistoryMirrorFailureIsWarning asserts a durable-side write failure
// warns to stderr and never fails the run.
func TestRun_HistoryMirrorFailureIsWarning(t *testing.T) {
	_, historyRunDir := isolateUserState(t)
	// A regular file squatting on the history run dir path makes MkdirAll fail.
	if err := os.MkdirAll(filepath.Dir(historyRunDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(historyRunDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runSmokeWithHistory(t, 100)
	if err != nil {
		t.Fatalf("durable mirror failure must not fail the run, got: %v", err)
	}
	if !strings.Contains(stderr, "mirror run artifacts") {
		t.Errorf("expected mirror warning on stderr, got:\n%s", stderr)
	}
}

// TestPruneRunHistory_HonoursCapAndSkipsPidMarkers asserts the durable
// prune keeps keep-1 newest dirs and never removes a dir holding a *.pid
// marker, regardless of age.
func TestPruneRunHistory_HonoursCapAndSkipsPidMarkers(t *testing.T) {
	root := t.TempDir()
	names := []string{"r1-1", "r2-2", "r3-3", "r4-4", "r5-5"}
	for i, n := range names {
		p := filepath.Join(root, n)
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if n == "r1-1" {
			// Oldest dir holds an orphan PID marker — must survive.
			if err := os.WriteFile(filepath.Join(p, "001-agent.pid"), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		ts := time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	pruneRunHistory(root, 3, io.Discard)

	entries, _ := os.ReadDir(root)
	got := map[string]bool{}
	for _, e := range entries {
		got[e.Name()] = true
	}
	want := map[string]bool{"r1-1": true, "r4-4": true, "r5-5": true}
	if len(got) != len(want) {
		t.Fatalf("after prune got %v, want %v", got, want)
	}
	for n := range want {
		if !got[n] {
			t.Errorf("expected %q to remain", n)
		}
	}
}

// TestResolveDispatchModel pins the optional later-channel model override: an
// agent that declares model-later-channel runs on it for common:false
// (later-channel, adapter-delta-only) dispatches, hard-gated by the
// acceptance-${channel} suite, and on its frontmatter model otherwise. An agent
// with no override (the default) keeps its frontmatter model on every channel.
func TestResolveDispatchModel(t *testing.T) {
	tests := []struct {
		name   string
		tuning agents.Tuning
		params map[string]string
		want   string
	}{
		{
			name:   "later channel uses the override",
			tuning: agents.Tuning{Model: "opus", ModelLaterChannel: "sonnet"},
			params: map[string]string{"common": "false"},
			want:   "sonnet",
		},
		{
			name:   "first channel keeps frontmatter model",
			tuning: agents.Tuning{Model: "opus", ModelLaterChannel: "sonnet"},
			params: map[string]string{"common": "true"},
			want:   "opus",
		},
		{
			name:   "common absent keeps frontmatter model (no silent downgrade)",
			tuning: agents.Tuning{Model: "opus", ModelLaterChannel: "sonnet"},
			params: map[string]string{},
			want:   "opus",
		},
		{
			name:   "no override declared keeps frontmatter model on later channel",
			tuning: agents.Tuning{Model: "opus"},
			params: map[string]string{"common": "false"},
			want:   "opus",
		},
		{
			name:   "empty frontmatter model preserved when no override applies",
			tuning: agents.Tuning{},
			params: map[string]string{"common": "false"},
			want:   "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveDispatchModel(tt.tuning, tt.params); got != tt.want {
				t.Errorf("resolveDispatchModel(%+v, %v) = %q; want %q",
					tt.tuning, tt.params, got, tt.want)
			}
		})
	}
}

// TestResolveSystemSurface pins the channel→tier mapping the driver uses to
// fill ${system-surface} (plan 20260619-1120 A1). The unknown-channel and
// non-monolith/multitier rows assert the fail-fast contract: ok=false so the
// caller leaves the placeholder unfilled rather than substituting "".
func TestResolveSystemSurface(t *testing.T) {
	monolith := &projectconfig.Config{
		System: projectconfig.System{
			Architecture: projectconfig.ArchMonolith,
			Path:         "system",
		},
	}
	multitier := &projectconfig.Config{
		System: projectconfig.System{
			Architecture: projectconfig.ArchMultitier,
			Backend:      projectconfig.TierSpec{Path: "backend"},
			Frontend:     projectconfig.TierSpec{Path: "frontend"},
		},
	}
	microservices := &projectconfig.Config{
		System: projectconfig.System{Architecture: projectconfig.ArchMicroservices},
	}

	tests := []struct {
		name    string
		cfg     *projectconfig.Config
		channel string
		want    string
		wantOK  bool
	}{
		{name: "monolith any channel → system path", cfg: monolith, channel: "api", want: "system", wantOK: true},
		{name: "monolith no channel → system path", cfg: monolith, channel: "", want: "system", wantOK: true},
		{name: "multitier api → backend", cfg: multitier, channel: "api", want: "backend", wantOK: true},
		{name: "multitier ui → frontend", cfg: multitier, channel: "ui", want: "frontend", wantOK: true},
		{name: "multitier whole-system → both tiers", cfg: multitier, channel: "", want: "backend/ and frontend/", wantOK: true},
		{name: "multitier unknown channel → unfilled", cfg: multitier, channel: "mobile", want: "", wantOK: false},
		{name: "microservices → unfilled (out of scope)", cfg: microservices, channel: "api", want: "", wantOK: false},
		{name: "nil cfg → unfilled", cfg: nil, channel: "api", want: "", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := resolveSystemSurface(tt.cfg, tt.channel)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("resolveSystemSurface(%v, %q) = (%q, %v); want (%q, %v)",
					tt.cfg, tt.channel, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// TestPrimaryLanguage_FromSystemTestLang pins that ${language} is seeded
// from system-test.lang for every architecture: the system language is
// informational for ATDD, so an unrecognized value there (e.g. "php")
// never reaches a per-language lookup.
func TestPrimaryLanguage_FromSystemTestLang(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  *projectconfig.Config
		want string
	}{
		{"nil config", nil, ""},
		{"monolith php system", &projectconfig.Config{
			System:     projectconfig.System{Architecture: projectconfig.ArchMonolith, Path: "src", Repo: "acme/legacy", Lang: "php"},
			SystemTest: projectconfig.TierSpec{Path: "system-test", Repo: "acme/legacy", Lang: projectconfig.LangTypescript},
		}, projectconfig.LangTypescript},
		{"monolith empty system lang", &projectconfig.Config{
			System:     projectconfig.System{Architecture: projectconfig.ArchMonolith, Path: "src", Repo: "acme/legacy"},
			SystemTest: projectconfig.TierSpec{Path: "system-test", Repo: "acme/legacy", Lang: projectconfig.LangJava},
		}, projectconfig.LangJava},
		{"multitier php backend", &projectconfig.Config{
			System: projectconfig.System{
				Architecture: projectconfig.ArchMultitier,
				Backend:      projectconfig.TierSpec{Path: "be", Repo: "acme/x", Lang: "php"},
				Frontend:     projectconfig.TierSpec{Path: "fe", Repo: "acme/x", Lang: projectconfig.LangTypescript},
			},
			SystemTest: projectconfig.TierSpec{Path: "st", Repo: "acme/x", Lang: projectconfig.LangDotnet},
		}, projectconfig.LangDotnet},
		{"microservices", &projectconfig.Config{
			System:     projectconfig.System{Architecture: projectconfig.ArchMicroservices},
			SystemTest: projectconfig.TierSpec{Path: "st", Repo: "acme/x", Lang: projectconfig.LangJava},
		}, projectconfig.LangJava},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := primaryLanguage(tc.cfg); got != tc.want {
				t.Errorf("primaryLanguage = %q, want %q", got, tc.want)
			}
			if tc.cfg == nil {
				return
			}
			sCtx := statemachine.NewContext()
			seedScopeState(sCtx, tc.cfg)
			if got := sCtx.GetString("language"); got != tc.want {
				t.Errorf("seeded ${language} = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPrintSystemLayout_EmptyLangShowsPlaceholder pins that the config
// banner renders an unset system lang as "-" rather than an empty slot.
func TestPrintSystemLayout_EmptyLangShowsPlaceholder(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	printSystemLayout(&buf, &projectconfig.Config{
		System: projectconfig.System{Architecture: projectconfig.ArchMonolith, Path: "src", Repo: "acme/legacy"},
	})
	if want := "src (lang: -, repo: acme/legacy)"; !strings.Contains(buf.String(), want) {
		t.Errorf("banner = %q, want it to contain %q", buf.String(), want)
	}
}

// #182: a category:human agent in a headless run ends needs-approval naming the
// agent, even with a TTY on stdin: it must not launch the interactive TUI.
func TestClaudeRunDispatch_HumanCategoryHeadlessWithTTYYields(t *testing.T) {
	prevTTY := stdinIsTTYFn
	stdinIsTTYFn = func() bool { return true }
	defer func() { stdinIsTTYFn = prevTTY }()

	claudeFake := &fakeClaude{}
	driverOpts := newDriverOpts(clauderun.Deps{Claude: claudeFake, Git: &fakeGit{}})
	driverOpts.Headless = true
	fn := buildEngine(t, driverOpts)

	ctx := newCtxWithIssue()
	ctx.Params["category"] = "human"
	out := fn(ctx)
	var pending *PendingHumanError
	if !errors.As(out.Err, &pending) || pending.Gate == "" {
		t.Fatalf("expected PendingHumanError naming the agent, got %v", out.Err)
	}
	if len(claudeFake.calls) != 0 {
		t.Errorf("claude must not be launched, got %d calls", len(claudeFake.calls))
	}
}

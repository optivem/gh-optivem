package orchestrate

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

func TestRun_TheContractCycleRunsBeforeTheTestsWriterUntilItPassed(t *testing.T) {
	r := newRig(newTracker(at("4", tracker.StatusAcceptanceCriteriaApproved)))
	n := 0
	r.fail[CheckTestsFailForRightReason] = func(*Job) error {
		n++
		if n == 1 {
			return Fail("", "shouldPay passed")
		}
		return nil
	}
	if _, err := r.loop(Options{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.tr.status["h4"]; got != tracker.StatusAcceptanceTestsDrafted {
		t.Fatalf("status = %q", got)
	}
	if r.steps[0] != "reopen-draft#4@0" || r.steps[1] != "external-system-contracts#4@1" || contains(r.steps, "external-system-contracts#4@2") {
		t.Errorf("the cycle runs first after the prepare step, and not again once it passed: %v", r.steps)
	}
}

func TestRun_AFailedContractCycleIsTheTestsWritersFailure(t *testing.T) {
	r := newRig(newTracker(at("5", tracker.StatusAcceptanceCriteriaApproved)))
	n := 0
	r.fail[ActionExternalContracts] = func(*Job) error {
		n++
		return Fail("", "the contract tests of erp still fail on contract-stub")
	}
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.tr.status["h5"]; got != tracker.StatusAcceptanceTestsBlocked {
		t.Fatalf("status = %q", got)
	}
	if n != 2 || len(r.agent.jobs) != 0 {
		t.Errorf("the cycle is retried (runs %d) and the tests writer never starts (%d launches)", n, len(r.agent.jobs))
	}
	if c := r.tr.comments["5"]; len(c) != 1 || !strings.Contains(c[0], "external-system-contracts") || !strings.Contains(c[0], "contract-stub") {
		t.Errorf("comment = %v", c)
	}
	if res.Tickets[0].Outcome != OutcomeFailure {
		t.Errorf("result = %+v", res.Tickets[0])
	}
}

// contractRig answers the cycle's agents and commands from scripts.
type contractRig struct {
	calls []string
	// red lists the test runs that fail, by "suite names", consumed in order.
	red     map[string]int
	reports map[string]Report
	// usage is the tokens and cost of every agent run.
	usage Usage
}

func (c *contractRig) exec(_ context.Context, _, name string, args ...string) ([]byte, error) {
	call := strings.Join(args, " ")
	c.calls = append(c.calls, call)
	for k, left := range c.red {
		if left > 0 && strings.Contains(call, k) {
			c.red[k] = left - 1
			return []byte("Tests run: 1, Failures: 1\nshouldX FAILED\n    org.opentest4j.AssertionFailedError: expected: <1> but was: <2>"), errors.New("exit status 1")
		}
	}
	return []byte("BUILD SUCCESSFUL"), nil
}

func (c *contractRig) launch(_ context.Context, job Job) (Report, error) {
	c.calls = append(c.calls, "agent "+job.Setting.Instructions+" "+job.Params["external-system-name"])
	rep := c.reports[job.Setting.Instructions]
	rep.Usage = c.usage
	return rep, nil
}

const esccBody = "## Acceptance Criteria\n- x\n\n## External System Contract Criteria\n\nExternal System: ERP\n\n- returns the price\n"

func contractReal(c *contractRig, kind projectconfig.RealKind, body string) *Real {
	cfg := &projectconfig.Config{ExternalSystems: projectconfig.ExternalSystems{"erp": {RealKind: kind}}}
	return &Real{Cfg: cfg, Tracker: &boardStub{body: body}, Exec: c.exec, Self: "self", Out: io.Discard, launchAgent: c.launch}
}

func TestExternalContracts_ATicketWithNoExternalSystemSkipsIt(t *testing.T) {
	c := &contractRig{}
	if err := contractReal(c, projectconfig.RealKindSimulator, "## Acceptance Criteria\n- x\n").externalContracts(context.Background(), &Job{Ticket: Ticket{ID: "1"}}); err != nil || len(c.calls) != 0 {
		t.Errorf("err %v, calls %v", err, c.calls)
	}
}

func TestExternalContracts_RealThenStubThenTheStubsOwnBehaviour(t *testing.T) {
	c := &contractRig{
		red: map[string]int{"--suite contract-real": 1, "--suite contract-stub --test shouldPrice": 1},
		reports: map[string]Report{
			agentContractTestWriter:     {Outputs: map[string][]string{OutputTestNames: {"shouldPrice"}, OutputDSLPortChanged: {"true"}}},
			agentStubFidelityTestWriter: {Outputs: map[string][]string{OutputIsolatedTestNames: {"shouldListNone"}}},
		},
	}
	if err := contractReal(c, projectconfig.RealKindSimulator, esccBody).externalContracts(context.Background(), &Job{Ticket: Ticket{ID: "2"}}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"agent contract-test-writer erp", "agent stub-fidelity-test-writer erp", "agent dsl-implementer erp", "agent external-system-driver-adapter-implementer erp",
		"system start --restart", "system-test run --suite contract-real --test shouldPrice",
		"agent external-system-real-simulator-implementer erp", "system start --restart", "system-test run --suite contract-real --test shouldPrice",
		"system start --suite=contract-stub", "system-test run --suite contract-stub --test shouldPrice",
		"agent external-system-stub-implementer erp", "system start --restart", "system-test run --suite contract-stub --test shouldPrice",
		"system-test run --suite contract-stub --test shouldListNone",
	}
	if !reflect.DeepEqual(c.calls, want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(c.calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestExternalContracts_EachFailureIsTheAttemptsFailure(t *testing.T) {
	writer := Report{Outputs: map[string][]string{OutputTestNames: {"shouldPrice"}}}
	cases := []struct {
		name string
		kind projectconfig.RealKind
		red  map[string]int
		rep  map[string]Report
		want string
	}{
		{"a vendor's test instance fails the contract", projectconfig.RealKindTestInstance, map[string]int{"contract-real": 1}, nil, "provider has not shipped"},
		{"the simulator still fails", projectconfig.RealKindSimulator, map[string]int{"contract-real": 2}, nil, "still fail on contract-real"},
		{"the stub still fails", projectconfig.RealKindSimulator, map[string]int{"--suite contract-stub": 2}, nil, "still fail on contract-stub"},
		{"an agent reports failure", projectconfig.RealKindSimulator, nil, map[string]Report{agentDriverAdapters: {Failed: true, Reason: "the port is outside my scope"}}, "outside my scope"},
	}
	for _, tc := range cases {
		c := &contractRig{red: tc.red, reports: map[string]Report{agentContractTestWriter: writer}}
		for k, v := range tc.rep {
			c.reports[k] = v
		}
		err := contractReal(c, tc.kind, esccBody).externalContracts(context.Background(), &Job{Ticket: Ticket{ID: "2"}})
		var f *Failure
		if !errors.As(err, &f) || f.Check != ActionExternalContracts || !strings.Contains(f.Reason, tc.want) {
			t.Errorf("%s: err = %v", tc.name, err)
		}
	}
	c := &contractRig{}
	r := contractReal(c, projectconfig.RealKindSimulator, strings.Replace(esccBody, "ERP", "Payments", 1))
	if err := r.externalContracts(context.Background(), &Job{Ticket: Ticket{ID: "2"}}); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Errorf("an unregistered system: %v", err)
	}
}

func TestAgentOptions_TheContractCyclesPromptsRender(t *testing.T) {
	r := &Real{Cfg: shopConfig(t), Dir: t.TempDir(), LogDir: t.TempDir(), Tracker: &boardStub{body: esccBody}}
	for name, a := range contractAgents {
		s := Settings()[1]
		s.Agent, s.Instructions = name, name
		job := Job{Setting: s, Ticket: Ticket{ID: "9"}, Attempt: 1, Attempts: 2, Values: map[string]string{},
			Params: map[string]string{"external-system-name": "erp", "external-system-contract-criteria": "External System: ERP\n- returns the price", "test-category": "contract", OutputTestNames: "shouldPrice"}}
		opts, err := r.agentOptions(context.Background(), job)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := clauderun.RenderPrompt(opts); err != nil {
			t.Errorf("%s: render: %v", name, err)
		}
		if !reflect.DeepEqual(opts.ScopeWrite, a.write) {
			t.Errorf("%s: write scope %v", name, opts.ScopeWrite)
		}
	}
}

// Every agent run of the contract cycle counts in the ticket's tokens and
// cost, a failed cycle's too (Control 48).
func TestExternalContracts_EachAgentRunCountsInTheTicketsUsage(t *testing.T) {
	c := &contractRig{
		red: map[string]int{"--suite contract-real": 1},
		reports: map[string]Report{
			agentContractTestWriter: {Outputs: map[string][]string{OutputTestNames: {"shouldPrice"}}},
		},
		usage: Usage{InputTokens: 10, OutputTokens: 2, CostUSD: 0.25},
	}
	job := &Job{Ticket: Ticket{ID: "2"}}
	if err := contractReal(c, projectconfig.RealKindSimulator, esccBody).externalContracts(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	// contract-test-writer, stub-fidelity-test-writer, the driver adapters, the simulator.
	if want := (Usage{InputTokens: 40, OutputTokens: 8, CostUSD: 1}); job.StepUsage != want {
		t.Errorf("step usage = %+v, want %+v", job.StepUsage, want)
	}
	c.reports = map[string]Report{}
	job = &Job{Ticket: Ticket{ID: "3"}}
	if err := contractReal(c, projectconfig.RealKindSimulator, esccBody).externalContracts(context.Background(), job); err == nil {
		t.Fatal("a contract test writer that names no test fails the cycle")
	}
	if job.StepUsage.CostUSD != 0.25 {
		t.Errorf("a failed cycle's agent counts too: %+v", job.StepUsage)
	}
}

// The ticket's usage adds the agents its steps launched to its own agent's.
func TestRun_TheStepsOwnAgentsCountInTheTicketsUsage(t *testing.T) {
	r := newRig(newTracker(at("6", tracker.StatusAcceptanceCriteriaApproved)))
	r.fail[ActionExternalContracts] = func(job *Job) error {
		job.StepUsage.add(Usage{InputTokens: 100, OutputTokens: 20, CostUSD: 2})
		return nil
	}
	res, err := r.loop(Options{}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Tickets[0].Usage, (Usage{InputTokens: 110, OutputTokens: 22, CostUSD: 2.5}); got != want {
		t.Errorf("usage = %+v, want %+v", got, want)
	}
}

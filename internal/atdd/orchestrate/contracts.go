package orchestrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// The agents of the external systems' contract cycle: the story workflow's
// own (process-flow.yaml, implement-and-verify-external-system-driver-
// adapters-contract-tests and reconcile-external-contract-producer), with the
// scopes the workflow gives them.
const (
	agentContractTestWriter     = "contract-test-writer"
	agentStubFidelityTestWriter = "stub-fidelity-test-writer"
	agentDSLImplementer         = "dsl-implementer"
	agentDriverAdapters         = "external-system-driver-adapter-implementer"
	agentSimulator              = "external-system-real-simulator-implementer"
	agentStubs                  = "external-system-stub-implementer"
)

// The outputs of the contract cycle's agents.
const (
	OutputDSLPortChanged    = "dsl-port-changed"
	OutputIsolatedTestNames = "isolated-test-names"
)

type contractAgent struct {
	read, write []string
	outputs     []statemachine.OutputSpec
}

var contractAgents = map[string]contractAgent{
	agentContractTestWriter: {
		read: []string{"ct-test", "dsl-port", "common", "common-domain"}, write: []string{"ct-test", "dsl-port", "dsl-core", "common", "common-domain"},
		outputs: []statemachine.OutputSpec{{Key: OutputDSLPortChanged, Type: "bool", Optional: true}},
	},
	agentStubFidelityTestWriter: {
		read: []string{"ct-test", "dsl-port", "common", "common-domain"}, write: []string{"ct-test"},
		outputs: []statemachine.OutputSpec{{Key: OutputIsolatedTestNames, Type: "string-list", Optional: true}},
	},
	agentDSLImplementer: {
		read:  []string{"dsl-core", "system-driver-port", "system-driver-adapter", "external-system-driver-port", "external-system-driver-adapter", "common", "common-domain"},
		write: []string{"dsl-core", "system-driver-port", "system-driver-adapter", "external-system-driver-port", "external-system-driver-adapter", "common", "common-domain"},
	},
	agentDriverAdapters: {
		read:  []string{"external-system-driver-port", "external-system-driver-adapter", "system-driver-adapter-shared", "common", "common-domain"},
		write: []string{"external-system-driver-adapter", "system-driver-adapter-shared", "common", "common-domain"},
	},
	agentSimulator: {
		read:  []string{"external-system-driver-adapter", "external-system-simulator", "external-system-stub", "system-driver-adapter-shared", "common", "common-domain"},
		write: []string{"external-system-simulator", "system-driver-adapter-shared", "common", "common-domain"},
	},
	agentStubs: {
		read:  []string{"external-system-driver-adapter", "external-system-simulator", "external-system-stub", "system-driver-adapter-shared", "common", "common-domain"},
		write: []string{"external-system-stub", "system-driver-adapter-shared", "common", "common-domain"},
	},
}

// externalContracts is the external systems' contract cycle (#456 Control
// 26), run before the acceptance tests writer for a ticket that declares
// External System Contract Criteria. Per declared system, as the story
// workflow runs it: the contract tests and the stub's own tests are written,
// the DSL (when its port changed) and the external driver adapters
// implemented; then the contract tests must pass against the real system
// (a simulator we own is implemented when they fail; a vendor's test
// instance that fails them is a gap upstream), then against the stub (the
// stub is implemented when they fail), then the stub's own tests against the
// stub. Any step that does not end green is the attempt's failure.
func (r *Real) externalContracts(ctx context.Context, job *Job) error {
	body, err := r.Tracker.ReadBody(ctx, tracker.Issue{ID: job.Ticket.ID, Handle: job.Ticket.Handle})
	if err != nil {
		return err
	}
	escc := intake.ExtractESCC(body)
	if len(escc.Systems) == 0 {
		return nil
	}
	for _, name := range escc.Systems {
		key, sys, ok := r.externalSystem(name)
		if !ok {
			return Fail(ActionExternalContracts, fmt.Sprintf("#%s declares the external system %s, which is not registered in gh-optivem.yaml external-systems: onboard it (with its real-kind) before its contract tests are written, following %s", job.Ticket.ID, name, actions.OnboardExternalSystemGuideURL))
		}
		if err := r.contractCycle(ctx, job, key, sys, escc.Body); err != nil {
			return err
		}
	}
	return nil
}

func (r *Real) externalSystem(name string) (string, projectconfig.ExternalSystem, bool) {
	for key, sys := range r.Cfg.ExternalSystems {
		if strings.EqualFold(strings.TrimSpace(key), strings.TrimSpace(name)) {
			return key, sys, true
		}
	}
	return "", projectconfig.ExternalSystem{}, false
}

// contractCycle runs the cycle for one external system.
func (r *Real) contractCycle(ctx context.Context, job *Job, system string, sys projectconfig.ExternalSystem, criteria string) error {
	params := map[string]string{
		"external-system-name":              system,
		"external-system-contract-criteria": criteria,
		"test-category":                     "contract",
	}
	agent := func(name string) (Report, error) { return r.contractAgent(ctx, job, name, params) }

	rep, err := agent(agentContractTestWriter)
	if err != nil {
		return err
	}
	names := rep.Outputs[OutputTestNames]
	if len(names) == 0 {
		return Fail(ActionExternalContracts, fmt.Sprintf("the %s named no contract test for %s (gh optivem output write test-names=...)", agentContractTestWriter, system))
	}
	portChanged := len(rep.Outputs[OutputDSLPortChanged]) > 0 && rep.Outputs[OutputDSLPortChanged][0] == "true"
	params[OutputTestNames] = strings.Join(names, ",")
	rep, err = agent(agentStubFidelityTestWriter)
	if err != nil {
		return err
	}
	isolated := rep.Outputs[OutputIsolatedTestNames]
	if portChanged {
		if _, err := agent(agentDSLImplementer); err != nil {
			return err
		}
	}
	if _, err := agent(agentDriverAdapters); err != nil {
		return err
	}

	// Against the real system.
	if err := r.refreshExternal(ctx); err != nil {
		return err
	}
	passed, err := r.contractRun(ctx, system, "contract-real", names)
	if err != nil {
		return err
	}
	if !passed {
		if sys.RealKind != projectconfig.RealKindSimulator {
			return Fail(ActionExternalContracts, fmt.Sprintf("the contract tests of %s fail against its real test instance: the provider has not shipped this contract yet, which cannot be fixed in this repo", system))
		}
		if err := r.makePass(ctx, agent, agentSimulator, system, "contract-real", names); err != nil {
			return err
		}
	}

	// Against the stub.
	if out, err := r.self(ctx, "system", "start", "--suite=contract-stub"); err != nil {
		return Broken("the stub system does not start:\n" + tail(out, 30))
	}
	if passed, err = r.contractRun(ctx, system, "contract-stub", names); err != nil {
		return err
	}
	if !passed {
		if err := r.makePass(ctx, agent, agentStubs, system, "contract-stub", names); err != nil {
			return err
		}
	}

	// The stub's own behaviour.
	if len(isolated) == 0 {
		return nil
	}
	if passed, err = r.contractRun(ctx, system, "contract-stub", isolated); err != nil {
		return err
	}
	if !passed {
		return r.makePass(ctx, agent, agentStubs, system, "contract-stub", isolated)
	}
	return nil
}

// makePass runs the implementer, restarts the system and runs the tests
// again: they must pass now.
func (r *Real) makePass(ctx context.Context, agent func(string) (Report, error), implementer, system, suite string, names []string) error {
	if _, err := agent(implementer); err != nil {
		return err
	}
	if err := r.refreshExternal(ctx); err != nil {
		return err
	}
	passed, err := r.contractRun(ctx, system, suite, names)
	if err != nil {
		return err
	}
	if !passed {
		return Fail(ActionExternalContracts, fmt.Sprintf("the contract tests of %s still fail on %s after the %s", system, suite, implementer))
	}
	return nil
}

// refreshExternal rebuilds and restarts the system, the real and stub
// stand-ins with it, after an agent changed them.
func (r *Real) refreshExternal(ctx context.Context) error {
	if out, err := r.self(ctx, "system", "start", "--restart"); err != nil {
		return Broken("the system does not start:\n" + tail(out, 30))
	}
	return nil
}

// contractRun runs the contract tests names on suite: passed, failed for a
// test-level reason (false, nil), or a broken environment.
func (r *Real) contractRun(ctx context.Context, system, suite string, names []string) (bool, error) {
	out, err := r.self(ctx, "system-test", "run", "--suite", suite, "--test", strings.Join(names, "|"))
	passed, red, broken := actions.ClassifyTestRun(out, err)
	switch {
	case passed:
		return true, nil
	case broken != "":
		return false, Broken(broken + "\n" + tail(out, 30))
	case !red:
		return false, Fail(ActionExternalContracts, fmt.Sprintf("the contract tests of %s on %s did not run to a result:\n%s", system, suite, tail(out, 40)))
	}
	fmt.Fprintf(r.Out, "the contract tests of %s fail on %s.\n", system, suite)
	return false, nil
}

// contractAgent runs one agent of the cycle with its own scope, on the
// ticket's paths; it reports failure like the step's own agent does. Its
// tokens and cost are counted in the ticket's (Job.StepUsage).
func (r *Real) contractAgent(ctx context.Context, job *Job, name string, params map[string]string) (Report, error) {
	sub := *job
	sub.Setting.Agent, sub.Setting.Instructions = name, name
	sub.Params = params
	launch := r.launchAgent
	if launch == nil {
		launch = r.Launch
	}
	rep, err := launch(ctx, sub)
	job.StepUsage.add(rep.Usage)
	if err != nil {
		return rep, fmt.Errorf("launch the %s: %w", name, err)
	}
	if rep.Failed {
		return rep, Fail(ActionExternalContracts, name+": "+strings.TrimSpace(rep.Reason))
	}
	return rep, nil
}

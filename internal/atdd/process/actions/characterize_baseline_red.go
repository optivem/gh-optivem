package actions

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/verify/testcheck"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// A red old test becomes a human decision (optivem/gh-optivem#385, part of
// optivem/gh-optivem#368). On a rerun, or a first adoption with tests that
// already exist, characterize runs each covered use case's tagged acceptance
// tests (the coverage baseline, State coverage-baseline-tests) against the
// running system before it proposes anything. A test that fails is either a
// regression (the system broke) or an intended change (the behaviour was
// changed on purpose, test-last); only a person can tell. So the use case's
// ticket ("Characterize <UC>", opened when no open one exists) is labelled
// `human` with that choice and the failing tests, and the run goes on with
// the use cases that have no tests (a red use case is covered, so it is not
// picked). Characterize never edits the test: an intended change updates the
// spec (narrative, business rules, criteria) and the test through a reviewed
// PR, changing the expected value, never removing an assertion (the
// no-removed-assertions safety gate still holds).
//
// A ticket already labelled `human` is not commented again (a rerun while
// the person decides). A test run with no verdict (a crash, no report) fails
// the step: it is not a red test.
//
// State keys: reads coverage-baseline-tests; writes baseline-red-use-cases
// (the red use case ids, comma-joined; unset when every test passes).

// ActionCheckBaselineTests is the red-old-test check's service task.
const ActionCheckBaselineTests = "check-baseline-tests"

// CtxKeyBaselineRedUseCases lists the use cases whose tagged tests failed.
const CtxKeyBaselineRedUseCases = "baseline-red-use-cases"

// BaselineRedQuestion is the decision a red old test asks of a person.
const BaselineRedQuestion = "a regression, or an intended change?"

// baselineTestRunner runs a use case's tagged tests; nil Deps.BaselineTests
// means the real acceptance run (the liveness check's runner: only a test
// that ran and failed reads as failed).
func (a actions) baselineTestRunner() testcheck.TestRunner {
	if a.deps.BaselineTests != nil {
		return a.deps.BaselineTests
	}
	return liveTestRunner{a: a}
}

func (a actions) checkBaselineTests(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionCheckBaselineTests, err)}
	}
	tests := ParseCoverageBaselineTests(ctx.GetString(CtxKeyCoverageBaselineTests))
	ctx.Unset(CtxKeyBaselineRedUseCases)
	if len(tests) == 0 {
		fmt.Fprintln(a.deps.Out.Phase, "Baseline tests: no use case has tagged tests yet; nothing to run.")
		return statemachine.Outcome{}
	}
	ids := make([]string, 0, len(tests))
	for id := range tests {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, spec.CompareUseCaseIDs)
	lang := ""
	if a.deps.Config != nil {
		lang = a.deps.Config.SystemTest.Lang
	}
	var red []string
	for _, id := range ids {
		failed, err := a.baselineTestRunner().RunTests(context.Background(), lang, tests[id])
		if err != nil {
			return fail(fmt.Errorf("use case %s: %w", id, err))
		}
		var names []string
		for _, n := range tests[id] {
			if failed[n] {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			continue
		}
		red = append(red, id)
		if err := a.handRedBaselineToHuman(id, names); err != nil {
			return fail(fmt.Errorf("use case %s: %w", id, err))
		}
	}
	if len(red) == 0 {
		fmt.Fprintf(a.deps.Out.Phase, "Baseline tests: the tagged tests of %d use case(s) pass.\n", len(ids))
		return statemachine.Outcome{}
	}
	ctx.Set(CtxKeyBaselineRedUseCases, strings.Join(red, ","))
	return statemachine.Outcome{}
}

// handRedBaselineToHuman labels the use case's ticket `human` with the
// regression vs intended-change choice; a ticket already labelled is left as
// it is.
func (a actions) handRedBaselineToHuman(id string, failed []string) error {
	host := a.useCaseTickets()
	open, err := host.OpenUseCaseTickets()
	if err != nil {
		return err
	}
	t, found := findUseCaseTicket(open, id)
	if !found {
		if t, err = host.CreateUseCaseTicket(UseCaseTicketTitle(id), useCaseTicketBody(id)); err != nil {
			return err
		}
	}
	if slices.Contains(t.Labels, statemachine.HumanLabel) {
		fmt.Fprintf(a.deps.Out.Phase, "Use case %s: %d tagged test(s) fail; its ticket %s already waits for a person.\n", id, len(failed), t.URL)
		return nil
	}
	h := a.humanHandoff()
	if err := h.LabelIssue(t.URL, statemachine.HumanLabel); err != nil {
		return fmt.Errorf("label %s %q: %w", t.URL, statemachine.HumanLabel, err)
	}
	if err := h.CommentIssue(t.URL, baselineRedComment(id, failed)); err != nil {
		return fmt.Errorf("comment on %s: %w", t.URL, err)
	}
	fmt.Fprintf(a.deps.Out.Phase, "Use case %s: %d tagged test(s) fail against the system; %s is labelled %s (%s).\n", id, len(failed), t.URL, statemachine.HumanLabel, BaselineRedQuestion)
	return nil
}

func baselineRedComment(id string, failed []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Characterize ran the existing acceptance tests of use case **%s** against the system, and these fail:\n\n", id)
	for _, n := range failed {
		fmt.Fprintf(&b, "- `%s`\n", n)
	}
	fmt.Fprintf(&b, "\n**Question: is this %s** Only a person can tell; characterize changes neither the test nor the system.\n\n", BaselineRedQuestion)
	b.WriteString("- **Regression** (the system broke): fix the system so the tests pass again, for example through a Bug ticket.\n")
	b.WriteString("- **Intended change** (the behaviour was changed on purpose): update the use case's narrative, business rules and criteria and the tests to the new behaviour in a pull request for review. Change the expected values; never remove an assertion (the no-removed-assertions safety gate).\n\n")
	fmt.Fprintf(&b, "Remove the `%s` label once it is decided.\n", statemachine.HumanLabel)
	return b.String()
}

package actions

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/build/runner"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/outlog"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
	"github.com/optivem/gh-optivem/internal/spec"
)

// The checks of the story workflow that the autonomous session
// (internal/atdd/orchestrate, optivem/gh-optivem#469) runs too, outside the
// workflow engine: the same rules, one implementation.

// ReadAgentOutputs reads the outputs an agent wrote with `gh optivem output
// write` to path (GH_OPTIVEM_OUTPUT_FILE), typed by declared. A missing file
// is no output.
func ReadAgentOutputs(path string, declared []statemachine.OutputSpec) (map[string]any, error) {
	return readOutputsJSONL(path, declared)
}

// ClassifyTestRun tells how a test run ended from its exit error and its
// output: passed (err nil), red (tests ran and failed for a test-level
// reason), or a broken test environment, named by broken (the runner never
// started, a browser could not launch, the system is unreachable).
func ClassifyTestRun(output string, err error) (passed, red bool, broken string) {
	class, label := classifyShellErr(output, err, false)
	switch class {
	case classOK:
		return true, false, ""
	case classInfra:
		return false, false, label
	}
	if l, ok := matchCrash(output); ok {
		return false, false, l
	}
	return false, true, ""
}

// StoryCriteriaFailing checks, from the acceptance run's JUnit results, that each of the criteria ids has a test that fails, and
// fails for the right reason (the behaviour is missing, not a stub, a crash or
// a compile error). skip is set when the spec gate is not configured in
// repoPath; problems name each criterion that does not hold.
func StoryCriteriaFailing(repoPath string, ids []string) (skip string, problems []string, err error) {
	a := actions{deps: Deps{RepoPath: repoPath}}
	rep, files, skip, err := a.storySpecReport()
	if skip != "" || err != nil {
		return skip, nil, err
	}
	bad, good := criteriaNotIn(rep, ids, []spec.State{spec.StateInProgress, spec.StateFailing})
	if len(bad) > 0 {
		problems = append(problems, fmt.Sprintf("each criterion must have a failing test, but %s", strings.Join(bad, "; ")))
	}
	if len(good) > 0 {
		wrong, err := criteriaWrongRed(files, good)
		if err != nil {
			return "", nil, err
		}
		if len(wrong) > 0 {
			problems = append(problems, "each criterion must fail because the behaviour is missing, but "+strings.Join(wrong, "; "))
		}
	}
	return "", problems, nil
}

// SystemStartNeedsRestart tells whether a change to files needs the system
// recreated (`gh optivem system start --restart`): a migration or a
// registered external system's stub mappings changed. Any other change is
// picked up by a plain `system start`.
func SystemStartNeedsRestart(cfg *projectconfig.Config, files []string) bool {
	return systemStartNeedsRestart(cfg, files)
}

// RefactorSignal runs the repo's own tidy-up signal (refactor-signal.command)
// over the system files changed in repoPath since it left trunk, as the story
// workflow's refactor step does: fired when the findings pass
// refactor-signal.max-findings, with the refactorer's checklist. No command
// configured, or no system file changed, never fires.
func RefactorSignal(cfg *projectconfig.Config, repoPath string, out io.Writer) (fired bool, checklist string, err error) {
	a := actions{deps: Deps{Config: cfg, RepoPath: repoPath, Out: outlog.Default(out)}.withDefaults()}
	ctx := statemachine.NewContext()
	if o := a.checkRefactorSignal(ctx); o.Err != nil {
		return false, "", o.Err
	}
	fired, _ = ctx.State[CtxKeyRefactorSignal].(bool)
	return fired, ctx.GetString("checklist"), nil
}

// ChannelsRegistered is the story workflow's validate-channels-registered:
// each of testNames ran in one of the configured channels, read from the
// acceptance run's reports (tests.yaml, system-test.config, as the workflow
// loads it). problem names the tests that ran in none; skip is set when the
// repo configures no tests.yaml; err is a report or tests.yaml that cannot be
// read.
func ChannelsRegistered(cfg *projectconfig.Config, repoPath string, testNames []string) (skip, problem string, err error) {
	if cfg == nil || cfg.SystemTest.Config == "" {
		return "gh-optivem.yaml names no system-test.config (tests.yaml)", "", nil
	}
	path := cfg.SystemTest.Config
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoPath, path)
	}
	tests, err := runner.LoadTests(path)
	if err != nil {
		return "", "", fmt.Errorf("load tests.yaml (%s): %w", path, err)
	}
	a := actions{deps: Deps{Config: cfg, RepoPath: repoPath, TestsConfig: tests, TestsCwd: filepath.Dir(path)}}
	ctx := statemachine.NewContext()
	ctx.Set("test-names", strings.Join(testNames, ","))
	o := a.validateChannelsRegistered(ctx)
	if errors.Is(o.Err, errTestsInNoChannel) {
		return "", strings.TrimPrefix(o.Err.Error(), "validate-channels-registered: "), nil
	}
	return "", "", o.Err
}

// FailingTests names the failing tests in the system test reports written
// since since, over every suite of the repo's tests.yaml. No tests.yaml is an
// error; a report that names no failing test gives none.
func FailingTests(cfg *projectconfig.Config, repoPath string, since time.Time) ([]string, error) {
	if cfg == nil || cfg.SystemTest.Config == "" {
		return nil, errors.New("gh-optivem.yaml names no system-test.config (tests.yaml)")
	}
	path := cfg.SystemTest.Config
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoPath, path)
	}
	tests, err := runner.LoadTests(path)
	if err != nil {
		return nil, fmt.Errorf("load tests.yaml (%s): %w", path, err)
	}
	rep, err := runner.FailuresInReports(tests, filepath.Dir(path), nil, since)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range rep.Failures {
		if !slices.Contains(names, f.Name) {
			names = append(names, f.Name)
		}
	}
	return names, nil
}

// BrokenEnvironment tells whether a failing test's message shows a broken test
// environment (a browser that did not launch, a crash, an unreachable system),
// and names it: then it says nothing about the system or the tests.
func BrokenEnvironment(detail string) (label string, broken bool) { return matchCrash(detail) }

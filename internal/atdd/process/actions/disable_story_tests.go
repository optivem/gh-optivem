package actions

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// Waiting story tests (optivem/gh-optivem#391). A story's tests reach trunk
// before its code exists, so once the test side is verified red each new
// test is disabled with its language's own annotation, whose reason is the
// story's ID and nothing else (`@Disabled("#142")`, `[Fact(Skip = "#142")]`,
// `test.skip(true, '#142');`). Deterministic, no agent: the annotations are
// written and found by package disabledtests, by the exact reason string. No
// date goes into the code; a story left waiting is flagged from its ticket's
// wait time.

// disableStoryTests is the disable-story-tests service task: it disables
// every test in test-names under the acceptance test path (system-test.paths
// at-test) for the ticket's story. A test already disabled for the story is
// left as is; a name declared nowhere, or a test disabled for another story,
// fails the step and writes no file.
func (a actions) disableStoryTests(ctx *statemachine.Context) statemachine.Outcome {
	const task = "disable-story-tests"
	reason := disabledtests.Reason(ctx.GetString("issue-num"))
	if reason == "" {
		return statemachine.Outcome{Err: fmt.Errorf("%s: issue-num is empty; the disable reason is the story's ID", task)}
	}
	names := splitTestNames(ctx.GetString("test-names"))
	if len(names) == 0 {
		return statemachine.Outcome{Err: fmt.Errorf("%s: test-names is empty; the acceptance-test writer reports every test it added or modified, so it is empty only if that output was lost", task)}
	}
	dir, err := a.atTestDir()
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", task, err)}
	}
	changed, err := disabledtests.DisableInDirs([]string{dir}, names, reason)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", task, err)}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Disabled %d test(s) for %s until the story's code is done (%d file(s) changed): %s\n", len(names), reason, len(changed), strings.Join(names, ", "))
	return statemachine.Outcome{}
}

// enableStoryTests is the enable-story-tests service task: before the system
// side runs, it removes the disable annotations of the ticket's story (found
// by the exact reason string) under the acceptance test path, so the story's
// tests run again; tests disabled for another story stay disabled. The
// change is committed with the system side. A ticket with no disabled test
// (a run that disabled none, or a re-run) changes nothing.
func (a actions) enableStoryTests(ctx *statemachine.Context) statemachine.Outcome {
	const task = "enable-story-tests"
	reason := disabledtests.Reason(ctx.GetString("issue-num"))
	if reason == "" {
		return statemachine.Outcome{Err: fmt.Errorf("%s: issue-num is empty; the disable reason is the story's ID", task)}
	}
	dir, err := a.atTestDir()
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", task, err)}
	}
	enabled, err := disabledtests.EnableInDirs([]string{dir}, reason)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", task, err)}
	}
	if len(enabled) == 0 {
		fmt.Fprintf(a.deps.Out.Phase, "No test is disabled for %s; nothing to enable.\n", reason)
		return statemachine.Outcome{}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Enabled %d test(s) disabled for %s: %s\n", len(enabled), reason, strings.Join(disabledtests.Names(enabled), ", "))
	return statemachine.Outcome{}
}

// storyDisabledTestNames returns the tests disabled for the story under the
// acceptance test path, found by the exact reason string.
func (a actions) storyDisabledTestNames(ticket string) ([]string, error) {
	if a.deps.Config == nil {
		return nil, nil
	}
	dir, err := a.atTestDir()
	if err != nil {
		return nil, err
	}
	found, err := disabledtests.FindInDirs([]string{dir}, disabledtests.Reason(ticket))
	if err != nil {
		return nil, err
	}
	return disabledtests.Names(found), nil
}

// atTestDir resolves the acceptance test path (system-test.paths at-test) in
// the checkout of the repo that holds the system tests.
func (a actions) atTestDir() (string, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return "", fmt.Errorf("no gh-optivem config wired (driver bug)")
	}
	rel := cfg.SystemTest.Paths["at-test"]
	if rel == "" {
		return "", fmt.Errorf("at-test is not set in gh-optivem.yaml system-test.paths:")
	}
	if filepath.IsAbs(rel) {
		return rel, nil
	}
	root, err := a.repoDir(cfg, cfg.SystemTest.Repo)
	if err != nil {
		return "", err
	}
	if root == "" {
		root = "."
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

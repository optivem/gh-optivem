package actions

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/build/runner"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// Expected-to-fail list (optivem/gh-optivem#288). It replaces the WIP gate:
// the acceptance-test writer adds no annotation; instead the ticket's new
// tests are listed in system-test/pending-tests.txt (test name, issue number,
// date added) once the test side is verified red, so a full test run (CI,
// local) treats them as expected to fail (runner.PendingTestsFile). Once the
// ticket's tests are green on every touched channel, the system side removes
// the ticket's entries: that file is the one test-side path its scope allows.
// Deterministic, no agent.

// listPendingTests is the list-pending-tests service task: it adds every test
// in test-names to the pending list, with the ticket's issue and today's date.
// A test already listed keeps its entry (and its date).
func (a actions) listPendingTests(ctx *statemachine.Context) statemachine.Outcome {
	path, names, err := a.pendingInputs(ctx, "list-pending-tests")
	if err != nil {
		return statemachine.Outcome{Err: err}
	}
	issue := pendingIssue(ctx.GetString("issue-num"))
	if issue == "" {
		return statemachine.Outcome{Err: fmt.Errorf("list-pending-tests: issue-num is empty; a pending entry names its issue")}
	}
	entries, err := runner.ReadPendingTests(path)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("list-pending-tests: %w", err)}
	}
	today, _ := time.Parse("2006-01-02", a.today().Format("2006-01-02"))
	var added []string
	for _, n := range names {
		if slices.ContainsFunc(entries, func(e runner.PendingTest) bool { return e.Name == n }) {
			continue
		}
		entries = append(entries, runner.PendingTest{Name: n, Issue: issue, Added: today})
		added = append(added, n)
	}
	if len(added) == 0 {
		fmt.Fprintf(a.deps.Out.Phase, "Pending list unchanged: %s already lists %d ticket test(s).\n", runner.PendingTestsFile, len(names))
		return statemachine.Outcome{}
	}
	if err := writePendingTests(path, entries); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("list-pending-tests: %w", err)}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Listed %d test(s) as expected to fail in %s: %s\n", len(added), runner.PendingTestsFile, strings.Join(added, ", "))
	return statemachine.Outcome{}
}

// removePendingTests is the remove-pending-tests service task: once the
// ticket's tests are green, it drops their entries (every test in test-names,
// and any other entry of the ticket's issue) from the pending list. A ticket
// with no entry leaves the file untouched, so the commit after it is a no-op.
func (a actions) removePendingTests(ctx *statemachine.Context) statemachine.Outcome {
	path, names, err := a.pendingInputs(ctx, "remove-pending-tests")
	if err != nil {
		return statemachine.Outcome{Err: err}
	}
	issue := pendingIssue(ctx.GetString("issue-num"))
	entries, err := runner.ReadPendingTests(path)
	if err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("remove-pending-tests: %w", err)}
	}
	var kept []runner.PendingTest
	var removed []string
	for _, e := range entries {
		if slices.Contains(names, e.Name) || (issue != "" && e.Issue == issue) {
			removed = append(removed, e.Name)
			continue
		}
		kept = append(kept, e)
	}
	if len(removed) == 0 {
		fmt.Fprintf(a.deps.Out.Phase, "No pending entry to remove (%d ticket test(s) were not listed).\n", len(names))
		return statemachine.Outcome{}
	}
	if len(kept) == 0 {
		if err := os.Remove(path); err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("remove-pending-tests: %w", err)}
		}
	} else if err := writePendingTests(path, kept); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("remove-pending-tests: %w", err)}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Removed %d test(s) from %s: %s\n", len(removed), runner.PendingTestsFile, strings.Join(removed, ", "))
	return statemachine.Outcome{}
}

// pendingInputs validates the wired config and test-names, and resolves the
// pending list in the checkout of the repo that holds the system tests.
func (a actions) pendingInputs(ctx *statemachine.Context, task string) (string, []string, error) {
	cfg := a.deps.Config
	if cfg == nil {
		return "", nil, fmt.Errorf("%s: no gh-optivem config wired (driver bug)", task)
	}
	names := splitTestNames(ctx.GetString("test-names"))
	if len(names) == 0 {
		return "", nil, fmt.Errorf("%s: test-names is empty; the acceptance-test writer reports every test it added or modified, so it is empty only if that output was lost", task)
	}
	dir, err := a.repoDir(cfg, cfg.SystemTest.Repo)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", task, err)
	}
	return filepath.Join(dir, filepath.FromSlash(runner.PendingTestsFile)), names, nil
}

// pendingIssue renders an issue number as a pending-list issue (`#N`).
func pendingIssue(num string) string {
	num = strings.TrimPrefix(strings.TrimSpace(num), "#")
	if num == "" {
		return ""
	}
	return "#" + num
}

// pendingNow is the clock a new pending entry is dated with; tests pin it.
var pendingNow = time.Now

// today is the date a new pending entry is stamped with.
func (a actions) today() time.Time { return pendingNow() }

func writePendingTests(path string, entries []runner.PendingTest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(runner.FormatPendingTests(entries)), 0o644)
}

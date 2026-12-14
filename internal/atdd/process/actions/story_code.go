package actions

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// A story's code on trunk (optivem/gh-optivem#393): no PR and no human review
// before Done. Once the story's own tests pass locally, the run pushes the
// code to trunk (push-story-code), waits for the commit stage run of the
// pushed commit (wait-commit-stage) and moves the story to Development Done
// when it is green; red, the story stays Code In Progress and the run fixes
// and pushes again, within the story's fix-retries, then `human`. The
// acceptance stage on trunk is the next check.

// Action names of the code side's trunk path.
const (
	ActionPushStoryCode           = "push-story-code"
	ActionWaitCommitStage         = "wait-commit-stage"
	ActionMoveToDevelopmentDone   = "move-to-development-done"
	CtxKeyStoryCodeCommit         = "story-code-commit"
	CtxKeyStoryCodeBase           = "story-code-base"
	CtxKeyCommitStageGreen        = "commit-stage-green"
	storyCodeTestSideCheckHeading = "the story's code changes the test side beyond removing its own disable annotations"
)

// commitStageHost reads the commit stage; tests swap it for a fake.
var commitStageHost = func(a actions) prstep.CommitStageSource {
	return prstep.GhHost{Gh: a.deps.Gh, Dir: a.deps.RepoPath}
}

// pushStoryCode pushes the story's committed system side to trunk
// (optivem/gh-optivem#393). Before anything is rebased or pushed, the test
// side check refuses the push when a test-side file changes other than by
// removing exactly the story's disable annotations. The pushed commit goes to
// State (story-code-commit) for wait-commit-stage. Not a story: nothing.
func (a actions) pushStoryCode(ctx *statemachine.Context) statemachine.Outcome {
	if ctx.GetString("ticket-kind") != "story" {
		return statemachine.Outcome{}
	}
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionPushStoryCode, err)}
	}
	ticket := strings.TrimPrefix(strings.TrimSpace(ctx.GetString("ticket-id")), "#")
	if ticket == "" {
		return fail(fmt.Errorf("ticket-id is required"))
	}
	commit, base, err := a.pushToTrunk(ticket, func(remote string) error {
		// No commit of the story's own: HEAD is a trunk commit, and its
		// commit stage would vouch for code the story never pushed.
		out, err := a.gitIn(a.deps.RepoPath, "rev-list", "--count", remote+"..HEAD")
		if err != nil {
			return fmt.Errorf("count the story's commits: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		if strings.TrimSpace(string(out)) == "0" {
			return fmt.Errorf("story #%s has no commit to push: its code is not on this branch, so nothing was pushed", ticket)
		}
		return a.checkStoryCodeTestSide(remote, ticket)
	})
	if err != nil {
		return fail(err)
	}
	ctx.Set(CtxKeyStoryCodeCommit, commit)
	ctx.Set(CtxKeyStoryCodeBase, base)
	fmt.Fprintf(a.deps.Out.Phase, "Pushed the code of story #%s to trunk (%s).\n", ticket, commit)
	return statemachine.Outcome{}
}

// checkStoryCodeTestSide is the per-push side check of the code side
// (optivem/gh-optivem#393): every test-side file (the paths the PR side
// check reads from gh-optivem.yaml, atdd.TestSidePaths) the story's commits
// change since they left remote must be the old file with exactly the
// story's disable annotations removed (disabledtests.Enable, by the reason
// string, never by judgement). A file added, deleted or changed any other
// way fails the push, naming the file and the first line that differs.
func (a actions) checkStoryCodeTestSide(remote, ticket string) error {
	side := atdd.TestSidePaths(a.deps.Config)
	if len(side) == 0 {
		return fmt.Errorf("gh-optivem.yaml names no test-side path (system-test.path / system-test.paths:); the code push's test side check has nothing to check against")
	}
	dir := a.deps.RepoPath
	out, err := a.gitIn(dir, "merge-base", remote, "HEAD")
	if err != nil {
		return fmt.Errorf("find where the story's commits left %s: %w (%s)", remote, err, strings.TrimSpace(string(out)))
	}
	base := strings.TrimSpace(string(out))
	out, err = a.gitIn(dir, append([]string{"diff", "--name-status", "--no-renames", "-z", base, "HEAD", "--"}, side...)...)
	if err != nil {
		return fmt.Errorf("list the test-side files the story's commits change: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	reason := disabledtests.Reason(ticket)
	fields := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	var bad []string
	for i := 0; i+1 < len(fields); i += 2 {
		status, file := strings.TrimSpace(fields[i]), fields[i+1]
		switch {
		case strings.HasPrefix(status, "A"):
			bad = append(bad, file+":1: a new test-side file")
			continue
		case strings.HasPrefix(status, "D"):
			bad = append(bad, file+": a test-side file deleted")
			continue
		}
		old, err := a.gitIn(dir, "show", base+":"+file)
		if err != nil {
			return fmt.Errorf("read %s before the story's commits: %w", file, err)
		}
		now, err := a.gitIn(dir, "show", "HEAD:"+file)
		if err != nil {
			return fmt.Errorf("read %s at the story's last commit: %w", file, err)
		}
		want := old
		if lang, ok := disabledtests.LangOf(file); ok {
			if want, _, err = disabledtests.Enable(lang, file, old, reason); err != nil {
				return fmt.Errorf("find the disable annotations for %s in %s: %w", reason, file, err)
			}
		}
		if bytes.Equal(want, now) {
			continue
		}
		bad = append(bad, fmt.Sprintf("%s:%d: changed beyond removing the disable annotations for %s", file, firstDiffLine(want, now), reason))
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s, so nothing was pushed (the test side is reviewed with the tests, optivem/gh-optivem#392):\n  %s", storyCodeTestSideCheckHeading, strings.Join(bad, "\n  "))
	}
	return nil
}

// firstDiffLine is the 1-based line of now where it first differs from want.
func firstDiffLine(want, now []byte) int {
	w := strings.Split(strings.ReplaceAll(string(want), "\r\n", "\n"), "\n")
	n := strings.Split(strings.ReplaceAll(string(now), "\r\n", "\n"), "\n")
	for i := range n {
		if i >= len(w) || w[i] != n[i] {
			return i + 1
		}
	}
	return len(n)
}

// waitCommitStage waits for the commit stage run of the pushed commit
// (optivem/gh-optivem#393): the workflow is stories.commit-stage-workflow
// (default commit-stage), found by the commit's SHA within
// stories.commit-stage-timeout (default 10m). Green stamps commit-stage-green
// true. Red stamps it false and gives the fix its reason: the failed runs and
// their failed logs (verify_failure_output) and the pushed change's files
// (phase-changed-files). No run in time, or runs that cannot be read, fail
// the step naming the workflow and the SHA: never a guess.
func (a actions) waitCommitStage(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionWaitCommitStage, err)}
	}
	sha := strings.TrimSpace(ctx.GetString(CtxKeyStoryCodeCommit))
	if sha == "" {
		return fail(fmt.Errorf("%s not in Context: push-story-code runs first", CtxKeyStoryCodeCommit))
	}
	if a.deps.Config == nil {
		return fail(fmt.Errorf("no gh-optivem config wired (driver bug)"))
	}
	workflow := a.deps.Config.Stories.CommitStageWorkflowOrDefault()
	limit, err := a.deps.Config.Stories.CommitStageTimeoutOrDefault()
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(a.deps.Out.Phase, "Waiting for the %s run of %s (up to %s for it to start).\n", workflow, sha, limit)
	res, err := commitStageHost(a).CommitStageCI(sha, workflow, limit)
	if err != nil {
		return fail(err)
	}
	ctx.Set(CtxKeyCommitStageGreen, res.Green)
	if res.Green {
		fmt.Fprintf(a.deps.Out.Phase, "The commit stage is green on %s (%d run(s)).\n", sha, res.Runs)
		return statemachine.Outcome{}
	}
	failed := "(no failed run named)"
	if len(res.Failed) > 0 {
		failed = strings.Join(res.Failed, ", ")
	}
	ctx.Set(CtxKeyTrunkCIRuns, trunkCIRuns(res.FailedRuns()))
	reason := fmt.Sprintf("The commit stage failed on the story's code, pushed to trunk as commit %s: %s. Fix the system code so the commit stage passes; the story's acceptance tests and the rest of the test side stay as they are.", sha, failed)
	ctx.Set(CtxKeyTrunkCIFailure, reason)
	ctx.Set("verify_failure_output", reason+a.trunkCIFailedLogs(ctx))
	if base := strings.TrimSpace(ctx.GetString(CtxKeyStoryCodeBase)); base != "" {
		out, err := a.gitIn(a.deps.RepoPath, "diff", "--name-only", base, sha)
		if err != nil {
			return fail(fmt.Errorf("list the files of the pushed change %s..%s: %w (%s)", base, sha, err, strings.TrimSpace(string(out))))
		}
		if files := strings.TrimSpace(string(out)); files != "" {
			ctx.Set("phase-changed-files", files)
		}
	}
	fmt.Fprintf(a.deps.Out.Phase, "The commit stage is red on %s: %s; the story stays %s and gets a fix.\n", sha, failed, tracker.StatusCodeInProgress)
	return statemachine.Outcome{}
}

// moveToDevelopmentDone sets the story to Development Done once the commit
// stage of its pushed code is green (optivem/gh-optivem#393).
func (a actions) moveToDevelopmentDone(ctx *statemachine.Context) statemachine.Outcome {
	handle := ctx.GetString(CtxKeyIssueHandle)
	if handle == "" {
		return statemachine.Outcome{Err: fmt.Errorf("%s: issue-handle not in Context", ActionMoveToDevelopmentDone)}
	}
	if err := a.deps.Tracker.SetStatus(context.Background(), handle, tracker.StatusDevelopmentDone); err != nil {
		return statemachine.Outcome{Err: fmt.Errorf("%s: the code is on trunk and its commit stage is green, but the story could not be set to %s: %w", ActionMoveToDevelopmentDone, tracker.StatusDevelopmentDone, err)}
	}
	fmt.Fprintf(a.deps.Out.Phase, "Moved card to %s.\n", tracker.StatusDevelopmentDone)
	return statemachine.Outcome{}
}

// codeSideStage stamps the code side's stage from the ticket status
// (optivem/gh-optivem#393): Tests Approved brings trunk in (it holds the
// approved tests) and writes the code on it; Code In Progress belongs to
// another run (tracker.ErrClaimLost, the ticket unchanged); Development Done
// and later have nothing left to do here. Any other status is not a stage
// the run can tell, so it stops.
func (a actions) codeSideStage(ctx *statemachine.Context, ticket, status string) statemachine.Outcome {
	id := strings.TrimPrefix(ticket, "#")
	switch status {
	case tracker.StatusTestsApproved:
		repo := prstep.GitRepo{Git: a.deps.Git, Dir: a.deps.RepoPath}
		trunk, err := repo.DefaultBranch()
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionStoryStage, err)}
		}
		if err := repo.SyncBase(trunk); err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: bring in origin/%s, which holds the story's approved tests: %w", ActionStoryStage, trunk, err)}
		}
		names, err := a.storyDisabledTestNames(ticket)
		if err != nil {
			return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionStoryStage, err)}
		}
		if len(names) > 0 {
			ctx.Set("test-names", names)
		}
		ctx.Set(CtxKeyStoryStage, prstep.StageCode)
		ctx.Set(CtxKeyStoryFixRun, false)
		fmt.Fprintf(a.deps.Out.Phase, "Story #%s: %s, code stage on trunk (brought in origin/%s).\n", id, status, trunk)
		return statemachine.Outcome{}
	case tracker.StatusCodeInProgress:
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w: %s is %s: another run is writing its code (a run that stopped leaves it there: set it back to %s to start the code again)", ActionStoryStage, tracker.ErrClaimLost, storyRef(ctx), status, tracker.StatusTestsApproved)}
	case tracker.StatusDevelopmentDone, tracker.StatusInAcceptance, tracker.StatusDone:
		ctx.Set(CtxKeyStoryStage, prstep.StageDone)
		fmt.Fprintf(a.deps.Out.Phase, "Story #%s: %s, its code is on trunk; nothing to do.\n", id, status)
		return statemachine.Outcome{}
	}
	return statemachine.Outcome{Err: fmt.Errorf("%s: %s has status %q, which is no stage of a story's tests or code", ActionStoryStage, storyRef(ctx), status)}
}

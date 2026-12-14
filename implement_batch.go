// implement_batch.go is `gh optivem implement` with no issue
// (optivem/gh-optivem#320): one run advances several ready stories, each to
// its next PR or end state. Stories that change different use cases run in
// parallel, stories that change the same use case one after the other, and no
// new story starts while the PRs waiting for review are at or above the
// stories.review-limit setting (per reviewer). The scheduling lives in
// internal/atdd/runtime/batch; this file wires the tracker, the per-story
// checkouts and the child runs into it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/batch"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/factory"
	"github.com/optivem/gh-optivem/internal/kernel/approval"
	"github.com/optivem/gh-optivem/internal/kernel/cmdctx"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// batchResult is the headless result of a run with no issue: one line of
// JSON, the last line of stdout. Result is the worst story outcome: failed
// when a story failed (or the queue could not be read), needs-approval when a
// story waits on a person or a review, or the review limit kept it from
// starting, otherwise done.
type batchResult struct {
	Result  string       `json:"result"`
	Error   string       `json:"error,omitempty"`
	Stories []batchStory `json:"stories"`
	Limit   int          `json:"review_limit,omitempty"`
}

// batchStory is one story of the headless batch result. Result is the story
// run's own result, or "not-started" (Reason says why).
type batchStory struct {
	Issue   string `json:"issue"`
	UseCase string `json:"use_case,omitempty"`
	Result  string `json:"result"`
	Reason  string `json:"reason,omitempty"`
	Error   string `json:"error,omitempty"`
}

// resultNotStarted is the batch result of a story the run did not start.
const resultNotStarted = "not-started"

// runImplementBatch runs `implement` with no issue.
func runImplementBatch(cmd *cobra.Command, f *driverRunFlags) {
	stdout := cmd.OutOrStdout()
	fail := func(err error) {
		if err != nil && f.headless {
			_ = json.NewEncoder(stdout).Encode(batchResult{Result: driver.ResultFailed, Error: err.Error(), Stories: []batchStory{}})
		}
		exitOnError(err)
	}
	if f.manualAgents {
		fail(errors.New("--manual-agents needs one issue: manual dispatch waits for an operator, and stories run side by side here"))
	}
	resolvedConfigPath, _ := projectconfig.ResolvePath(projectConfigPath)
	exportConfigForShellOuts(resolvedConfigPath)
	cfg, err := runImplementPreflight(resolvedConfigPath, f.workspace, false)
	fail(err)
	ctx := context.Background()
	tr, err := factory.Open(ctx, cfg.Project)
	fail(err)
	lister, ok := tr.(tracker.StatusLister)
	if !ok {
		fail(fmt.Errorf("the %s tracker cannot list its ready stories; pass an issue", cfg.Project.Provider))
	}
	stories, err := readyStories(ctx, tr, lister)
	fail(err)
	runner, err := newStoryRunner(resolvedConfigPath, f, cmdctx.Approval(cmd))
	fail(err)

	limit := cfg.Stories.ReviewWaitLimit()
	results := batch.Run(ctx, batch.Options{
		Stories: stories,
		Limit:   limit,
		LimitWhy: fmt.Sprintf("stories.review-limit %d per reviewer x stories.reviewers %d",
			cfg.Stories.ReviewLimitOrDefault(), cfg.Stories.ReviewersOrDefault()),
		Waiting:  func(ctx context.Context) (int, error) { return waitingForReview(ctx, lister) },
		RunStory: runner.run,
		Out:      cmd.ErrOrStderr(),
	})
	res := summarizeBatch(results, limit)
	if f.headless {
		if err := json.NewEncoder(stdout).Encode(res); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "gh optivem: write headless result: %v\n", err)
		}
	}
	runExitHooks()
	switch res.Result {
	case driver.ResultFailed:
		os.Exit(driver.ExitCodeFailed)
	case driver.ResultNeedsApproval:
		os.Exit(driver.ExitCodePendingHuman)
	}
}

// readyStories reads the ready queue (Todo, oldest first) and each story's
// use case from its body.
func readyStories(ctx context.Context, tr tracker.Tracker, lister tracker.StatusLister) ([]batch.Story, error) {
	issues, err := lister.ListByStatus(ctx, tracker.StatusTodo)
	if err != nil {
		return nil, fmt.Errorf("read the ready stories: %w", err)
	}
	stories := make([]batch.Story, 0, len(issues))
	for _, i := range issues {
		body, err := tr.ReadBody(ctx, i)
		if err != nil {
			return nil, fmt.Errorf("read the body of #%s: %w", i.ID, err)
		}
		stories = append(stories, batch.Story{ID: i.ID, Title: i.Title, UseCase: actions.StoryUseCase(body)})
	}
	return stories, nil
}

// waitingForReview counts the stories whose PR waits for review: the tickets
// In review (tests) or In review (code), one per open story PR.
func waitingForReview(ctx context.Context, lister tracker.StatusLister) (int, error) {
	n := 0
	for _, status := range []string{tracker.StatusInReviewTests, tracker.StatusInReviewCode} {
		issues, err := lister.ListByStatus(ctx, status)
		if err != nil {
			return 0, err
		}
		n += len(issues)
	}
	return n, nil
}

// summarizeBatch turns the story results into the batch result.
func summarizeBatch(results []batch.Result, limit int) batchResult {
	res := batchResult{Result: driver.ResultDone, Stories: []batchStory{}, Limit: limit}
	for _, r := range results {
		s := batchStory{Issue: r.Story.ID, UseCase: r.Story.UseCase, Result: r.Outcome, Reason: r.Reason}
		if !r.Started {
			s.Result = resultNotStarted
		}
		if r.Err != nil {
			s.Error = r.Err.Error()
		}
		switch {
		case r.Failed():
			res.Result = driver.ResultFailed
		// A story the review limit kept from starting waits on the
		// reviewers: the run did not finish its work.
		case !r.Started, r.Outcome == driver.ResultNeedsApproval, r.Outcome == driver.ResultWaitingForReview:
			if res.Result == driver.ResultDone {
				res.Result = driver.ResultNeedsApproval
			}
		}
		res.Stories = append(res.Stories, s)
	}
	return res
}

// storyRunner runs one story as a child `gh optivem implement <N> --headless`
// in the story's own checkout: a linked git worktree next to the main one,
// which gets its own compose project and host ports (optivem/gh-optivem#333),
// so stories running side by side never share a branch, a working tree or a
// stack. The worktree is kept, so the story's next run resumes from it.
type storyRunner struct {
	root       string // main checkout root
	configPath string // absolute gh-optivem.yaml of the main checkout
	exe        string
	args       []string // flags passed on to every child run
	env        []string
	mu         sync.Mutex // serializes `git worktree add`
}

func newStoryRunner(configPath string, f *driverRunFlags, r approval.Resolved) (*storyRunner, error) {
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--show-toplevel").Output()
	if err != nil {
		return nil, fmt.Errorf("a run with no issue needs a git checkout (one worktree per story): git rev-parse: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate the gh-optivem binary for the story runs: %w", err)
	}
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return nil, err
	}
	return &storyRunner{
		root:       filepath.Clean(strings.TrimSpace(string(out))),
		configPath: abs,
		exe:        exe,
		args:       childFlags(f),
		env:        approvalEnv(r),
	}, nil
}

// childFlags are the parent's flags a story run gets too. The workspace is
// passed only when set: the default (the checkout's parent directory) is the
// same for a sibling worktree.
func childFlags(f *driverRunFlags) []string {
	args := []string{"--headless", "--keep-runs", strconv.Itoa(f.keepRuns), "--keep-run-history", strconv.Itoa(f.keepRunHistory)}
	if f.workspace != "" {
		if abs, err := filepath.Abs(f.workspace); err == nil {
			args = append(args, "--workspace", abs)
		}
	}
	if f.reference != "" {
		if abs, err := filepath.Abs(f.reference); err == nil {
			args = append(args, "--reference", abs)
		}
	}
	return args
}

// approvalEnv passes the parent's approval policy to a child run.
func approvalEnv(r approval.Resolved) []string {
	if !r.Auto {
		return nil
	}
	return []string{approval.EnvAuto + "=true", approval.EnvConfirm + "=" + r.ConfirmFloorString()}
}

// storyWorktree is the checkout of story id: a sibling of the main checkout.
func storyWorktree(root, id string) string {
	return filepath.Join(filepath.Dir(root), filepath.Base(root)+"-story-"+id)
}

// childConfigPath is the story checkout's copy of the project config: the
// same path inside the worktree when the config lives in the main checkout,
// otherwise the config itself.
func childConfigPath(root, configPath, worktree string) string {
	rel, err := filepath.Rel(root, configPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return configPath
	}
	return filepath.Join(worktree, rel)
}

func (r *storyRunner) run(ctx context.Context, s batch.Story) (string, error) {
	wt := storyWorktree(r.root, s.ID)
	if err := r.ensureWorktree(ctx, wt); err != nil {
		return "", err
	}
	logPath := filepath.Join(wt, ".gh-optivem", "implement-story.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return "", err
	}
	logFile, err := os.Create(logPath)
	if err != nil {
		return "", err
	}
	defer logFile.Close()
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, r.exe, append([]string{"implement", s.ID}, r.args...)...)
	cmd.Dir = wt
	cmd.Env = append(append(os.Environ(), "GH_OPTIVEM_CONFIG="+childConfigPath(r.root, r.configPath, wt)), r.env...)
	cmd.Stdout = io.MultiWriter(&stdout, logFile)
	cmd.Stderr = logFile
	runErr := cmd.Run()
	return childOutcome(stdout.Bytes(), runErr, logPath)
}

func (r *storyRunner) ensureWorktree(ctx context.Context, wt string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := os.Stat(wt); err == nil {
		return nil
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", r.root, "worktree", "add", "--detach", wt).CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree add %s: %w\n%s", wt, err, out)
	}
	return nil
}

// childOutcome reads a story run's result from the last line of its stdout
// (the headless result). A failed result is an error naming the log.
func childOutcome(stdout []byte, runErr error, logPath string) (string, error) {
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	var rep driver.RunReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &rep); err != nil || rep.Result == "" {
		if runErr == nil {
			runErr = errors.New("no headless result on its last stdout line")
		}
		return "", fmt.Errorf("story run ended without a result (%v); log: %s", runErr, logPath)
	}
	if rep.Result == driver.ResultFailed {
		msg := rep.Error
		if rep.FailedStep != "" {
			msg = rep.FailedStep + ": " + msg
		}
		return "", fmt.Errorf("%s; log: %s", msg, logPath)
	}
	return rep.Result, nil
}

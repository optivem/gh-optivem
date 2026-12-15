// implement_batch.go is `gh optivem implement` with no issue
// (optivem/gh-optivem#320): one run advances several ready stories, each to
// its next review or end state. Stories that change different use cases run
// in parallel, stories that change the same use case one after the other, and
// no new story starts while the stories whose tests wait for review are at or
// above the stories.review-limit setting (per reviewer). The scheduling lives in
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/batch"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/driver"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/repolocator"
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
	staleAfter, err := cfg.Stories.PickUpStaleAfterOrDefault()
	fail(err)
	stories, err := readyStories(ctx, tr, lister, staleAfter, cmd.ErrOrStderr())
	fail(err)
	located, err := repolocator.Resolve(cfg, f.workspace, "")
	fail(err)
	runner, err := newStoryRunner(resolvedConfigPath, f, cmdctx.Approval(cmd), located.Local, cfg.RepoStrategy == projectconfig.RepoStrategyMonoRepo)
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

// readyStories reads the queue: the stories whose tests were approved first
// (Tests Approved, optivem/gh-optivem#399: their code side; finishing a
// reviewed story lowers work in progress before new test work starts), then
// the ones whose tests were sent back (optivem/gh-optivem#392,
// sentBackStories), then the ready ones (Ready), each oldest first, with each
// story's use case from its body. The run of a Tests Approved story claims it
// (Tests Approved -> Code In Progress), as when it is named.
//
// While a regression bug is open (optivem/gh-optivem#395) the Ready stories are
// skipped, with the reason written to out, and the approved and sent-back
// stories stay; the regression bug itself stays too. A failed read of the open
// regressions fails the batch, never reads as "none open".
func readyStories(ctx context.Context, tr tracker.Tracker, lister tracker.StatusLister, staleAfter time.Duration, out io.Writer) ([]batch.Story, error) {
	issues, err := lister.ListByStatus(ctx, tracker.StatusTestsApproved)
	if err != nil {
		return nil, fmt.Errorf("read the stories in %s: %w", tracker.StatusTestsApproved, err)
	}
	sentBack, err := sentBackStories(ctx, tr, lister, time.Now(), staleAfter)
	if err != nil {
		return nil, err
	}
	issues = append(issues, sentBack...)
	open, err := tracker.OpenRegressions(ctx, tr)
	if err != nil {
		return nil, err
	}
	ready, err := lister.ListByStatus(ctx, tracker.StatusReady)
	if err != nil {
		return nil, fmt.Errorf("read the ready stories: %w", err)
	}
	var newWork []tracker.Issue
	for _, i := range ready {
		if tracker.BlocksNewWork(tracker.StatusReady, i.Handle, open) {
			fmt.Fprintf(out, "Skipping #%s %s: %v\n", i.ID, i.Title, tracker.RegressionBlockedError(open))
			continue
		}
		newWork = append(newWork, i)
	}
	issues = append(issues, newWork...)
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

// sentBackStories lists the stories whose tests a person sent back
// (optivem/gh-optivem#392): in Tests In Progress, their tests pushed (a Story
// tests comment) and nobody picked them up since, or only by a pick-up older
// than staleAfter (stories.pick-up-stale-after, optivem/gh-optivem#398: its run
// crashed, so it counts as released). A story in Tests In Progress with no
// Story tests comment is being written by a run and is left out. A tracker
// without comments has no sent-back story.
func sentBackStories(ctx context.Context, tr tracker.Tracker, lister tracker.StatusLister, now time.Time, staleAfter time.Duration) ([]tracker.Issue, error) {
	commenter, ok := tr.(tracker.Commenter)
	if !ok {
		return nil, nil
	}
	issues, err := lister.ListByStatus(ctx, tracker.StatusTestsInProgress)
	if err != nil {
		return nil, fmt.Errorf("read the stories in %s: %w", tracker.StatusTestsInProgress, err)
	}
	var out []tracker.Issue
	for _, i := range issues {
		comments, err := commenter.Comments(ctx, i.Handle)
		if err != nil {
			return nil, fmt.Errorf("read the comments of #%s: %w", i.ID, err)
		}
		if sb := tracker.ReadSentBack(comments, now, staleAfter); sb.Pushed && sb.PickedUp == "" {
			out = append(out, i)
		}
	}
	return out, nil
}

// waitingForReview counts the stories whose tests wait for review: the
// tickets in Tests In Review. Development Done is a finished code side with no
// review (optivem/gh-optivem#393, #397), so it is not counted.
func waitingForReview(ctx context.Context, lister tracker.StatusLister) (int, error) {
	issues, err := lister.ListByStatus(ctx, tracker.StatusTestsInReview)
	if err != nil {
		return 0, err
	}
	return len(issues), nil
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
// in the story's own checkouts: a linked git worktree of every repo of the
// project, which gets its own compose project and host ports
// (optivem/gh-optivem#333), so stories running side by side never share a
// branch, a working tree or a stack (optivem/gh-optivem#371). The worktrees
// are kept, so the story's next run resumes from them.
type storyRunner struct {
	root       string   // main checkout root
	clones     []string // the project's local clones (the main checkout among them)
	workspace  string   // the parent's absolute --workspace, "" when unset
	monoRepo   bool     // repo-strategy mono-repo: a child with no --workspace finds its repo by walking up from its directory
	configPath string   // absolute gh-optivem.yaml of the main checkout
	exe        string
	args       []string // flags passed on to every child run
	env        []string
	mu         sync.Mutex // serializes `git worktree add`
}

func newStoryRunner(configPath string, f *driverRunFlags, r approval.Resolved, local map[string]string, monoRepo bool) (*storyRunner, error) {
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
	clones := make([]string, 0, len(local))
	for _, p := range local {
		clones = append(clones, p)
	}
	sort.Strings(clones)
	workspace := ""
	if f.workspace != "" {
		if workspace, err = filepath.Abs(f.workspace); err != nil {
			return nil, err
		}
	}
	return &storyRunner{
		root:       filepath.Clean(strings.TrimSpace(string(out))),
		clones:     clones,
		workspace:  workspace,
		monoRepo:   monoRepo,
		configPath: abs,
		exe:        exe,
		args:       childFlags(f),
		env:        approvalEnv(r),
	}, nil
}

// childFlags are the parent's flags a story run gets too. The workspace is
// not among them: it depends on the story (storyLayout.childArgs).
func childFlags(f *driverRunFlags) []string {
	args := []string{"--headless", "--keep-runs", strconv.Itoa(f.keepRuns), "--keep-run-history", strconv.Itoa(f.keepRunHistory)}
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

// storyWorktree is the checkout of story id in a mono-repo project run with
// no --workspace: a sibling of the main checkout.
func storyWorktree(root, id string) string {
	return filepath.Join(filepath.Dir(root), filepath.Base(root)+"-story-"+id)
}

// storyCheckout is one repo's worktree of a story.
type storyCheckout struct {
	clone    string // the main clone the worktree is added from
	worktree string
}

// storyLayout is where story id's checkouts live and how its child run finds
// them.
type storyLayout struct {
	dir       string // the child's working directory: the main checkout's worktree
	workspace string // the child's --workspace; "" keeps the parent's
	checkouts []storyCheckout
}

// storyCheckouts lays out story id's checkouts. A mono-repo project run
// with no --workspace keeps one worktree next to the main checkout
// (storyWorktree): its child finds the repo by walking up from that worktree.
// Every other project gets a story workspace next to the workspace,
// <workspace>-story-<id>, holding one worktree of every repo under the
// repo's own name, so the child run, pointed at it with --workspace,
// resolves every repo to this story's worktree and never to a checkout
// another story uses. workspace is the parent's --workspace (default: the
// main checkout's parent directory); clones are the project's local clones.
func storyCheckouts(root, workspace string, clones []string, id string, monoRepo bool) (storyLayout, error) {
	root = filepath.Clean(root)
	var others []string
	for _, c := range clones {
		if c = filepath.Clean(c); !samePath(c, root) {
			others = append(others, c)
		}
	}
	if len(others) == 0 && monoRepo && workspace == "" {
		wt := storyWorktree(root, id)
		return storyLayout{dir: wt, checkouts: []storyCheckout{{clone: root, worktree: wt}}}, nil
	}
	if workspace == "" {
		workspace = filepath.Dir(root)
	}
	workspace = filepath.Clean(workspace)
	ws := filepath.Join(filepath.Dir(workspace), filepath.Base(workspace)+"-story-"+id)
	l := storyLayout{dir: filepath.Join(ws, filepath.Base(root)), workspace: ws}
	l.checkouts = append(l.checkouts, storyCheckout{clone: root, worktree: l.dir})
	seen := map[string]string{strings.ToLower(filepath.Base(root)): root}
	for _, c := range others {
		name := filepath.Base(c)
		if prev, ok := seen[strings.ToLower(name)]; ok {
			return storyLayout{}, fmt.Errorf("story %s: clones %s and %s share the folder name %q, so they cannot both be checked out in the story workspace %s", id, prev, c, name, ws)
		}
		seen[strings.ToLower(name)] = c
		l.checkouts = append(l.checkouts, storyCheckout{clone: c, worktree: filepath.Join(ws, name)})
	}
	return l, nil
}

// samePath reports whether a and b name the same folder (case-insensitive on
// Windows).
func samePath(a, b string) bool {
	if os.PathSeparator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// childArgs are the child run's flags: the shared ones plus the story's
// workspace, when it has one.
func (l storyLayout) childArgs(shared []string) []string {
	args := append([]string(nil), shared...)
	if l.workspace != "" {
		args = append(args, "--workspace", l.workspace)
	}
	return args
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
	layout, err := storyCheckouts(r.root, r.workspace, r.clones, s.ID, r.monoRepo)
	if err != nil {
		return "", err
	}
	if err := r.ensureWorktrees(ctx, layout); err != nil {
		return "", err
	}
	wt := layout.dir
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
	cmd := exec.CommandContext(ctx, r.exe, append([]string{"implement", s.ID}, layout.childArgs(r.args)...)...)
	cmd.Dir = wt
	cmd.Env = append(append(os.Environ(), "GH_OPTIVEM_CONFIG="+childConfigPath(r.root, r.configPath, wt)), r.env...)
	cmd.Stdout = io.MultiWriter(&stdout, logFile)
	cmd.Stderr = logFile
	runErr := cmd.Run()
	return childOutcome(stdout.Bytes(), runErr, logPath)
}

// ensureWorktrees adds each missing worktree of the story, detached at its
// clone's HEAD; one that exists is kept (the story resumes from it).
func (r *storyRunner) ensureWorktrees(ctx context.Context, l storyLayout) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range l.checkouts {
		if _, err := os.Stat(c.worktree); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(c.worktree), 0o755); err != nil {
			return err
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", c.clone, "worktree", "add", "--detach", c.worktree).CombinedOutput(); err != nil {
			return fmt.Errorf("git worktree add %s (from %s): %w\n%s", c.worktree, c.clone, err, out)
		}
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

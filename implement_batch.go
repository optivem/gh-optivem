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
	"os/signal"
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
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker/markdown"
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

// resultInterrupted is the batch result of a story whose child run was
// cancelled with the batch (Ctrl-C).
const resultInterrupted = batch.OutcomeInterrupted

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
	// Ctrl-C (SIGINT) cancels the run: every running story child is stopped
	// and reported as interrupted (optivem/gh-optivem#375).
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stopSignals()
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
	// A markdown board lives in the checkout, and each story child runs in a
	// worktree with its own copy of it: point the children at the main board
	// so every story's moves land there (optivem/gh-optivem#373).
	runner.env = append(runner.env, boardEnv(tr)...)
	runner.inFlight, err = openPredecessors(ctx, tr, lister, stories)
	fail(err)

	runner.pruneDone(ctx, storyDone(tr), cmd.ErrOrStderr())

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
	stopSignals()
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

// readyStories reads the queue: the stories whose design was approved first
// (Design Approved, optivem/gh-optivem#557), then those whose tests were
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
	issues, err := lister.ListByStatus(ctx, tracker.StatusDesignApproved)
	if err != nil {
		return nil, fmt.Errorf("read the stories in %s: %w", tracker.StatusDesignApproved, err)
	}
	approved, err := lister.ListByStatus(ctx, tracker.StatusTestsApproved)
	if err != nil {
		return nil, fmt.Errorf("read the stories in %s: %w", tracker.StatusTestsApproved, err)
	}
	issues = append(issues, approved...)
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
// tickets in Acceptance Tests Drafted or In Review. Development Done is a finished code side with no
// review (optivem/gh-optivem#393, #397), so it is not counted.
func waitingForReview(ctx context.Context, lister tracker.StatusLister) (int, error) {
	n := 0
	for _, status := range []string{tracker.StatusAcceptanceTestsDrafted, tracker.StatusTestsInReview} {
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
		case r.Failed(), r.Outcome == resultInterrupted:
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

	// prMerged tells whether a story's review PR is merged (gh pr view by
	// default; tests swap it).
	prMerged func(ctx context.Context, pr string) (bool, error)
	// pending maps a use case to the open review PR of the story that last
	// ran on it in this batch: the next story on that use case starts only
	// once it is merged (optivem/gh-optivem#372).
	pending map[string]string
	pendMu  sync.Mutex
	// inFlight maps a use case to the stories of earlier runs not merged yet
	// (Tests In Review up to In Acceptance): a story on that use case does not
	// start.
	inFlight map[string][]string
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
		prMerged:   ghPRMerged,
		pending:    map[string]string{},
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

// boardEnv points a story child at the main checkout's board when the
// tracker is a markdown board; any other tracker needs nothing.
func boardEnv(tr tracker.Tracker) []string {
	if mt, ok := tr.(*markdown.Tracker); ok {
		return []string{factory.EnvBoardDir + "=" + mt.BoardDir()}
	}
	return nil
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
	if err := r.waitForPredecessor(ctx, s); err != nil {
		return "", err
	}
	batch.Announce(ctx)
	layout, err := storyCheckouts(r.root, r.workspace, r.clones, s.ID, r.monoRepo)
	if err != nil {
		return "", err
	}
	if err := r.ensureWorktrees(ctx, layout); err != nil {
		return "", err
	}
	wt := layout.dir
	logPath := filepath.Join(wt, ".gh-optivem", "implement-story.log")
	logFile, err := openStoryLog(logPath, s.ID)
	if err != nil {
		return "", err
	}
	defer logFile.Close()
	cmd := exec.CommandContext(ctx, r.exe, append([]string{"implement", s.ID}, layout.childArgs(r.args)...)...)
	cmd.Dir = wt
	cmd.Env = append(append(os.Environ(), "GH_OPTIVEM_CONFIG="+childConfigPath(r.root, r.configPath, wt)), r.env...)
	rep, err := runChild(ctx, cmd, logFile, logPath)
	r.notePending(s, rep)
	return rep.Result, err
}

// openStoryLog opens the story's log for appending, so an earlier run's log
// is kept (optivem/gh-optivem#375), and starts this run's section with a
// header line.
func openStoryLog(path, id string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(f, "=== story %s: run started %s ===\n", id, time.Now().Format(time.RFC3339))
	return f, nil
}

// childStopGrace is how long a cancelled child gets to stop after the
// interrupt before it is killed.
const childStopGrace = 30 * time.Second

// runChild runs the story child (cmd was made with exec.CommandContext(ctx))
// and returns its run report, parsed once by childOutcome. When ctx is
// cancelled (Ctrl-C of the batch) the child is interrupted, then killed after
// childStopGrace (an interrupt is not supported on Windows: it is killed at
// once), and the report's result is resultInterrupted with no error.
func runChild(ctx context.Context, cmd *exec.Cmd, logFile io.Writer, logPath string) (driver.RunReport, error) {
	var stdout bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, logFile)
	cmd.Stderr = logFile
	cmd.Cancel = func() error {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = childStopGrace
	runErr := cmd.Run()
	if ctx.Err() != nil {
		fmt.Fprintf(logFile, "=== interrupted: the batch run was cancelled ===\n")
		return driver.RunReport{Result: resultInterrupted}, nil
	}
	return childOutcome(stdout.Bytes(), runErr, logPath)
}

// notePending remembers the review PR a story run left open on its use case,
// so the next story on that use case waits for the merge; a story whose run
// ended any other way leaves nothing pending.
func (r *storyRunner) notePending(s batch.Story, rep driver.RunReport) {
	if s.UseCase == "" {
		return
	}
	r.pendMu.Lock()
	defer r.pendMu.Unlock()
	delete(r.pending, s.UseCase)
	if rep.Result == driver.ResultWaitingForReview && rep.PR != "" {
		r.pending[s.UseCase] = rep.PR
	}
}

// waitForPredecessor keeps a story from starting while the review PR of the
// story before it on the same use case is open: stacking on the unmerged
// branch would make this story's PR carry the predecessor's diff, so it
// starts from the default branch once that PR is merged
// (optivem/gh-optivem#372). Until then it is not started in this run
// (batch.Deferred); a later run takes it.
func (r *storyRunner) waitForPredecessor(ctx context.Context, s batch.Story) error {
	if s.UseCase == "" {
		return nil
	}
	r.pendMu.Lock()
	pr := r.pending[s.UseCase]
	r.pendMu.Unlock()
	if pr == "" {
		if open := r.inFlight[s.UseCase]; len(open) > 0 {
			return batch.Deferred(fmt.Sprintf("waits for #%s, earlier work on %s that is not merged yet, to merge", strings.Join(open, ", #"), s.UseCase))
		}
		return nil
	}
	merged, err := r.prMerged(ctx, pr)
	if err != nil {
		return fmt.Errorf("check whether %s, the PR of the story before %s on %s, is merged: %w", pr, s.Ref(), s.UseCase, err)
	}
	if !merged {
		return batch.Deferred(fmt.Sprintf("waits for %s, the PR of the story before it on %s, to merge", pr, s.UseCase))
	}
	r.pendMu.Lock()
	delete(r.pending, s.UseCase)
	r.pendMu.Unlock()
	return nil
}

// openPredecessorStatuses are the statuses of a story whose work is not yet
// merged into the default branch: from its tests' review up to, not
// including, Done.
var openPredecessorStatuses = []string{
	tracker.StatusAcceptanceTestsDrafted, tracker.StatusTestsInReview, tracker.StatusTestsApproved, tracker.StatusDesignDrafted,
	tracker.StatusDesignInReview, tracker.StatusDesignApproved, tracker.StatusCodeInProgress,
	tracker.StatusDevelopmentDone, tracker.StatusInAcceptance,
}

// openPredecessors lists, per use case, the stories of earlier runs that are
// not merged yet (openPredecessorStatuses), as "<id> (<status>)"; the stories
// of this batch's own queue are left out, since their lane runs them in order
// (optivem/gh-optivem#372). A failed read fails the batch, never reads as
// "none open".
func openPredecessors(ctx context.Context, tr tracker.Tracker, lister tracker.StatusLister, queue []batch.Story) (map[string][]string, error) {
	inQueue := map[string]bool{}
	for _, s := range queue {
		inQueue[s.ID] = true
	}
	out := map[string][]string{}
	for _, status := range openPredecessorStatuses {
		issues, err := lister.ListByStatus(ctx, status)
		if err != nil {
			return nil, fmt.Errorf("read the stories in %s: %w", status, err)
		}
		for _, i := range issues {
			if inQueue[i.ID] {
				continue
			}
			body, err := tr.ReadBody(ctx, i)
			if err != nil {
				return nil, fmt.Errorf("read the body of #%s: %w", i.ID, err)
			}
			if uc := actions.StoryUseCase(body); uc != "" {
				out[uc] = append(out[uc], fmt.Sprintf("%s (%s)", i.ID, status))
			}
		}
	}
	return out, nil
}

// ghPRMerged asks gh whether the pull request is merged.
func ghPRMerged(ctx context.Context, pr string) (bool, error) {
	out, err := exec.CommandContext(ctx, "gh", "pr", "view", pr, "--json", "state", "--jq", ".state").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("gh pr view %s: %w\n%s", pr, err, out)
	}
	return strings.TrimSpace(string(out)) == "MERGED", nil
}

// ensureWorktrees adds each missing worktree of the story, detached at the
// latest commit of the clone's default branch (optivem/gh-optivem#372). One
// that exists must be a worktree of its clone, else the run fails: it is
// brought up to date when it is a clean detached checkout behind the default
// branch, and kept when it is on a branch (the story resumes its own work).
func (r *storyRunner) ensureWorktrees(ctx context.Context, l storyLayout) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range l.checkouts {
		base, err := defaultBase(ctx, c.clone)
		if err != nil {
			return err
		}
		if _, err := os.Stat(c.worktree); err == nil {
			if err := refreshWorktree(ctx, c, base); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(c.worktree), 0o755); err != nil {
			return err
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", c.clone, "worktree", "add", "--detach", c.worktree, base).CombinedOutput(); err != nil {
			return fmt.Errorf("git worktree add %s (from %s at %s): %w\n%s", c.worktree, c.clone, base, err, out)
		}
	}
	return nil
}

// gitOut runs git in dir and returns its trimmed output.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// defaultBase is the ref of the latest commit of the clone's default branch:
// origin's, fetched now, when the clone has an origin; else the local main or
// master. A clone whose default branch cannot be told is an error.
func defaultBase(ctx context.Context, clone string) (string, error) {
	if ref, err := gitOut(ctx, clone, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil && strings.HasPrefix(ref, "origin/") {
		return fetchBase(ctx, clone, ref)
	}
	for _, b := range []string{"main", "master"} {
		if _, err := gitOut(ctx, clone, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b); err == nil {
			return fetchBase(ctx, clone, "origin/"+b)
		}
	}
	for _, b := range []string{"main", "master"} {
		if _, err := gitOut(ctx, clone, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
			return b, nil
		}
	}
	return "", fmt.Errorf("cannot tell the default branch of %s (no origin/HEAD, main or master): set it with `git remote set-head origin -a`", clone)
}

// fetchBase fetches origin's branch of ref ("origin/<branch>") and returns ref.
func fetchBase(ctx context.Context, clone, ref string) (string, error) {
	if out, err := gitOut(ctx, clone, "fetch", "--quiet", "origin", strings.TrimPrefix(ref, "origin/")); err != nil {
		return "", fmt.Errorf("git fetch origin %s in %s: %w\n%s", strings.TrimPrefix(ref, "origin/"), clone, err, out)
	}
	return ref, nil
}

// sameDir reports whether a and b are the same folder, symlinks resolved.
func sameDir(a, b string) bool {
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return samePath(filepath.Clean(a), filepath.Clean(b))
}

// isWorktreeOf reports whether dir is a checkout root linked to clone's
// repository.
func isWorktreeOf(ctx context.Context, dir, clone string) bool {
	top, err := gitOut(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil || !sameDir(top, dir) {
		return false
	}
	common, err := gitOut(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return false
	}
	want, err := gitOut(ctx, clone, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return err == nil && sameDir(common, want)
}

// refreshWorktree checks that the existing worktree c belongs to its clone
// and brings a detached, clean one forward to base.
func refreshWorktree(ctx context.Context, c storyCheckout, base string) error {
	if !isWorktreeOf(ctx, c.worktree, c.clone) {
		return fmt.Errorf("%s exists but is not a git worktree of %s: remove or rename it, then run again", c.worktree, c.clone)
	}
	if _, err := gitOut(ctx, c.worktree, "symbolic-ref", "-q", "HEAD"); err == nil {
		return nil // on a branch: the story's own work resumes
	}
	st, err := gitOut(ctx, c.worktree, "status", "--porcelain")
	if err != nil {
		return fmt.Errorf("could not read the status of %s: %w", c.worktree, err)
	}
	if st != "" {
		return fmt.Errorf("the story worktree %s is detached with uncommitted changes, so it cannot be moved to %s: commit or discard them, or remove the worktree", c.worktree, base)
	}
	if _, err := gitOut(ctx, c.worktree, "merge-base", "--is-ancestor", "HEAD", base); err != nil {
		return fmt.Errorf("the story worktree %s is detached at commits that are not on %s: push or discard them, or remove the worktree", c.worktree, base)
	}
	if out, err := gitOut(ctx, c.worktree, "checkout", "--quiet", "--detach", base); err != nil {
		return fmt.Errorf("move the story worktree %s to %s: %w\n%s", c.worktree, base, err, out)
	}
	return nil
}

// storyIDs lists the ids of the story checkouts that exist next to the main
// checkout: <root>-story-<id> and <workspace>-story-<id>.
func (r *storyRunner) storyIDs() []string {
	seen := map[string]bool{}
	var ids []string
	add := func(base string) {
		matches, _ := filepath.Glob(base + "-story-*")
		for _, m := range matches {
			if id := strings.TrimPrefix(filepath.Base(m), filepath.Base(base)+"-story-"); id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	add(r.root)
	ws := r.workspace
	if ws == "" {
		ws = filepath.Dir(r.root)
	}
	add(ws)
	sort.Strings(ids)
	return ids
}

// pruneDone removes the worktrees of the stories that are Done, at the start
// of a batch run (optivem/gh-optivem#372). A story whose state cannot be read,
// or a worktree that cannot be removed, is reported on out and left; neither
// stops the run.
func (r *storyRunner) pruneDone(ctx context.Context, isDone func(ctx context.Context, id string) (bool, error), out io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range r.storyIDs() {
		l, err := storyCheckouts(r.root, r.workspace, r.clones, id, r.monoRepo)
		if err != nil {
			fmt.Fprintf(out, "Not pruning the worktrees of story %s: %v\n", id, err)
			continue
		}
		done, err := isDone(ctx, id)
		if err != nil {
			fmt.Fprintf(out, "Not pruning the worktrees of story %s: its status cannot be read: %v\n", id, err)
			continue
		}
		if !done {
			continue
		}
		for _, c := range l.checkouts {
			if _, err := os.Stat(c.worktree); err != nil {
				continue
			}
			if !isWorktreeOf(ctx, c.worktree, c.clone) {
				fmt.Fprintf(out, "Not removing %s: it is not a git worktree of %s\n", c.worktree, c.clone)
				continue
			}
			// No --force: git refuses a worktree with uncommitted or untracked
			// files, so a Done story's unsaved work is reported, never discarded.
			if o, err := gitOut(ctx, c.clone, "worktree", "remove", c.worktree); err != nil {
				fmt.Fprintf(out, "Not removing %s (commit or remove its changes first): %v\n%s\n", c.worktree, err, o)
				continue
			}
			fmt.Fprintf(out, "Removed the worktree %s: story %s is Done.\n", c.worktree, id)
		}
		if l.workspace != "" {
			_ = os.Remove(l.workspace) // only when empty
		}
	}
}

// storyDone returns the check pruneDone uses: whether the story is Done, as
// the tracker reports it: closed (tracker.ClosedReader) or its status is Done
// (tracker.StatusReader), whatever the tracker or the shape of the issue handle.
func storyDone(tr tracker.Tracker) func(ctx context.Context, id string) (bool, error) {
	return func(ctx context.Context, id string) (bool, error) {
		sr, ok := tr.(tracker.StatusReader)
		if !ok {
			return false, fmt.Errorf("the %T tracker cannot read a story's status", tr)
		}
		i, err := tr.FindIssue(ctx, id)
		if err != nil {
			return false, err
		}
		// A closed story is Done whatever its status says (or cannot say).
		if cr, ok := tr.(tracker.ClosedReader); ok {
			closed, err := cr.Closed(ctx, i.Handle)
			if err != nil {
				return false, err
			}
			if closed {
				return true, nil
			}
		}
		status, err := sr.Status(ctx, i.Handle)
		if err != nil {
			return false, err
		}
		return status == tracker.StatusDone, nil
	}
}

// childOutcome reads a story run's report from the last line of its stdout
// (the headless result); it is the only parser of that line. A failed result
// is an error naming the log.
func childOutcome(stdout []byte, runErr error, logPath string) (driver.RunReport, error) {
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	var rep driver.RunReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &rep); err != nil || rep.Result == "" {
		if runErr == nil {
			runErr = errors.New("no headless result on its last stdout line")
		}
		return driver.RunReport{}, fmt.Errorf("story run ended without a result (%v); log: %s", runErr, logPath)
	}
	if rep.Result == driver.ResultFailed {
		msg := rep.Error
		if rep.FailedStep != "" {
			msg = rep.FailedStep + ": " + msg
		}
		return driver.RunReport{}, fmt.Errorf("%s; log: %s", msg, logPath)
	}
	return rep, nil
}

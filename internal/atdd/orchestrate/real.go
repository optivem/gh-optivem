package orchestrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/clauderun"
	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/process/verify/testcheck"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/agents"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// Exec runs name with args in dir and returns its combined output.
type Exec func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

// RunCommand is the real Exec.
func RunCommand(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// envExec is RunCommand with env added to the command's environment.
func envExec(env []string) Exec {
	if len(env) == 0 {
		return RunCommand
	}
	return func(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		return cmd.CombinedOutput()
	}
}

// In returns the collaborators of a ticket worked in its own checkout dir
// (Deps.ForTicket): the same wiring, every command, check and agent run in
// dir with env added.
func (r *Real) In(dir string, env []string) (TicketDeps, error) {
	c := *r
	c.Dir, c.Env, c.Exec = dir, env, envExec(env)
	d, err := c.Deps()
	if err != nil {
		return TicketDeps{}, err
	}
	return TicketDeps{Launcher: d.Launcher, Workspace: d.Workspace, Checks: d.Checks, Actions: d.Actions}, nil
}

// P0Label is the label of a ticket taken before any other.
const P0Label = "P0"

// Real wires the loop to the repository, the tracker, the agents and the
// pipeline: the same rules the story workflow runs (process-flow.yaml), called
// directly.
type Real struct {
	Cfg *projectconfig.Config
	// Dir is the repository root, where gh-optivem.yaml is.
	Dir     string
	Tracker tracker.Tracker
	// Exec runs git, gh and Self; RunCommand when nil.
	Exec Exec
	// Self is the gh-optivem binary that runs the tests.
	Self string
	// LogDir keeps each agent run's prompt and outputs.
	LogDir string
	Claude clauderun.Deps
	Out    io.Writer
	// Env is added to the environment of every command and agent run in
	// Dir (GH_OPTIVEM_CONFIG of a per-ticket checkout).
	Env []string
	// Parallel is the most tickets worked at once: above 1 the queues read
	// each ticket's use case, so tickets on one use case run one after the
	// other.
	Parallel int
	// launchAgent launches a step's own agent (the contract cycle's, the
	// tidy-up's); Launch
	// when nil.
	launchAgent func(ctx context.Context, job Job) (Report, error)
	// refactorSignal is the repo's tidy-up signal; actions.RefactorSignal
	// when nil.
	refactorSignal func(cfg *projectconfig.Config, repoPath string, out io.Writer) (bool, string, error)
	// CommitStageWait is how long the code writer waits for the commit stage
	// run of its push to start; the stories.commit-stage-timeout setting when 0.
	CommitStageWait time.Duration
	// AcceptanceWait bounds the wait for the acceptance stage's result on a
	// draft before its review; defaultAcceptanceWait when 0.
	AcceptanceWait time.Duration
	// pause waits between two reads of the pipeline; a real wait when nil.
	pause func(ctx context.Context, d time.Duration) error
	// Trunk is the branch the session works on and pushes to, in place of
	// the clone's origin/HEAD (--trunk, for a rehearsal/** branch); empty for
	// origin/HEAD.
	Trunk string
}

// Deps returns the loop's dependencies.
func (r *Real) Deps() (Deps, error) {
	if r.Exec == nil {
		r.Exec = envExec(r.Env)
	}
	if r.Out == nil {
		r.Out = io.Discard
	}
	tr, err := NewTracker(r.Tracker)
	if err != nil {
		return Deps{}, err
	}
	if r.Cfg != nil {
		stale, err := r.Cfg.Stories.PickUpStaleAfterOrDefault()
		if err != nil {
			return Deps{}, err
		}
		tr.(*realTracker).staleAfter = stale
	}
	tr.(*realTracker).useCases = r.Parallel > 1
	return Deps{
		Tracker:   tr,
		Pipeline:  r,
		Launcher:  r,
		Workspace: r,
		Checks: map[string]Step{
			CheckTestsCompile:              r.testsCompile,
			CheckTestsFailForRightReason:   r.testsFailForRightReason,
			CheckTestsCheckOutcome:         r.testsCheckOutcome,
			CheckEveryCriterionHasFailing:  r.everyCriterionHasFailing,
			CheckStoryTestsPass:            r.storyTestsPass,
			CheckApprovedTestsUnchanged:    r.approvedTestsUnchanged,
			CheckInnerLoop:                 r.innerLoop,
			CheckExternalSystemsConfigured: r.externalSystemsConfigured,
			CheckChannelsConfigured:        r.channelsConfigured,
			CheckSwitchedOnTests:           r.switchedOnTestsPass,
		},
		Actions: map[string]Step{
			ActionEnableTests:       r.enableTests,
			ActionReopenDraft:       r.reopenDraft,
			ActionDisableTests:      r.disableTests,
			ActionCommit:            r.commit,
			ActionPush:              r.push,
			ActionCommitStageGreen:  r.commitStageGreen,
			ActionPark:              r.park,
			ActionRecordTests:       r.recordTests,
			ActionResume:            r.resume,
			ActionTidyUp:            r.tidyUp,
			ActionExternalContracts: r.externalContracts,
		},
		Out: r.Out,
	}, nil
}

func (r *Real) git(ctx context.Context, args ...string) (string, error) {
	out, err := r.Exec(ctx, r.Dir, "git", args...)
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// ---------------------------------------------------------------------------
// Tracker
// ---------------------------------------------------------------------------

type realTracker struct {
	t       tracker.Tracker
	lister  tracker.StatusLister
	comment tracker.Commenter
	// run names this run in its pick-up comments; staleAfter is how old a
	// pick-up gets before its run counts as gone
	// (stories.pick-up-stale-after).
	run        string
	staleAfter time.Duration
	now        func() time.Time
	// useCases reads each queued ticket's use case (its body).
	useCases bool
}

// NewTracker adapts a tracker backend to the loop. It needs a backend that
// lists its tickets by status and takes comments.
func NewTracker(t tracker.Tracker) (Tracker, error) {
	lister, ok := t.(tracker.StatusLister)
	if !ok {
		return nil, errors.New("this tracker cannot list its tickets by status, so the autonomous session cannot read its queues")
	}
	c, ok := t.(tracker.Commenter)
	if !ok {
		return nil, errors.New("this tracker cannot comment on a ticket, so the autonomous session cannot write a failure on it")
	}
	host, _ := os.Hostname()
	run := fmt.Sprintf("gh optivem orchestrate on %s (pid %d, %s)", host, os.Getpid(), time.Now().UTC().Format(time.RFC3339))
	return &realTracker{t: t, lister: lister, comment: c, run: run, staleAfter: projectconfig.DefaultPickUpStaleAfter, now: time.Now}, nil
}

func (r *realTracker) Queue(ctx context.Context, status string) ([]Ticket, error) {
	issues, err := r.lister.ListByStatus(ctx, status)
	if err != nil {
		return nil, err
	}
	out := make([]Ticket, 0, len(issues))
	for _, i := range issues {
		t := Ticket{ID: i.ID, Title: i.Title, Handle: i.Handle}
		kind, confident, err := r.t.Classify(ctx, i)
		if err != nil {
			return nil, fmt.Errorf("read the type of #%s: %w", i.ID, err)
		}
		if confident {
			t.Kind = kindOf(kind)
		}
		if r.useCases {
			body, err := r.t.ReadBody(ctx, i)
			if err != nil {
				return nil, fmt.Errorf("read #%s: %w", i.ID, err)
			}
			t.UseCase = actions.StoryUseCase(body)
		}
		if lr, ok := r.t.(tracker.LabelReader); ok {
			labels, err := lr.Labels(ctx, i)
			if err != nil {
				return nil, fmt.Errorf("read the labels of #%s: %w", i.ID, err)
			}
			t.P0 = slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(l, P0Label) })
		}
		out = append(out, t)
	}
	return out, nil
}

func kindOf(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "feature" || k == "user story" {
		return "story"
	}
	return k
}

func (r *realTracker) Count(ctx context.Context, statuses []string) (int, error) {
	n := 0
	for _, s := range statuses {
		issues, err := r.lister.ListByStatus(ctx, s)
		if err != nil {
			return 0, err
		}
		n += len(issues)
	}
	return n, nil
}

// Claim moves the ticket and writes this run's pick-up comment on it: the
// trace the restart reads to tell a live run from a crashed one.
//
// A story whose design still needs an approval is not claimed for its code: it
// moves to Design Drafted for the design review (optivem/gh-optivem#557), and
// the claim is lost.
func (r *realTracker) Claim(ctx context.Context, t Ticket, from, to string) error {
	if from == tracker.StatusAcceptanceTestsApproved {
		routed, err := tracker.RouteToDesign(ctx, r.t, tracker.Issue{ID: t.ID, Title: t.Title, Handle: t.Handle})
		if err != nil {
			return err
		}
		if routed {
			return fmt.Errorf("%w: it changes a boundary, so it is now %s and its design is approved before its code (gh optivem session developer)", tracker.ErrClaimLost, tracker.StatusDesignDrafted)
		}
	}
	if err := r.t.Claim(ctx, t.Handle, from, to); err != nil {
		return err
	}
	if _, err := r.comment.AddComment(ctx, t.Handle, tracker.PickedUpBy(r.run)); err != nil {
		return fmt.Errorf("write the pick-up on %s: %w", t.Ref(), err)
	}
	return nil
}

// livePickUps are the pick-up comments younger than the stale limit, oldest
// first.
func (r *realTracker) livePickUps(ctx context.Context, t Ticket) ([]tracker.Comment, error) {
	cs, err := r.comment.Comments(ctx, t.Handle)
	if err != nil {
		return nil, fmt.Errorf("read the comments of %s: %w", t.Ref(), err)
	}
	var live []tracker.Comment
	for _, c := range cs {
		if strings.HasPrefix(strings.TrimSpace(c.Body), tracker.PickedUpByPrefix) && (r.staleAfter <= 0 || r.now().Sub(c.Created) <= r.staleAfter) {
			live = append(live, c)
		}
	}
	return live, nil
}

// Orphans are the tickets at status with no live pick-up: their run wrote
// its pick-up longer ago than stories.pick-up-stale-after, or none.
func (r *realTracker) Orphans(ctx context.Context, status string) ([]Ticket, error) {
	all, err := r.Queue(ctx, status)
	if err != nil {
		return nil, err
	}
	var out []Ticket
	for _, t := range all {
		live, err := r.livePickUps(ctx, t)
		if err != nil {
			return nil, err
		}
		if len(live) == 0 {
			out = append(out, t)
		}
	}
	return out, nil
}

// The pick-ups a run writes after its claim end with one of these marks, so
// the restart can find the claim that moved the ticket into its In Progress
// status: a resume's pick-up, and a live run's refresh of its own.
const (
	pickUpResumed = " (resumed)"
	pickUpRefresh = " (still working)"
)

// RefreshEvery is how often a live run refreshes its pick-up, so a ticket
// worked longer than stories.pick-up-stale-after is never taken for an
// orphan: a third of the stale limit, none without one.
func (r *realTracker) RefreshEvery() time.Duration {
	if r.staleAfter <= 0 {
		return 0
	}
	return r.staleAfter / 3
}

// Refresh writes a fresh pick-up for this run on a ticket it is working and
// reads the comments again, as Reclaim does: when the oldest live pick-up is
// another run's, that run took the ticket over while this one stalled longer
// than stories.pick-up-stale-after, and the error wraps tracker.ErrClaimLost.
func (r *realTracker) Refresh(ctx context.Context, t Ticket) error {
	if _, err := r.comment.AddComment(ctx, t.Handle, tracker.PickedUpBy(r.run)+pickUpRefresh); err != nil {
		return fmt.Errorf("refresh the pick-up on %s: %w", t.Ref(), err)
	}
	live, err := r.livePickUps(ctx, t)
	if err != nil {
		return err
	}
	if len(live) > 0 && !strings.HasPrefix(strings.TrimSpace(live[0].Body), tracker.PickedUpBy(r.run)) {
		return fmt.Errorf("%w: %s was taken over by another run while this one stalled (%q)", tracker.ErrClaimLost, t.Ref(), strings.TrimSpace(live[0].Body))
	}
	return nil
}

// Reclaim writes this run's pick-up and reads the comments again: the oldest
// live pick-up wins, so of two runs that resume one ticket only one goes on.
func (r *realTracker) Reclaim(ctx context.Context, t Ticket, status string) error {
	mine, err := r.comment.AddComment(ctx, t.Handle, tracker.PickedUpBy(r.run)+pickUpResumed)
	if err != nil {
		return fmt.Errorf("write the pick-up on %s: %w", t.Ref(), err)
	}
	live, err := r.livePickUps(ctx, t)
	if err != nil {
		return err
	}
	if len(live) > 0 && live[0].ID != mine.ID {
		return fmt.Errorf("%w: %s in %s was resumed first by another run (%q)", tracker.ErrClaimLost, t.Ref(), status, strings.TrimSpace(live[0].Body))
	}
	return nil
}

func (r *realTracker) SetStatus(ctx context.Context, t Ticket, status string) error {
	return r.t.SetStatus(ctx, t.Handle, status)
}

func (r *realTracker) Comment(ctx context.Context, t Ticket, body string) error {
	_, err := r.comment.AddComment(ctx, t.Handle, body)
	return err
}

// ---------------------------------------------------------------------------
// Pipeline
// ---------------------------------------------------------------------------

// Red reports the pipeline red while a regression bug is open (a failing
// acceptance test that belongs to no story) or while the newest finished run
// of a commit stage workflow on trunk failed.
func (r *Real) Red(ctx context.Context) (bool, string, error) {
	open, err := tracker.OpenRegressions(ctx, r.Tracker)
	if err != nil {
		return false, "", err
	}
	if len(open) > 0 {
		return true, tracker.RegressionBlockedError(open).Error(), nil
	}
	trunk, err := r.trunk(ctx)
	if err != nil {
		return false, "", err
	}
	return r.commitStageOnTrunk(ctx, trunk, r.Cfg.Stories.CommitStageWorkflowOrDefault())
}

// commitStageOnTrunk reads the newest finished run of every commit stage
// workflow on trunk, each asked for by its name. No commit stage workflow,
// or one with no finished run on trunk, is an error: the pipeline's state is
// unknown then, never green.
func (r *Real) commitStageOnTrunk(ctx context.Context, trunk, workflow string) (bool, string, error) {
	out, err := r.Exec(ctx, r.Dir, "gh", "workflow", "list", "--all", "--limit", "200", "--json", "name")
	if err != nil {
		return false, "", fmt.Errorf("list the workflows: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	var wfs []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &wfs); err != nil {
		return false, "", fmt.Errorf("read the workflows: %w", err)
	}
	var runs []ghRun
	found := false
	for _, wf := range wfs {
		if !prstep.IsCommitStageWorkflow(wf.Name, workflow) {
			continue
		}
		found = true
		out, err := r.Exec(ctx, r.Dir, "gh", "run", "list", "--workflow", wf.Name, "--branch", trunk, "--status", "completed", "--limit", "1", "--json", "workflowName,status,conclusion,headSha,url")
		if err != nil {
			return false, "", fmt.Errorf("list the runs of %s on %s: %w (%s)", wf.Name, trunk, err, strings.TrimSpace(string(out)))
		}
		var got []ghRun
		if err := json.Unmarshal(out, &got); err != nil {
			return false, "", fmt.Errorf("read the runs of %s: %w", wf.Name, err)
		}
		if len(got) == 0 {
			return false, "", fmt.Errorf("the workflow %s has no finished run on %s, so the pipeline's state is unknown: run it once on %s, then start the session again", wf.Name, trunk, trunk)
		}
		got[0].WorkflowName = wf.Name
		runs = append(runs, got[0])
	}
	if !found {
		return false, "", fmt.Errorf("no workflow is a commit stage (%s, or a name ending in -%s), so the pipeline's state is unknown: set stories.commit-stage-workflow in gh-optivem.yaml", workflow, workflow)
	}
	raw, _ := json.Marshal(runs)
	return commitStageRed(raw, workflow)
}

type ghRun struct {
	WorkflowName string `json:"workflowName"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	HeadSha      string `json:"headSha"`
	URL          string `json:"url"`
}

// commitStageRed reads `gh run list --json` (newest first): red when the
// newest finished run of a commit stage workflow did not pass.
func commitStageRed(raw []byte, workflow string) (bool, string, error) {
	var runs []ghRun
	if err := json.Unmarshal(raw, &runs); err != nil {
		return false, "", fmt.Errorf("read the workflow runs: %w", err)
	}
	seen := map[string]bool{}
	var red []string
	for _, run := range runs {
		if run.Status != "completed" || seen[run.WorkflowName] || !prstep.IsCommitStageWorkflow(run.WorkflowName, workflow) {
			continue
		}
		seen[run.WorkflowName] = true
		switch run.Conclusion {
		case "success", "skipped", "neutral":
		default:
			red = append(red, fmt.Sprintf("%s %s on %s (%s)", run.WorkflowName, run.Conclusion, short(run.HeadSha), run.URL))
		}
	}
	if len(red) > 0 {
		return true, strings.Join(red, "; "), nil
	}
	if len(seen) == 0 {
		return false, "", fmt.Errorf("no finished run of a commit stage workflow (%s) was found, so the pipeline's state is unknown", workflow)
	}
	return false, "", nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// trunk is the branch the session works on: Trunk when set (--trunk), else
// the clone's origin/HEAD.
func (r *Real) trunk(ctx context.Context) (string, error) {
	if r.Trunk != "" {
		return r.Trunk, nil
	}
	out, err := r.git(ctx, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", fmt.Errorf("find the default branch (run `git remote set-head origin --auto`): %w", err)
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "origin/"), nil
}

// CheckTrunk fails when Trunk is set and names no branch on origin, so a
// mistyped --trunk stops the session before any ticket is claimed.
func (r *Real) CheckTrunk(ctx context.Context) error {
	if r.Trunk == "" {
		return nil
	}
	if r.Exec == nil {
		r.Exec = envExec(r.Env)
	}
	out, err := r.git(ctx, "ls-remote", "--heads", "origin", "refs/heads/"+r.Trunk)
	if err != nil {
		return fmt.Errorf("check --trunk %s on origin: %w", r.Trunk, err)
	}
	if strings.TrimSpace(out) == "" {
		return fmt.Errorf("--trunk %s: origin has no branch %s (push it first, or check the name)", r.Trunk, r.Trunk)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Workspace
// ---------------------------------------------------------------------------

// Ready fails when the checkout has uncommitted changes: the work of each
// ticket starts from a clean checkout.
func (r *Real) Ready(ctx context.Context) error {
	if err := r.showSystemCode(ctx); err != nil {
		return err
	}
	files, err := r.dirty(ctx)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		return fmt.Errorf("the checkout %s has uncommitted changes (%s): commit or stash them before the autonomous session starts", r.Dir, strings.Join(files, ", "))
	}
	return nil
}

// sparseMarker, in the git folder, says the session made the checkout
// sparse: a run that crashed while the tests writer worked left it so.
const sparseMarker = "gh-optivem-orchestrate-sparse"

// hideSystemCode takes the system's implementation code out of the checkout
// while the acceptance tests writer works (#456 Control 16, stronger: its
// checkout does not contain that code), with a non-cone sparse checkout, and
// returns what puts it back. A checkout that is sparse already (the repo's
// own choice) is left as it is: the path hook still blocks the reads.
func (r *Real) hideSystemCode(ctx context.Context) (func(context.Context) error, error) {
	none := func(context.Context) error { return nil }
	var hide []string
	for _, p := range r.Cfg.SystemImplementationPaths() {
		p = path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./"))
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") || path.IsAbs(p) || filepath.IsAbs(p) {
			continue // another repo: not in this checkout
		}
		hide = append(hide, "!/"+p+"/")
	}
	if len(hide) == 0 {
		return none, nil
	}
	if out, _ := r.git(ctx, "config", "--get", "core.sparseCheckout"); strings.TrimSpace(out) == "true" {
		fmt.Fprintf(r.Out, "The checkout %s is sparse already, so the system's code stays in it while the tests are written (the path hook still blocks its reads).\n", r.Dir)
		return none, nil
	}
	marker, err := r.gitPath(ctx, sparseMarker)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(marker, []byte("the acceptance tests writer's sparse checkout\n"), 0o644); err != nil {
		return nil, err
	}
	args := append([]string{"sparse-checkout", "set", "--no-cone", "/*"}, hide...)
	if _, err := r.git(ctx, args...); err != nil {
		return nil, errors.Join(fmt.Errorf("hide the system's code from the acceptance tests writer: %w", err), r.showSystemCode(ctx))
	}
	return r.showSystemCode, nil
}

// showSystemCode ends the session's sparse checkout, if it made one.
func (r *Real) showSystemCode(ctx context.Context) error {
	marker, err := r.gitPath(ctx, sparseMarker)
	if err != nil {
		return err
	}
	if _, err := os.Stat(marker); err != nil {
		return nil
	}
	if _, err := r.git(ctx, "sparse-checkout", "disable"); err != nil {
		return fmt.Errorf("put the system's code back in the checkout (run `git sparse-checkout disable`): %w", err)
	}
	return os.Remove(marker)
}

func (r *Real) gitPath(ctx context.Context, name string) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--path-format=absolute", "--git-path", name)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Paths resolves the path lists: the tests are every test-side folder, the
// system every tier of the system and its migrations, the use cases the use
// cases and business rules folder.
func (r *Real) Paths(lists []string) ([]string, error) {
	var out []string
	add := func(ps ...string) {
		for _, p := range ps {
			p = path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./"))
			if p != "" && p != "." && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	for _, l := range lists {
		switch l {
		case PathsTests:
			add(atdd.TestSidePaths(r.Cfg)...)
		case PathsSystem:
			add(r.Cfg.SystemImplementationPaths()...)
			mig, err := actions.ResolveLayerPaths([]string{"system-db-migration-path"}, r.Cfg)
			if err != nil {
				return nil, err
			}
			add(mig...)
		case PathsUseCases:
			add(r.Cfg.UseCasesPath())
		default:
			return nil, fmt.Errorf("unknown path list %q", l)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the path lists %s resolve to no path in gh-optivem.yaml", strings.Join(lists, ", "))
	}
	return out, nil
}

// dirty lists the changed and untracked files, repo-relative.
func (r *Real) dirty(ctx context.Context) ([]string, error) {
	out, err := r.git(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	return parsePorcelainZ(out), nil
}

func parsePorcelainZ(out string) []string {
	var files []string
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		e := parts[i]
		if len(e) < 4 {
			continue
		}
		files = append(files, e[3:])
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the rename's source follows
		}
	}
	sort.Strings(files)
	return files
}

func (r *Real) Snapshot(ctx context.Context) (Snapshot, error) {
	files, err := r.dirty(ctx)
	if err != nil {
		return nil, err
	}
	s := Snapshot{}
	for _, f := range files {
		s[f] = r.fingerprint(f)
	}
	return s, nil
}

func (r *Real) fingerprint(f string) string {
	b, err := os.ReadFile(filepath.Join(r.Dir, filepath.FromSlash(f)))
	if err != nil {
		return "missing"
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Changed returns the files that changed since the snapshot: a new dirty
// file, a dirty file whose content changed, or one no longer dirty.
func (r *Real) Changed(ctx context.Context, since Snapshot) ([]string, error) {
	files, err := r.dirty(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	now := map[string]bool{}
	for _, f := range files {
		now[f] = true
		if fp, ok := since[f]; !ok || fp != r.fingerprint(f) {
			out = append(out, f)
		}
	}
	for f := range since {
		if !now[f] {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ---------------------------------------------------------------------------
// Launcher
// ---------------------------------------------------------------------------

// The scope of each agent, as the story workflow's layer keys: what its
// prompt and the path hook are given.
var (
	testsWriterRead  = []string{"at-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter", "system-driver-adapter-shared", "external-system-driver-port", "common", "common-domain"}
	testsWriterWrite = []string{"at-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter", "system-driver-adapter-shared", "common", "common-domain"}
	codeWriterRead   = []string{"at-test", "ct-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter", "external-system-driver-port", "external-system-driver-adapter", "system-path", "system-db-migration-path", "common-domain", projectconfig.UseCasesPathKey, projectconfig.PrototypePathKey}
	codeWriterWrite  = []string{"system-path", "system-db-migration-path", projectconfig.UseCasesPathKey}
)

// stepTools are the only tools an agent of the session may use: its file
// work and the few commands its step needs (compile and run the tests, start
// the system, write its outputs). Never git, a status, the tracker or the
// cloud: the loop commits and moves the ticket (#456 Control 15, stronger).
var stepTools = []string{
	"Read", "Glob", "Grep", "Edit", "Write",
	"Bash(gh optivem system-test compile*)",
	"Bash(gh optivem system-test run *)",
	"Bash(gh optivem system start*)",
	"Bash(gh optivem output write *)",
}

// testsWriterTools are the acceptance tests writer's: no test run and no
// system start, as its checkout does not hold the system's code to build
// (hideSystemCode); the session runs its tests after it.
var testsWriterTools = slices.DeleteFunc(slices.Clone(stepTools), func(t string) bool {
	return t == "Bash(gh optivem system-test run *)" || t == "Bash(gh optivem system start*)"
})

// testsWriterRules is added to the acceptance tests writer's instructions.
const testsWriterRules = `

## Your checkout holds no system code

Do not run your tests or start the system: the system's code is not in your checkout, so it cannot be built. Compile the test side with ` + "`gh optivem system-test compile`" + ` and fix every error; the session then runs your tests and checks that each fails for the right reason.`

// agentSettingSources loads no Claude settings file into an agent's run,
// the user's or the repo's: a repo setting could widen the allowlist (e.g.
// allow git) or add hooks. Only the dispatch's own flags apply.
const agentSettingSources = clauderun.SettingSourcesNone

// The outputs an agent may write.
const (
	OutputTestNames = "test-names"
	OutputFailure   = "failure"
)

var agentOutputs = []statemachine.OutputSpec{
	{Key: OutputTestNames, Type: "string-list", Optional: true},
	{Key: OutputFailure, Type: "string", Optional: true},
}

// agentRules is added to every agent's instructions: the agent never commits
// and never sets a status, and it reports a failure instead of guessing.
const agentRules = `## Autonomous session

You are one step of the autonomous session. Never commit, push or set a ticket's status: gh optivem does that after its checks. Your work is checked when you finish; only the checks declare success.
Report the names of the tests you wrote or changed with ` + "`gh optivem output write test-names=<name>,<name>`" + `.
If you cannot do this step (the criteria contradict each other or a use case, a file you need is outside your scope), report why with ` + "`gh optivem output write failure=<reason>`" + ` and stop.`

// Launch runs a fresh agent for the job.
func (r *Real) Launch(ctx context.Context, job Job) (Report, error) {
	opts, err := r.agentOptions(ctx, job)
	if err != nil {
		return Report{}, err
	}
	// A previous attempt's outputs must never be read as this agent's.
	if err := os.Remove(opts.OutputFilePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Report{}, fmt.Errorf("remove the previous outputs %s: %w", opts.OutputFilePath, err)
	}
	if _, contract := contractAgents[job.Setting.Instructions]; job.Setting.Agent == AcceptanceTestsWriter || contract {
		restore, err := r.hideSystemCode(ctx)
		if err != nil {
			return Report{}, err
		}
		defer func() {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			if err := restore(cctx); err != nil {
				fmt.Fprintf(r.Out, "#%s: %v\n", job.Ticket.ID, err)
			}
		}()
	}
	res, err := clauderun.Dispatch(ctx, r.Claude, opts)
	rep := Report{}
	if res.Usage != nil {
		rep.Usage = Usage{InputTokens: res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens, OutputTokens: res.Usage.OutputTokens, CostUSD: res.Usage.TotalCostUSD}
	}
	if err != nil {
		return rep, err
	}
	outs, err := actions.ReadAgentOutputs(opts.OutputFilePath, opts.ExpectedOutputs)
	if err != nil {
		return rep, fmt.Errorf("read the outputs of the %s: %w", job.Setting.Agent, err)
	}
	rep.Outputs = map[string][]string{}
	for _, spec := range opts.ExpectedOutputs {
		switch v := outs[spec.Key].(type) {
		case []string:
			rep.Outputs[spec.Key] = v
		case bool:
			rep.Outputs[spec.Key] = []string{strconv.FormatBool(v)}
		}
	}
	if v, ok := outs[OutputFailure].(string); ok && strings.TrimSpace(v) != "" {
		rep.Failed, rep.Reason = true, v
	}
	if job.Setting.Agent == AcceptanceTestsWriter {
		if rep.Outputs[OutputTestNames], err = r.withReopened(job, rep.Outputs[OutputTestNames]); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// agentOptions builds the dispatch of the job's agent: its instructions, the
// ticket, its scope (prompt and path hook), the previous failure for a fix.
func (r *Real) agentOptions(ctx context.Context, job Job) (clauderun.Options, error) {
	set := agents.DefaultAgentSet()
	tuning, err := set.LoadTuning(job.Setting.Instructions)
	if err != nil {
		return clauderun.Options{}, err
	}
	body, err := r.Tracker.ReadBody(ctx, tracker.Issue{ID: job.Ticket.ID, Title: job.Ticket.Title, Handle: job.Ticket.Handle})
	if err != nil {
		return clauderun.Options{}, fmt.Errorf("read #%s: %w", job.Ticket.ID, err)
	}
	read, write := testsWriterRead, testsWriterWrite
	outputs, keys := agentOutputs, OutputTestNames+":string-list,"+OutputFailure+":string"
	if c, ok := contractAgents[job.Setting.Instructions]; ok {
		read, write = c.read, c.write
		for _, o := range c.outputs {
			outputs = append(slices.Clone(outputs), o)
			keys += "," + o.Key + ":" + o.Type
		}
	} else if job.Setting.Agent != AcceptanceTestsWriter {
		read, write = codeWriterRead, codeWriterWrite
	}
	placeholders := r.Cfg.PlaceholderMap()
	if placeholders == nil {
		placeholders = map[string]string{}
	}
	placeholders[projectconfig.UseCasesPathKey] = r.Cfg.UseCasesPath()
	if placeholders["system-surface"] == "" {
		placeholders["system-surface"] = strings.Join(r.Cfg.SystemImplementationPaths(), ",")
	}
	logs := r.LogDir
	if logs == "" {
		logs = os.TempDir()
	}
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return clauderun.Options{}, err
	}
	base := filepath.Join(logs, fmt.Sprintf("%s-%s-%d", job.Ticket.ID, job.Setting.Agent, job.Attempt))
	// A markdown ticket's ID is its file name: it has no issue number, and
	// TicketID names it.
	num, err := strconv.Atoi(job.Ticket.ID)
	if err != nil {
		num = 0
	}
	changed, failure, checklist := "", job.Failure, ""
	if job.Setting.Agent == ActionTidyUp {
		// The tidy-up's to-do is the repo's findings, not a failure.
		failure, checklist = "", job.Failure
	}
	if failure != "" {
		changed = "(see the failure above)"
	}
	params := map[string]string{
		"channel":    strings.Join(r.Cfg.Channels, ", "),
		"test-names": job.Values[OutputTestNames],
		"checklist":  checklist,
	}
	for k, v := range job.Params {
		params[k] = v
	}
	rules, tools := agentRules, stepTools
	if job.Setting.Agent == AcceptanceTestsWriter {
		rules, tools = agentRules+testsWriterRules, testsWriterTools
	}
	return clauderun.Options{
		Agent:                     job.Setting.Instructions,
		AgentSet:                  set,
		NodeDescription:           job.Setting.Agent,
		IssueNum:                  num,
		IssueTitle:                job.Ticket.Title,
		TicketID:                  job.Ticket.ID,
		Architecture:              string(r.Cfg.System.Architecture),
		ScopeRead:                 read,
		ScopeWrite:                write,
		SystemImplementationPaths: r.Cfg.SystemImplementationPaths(),
		HasExternalSystems:        r.Cfg.HasExternalSystems(),
		AcceptanceCriteria:        body,
		VerifyFailureOutput:       failure,
		ChangedFiles:              changed,
		Language:                  r.Cfg.SystemTest.Lang,
		NodeParams:                params,
		Placeholders:              placeholders,
		OverrideText:              rules,
		Headless:                  true,
		Model:                     tuning.Model,
		Effort:                    tuning.Effort,
		AllowedTools:              tools,
		SettingSources:            agentSettingSources,
		PromptLogPath:             base + ".prompt.md",
		OutputFilePath:            base + ".outputs.jsonl",
		OutputKeysSpec:            keys,
		ExpectedOutputs:           outputs,
		AttemptNumber:             job.Attempt,
		AttemptMax:                job.Attempts,
		RepoPath:                  r.Dir,
		Env:                       r.Env,
		Stdout:                    r.Out,
		Stderr:                    r.Out,
	}, nil
}

// ---------------------------------------------------------------------------
// Checks
// ---------------------------------------------------------------------------

func (r *Real) self(ctx context.Context, args ...string) (string, error) {
	out, err := r.Exec(ctx, r.Dir, r.Self, args...)
	return string(out), err
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// testNames are the job's tests: those the agent reported, else those the
// code writer enabled.
func testNames(job *Job) []string {
	if names := job.Outputs[OutputTestNames]; len(names) > 0 {
		return names
	}
	if v := job.Values[OutputTestNames]; v != "" {
		return strings.Split(v, ",")
	}
	return nil
}

func (r *Real) testsCompile(ctx context.Context, job *Job) error {
	if out, err := r.self(ctx, "system-test", "compile"); err != nil {
		return Fail(CheckTestsCompile, "the tests do not compile:\n"+tail(out, 40))
	}
	return nil
}

// runStoryTests starts the system and runs the job's tests over every
// acceptance suite. A system that does not start is a broken environment.
func (r *Real) runStoryTests(ctx context.Context, job *Job, check string) (out string, err error) {
	names := testNames(job)
	if len(names) == 0 {
		return "", Fail(check, "the agent named no test (gh optivem output write test-names=...), so no test can be run")
	}
	if err := r.startSystem(ctx); err != nil {
		return "", err
	}
	return r.self(ctx, "system-test", "run", "--suite", "acceptance", "--test", strings.Join(names, "|"), "--membership-probe")
}

// startSystem starts the system; it is recreated (--restart) only when a
// migration or a stub changed in the checkout (#456 Control 32), else a plain
// start rebuilds just the services whose code changed.
func (r *Real) startSystem(ctx context.Context) error {
	files, err := r.dirty(ctx)
	if err != nil {
		return err
	}
	args := []string{"system", "start"}
	if actions.SystemStartNeedsRestart(r.Cfg, files) {
		args = append(args, "--restart")
	}
	if out, err := r.self(ctx, args...); err != nil {
		return Broken("the system does not start:\n" + tail(out, 30))
	}
	return nil
}

// channelOrder is the channels to verify, API before UI (#456 Control 30):
// api first, ui last, the others between in their configured order.
func channelOrder(channels []string) []string {
	rank := func(c string) int {
		switch strings.ToLower(c) {
		case "api":
			return 0
		case "ui":
			return 2
		}
		return 1
	}
	out := slices.Clone(channels)
	slices.SortStableFunc(out, func(a, b string) int { return rank(a) - rank(b) })
	return out
}

// externalSystemsConfigured: every external system the ticket declares (its
// External System Contract Criteria, `External System: <name>`) is
// registered in gh-optivem.yaml (#456 Control 25), as the story workflow's
// validate-external-systems-registered requires before any contract test.
func (r *Real) externalSystemsConfigured(ctx context.Context, job *Job) error {
	body, err := r.Tracker.ReadBody(ctx, tracker.Issue{ID: job.Ticket.ID, Handle: job.Ticket.Handle})
	if err != nil {
		return err
	}
	var missing []string
	for _, name := range intake.ExtractESCC(body).Systems {
		found := false
		for known := range r.Cfg.ExternalSystems {
			if strings.EqualFold(strings.TrimSpace(known), strings.TrimSpace(name)) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return Fail(CheckExternalSystemsConfigured, fmt.Sprintf("#%s declares the external system(s) %s, which are not registered in gh-optivem.yaml external-systems: onboard them (with their real-kind) before their contract tests are written, following %s", job.Ticket.ID, strings.Join(missing, ", "), actions.OnboardExternalSystemGuideURL))
	}
	return nil
}

// channelsConfigured: each of the ticket's tests ran in a configured channel
// (#456 Control 25), read from the reports the right-red run just wrote, as
// the story workflow's validate-channels-registered does: a test registered
// for a channel gh-optivem.yaml does not list would be skipped by every
// channel's run. A repo with no tests.yaml is skipped with a notice.
func (r *Real) channelsConfigured(ctx context.Context, job *Job) error {
	names := testNames(job)
	if len(names) == 0 {
		return Fail(CheckChannelsConfigured, "the agent named no test")
	}
	skip, problem, err := actions.ChannelsRegistered(r.Cfg, r.Dir, names)
	if err != nil {
		return err
	}
	if skip != "" {
		fmt.Fprintf(r.Out, "#%s: %s skipped: %s\n", job.Ticket.ID, CheckChannelsConfigured, skip)
		return nil
	}
	if problem != "" {
		return Fail(CheckChannelsConfigured, problem)
	}
	return nil
}

// testsFailForRightReason: the new tests run and fail, for a test-level
// reason; a run that crashed or never started is a broken environment.
func (r *Real) testsFailForRightReason(ctx context.Context, job *Job) error {
	out, err := r.runStoryTests(ctx, job, CheckTestsFailForRightReason)
	var f *Failure
	if errors.As(err, &f) || errors.Is(err, ErrBrokenEnvironment) {
		return err
	}
	passed, red, broken := actions.ClassifyTestRun(out, err)
	switch {
	case passed:
		return Fail(CheckTestsFailForRightReason, "the new tests pass, but they must fail until the code is written: they do not test the new behaviour")
	case broken != "":
		return Broken(broken + "\n" + tail(out, 30))
	case !red:
		return Fail(CheckTestsFailForRightReason, "the tests did not fail for a test-level reason:\n"+tail(out, 40))
	}
	return nil
}

// testsCheckOutcome: each new test checks an outcome, not only that nothing
// failed.
func (r *Real) testsCheckOutcome(ctx context.Context, job *Job) error {
	names := testNames(job)
	if len(names) == 0 {
		return Fail(CheckTestsCheckOutcome, "the agent named no test")
	}
	var roots []string
	for _, p := range atdd.TestSidePaths(r.Cfg) {
		roots = append(roots, filepath.Join(r.Dir, filepath.FromSlash(p)))
	}
	findings, err := testcheck.CheckWeakAssertions(testcheck.Inputs{Lang: r.Cfg.SystemTest.Lang, Roots: roots, Names: names, SourceRoots: roots})
	if err != nil {
		return err
	}
	if len(findings) > 0 {
		var lines []string
		for _, f := range findings {
			lines = append(lines, f.String())
		}
		return Fail(CheckTestsCheckOutcome, "these tests check no outcome (only that nothing failed):\n"+strings.Join(lines, "\n"))
	}
	return nil
}

var criterionID = regexp.MustCompile(`\bUC-\d+\.\d+\b`)

// everyCriterionHasFailing: each criterion the ticket names (UC-NNN.M) has a
// test that fails for the right reason, read from the acceptance run's
// results. A ticket that names no criterion id, or a repo without the spec
// gate, is skipped with a notice, as in the story workflow.
func (r *Real) everyCriterionHasFailing(ctx context.Context, job *Job) error {
	body, err := r.Tracker.ReadBody(ctx, tracker.Issue{ID: job.Ticket.ID, Handle: job.Ticket.Handle})
	if err != nil {
		return err
	}
	var ids []string
	for _, id := range criterionID.FindAllString(body, -1) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		fmt.Fprintf(r.Out, "%s: skipped, #%s names no criterion (UC-NNN.M).\n", CheckEveryCriterionHasFailing, job.Ticket.ID)
		return nil
	}
	skip, problems, err := actions.StoryCriteriaFailing(r.Dir, ids)
	if err != nil {
		return err
	}
	if skip != "" {
		fmt.Fprintf(r.Out, "%s: skipped, %s.\n", CheckEveryCriterionHasFailing, skip)
		return nil
	}
	if len(problems) > 0 {
		return Fail(CheckEveryCriterionHasFailing, strings.Join(problems, ". Also, "))
	}
	return nil
}

// storyTestsPass: the story's tests, enabled by enable-tests, pass, channel
// by channel, API before UI; the first channel that fails is the failure.
// A repo with no channels runs them over the whole acceptance suite.
func (r *Real) storyTestsPass(ctx context.Context, job *Job) error {
	names := testNames(job)
	if len(names) == 0 {
		return Fail(CheckStoryTestsPass, "no test of the story is enabled, so none can be run")
	}
	if err := r.startSystem(ctx); err != nil {
		return err
	}
	suites := []string{"acceptance"}
	if chs := channelOrder(r.Cfg.Channels); len(chs) > 0 {
		suites = suites[:0]
		for _, c := range chs {
			suites = append(suites, "acceptance-"+c)
		}
	}
	for _, suite := range suites {
		out, err := r.self(ctx, "system-test", "run", "--suite", suite, "--test", strings.Join(names, "|"), "--membership-probe")
		passed, _, broken := actions.ClassifyTestRun(out, err)
		switch {
		case passed:
			continue
		case broken != "":
			return Broken(broken + "\n" + tail(out, 30))
		}
		return Fail(CheckStoryTestsPass, fmt.Sprintf("the story's tests fail on %s:\n%s", suite, tail(out, 60)))
	}
	return nil
}

// innerLoop: the component tests and the mutation gate pass for every
// component whose inner loop the repo turns on (inner-loop.mode test-after,
// #456 Control 31), as the story workflow's verify-inner-loop runs them.
func (r *Real) innerLoop(ctx context.Context, job *Job) error {
	channels := r.Cfg.Channels
	if len(channels) == 0 {
		channels = []string{""}
	}
	seen := map[string]bool{}
	for _, ch := range channelOrder(channels) {
		il, component := r.Cfg.InnerLoopForChannel(ch)
		if component == "" || seen[component] {
			continue
		}
		seen[component] = true
		switch il.EffectiveMode() {
		case projectconfig.InnerLoopNone:
			continue
		case projectconfig.InnerLoopTDD:
			return fmt.Errorf("the %s component's inner loop is tdd, which the autonomous session does not run: set inner-loop.mode to test-after or none", component)
		}
		if out, err := r.self(ctx, "component-test", "run", "--component", component, "--suite", "component"); err != nil {
			return Fail(CheckInnerLoop, fmt.Sprintf("the %s component tests fail:\n%s", component, tail(out, 60)))
		}
		if out, err := r.self(ctx, "component-test", "mutation", "--component", component); err != nil {
			return Fail(CheckInnerLoop, fmt.Sprintf("the %s mutation gate fails:\n%s", component, tail(out, 60)))
		}
	}
	return nil
}

// tidyUp runs the repo's own tidy-up signal over the changed system files;
// when it fires, a refactorer (system-refactorer, the code writer's scope)
// resolves the findings without changing behaviour, then it may have changed
// only the code writer's paths, and the story's tests, the component tests
// and the mutation gate must still pass.
func (r *Real) tidyUp(ctx context.Context, job *Job) error {
	signal := r.refactorSignal
	if signal == nil {
		signal = actions.RefactorSignal
	}
	fired, checklist, err := signal(r.Cfg, r.Dir, r.Out)
	if err != nil || !fired {
		return err
	}
	snap, err := r.Snapshot(ctx)
	if err != nil {
		return err
	}
	tidy := *job
	tidy.Setting.Agent, tidy.Setting.Instructions = ActionTidyUp, "system-refactorer"
	tidy.Failure = checklist
	launch := r.launchAgent
	if launch == nil {
		launch = r.Launch
	}
	rep, err := launch(ctx, tidy)
	job.StepUsage.add(rep.Usage)
	if err != nil {
		return fmt.Errorf("launch the tidy-up: %w", err)
	}
	if rep.Failed {
		return Fail(ActionTidyUp, rep.Reason)
	}
	changed, err := r.Changed(ctx, snap)
	if err != nil {
		return err
	}
	if out := outside(changed, job.MayChange); len(out) > 0 {
		return Fail(ActionTidyUp, "the tidy-up changed files outside the code writer's paths: "+strings.Join(out, ", "))
	}
	if err := r.storyTestsPass(ctx, job); err != nil {
		var f *Failure
		if errors.As(err, &f) {
			return Fail(ActionTidyUp, "the story's tests fail after the tidy-up: "+f.Reason)
		}
		return err
	}
	// The component tests and the mutation gate passed before the tidy-up
	// (Control 31); a refactoring may break them too.
	if err := r.innerLoop(ctx, job); err != nil {
		var f *Failure
		if errors.As(err, &f) {
			return Fail(ActionTidyUp, "after the tidy-up, "+f.Reason)
		}
		return err
	}
	return nil
}

// approvedTestsUnchanged: the test side differs from the last commit only by
// the story's disable annotations removed (the rule `gh optivem push
// check-side` runs on each push). The working tree is compared through `git
// stash create`, which records it without touching it.
func (r *Real) approvedTestsUnchanged(ctx context.Context, job *Job) error {
	out, err := r.git(ctx, "stash", "create")
	if err != nil {
		return err
	}
	head := strings.TrimSpace(out)
	if head == "" {
		head = "HEAD"
	}
	base := strings.TrimSpace(job.Values["base"])
	if base == "" {
		base = "HEAD"
	}
	bad, err := atdd.StoryCodeTestSideViolations(r.Cfg, r.gitArgs(ctx), base, head, job.Ticket.ID)
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		return Fail(CheckApprovedTestsUnchanged, "the approved tests changed:\n"+strings.Join(bad, "\n"))
	}
	return nil
}

func (r *Real) gitArgs(ctx context.Context) atdd.Git {
	return func(args ...string) ([]byte, error) {
		return r.Exec(ctx, r.Dir, "git", args...)
	}
}

// ---------------------------------------------------------------------------
// Actions
// ---------------------------------------------------------------------------

func (r *Real) testDirs() []string {
	var dirs []string
	for _, p := range atdd.TestSidePaths(r.Cfg) {
		dirs = append(dirs, filepath.Join(r.Dir, filepath.FromSlash(p)))
	}
	return dirs
}

// enableTests enables the story's tests, disabled with its ticket number, and
// only those (Prepare of the code writer). The commit it starts from is the
// base the approved tests are compared to.
func (r *Real) enableTests(ctx context.Context, job *Job) error {
	head, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	job.Values["base"] = strings.TrimSpace(head)
	found, err := disabledtests.EnableInDirs(r.testDirs(), disabledtests.Reason(job.Ticket.ID))
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return fmt.Errorf("#%s has no test disabled with its number (%q), so there is nothing for the code to pass", job.Ticket.ID, disabledtests.Reason(job.Ticket.ID))
	}
	job.Values[OutputTestNames] = strings.Join(disabledtests.Names(found), ",")
	var files []string
	for _, t := range found {
		rel := t.File
		if filepath.IsAbs(rel) {
			if rel, err = filepath.Rel(r.Dir, t.File); err != nil {
				return err
			}
		}
		rel = filepath.ToSlash(rel)
		if !slices.Contains(files, rel) {
			files = append(files, rel)
		}
	}
	job.Values[ValueEnabledFiles] = strings.Join(files, "\n")
	return nil
}

// ValueEnabledFiles are the test files enable-tests changed (one per line):
// the code writer's commit takes them too, so trunk gets the story's tests
// enabled with its code.
const ValueEnabledFiles = "enabled-files"

// disableTests disables the new tests with the ticket number and records
// their names on the ticket.
func (r *Real) disableTests(ctx context.Context, job *Job) error {
	names := testNames(job)
	if _, err := disabledtests.DisableInDirs(r.testDirs(), names, disabledtests.Reason(job.Ticket.ID)); err != nil {
		return err
	}
	job.Values[OutputTestNames] = strings.Join(names, ",")
	return nil
}

// commit commits the paths the agent may change, the message naming the
// ticket. An agent that changed nothing has nothing to commit: a failure.
func (r *Real) commit(ctx context.Context, job *Job) error {
	base, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if _, err := r.git(ctx, append([]string{"add", "-A", "--"}, ticketPaths(job)...)...); err != nil {
		return err
	}
	out, err := r.git(ctx, "diff", "--cached", "--name-only")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) == "" {
		return Fail(ActionCommit, "the "+job.Setting.Agent+" changed no file")
	}
	what := "Acceptance tests"
	switch job.Setting.Agent {
	case CodeWriter:
		what = "Code"
	case DesignReview:
		what = "Design"
	}
	msg := fmt.Sprintf("%s for #%s %s", what, job.Ticket.ID, job.Ticket.Title)
	if _, err := r.git(ctx, "commit", "--no-verify", "-m", strings.TrimSpace(msg)); err != nil {
		return err
	}
	head, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if job.Values[ValueCommitBase] == "" {
		job.Values[ValueCommitBase] = strings.TrimSpace(base)
	}
	job.Values[ValueCommitted] = strings.TrimSpace(head)
	return nil
}

// ValueCommitBase is the commit the ticket's unpushed commits sit on: the
// commit its first commit was made on, moved by push to the trunk it rebased
// onto and then to the pushed commit. A failure action undoes the commits
// after it, the ones that were not pushed.
const ValueCommitBase = "commit-base"

// ticketCommit tells whether a commit subject is one of ticket id's commits
// ("Acceptance tests for #12 ...", "Design for #12 ..." or "Code for #12
// ...").
func ticketCommit(subject, id string) bool {
	for _, what := range []string{"Acceptance tests", "Design", "Code"} {
		p := what + " for #" + id
		if subject == p || strings.HasPrefix(subject, p+" ") {
			return true
		}
	}
	return false
}

// checkPushable refuses a push from a checkout on another branch than trunk
// (a per-ticket checkout is detached, which is fine), or one whose commits
// over remote are not all this ticket's: the session pushes HEAD to trunk, so
// anything else would go with it.
func (r *Real) checkPushable(ctx context.Context, job *Job, trunk, remote string) error {
	if out, err := r.git(ctx, "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		if b := strings.TrimSpace(out); b != trunk {
			return fmt.Errorf("the checkout %s is on the branch %s, not %s, so nothing was pushed", r.Dir, b, trunk)
		}
	}
	out, err := r.git(ctx, "log", "--format=%s", remote+"..HEAD")
	if err != nil {
		return err
	}
	var others []string
	for _, subj := range strings.Split(strings.TrimSpace(out), "\n") {
		if subj = strings.TrimSpace(subj); subj != "" && !ticketCommit(subj, job.Ticket.ID) {
			others = append(others, subj)
		}
	}
	if len(others) > 0 {
		return fmt.Errorf("the checkout %s holds commits over %s that are not #%s's, so nothing was pushed (they would go to %s with it): %s", r.Dir, remote, job.Ticket.ID, trunk, strings.Join(others, "; "))
	}
	return nil
}

// push rebases the ticket's commits onto trunk and pushes them; the code
// writer's push is refused when an approved test changed.
func (r *Real) push(ctx context.Context, job *Job) error {
	trunk, err := r.trunk(ctx)
	if err != nil {
		return err
	}
	remote := "origin/" + trunk
	if _, err := r.git(ctx, "fetch", "origin", "+refs/heads/"+trunk+":refs/remotes/"+remote); err != nil {
		return err
	}
	if err := r.checkPushable(ctx, job, trunk, remote); err != nil {
		return err
	}
	if job.Setting.Agent == CodeWriter {
		base, err := r.git(ctx, "merge-base", remote, "HEAD")
		if err != nil {
			return err
		}
		bad, err := atdd.StoryCodeTestSideViolations(r.Cfg, r.gitArgs(ctx), strings.TrimSpace(base), "HEAD", job.Ticket.ID)
		if err != nil {
			return err
		}
		if len(bad) > 0 {
			return fmt.Errorf("the approved tests changed, so nothing was pushed:\n  %s", strings.Join(bad, "\n  "))
		}
	}
	if _, err := r.git(ctx, "rebase", remote); err != nil {
		_, abortErr := r.git(ctx, "rebase", "--abort")
		return errors.Join(fmt.Errorf("rebase onto %s failed (a conflict with trunk?), nothing was pushed: %w", remote, err), abortErr)
	}
	base, err := r.git(ctx, "rev-parse", remote)
	if err != nil {
		return err
	}
	head, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// The rebase moved the ticket's commits onto the newer trunk: a failed
	// push undoes them back to that trunk, never to the old base (that
	// would revert every upstream change in the checkout).
	job.Values[ValueCommitBase], job.Values[ValueCommitted] = strings.TrimSpace(base), strings.TrimSpace(head)
	if _, err := r.git(ctx, "push", "origin", "HEAD:refs/heads/"+trunk); err != nil {
		return err
	}
	job.Values[ValuePushed] = strings.TrimSpace(head)
	job.Values[ValueCommitBase] = strings.TrimSpace(head)
	job.Values["pushed-onto"] = strings.TrimSpace(base)
	fmt.Fprintf(r.Out, "#%s: pushed %s to %s.\n", job.Ticket.ID, short(job.Values["pushed"]), trunk)
	return nil
}

// recordTests writes the disabled tests' names on the ticket, for the review
// and for the code writer: a Story tests comment that is there already (a
// resumed ticket) is kept when it names the same tests, else edited in place.
func (r *Real) recordTests(ctx context.Context, job *Job) error {
	c, ok := r.Tracker.(tracker.Commenter)
	if !ok {
		return errors.New("this tracker cannot comment, so the story's tests cannot be recorded on it")
	}
	cs, err := c.Comments(ctx, job.Ticket.Handle)
	if err != nil {
		return fmt.Errorf("read the comments of #%s: %w", job.Ticket.ID, err)
	}
	var names []string
	for _, n := range testNames(job) {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("no test name of #%s to record on it (pushed as %s)", job.Ticket.ID, short(job.Values[ValuePushed]))
	}
	body := tracker.FormatStoryTests(job.Ticket.ID, job.Values[ValuePushed], names)
	if st, ok := tracker.FindStoryTests(cs); ok {
		// One Story tests comment per ticket, edited in place when the tests
		// changed (a review renamed or added one): the code writer reads its
		// names.
		if tracker.SameStoryTests(st.Body, names) {
			return nil
		}
		if _, err := c.EditComment(ctx, job.Ticket.Handle, st.ID, body); err != nil {
			return fmt.Errorf("update the story's tests on #%s: %w", job.Ticket.ID, err)
		}
		return nil
	}
	if _, err := c.AddComment(ctx, job.Ticket.Handle, body); err != nil {
		return fmt.Errorf("record the story's tests on #%s: %w", job.Ticket.ID, err)
	}
	return nil
}

// resume finds what a crashed run of the job's agent finished: its commit on
// trunk ("Acceptance tests for #N" or "Code for #N"), made after that run
// claimed the ticket, means the checks passed and the work was pushed, so
// the steps up to the push are skipped and the pushed commit (and, for the
// tests, their names, read from that commit) are restored. A commit of an
// earlier claim (the ticket went back to its queue, or was Blocked and fixed)
// is not this claim's work. No such commit, or no known claim time: the
// ticket is worked from the start.
func (r *Real) resume(ctx context.Context, job *Job) error {
	claimed, ok, err := r.crashedClaim(ctx, job)
	if err != nil || !ok {
		return err
	}
	trunk, err := r.trunk(ctx)
	if err != nil {
		return err
	}
	remote := "origin/" + trunk
	if _, err := r.git(ctx, "fetch", "origin", "+refs/heads/"+trunk+":refs/remotes/"+remote); err != nil {
		return err
	}
	out, err := r.git(ctx, "log", remote, "-n", "500", "--fixed-strings", "--grep", "for #"+job.Ticket.ID, "--format=%H%x09%cI%x09%s")
	if err != nil {
		return err
	}
	what := "Acceptance tests"
	if job.Setting.Agent == CodeWriter {
		what = "Code"
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || !ticketCommit(parts[2], job.Ticket.ID) || !strings.HasPrefix(parts[2], what+" for #") {
			continue
		}
		sha := parts[0]
		at, err := time.Parse(time.RFC3339, parts[1])
		if err != nil || at.Before(claimed.Add(-claimClockSkew)) {
			// The newest such commit is older than the claim: not its work.
			return nil
		}
		job.Values[ValuePushed], job.Values[ValueCommitted] = sha, sha
		job.Values[ValueResumedAfter] = ActionPush
		if job.Setting.Agent == AcceptanceTestsWriter {
			names, err := r.disabledInCommit(ctx, sha, job.Ticket.ID)
			if err != nil {
				return err
			}
			if len(names) == 0 {
				return fmt.Errorf("the pushed commit %s of #%s disables no test with the reason %s, so its tests cannot be recorded", short(sha), job.Ticket.ID, disabledtests.Reason(job.Ticket.ID))
			}
			job.Values[OutputTestNames] = strings.Join(names, ",")
			// The list itself: a name may hold a comma.
			job.Outputs = map[string][]string{OutputTestNames: names}
		}
		fmt.Fprintf(r.Out, "#%s: its %s commit %s is on %s.\n", job.Ticket.ID, strings.ToLower(what), short(sha), trunk)
		return nil
	}
	return nil
}

// claimClockSkew is how much older than the claim's pick-up comment (the
// tracker's clock) a commit (the committing machine's clock) may look and
// still be that claim's work.
const claimClockSkew = time.Minute

// crashedClaim is when the ticket was claimed into its In Progress status:
// walking back from the pick-up this run's resume wrote, the newest pick-up
// that is neither a resume's nor a refresh, so work an earlier resume pushed
// after several crashes is still found. ok is false when there is none, or
// the tracker gives no time.
func (r *Real) crashedClaim(ctx context.Context, job *Job) (time.Time, bool, error) {
	c, ok := r.Tracker.(tracker.Commenter)
	if !ok {
		return time.Time{}, false, nil
	}
	cs, err := c.Comments(ctx, job.Ticket.Handle)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read the comments of #%s: %w", job.Ticket.ID, err)
	}
	var picks []tracker.Comment
	for _, c := range cs {
		if strings.HasPrefix(strings.TrimSpace(c.Body), tracker.PickedUpByPrefix) {
			picks = append(picks, c)
		}
	}
	slices.SortStableFunc(picks, func(a, b tracker.Comment) int { return a.Created.Compare(b.Created) })
	// The last pick-up is this run's own resume.
	for i := len(picks) - 2; i >= 0; i-- {
		body := strings.TrimSpace(picks[i].Body)
		if strings.HasSuffix(body, pickUpResumed) || strings.HasSuffix(body, pickUpRefresh) {
			continue
		}
		if picks[i].Created.IsZero() {
			break
		}
		return picks[i].Created, true, nil
	}
	fmt.Fprintf(r.Out, "#%s: no pick-up of the stopped run's claim with a time, so its work is not resumed.\n", job.Ticket.ID)
	return time.Time{}, false, nil
}

// disabledInCommit are the tests of ticket id that are disabled at commit
// sha, read from the commit's tree (the checkout may not have it): every one,
// not only those in the files it changed, as a redraft may change only a
// driver.
func (r *Real) disabledInCommit(ctx context.Context, sha, id string) ([]string, error) {
	out, err := r.git(ctx, "grep", "-l", "--fixed-strings", "--full-name", "-e", disabledtests.Reason(id), sha)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // no file holds it
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
		f = strings.TrimPrefix(strings.TrimSpace(f), sha+":")
		lang, ok := disabledtests.LangOf(f)
		if f == "" || !ok {
			continue
		}
		src, err := r.git(ctx, "show", sha+":"+f)
		if err != nil {
			return nil, err
		}
		found, err := disabledtests.Find(lang, f, []byte(src), disabledtests.Reason(id))
		if err != nil {
			return nil, err
		}
		names = append(names, disabledtests.Names(found)...)
	}
	return names, nil
}

// commitStageGreen waits for the commit stage run of the pushed commit: red
// is a failed attempt, with the failed runs for the fix.
func (r *Real) commitStageGreen(ctx context.Context, job *Job) error {
	sha := job.Values["pushed"]
	if sha == "" {
		return errors.New("no pushed commit: push runs first")
	}
	wait := r.CommitStageWait
	if wait == 0 {
		var err error
		if wait, err = r.Cfg.Stories.CommitStageTimeoutOrDefault(); err != nil {
			return err
		}
	}
	host := prstep.GhHost{Gh: ghRunner{r}, Dir: r.Dir}
	res, err := host.CommitStageCI(sha, r.Cfg.Stories.CommitStageWorkflowOrDefault(), wait)
	if err != nil {
		return err
	}
	if !res.Green {
		return Fail(ActionCommitStageGreen, fmt.Sprintf("the commit stage failed on %s: %s", short(sha), strings.Join(res.Failed, ", ")))
	}
	return nil
}

type ghRunner struct{ r *Real }

func (g ghRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	return g.r.Exec(ctx, g.r.Dir, "gh", args...)
}

// park keeps the unfinished work of a ticket that leaves the session without
// success on a branch of the remote, blocked/<ticket number> (never trunk),
// so whoever fixes the Blocked ticket finds it from any machine; the branch
// is named in the failure comment. The checkout is then back at its base, so
// the next ticket starts clean. A branch of that name that holds other work
// is kept: the work goes to blocked/<number>-<time> instead. When no push
// works, the work stays in a local stash, and the comment says so.
func (r *Real) park(ctx context.Context, job *Job) error {
	if err := r.undoLocalCommits(ctx, job); err != nil {
		return err
	}
	files, err := r.dirty(ctx)
	if err != nil || len(files) == 0 {
		return err
	}
	msg := fmt.Sprintf("Unfinished work of #%s %s (%s, attempt %d)", job.Ticket.ID, job.Ticket.Title, job.Setting.Agent, job.Attempt)
	var aside string
	if others := outside(files, ticketPaths(job)); len(others) > 0 {
		// Files outside the ticket's paths never go on its branch: they are
		// put aside in a local stash, so the checkout is clean for the next
		// ticket and nothing is lost.
		args := append([]string{"stash", "push", "--include-untracked", "-m", "gh optivem orchestrate: outside the paths of " + msg, "--"}, others...)
		if _, err := r.git(ctx, args...); err != nil {
			return err
		}
		aside = fmt.Sprintf("; the files outside its paths (%s) are in a local git stash %q in %s", strings.Join(others, ", "), "gh optivem orchestrate: outside the paths of "+msg, r.Dir)
		if files, err = r.dirty(ctx); err != nil || len(files) == 0 {
			if err == nil {
				job.Values[ValueParked] = strings.TrimPrefix(aside, "; ")
			}
			return err
		}
	}
	base, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	base = strings.TrimSpace(base)
	if _, err := r.git(ctx, append([]string{"add", "-A", "--"}, files...)...); err != nil {
		return err
	}
	// --no-verify: the work is unfinished by definition, and the repo's
	// pre-commit hook (compile and lint the staged projects) would refuse it,
	// leaving it where no other machine can find it.
	if _, err := r.git(ctx, "commit", "--no-verify", "-q", "-m", msg); err != nil {
		return err
	}
	sha, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	sha = strings.TrimSpace(sha)
	branch := BlockedBranch(job.Ticket.ID)
	_, pushErr := r.git(ctx, "push", "origin", "HEAD:refs/heads/"+branch)
	if pushErr != nil {
		branch = fmt.Sprintf("%s-%s", BlockedBranch(job.Ticket.ID), time.Now().UTC().Format("20060102-150405"))
		_, pushErr = r.git(ctx, "push", "origin", "HEAD:refs/heads/"+branch)
	}
	if pushErr != nil {
		if _, err := r.git(ctx, "reset", "--mixed", "-q", base); err != nil {
			return errors.Join(pushErr, err)
		}
		if _, err := r.git(ctx, "stash", "push", "--include-untracked", "-m", "gh optivem orchestrate: "+msg); err != nil {
			return errors.Join(pushErr, err)
		}
		host, _ := os.Hostname()
		job.Values[ValueParked] = fmt.Sprintf("in a local git stash %q in %s on %s (the push to %s failed: %v)%s", "gh optivem orchestrate: "+msg, r.Dir, host, BlockedBranch(job.Ticket.ID), pushErr, aside)
		fmt.Fprintf(r.Out, "#%s: the unfinished work is %s.\n", job.Ticket.ID, job.Values[ValueParked])
		return nil
	}
	if _, err := r.git(ctx, "reset", "--hard", "-q", base); err != nil {
		return err
	}
	job.Values[ValueParked] = fmt.Sprintf("on the branch `%s` (commit %s): `git fetch origin %s && git checkout %s`%s", branch, short(sha), branch, branch, aside)
	fmt.Fprintf(r.Out, "#%s: the unfinished work is on the branch %s.\n", job.Ticket.ID, branch)
	return nil
}

// ticketPaths are the paths a ticket's work may be in: the paths its agent
// may change and the test files enable-tests changed.
func ticketPaths(job *Job) []string {
	paths := slices.Clone(job.MayChange)
	if v := job.Values[ValueEnabledFiles]; v != "" {
		paths = append(paths, strings.Split(v, "\n")...)
	}
	return paths
}

// BlockedBranch is the remote branch a Blocked ticket's unfinished work is
// pushed to.
func BlockedBranch(id string) string { return "blocked/" + id }

// undoLocalCommits undoes the ticket's commits after the last one pushed
// (all of them when none was), keeping their changes in the checkout, so the
// failure action keeps them with the rest of the unfinished work and the
// checkout is back at its base: the last pushed commit, or the commit the
// first one was made on.
func (r *Real) undoLocalCommits(ctx context.Context, job *Job) error {
	base, committed := job.Values[ValueCommitBase], job.Values[ValueCommitted]
	if committed == "" || committed == job.Values[ValuePushed] || base == "" {
		return nil
	}
	if _, err := r.git(ctx, "reset", "--mixed", "-q", base); err != nil {
		return fmt.Errorf("undo #%s's local commit: %w", job.Ticket.ID, err)
	}
	fmt.Fprintf(r.Out, "#%s: its commit was not pushed, so it is undone (back to %s) and its changes are kept with the unfinished work.\n", job.Ticket.ID, short(base))
	delete(job.Values, ValueCommitted)
	delete(job.Values, ValueCommitBase)
	return nil
}

package orchestrate

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/disabledtests"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
	"github.com/optivem/gh-optivem/internal/devworkflow/ticketstatus"
)

// The check before Acceptance Tests In Review (optivem/gh-optivem#586): the
// switched-on system tests pass on the draft. The repo's localStackGate
// setting (.claude/optivem.json) says where: `run` runs them here, on a
// checkout of the draft commit; `ci`, or no setting, reads the pipeline's
// acceptance stage. A red run on the draft is a *Failure naming the failing
// tests; anything that cannot be read is another error, never green.

// CheckSwitchedOnTests is the check's name.
const CheckSwitchedOnTests = "switched-on-tests-pass"

const (
	localStackSetting = "localStackGate"
	localStackRun     = "run"
	localStackCI      = "ci"
)

// The pipeline wait: the acceptance stage runs hourly, and a run can take
// more than an hour.
const (
	defaultAcceptanceWait = 3 * time.Hour
	acceptancePoll        = 2 * time.Minute
)

func (r *Real) switchedOnTestsPass(ctx context.Context, job *Job) error {
	local, err := r.localStackAllowed()
	if err != nil {
		return err
	}
	draft, err := r.draftCommit(ctx, job.Ticket)
	if err != nil {
		return err
	}
	if local {
		return r.switchedOnLocally(ctx, job, draft)
	}
	return r.switchedOnInPipeline(ctx, job, draft)
}

// localStackAllowed reads localStackGate; an unreadable settings file or an
// unknown value is an error.
func (r *Real) localStackAllowed() (bool, error) {
	s, err := pluginsettings.Load(r.Dir)
	if err != nil {
		return false, err
	}
	switch v := s[localStackSetting]; v {
	case nil, localStackCI:
		return false, nil
	case localStackRun:
		return true, nil
	default:
		return false, fmt.Errorf("unknown %s '%v' (%s or %s); fix it in .claude/optivem.json", localStackSetting, v, localStackCI, localStackRun)
	}
}

// storyTestsCommit is the commit a Story tests comment names.
var storyTestsCommit = regexp.MustCompile(`\(commit ([0-9a-f]{7,40})\)`)

// draftCommit is the commit on trunk that holds the ticket's newest drafted
// tests: its newest "Acceptance tests for #N" commit, or the one its Story
// tests comment names when that is newer (the implement flow's commits have
// other subjects). Trunk is fetched first.
func (r *Real) draftCommit(ctx context.Context, t Ticket) (string, error) {
	trunk, err := r.fetchTrunk(ctx)
	if err != nil {
		return "", err
	}
	remote := "origin/" + trunk
	subject := "Acceptance tests for #" + t.ID
	out, err := r.git(ctx, "log", remote, "-n", "500", "--fixed-strings", "--grep", subject, "--format=%H%x09%s")
	if err != nil {
		return "", err
	}
	draft := ""
	for _, line := range strings.Split(out, "\n") {
		sha, s, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if s == subject || strings.HasPrefix(s, subject+" ") {
			draft = sha
			break
		}
	}
	recorded, err := r.recordedDraft(ctx, t)
	if err != nil {
		return "", err
	}
	if recorded != "" {
		full, err := r.git(ctx, "rev-parse", "--verify", recorded+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("the Story tests comment of %s names the commit %s, which is not in this clone: %w", t.Ref(), recorded, err)
		}
		full = strings.TrimSpace(full)
		on, err := r.contains(ctx, remote, full)
		if err != nil {
			return "", err
		}
		if on {
			newer := draft == ""
			if !newer {
				if newer, err = r.contains(ctx, full, draft); err != nil {
					return "", err
				}
			}
			if newer {
				draft = full
			}
		}
	}
	if draft == "" {
		return "", fmt.Errorf("no commit on %s holds the drafted tests of %s (no commit %q, and no Story tests comment names one on it), so the switched-on tests cannot be checked on them", remote, t.Ref(), subject)
	}
	return draft, nil
}

func (r *Real) recordedDraft(ctx context.Context, t Ticket) (string, error) {
	cs, err := r.ticketComments(ctx, t)
	if err != nil {
		return "", err
	}
	if st, ok := tracker.FindStoryTests(cs); ok {
		if m := storyTestsCommit.FindStringSubmatch(st.Body); m != nil {
			return m[1], nil
		}
	}
	return "", nil
}

func (r *Real) ticketComments(ctx context.Context, t Ticket) ([]tracker.Comment, error) {
	c, ok := r.Tracker.(tracker.Commenter)
	if !ok {
		return nil, fmt.Errorf("this tracker cannot read the comments of %s", t.Ref())
	}
	cs, err := c.Comments(ctx, t.Handle)
	if err != nil {
		return nil, fmt.Errorf("read the comments of %s: %w", t.Ref(), err)
	}
	return cs, nil
}

func (r *Real) fetchTrunk(ctx context.Context) (string, error) {
	trunk, err := r.trunk(ctx)
	if err != nil {
		return "", err
	}
	_, err = r.git(ctx, "fetch", "origin", "+refs/heads/"+trunk+":refs/remotes/origin/"+trunk)
	return trunk, err
}

// contains tells whether commit is rev or an ancestor of it.
func (r *Real) contains(ctx context.Context, rev, commit string) (bool, error) {
	out, err := r.git(ctx, "rev-list", "-n", "1", commit, "^"+rev)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "", nil
}

// brokenByDraft is the red result: the ticket goes back to the writer.
func brokenByDraft(draft string, failing []string) error {
	return Fail(CheckSwitchedOnTests, fmt.Sprintf("these switched-on tests fail on the draft (commit %s):\n- %s", draft, strings.Join(failing, "\n- ")))
}

// ---------------------------------------------------------------------------
// Locally
// ---------------------------------------------------------------------------

// switchedOnLocally runs every suite on the draft commit itself, so a later
// commit on trunk is never blamed on the draft. The checkout, clean before
// (Ready), is put back after the run.
func (r *Real) switchedOnLocally(ctx context.Context, job *Job, draft string) (err error) {
	head, err := r.git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	head = strings.TrimSpace(head)
	if head != draft {
		back := []string{"checkout", "--detach", head}
		branch, err := r.git(ctx, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return err
		}
		if branch = strings.TrimSpace(branch); branch != "HEAD" {
			back = []string{"checkout", branch}
		}
		if _, err := r.git(ctx, "checkout", "--detach", draft); err != nil {
			return fmt.Errorf("check out the draft of %s: %w", job.Ticket.Ref(), err)
		}
		defer func() {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			defer cancel()
			if _, berr := r.git(cctx, back...); berr != nil {
				// Not a *Failure any more: a checkout left on the draft stops
				// the session.
				err = fmt.Errorf("put the checkout back after the check (run `git %s`): %w; the check ended with: %v", strings.Join(back, " "), berr, err)
			}
		}()
	}
	fmt.Fprintf(r.Out, "%s: running the switched-on system tests on its draft (%s) before the review.\n", job.Ticket.Ref(), short(draft))
	if err := r.startSystem(ctx); err != nil {
		return err
	}
	started := time.Now()
	out, runErr := r.self(ctx, "system-test", "run")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	passed, _, broken := actions.ClassifyTestRun(out, runErr)
	if passed {
		return nil
	}
	if broken != "" {
		return Broken("the switched-on tests could not be judged: " + broken + "\n" + tail(out, 30))
	}
	failing, err := actions.FailingTests(r.Cfg, r.Dir, started)
	if err != nil {
		return fmt.Errorf("the switched-on tests failed, but their reports cannot be read: %w", err)
	}
	if len(failing) == 0 {
		return Broken("the switched-on test run failed, but its reports name no failing test:\n" + tail(out, 30))
	}
	return brokenByDraft(draft, failing)
}

// ---------------------------------------------------------------------------
// In the pipeline
// ---------------------------------------------------------------------------

const (
	acceptanceStage        = "acceptance-stage"
	acceptanceStageCompose = "acceptance-stage-docker-compose"
	junitArtifactPrefix    = "junit-results"
)

type acceptanceRun struct {
	ID           int64  `json:"databaseId"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	HeadSha      string `json:"headSha"`
	DisplayTitle string `json:"displayTitle"`
	URL          string `json:"url"`
}

// testedCommit is the commit in a run's name ("... [sha:<commit>]"), set when
// the run was dispatched on another commit than its head.
var testedCommit = regexp.MustCompile(`\[sha:([0-9a-fA-F]{7,40})\]`)

func (a acceptanceRun) commit() string {
	if m := testedCommit.FindStringSubmatch(a.DisplayTitle); m != nil {
		return strings.ToLower(m[1])
	}
	return a.HeadSha
}

// runVerdict is what a finished run proves.
type runVerdict struct {
	green   bool
	failing []failedTest
	// nothing says why the run proves nothing (it ran no test, or failed
	// before one).
	nothing string
}

// failedTest is a failing test of a run; infra names the broken environment
// its message shows, "" when it shows none.
type failedTest struct {
	name, infra string
}

func failedNames(fs []failedTest) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.name)
	}
	return out
}

// stageVerdict is where one acceptance workflow stands on the draft.
type stageVerdict struct {
	green bool
	// red: a run of the draft commit itself failed these tests, which did
	// not fail before it.
	red []string
	// stop: the runs failed, but not provably because of the draft (on a
	// later commit, in tests that failed before it, on a broken
	// environment).
	stop string
	// why it is still open.
	why string
}

// switchedOnInPipeline waits until every required acceptance stage workflow
// (acceptanceWorkflows) has a green run that tested the draft: on the draft
// commit, or on a later trunk commit that holds it. A red run on the draft
// commit is a *Failure; a red run the draft may not have caused is an error.
// It never starts a workflow.
func (r *Real) switchedOnInPipeline(ctx context.Context, job *Job, draft string) error {
	workflows, err := r.acceptanceWorkflows(ctx, job.Ticket, draft)
	if err != nil {
		return err
	}
	wait := r.AcceptanceWait
	if wait == 0 {
		wait = defaultAcceptanceWait
	}
	tries := max(int(wait/acceptancePoll), 1)
	judged := map[int64]runVerdict{}
	fmt.Fprintf(r.Out, "%s: checking the acceptance stage on its draft (%s) before the review: %s.\n", job.Ticket.Ref(), short(draft), strings.Join(workflows, ", "))
	for attempt := 1; ; attempt++ {
		later, err := r.laterCommits(ctx, draft)
		if err != nil {
			return err
		}
		var red, stop, open []string
		for _, wf := range workflows {
			v, err := r.stageOn(ctx, job.Ticket, wf, draft, later, judged)
			if err != nil {
				return err
			}
			switch {
			case v.green:
			case len(v.red) > 0:
				red = append(red, v.red...)
			case v.stop != "":
				stop = append(stop, v.stop)
			default:
				open = append(open, wf+": "+v.why)
			}
		}
		if len(red) > 0 {
			return brokenByDraft(draft, red)
		}
		if len(stop) > 0 {
			return fmt.Errorf("the acceptance stage never passed with the draft of %s (%s), and the draft may not be the cause, so nothing is moved; find the cause, then start the session again:\n%s", job.Ticket.Ref(), short(draft), strings.Join(stop, "\n"))
		}
		if len(open) == 0 {
			return nil
		}
		if attempt >= tries {
			return fmt.Errorf("no result of the acceptance stage on the draft of %s (%s) within %s, so nothing is moved; start the session again after the stage ran (or set %s to %s in .claude/optivem.json to run the tests here):\n%s", job.Ticket.Ref(), short(draft), wait, localStackSetting, localStackRun, strings.Join(open, "\n"))
		}
		if attempt == 1 {
			fmt.Fprintf(r.Out, "%s: waiting up to %s (Ctrl-C stops, nothing is moved): %s.\n", job.Ticket.Ref(), wait, strings.Join(open, "; "))
		}
		if err := r.sleep(ctx, acceptancePoll); err != nil {
			return err
		}
	}
}

func (r *Real) sleep(ctx context.Context, d time.Duration) error {
	if r.pause != nil {
		return r.pause(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// acceptanceWorkflows are the acceptance stage workflows that must each pass.
// The candidates are every "<variant>-acceptance-stage-docker-compose", and
// the "<variant>-acceptance-stage" of a variant that has no Docker Compose
// one. A draft that changed only the project's own test folders needs those
// whose name has the test language as a dash-separated part: the pipeline
// skips a variant whose images and tests did not change, so the others would
// never have a result. All are required when no name has it, or when the draft
// changed a file elsewhere. A disabled required one is an error: it would never
// run.
func (r *Real) acceptanceWorkflows(ctx context.Context, t Ticket, draft string) ([]string, error) {
	out, err := r.gh(ctx, "workflow", "list", "--all", "--limit", "200", "--json", "name,state")
	if err != nil {
		return nil, fmt.Errorf("list the workflows: %w", err)
	}
	var wfs []struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	if err := json.Unmarshal(out, &wfs); err != nil {
		return nil, fmt.Errorf("read the workflows: %w", err)
	}
	variantOf := func(name, stage string) (string, bool) {
		if name == stage {
			return "", true
		}
		return strings.CutSuffix(name, "-"+stage)
	}
	compose := map[string]bool{}
	for _, wf := range wfs {
		if v, ok := variantOf(strings.TrimSpace(wf.Name), acceptanceStageCompose); ok {
			compose[v] = true
		}
	}
	var names []string
	state := map[string]string{}
	for _, wf := range wfs {
		name := strings.TrimSpace(wf.Name)
		_, ok := variantOf(name, acceptanceStageCompose)
		if !ok {
			v, plain := variantOf(name, acceptanceStage)
			if !plain || compose[v] {
				continue
			}
		}
		if slices.Contains(names, name) {
			continue
		}
		names = append(names, name)
		state[name] = wf.State
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no workflow is an acceptance stage (%s or %s, or a name ending in one after a dash), so the draft cannot be checked in the pipeline", acceptanceStageCompose, acceptanceStage)
	}
	names, err = r.requiredWorkflows(ctx, t, draft, names)
	if err != nil {
		return nil, err
	}
	var disabled []string
	for _, name := range names {
		if state[name] != "active" {
			disabled = append(disabled, name+" ("+state[name]+")")
		}
	}
	if len(disabled) > 0 {
		return nil, fmt.Errorf("these acceptance stage workflows are not active, so they never test the draft: %s; enable or delete them", strings.Join(disabled, ", "))
	}
	return names, nil
}

// requiredWorkflows leaves out the variants the draft cannot change, and says
// so.
func (r *Real) requiredWorkflows(ctx context.Context, t Ticket, draft string, names []string) ([]string, error) {
	lang := strings.ToLower(strings.TrimSpace(r.Cfg.SystemTest.Lang))
	var own, others []string
	for _, n := range names {
		if lang != "" && slices.Contains(strings.Split(strings.ToLower(n), "-"), lang) {
			own = append(own, n)
		} else {
			others = append(others, n)
		}
	}
	if len(own) == 0 || len(others) == 0 {
		return names, nil
	}
	files, err := r.draftFiles(ctx, t, draft)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return names, nil
	}
	if elsewhere := outside(files, atdd.TestSidePaths(r.Cfg)); len(elsewhere) > 0 {
		fmt.Fprintf(r.Out, "%s: every variant is checked, as its draft changed files outside the project's test folders (%s).\n", t.Ref(), strings.Join(elsewhere, ", "))
		return names, nil
	}
	fmt.Fprintf(r.Out, "%s: not checked, as its draft changed only this project's %s tests: %s.\n", t.Ref(), lang, strings.Join(others, ", "))
	return own, nil
}

// draftFiles are the files the draft changed: its commit, and the commits
// right before it that name the ticket, as one push may hold several.
func (r *Real) draftFiles(ctx context.Context, t Ticket, draft string) ([]string, error) {
	named := regexp.MustCompile(`#` + regexp.QuoteMeta(t.ID) + `\b`)
	out, err := r.git(ctx, "log", "-n", "50", "--format=%x1e%H%x1f%B", draft)
	if err != nil {
		return nil, err
	}
	var files []string
	for i, c := range strings.Split(strings.TrimPrefix(strings.TrimSpace(out), "\x1e"), "\x1e") {
		sha, msg, _ := strings.Cut(c, "\x1f")
		if i > 0 && !named.MatchString(msg) {
			break
		}
		// -m: a merge commit's files too.
		changed, err := r.git(ctx, "diff-tree", "--root", "-m", "--no-commit-id", "--name-only", "-r", "-z", sha)
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(changed, "\x00") {
			if f != "" && !slices.Contains(files, f) {
				files = append(files, f)
			}
		}
	}
	return files, nil
}

func (r *Real) gh(ctx context.Context, args ...string) ([]byte, error) {
	out, err := r.Exec(ctx, r.Dir, "gh", args...)
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// laterCommits are the trunk commits that hold the draft, without the draft.
func (r *Real) laterCommits(ctx context.Context, draft string) ([]string, error) {
	trunk, err := r.fetchTrunk(ctx)
	if err != nil {
		return nil, err
	}
	out, err := r.git(ctx, "rev-list", "--ancestry-path", draft+"..origin/"+trunk)
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// stageOn judges one workflow: the newest run of the draft commit that tested
// anything decides when it is green, or red in a test that did not fail before
// the draft; otherwise any green run of a later commit does.
func (r *Real) stageOn(ctx context.Context, t Ticket, wf, draft string, later []string, judged map[int64]runVerdict) (stageVerdict, error) {
	res := stageVerdict{why: "no run on the draft or a later commit yet"}
	trunk, err := r.trunk(ctx)
	if err != nil {
		return res, err
	}
	var runs []acceptanceRun
	for _, which := range [][]string{{"--commit", draft}, {"--branch", trunk}} {
		args := append([]string{"run", "list", "--workflow", wf}, which...)
		out, err := r.gh(ctx, append(args, "--limit", "200", "--json", "databaseId,status,conclusion,headSha,displayTitle,url")...)
		if err != nil {
			return res, fmt.Errorf("list the runs of %s: %w", wf, err)
		}
		var got []acceptanceRun
		if err := json.Unmarshal(out, &got); err != nil {
			return res, fmt.Errorf("read the runs of %s: %w", wf, err)
		}
		for _, run := range got {
			if !slices.ContainsFunc(runs, func(o acceptanceRun) bool { return o.ID == run.ID }) {
				runs = append(runs, run)
			}
		}
	}
	// Newest first; a run's id grows with time.
	slices.SortFunc(runs, func(a, b acceptanceRun) int {
		switch {
		case a.ID > b.ID:
			return -1
		case a.ID < b.ID:
			return 1
		}
		return 0
	})
	var own, after []acceptanceRun
	for _, run := range runs {
		c := run.commit()
		switch {
		case c == "":
		case strings.HasPrefix(draft, c):
			own = append(own, run)
		case slices.ContainsFunc(later, func(l string) bool { return strings.HasPrefix(l, c) }):
			after = append(after, run)
		}
	}
	var stop []string
	for _, run := range own {
		if run.Status != "completed" {
			res.why = "running: " + run.URL
			return res, nil
		}
		v, err := r.judge(ctx, wf, run, judged)
		if err != nil {
			return res, err
		}
		switch {
		case v.green:
			res.green = true
			return res, nil
		case len(v.failing) > 0:
			if res.red, res.stop, err = r.blame(ctx, t, wf, draft, run, v.failing, runs, judged); err != nil || len(res.red) > 0 {
				return res, err
			}
			stop = append(stop, res.stop)
		}
		if len(stop) > 0 {
			break
		}
		res.why = v.nothing
	}
	// The first run after the draft is the likeliest to have tested it: the
	// later ones skip when nothing changed since.
	slices.Reverse(after)
	running := ""
	for _, run := range after {
		if run.Status != "completed" {
			running = run.URL
			continue
		}
		v, err := r.judge(ctx, wf, run, judged)
		if err != nil {
			return res, err
		}
		switch {
		case v.green:
			res.green = true
			return res, nil
		case len(v.failing) > 0:
			later := fmt.Sprintf("%s is red on the later commit %s (%s): %s", wf, short(run.commit()), run.URL, strings.Join(failedNames(v.failing), ", "))
			res.stop = strings.Join(append(slices.Clone(stop), later), "\n")
		default:
			res.why = v.nothing
		}
	}
	if running != "" {
		// It may still turn green.
		res.stop, res.why = "", "running: "+running
	}
	return res, nil
}

// blame splits the failing tests of a run of the draft commit: red are those
// the draft broke. A test that already failed in the newest earlier run that
// tested anything is not one, and a broken environment proves nothing: with no
// other left, stop says why. A run that held an earlier draft of the ticket,
// sent back, is no such earlier run: the ticket broke its tests itself.
func (r *Real) blame(ctx context.Context, t Ticket, wf, draft string, run acceptanceRun, failing []failedTest, runs []acceptanceRun, judged map[int64]runVerdict) (red []string, stop string, err error) {
	sentBack, err := r.sentBackDrafts(ctx, t)
	if err != nil {
		return nil, "", err
	}
	out, err := r.git(ctx, "rev-list", draft)
	if err != nil {
		return nil, "", err
	}
	ancestors := strings.Fields(out)[1:]
	for _, d := range sentBack {
		if out, err = r.git(ctx, "rev-list", d+".."+draft); err != nil {
			return nil, "", err
		}
		with := append(strings.Fields(out), d)
		ancestors = slices.DeleteFunc(ancestors, func(a string) bool { return slices.Contains(with, a) })
	}
	var before []string
	earlier := ""
	for _, e := range runs {
		c := e.commit()
		if e.Status != "completed" || c == "" || !slices.ContainsFunc(ancestors, func(a string) bool { return strings.HasPrefix(a, c) }) {
			continue
		}
		v, err := r.judge(ctx, wf, e, judged)
		if err != nil {
			return nil, "", err
		}
		if v.green || len(v.failing) > 0 {
			before, earlier = failedNames(v.failing), e.URL
			break
		}
	}
	var fresh []failedTest
	for _, f := range failing {
		if !slices.Contains(before, f.name) {
			fresh = append(fresh, f)
		}
	}
	if len(fresh) == 0 {
		return nil, fmt.Sprintf("%s (%s) fails only in tests that already failed before the draft (%s): %s", wf, run.URL, earlier, strings.Join(before, ", ")), nil
	}
	// As a local run is judged: one test on a broken environment makes the
	// others' failures no proof either.
	for _, f := range fresh {
		if f.infra != "" {
			return nil, fmt.Sprintf("%s (%s) ran on a broken environment: %s: %s", wf, run.URL, f.name, f.infra), nil
		}
	}
	for _, f := range fresh {
		red = append(red, fmt.Sprintf("%s in %s (%s)", f.name, wf, run.URL))
	}
	return red, "", nil
}

// judge reads what a finished run proves from its JUnit results, never from
// its conclusion alone: a run that skipped its tests also ends in success.
func (r *Real) judge(ctx context.Context, wf string, run acceptanceRun, judged map[int64]runVerdict) (runVerdict, error) {
	if v, ok := judged[run.ID]; ok {
		return v, nil
	}
	v, err := r.readRun(ctx, run)
	if err != nil {
		return v, fmt.Errorf("the run %s of %s cannot be read, so the draft is not checked: %w", run.URL, wf, err)
	}
	judged[run.ID] = v
	return v, nil
}

func (r *Real) readRun(ctx context.Context, run acceptanceRun) (runVerdict, error) {
	out, err := r.gh(ctx, "api", fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/artifacts?per_page=100", run.ID))
	if err != nil {
		return runVerdict{}, err
	}
	var list struct {
		Artifacts []struct {
			Name    string `json:"name"`
			Expired bool   `json:"expired"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return runVerdict{}, fmt.Errorf("read its artifacts: %w", err)
	}
	found := false
	for _, a := range list.Artifacts {
		if !strings.HasPrefix(a.Name, junitArtifactPrefix) {
			continue
		}
		if a.Expired {
			return runVerdict{nothing: fmt.Sprintf("the test results of %s expired", run.URL)}, nil
		}
		found = true
	}
	if !found {
		return runVerdict{nothing: fmt.Sprintf("%s (%s) has no test results: it ran no test", run.URL, run.Conclusion)}, nil
	}
	dir, err := os.MkdirTemp("", "gh-optivem-acceptance-*")
	if err != nil {
		return runVerdict{}, err
	}
	defer os.RemoveAll(dir)
	if _, err := r.gh(ctx, "run", "download", fmt.Sprint(run.ID), "--dir", dir, "--pattern", junitArtifactPrefix+"*"); err != nil {
		return runVerdict{}, err
	}
	ran, failing, err := readJUnit(dir)
	if err != nil {
		return runVerdict{}, err
	}
	switch {
	case len(failing) > 0:
		return runVerdict{failing: failing}, nil
	case ran == 0:
		return runVerdict{nothing: fmt.Sprintf("the test results of %s hold no test that ran", run.URL)}, nil
	case run.Conclusion != "success":
		return runVerdict{nothing: fmt.Sprintf("%s ended in %s, but no test failed in it", run.URL, run.Conclusion)}, nil
	}
	return runVerdict{green: true}, nil
}

// junitSuite is a <testsuites> or <testsuite> element.
type junitSuite struct {
	XMLName xml.Name
	Suites  []junitSuite `xml:"testsuite"`
	Cases   []struct {
		Name      string         `xml:"name,attr"`
		Classname string         `xml:"classname,attr"`
		Failures  []junitProblem `xml:"failure"`
		Errors    []junitProblem `xml:"error"`
		Skipped   *struct{}      `xml:"skipped"`
	} `xml:"testcase"`
}

type junitProblem struct {
	Type    string `xml:"type,attr"`
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

// readJUnit reads the JUnit reports under dir: how many tests ran (a skipped
// one did not) and which failed, named as ticketstatus.FailedTest names them.
// An .xml file with another root is no report; a malformed one, or none at
// all, is an error.
func readJUnit(dir string) (ran int, failing []failedTest, err error) {
	reports := 0
	var add func(s junitSuite)
	add = func(s junitSuite) {
		for _, c := range s.Cases {
			if problems := append(slices.Clone(c.Failures), c.Errors...); len(problems) > 0 {
				ran++
				f := failedTest{name: ticketstatus.FailedTest{Name: c.Name, Classname: c.Classname}.String()}
				for _, p := range problems {
					if label, ok := actions.BrokenEnvironment(p.Type + "\n" + p.Message + "\n" + p.Body); ok {
						f.infra = label
					}
				}
				if i := slices.IndexFunc(failing, func(o failedTest) bool { return o.name == f.name }); i < 0 {
					failing = append(failing, f)
				} else if failing[i].infra == "" {
					failing[i].infra = f.infra
				}
			} else if c.Skipped == nil {
				ran++
			}
		}
		for _, child := range s.Suites {
			add(child)
		}
	}
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.EqualFold(filepath.Ext(p), ".xml") {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var root junitSuite
		if err := xml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("%s is not a readable JUnit report: %w", filepath.Base(p), err)
		}
		if n := root.XMLName.Local; n == "testsuites" || n == "testsuite" {
			reports++
			add(root)
		}
		return nil
	})
	if err == nil && reports == 0 {
		err = errors.New("its test results hold no JUnit report")
	}
	return ran, failing, err
}

// ---------------------------------------------------------------------------
// Back to the writer
// ---------------------------------------------------------------------------

// SentBackPrefix starts the comment that sends a draft back to the acceptance
// tests writer; the writer's Prepare (ActionReopenDraft) reads it.
const SentBackPrefix = "Sent back to the acceptance tests writer: "

// SentBack is that comment for the check's failure.
func SentBack(f *Failure) string { return SentBackPrefix + f.Error() }

// valueReopened are the tests of a draft that was sent back, enabled again by
// ActionReopenDraft, one per line: a Playwright title may hold a comma, never a
// line break.
const valueReopened = "reopened-tests"

// draftInFailure is the draft commit a sent-back comment names.
var draftInFailure = regexp.MustCompile(`on the draft \(commit ([0-9a-f]{40})\)`)

// sentBackDrafts are the draft commits the ticket's sent-back comments name.
func (r *Real) sentBackDrafts(ctx context.Context, t Ticket) ([]string, error) {
	cs, err := r.ticketComments(ctx, t)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range cs {
		if b := strings.TrimSpace(c.Body); strings.HasPrefix(b, SentBackPrefix) {
			if m := draftInFailure.FindStringSubmatch(b); m != nil {
				out = append(out, m[1])
			}
		}
	}
	return out, nil
}

// reopenDraft (Prepare of the acceptance tests writer) picks up a draft that
// was sent back: its tests, on trunk and disabled, are enabled again, and the
// failure goes to the writer as its first attempt's failure. A ticket never
// sent back, or whose tests were pushed again since, is left as it is.
func (r *Real) reopenDraft(ctx context.Context, job *Job) error {
	cs, err := r.ticketComments(ctx, job.Ticket)
	if err != nil {
		return err
	}
	body := ""
	for _, c := range cs {
		if b := strings.TrimSpace(c.Body); strings.HasPrefix(b, SentBackPrefix) {
			body = b
		}
	}
	if body == "" {
		return nil
	}
	m := draftInFailure.FindStringSubmatch(body)
	if m == nil {
		return fmt.Errorf("the comment that sent %s back names no draft commit; delete it, or write it again as gh optivem does", job.Ticket.Ref())
	}
	draft, err := r.draftCommit(ctx, job.Ticket)
	if err != nil {
		return err
	}
	if draft != m[1] {
		return nil
	}
	names, err := r.enableDraft(ctx, job.Ticket, draft)
	if err != nil {
		return err
	}
	job.Values[OutputTestNames], job.Values[valueReopened] = strings.Join(names, ","), strings.Join(names, "\n")
	job.Failure = body + "\n\nYour earlier draft is in the checkout, its tests enabled again. Fix the test side so that the tests above pass, and keep the story's own tests failing until its code is written."
	fmt.Fprintf(r.Out, "%s: its draft was sent back, so its tests are enabled again and the writer gets the failure.\n", job.Ticket.Ref())
	return nil
}

// enableDraft enables the draft's tests in the checkout and returns their
// names. Tests the checkout already holds enabled, uncommitted, are taken as
// they are. Every one can be found again by its name, or nothing is enabled:
// one that cannot would be pushed enabled.
func (r *Real) enableDraft(ctx context.Context, t Ticket, draft string) ([]string, error) {
	reason := disabledtests.Reason(t.ID)
	drafted, err := r.disabledInCommit(ctx, draft, t.ID)
	if err != nil {
		return nil, err
	}
	found, err := disabledtests.FindInDirs(r.testDirs(), reason)
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		if f.Name == "" {
			return nil, fmt.Errorf("%s:%d: a test of %s is disabled with %q, but its name cannot be read, so it could not be disabled again; fix the file by hand", f.File, f.Line, t.Ref(), reason)
		}
	}
	disabled := disabledtests.Names(found)
	all := slices.Clone(disabled)
	for _, n := range drafted {
		if !slices.Contains(all, n) {
			all = append(all, n)
		}
	}
	here, err := disabledtests.Declared(r.testDirs(), all, reason)
	if err != nil {
		return nil, err
	}
	enabled, gone := false, []string{}
	for _, n := range all {
		switch {
		case !slices.Contains(here, n) && slices.Contains(disabled, n):
			return nil, fmt.Errorf("the test %q of %s is disabled with %q, but cannot be found by its name, so it could not be disabled again; fix the file by hand", n, t.Ref(), reason)
		case !slices.Contains(here, n):
			gone = append(gone, n)
		case !slices.Contains(disabled, n):
			enabled = true
		}
	}
	if len(here) == 0 {
		return nil, fmt.Errorf("%s was sent back, but this checkout does not hold its tests (%s): pull trunk, which holds its draft (%s), and start again", t.Ref(), strings.Join(gone, ", "), short(draft))
	}
	if len(gone) > 0 {
		fmt.Fprintf(r.Out, "%s: these tests of its draft are no longer in the checkout: %s.\n", t.Ref(), strings.Join(gone, "; "))
	}
	if enabled {
		dirty, err := r.dirty(ctx)
		if err != nil {
			return nil, err
		}
		tests := atdd.TestSidePaths(r.Cfg)
		if len(outside(dirty, tests)) == len(dirty) {
			return nil, fmt.Errorf("%s was sent back, but this checkout holds its tests enabled in a commit, not disabled with %q as on trunk: go back to trunk and start again", t.Ref(), reason)
		}
		fmt.Fprintf(r.Out, "%s: the checkout holds its tests enabled and uncommitted, so the work goes on from there.\n", t.Ref())
	}
	_, err = disabledtests.EnableInDirs(r.testDirs(), reason)
	return here, err
}

// withReopened adds the reopened draft's tests that still exist to the tests
// the writer reported: one it left out would be pushed enabled. One that no
// longer exists is stated.
func (r *Real) withReopened(job Job, reported []string) ([]string, error) {
	v := job.Values[valueReopened]
	if v == "" {
		return reported, nil
	}
	reopened := strings.Split(v, "\n")
	still, err := disabledtests.Declared(r.testDirs(), reopened, disabledtests.Reason(job.Ticket.ID))
	if err != nil {
		return nil, err
	}
	out := slices.Clone(reported)
	for _, n := range reopened {
		if parts := commaParts(n); len(parts) > 1 {
			// The writer's output splits a name at its commas.
			for i := 0; i+len(parts) <= len(out); i++ {
				if slices.Equal(out[i:i+len(parts)], parts) {
					out = slices.Delete(out, i, i+len(parts))
					break
				}
			}
		}
	}
	for _, n := range reopened {
		switch {
		case !slices.Contains(still, n):
			fmt.Fprintf(r.Out, "%s: the writer removed or renamed the test %q of its earlier draft.\n", job.Ticket.Ref(), n)
		case !slices.Contains(out, n):
			out = append(out, n)
		}
	}
	return out, nil
}

func commaParts(name string) []string {
	var out []string
	for _, p := range strings.Split(name, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// IsRed tells whether err is the check's red result, and returns it.
func IsRed(err error) (*Failure, bool) {
	var f *Failure
	return f, errors.As(err, &f)
}

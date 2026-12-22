package orchestrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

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
	failing []string
	// nothing says why the run proves nothing (it ran no test, or failed
	// before one).
	nothing string
}

// stageVerdict is where one acceptance workflow stands on the draft.
type stageVerdict struct {
	workflow string
	green    bool
	// red: a run of the draft commit itself failed these tests.
	red []string
	// laterRed: only runs of later commits failed.
	laterRed string
	// why it is still open.
	why string
}

// switchedOnInPipeline waits until every acceptance stage workflow has a green
// run that tested the draft: on the draft commit, or on a later trunk commit
// that holds it. A red run on the draft commit is a *Failure; a red run on a
// later commit is an error, as another commit may have caused it. It never
// starts a workflow.
func (r *Real) switchedOnInPipeline(ctx context.Context, job *Job, draft string) error {
	workflows, err := r.acceptanceWorkflows(ctx)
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
		var red, laterRed, open []string
		for _, wf := range workflows {
			v, err := r.stageOn(ctx, wf, draft, later, judged)
			if err != nil {
				return err
			}
			switch {
			case v.green:
			case len(v.red) > 0:
				red = append(red, v.red...)
			case v.laterRed != "":
				laterRed = append(laterRed, v.laterRed)
			default:
				open = append(open, wf+": "+v.why)
			}
		}
		if len(red) > 0 {
			return brokenByDraft(draft, red)
		}
		if len(laterRed) > 0 {
			return fmt.Errorf("the acceptance stage never passed with the draft of %s (%s): it is red on a later commit, which may have another cause, so nothing is moved; find the cause, then start the session again:\n%s", job.Ticket.Ref(), short(draft), strings.Join(laterRed, "\n"))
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

// acceptanceWorkflows are the acceptance stage workflows that must each pass:
// every "<variant>-acceptance-stage-docker-compose", and the
// "<variant>-acceptance-stage" of a variant that has no Docker Compose one. A
// disabled one is an error: it would never run.
func (r *Real) acceptanceWorkflows(ctx context.Context) ([]string, error) {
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
	var names, disabled []string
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
		if wf.State != "active" {
			disabled = append(disabled, name+" ("+wf.State+")")
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no workflow is an acceptance stage (%s or %s, or a name ending in one after a dash), so the draft cannot be checked in the pipeline", acceptanceStageCompose, acceptanceStage)
	}
	if len(disabled) > 0 {
		return nil, fmt.Errorf("these acceptance stage workflows are not active, so they never test the draft: %s; enable or delete them", strings.Join(disabled, ", "))
	}
	return names, nil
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
// anything decides; without one, any green run of a later commit does.
func (r *Real) stageOn(ctx context.Context, wf, draft string, later []string, judged map[int64]runVerdict) (stageVerdict, error) {
	res := stageVerdict{workflow: wf, why: "no run on the draft or a later commit yet"}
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
			for _, f := range v.failing {
				res.red = append(res.red, fmt.Sprintf("%s in %s (%s)", f, wf, run.URL))
			}
			return res, nil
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
			res.laterRed = fmt.Sprintf("%s on %s (%s): %s", wf, short(run.commit()), run.URL, strings.Join(v.failing, ", "))
		default:
			res.why = v.nothing
		}
	}
	if running != "" {
		// It may still turn green.
		res.laterRed, res.why = "", "running: "+running
	}
	return res, nil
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
	res, err := ticketstatus.ReadJUnitResults(dir)
	if err != nil {
		return runVerdict{}, err
	}
	var failing []string
	for _, f := range res.Failed {
		if n := f.String(); !slices.Contains(failing, n) {
			failing = append(failing, n)
		}
	}
	switch {
	case len(failing) > 0:
		return runVerdict{failing: failing}, nil
	case res.Tests == 0:
		return runVerdict{nothing: fmt.Sprintf("the test results of %s hold no test", run.URL)}, nil
	case run.Conclusion != "success":
		return runVerdict{nothing: fmt.Sprintf("%s ended in %s, but no test failed in it", run.URL, run.Conclusion)}, nil
	}
	return runVerdict{green: true}, nil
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
// ActionReopenDraft.
const valueReopened = "reopened-tests"

// draftInFailure is the draft commit a sent-back comment names.
var draftInFailure = regexp.MustCompile(`on the draft \(commit ([0-9a-f]{40})\)`)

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
	reason := disabledtests.Reason(job.Ticket.ID)
	found, err := disabledtests.EnableInDirs(r.testDirs(), reason)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return fmt.Errorf("%s was sent back, but this checkout has no test disabled with %q: pull trunk, which holds its draft (%s), and start again", job.Ticket.Ref(), reason, short(draft))
	}
	names := strings.Join(disabledtests.Names(found), ",")
	job.Values[OutputTestNames], job.Values[valueReopened] = names, names
	job.Failure = body + "\n\nYour earlier draft is in the checkout, its tests enabled again. Fix the test side so that the tests above pass, and keep the story's own tests failing until its code is written."
	fmt.Fprintf(r.Out, "%s: its draft was sent back, so its tests are enabled again and the writer gets the failure.\n", job.Ticket.Ref())
	return nil
}

// withReopened adds the reopened draft's tests that still exist to the tests
// the writer reported: one it left out would be pushed enabled.
func (r *Real) withReopened(job Job, reported []string) ([]string, error) {
	v := job.Values[valueReopened]
	if v == "" {
		return reported, nil
	}
	still, err := disabledtests.Declared(r.testDirs(), strings.Split(v, ","), disabledtests.Reason(job.Ticket.ID))
	if err != nil {
		return nil, err
	}
	out := slices.Clone(reported)
	for _, n := range still {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// IsRed tells whether err is the check's red result, and returns it.
func IsRed(err error) (*Failure, bool) {
	var f *Failure
	return f, errors.As(err, &f)
}

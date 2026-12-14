package process_test

// Story flow over two PRs (optivem/gh-optivem#317, #318): the test side goes to
// a tests PR once it is verified red; the walk reuses the characterize harness
// (scripted agents and commands, real gates) and drives the PR step through the
// real prstep.Step over an in-memory git / GitHub.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd"
	"github.com/optivem/gh-optivem/internal/atdd/process"
	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/atdd/process/gates"
	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/process/verify/testcheck"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kernel/projectconfig"
)

// storyHost is an in-memory GitHub: PRs by head branch, issue labels.
type storyHost struct {
	prs    map[string]prstep.PR
	opened []prstep.OpenRequest
	labels map[string][]string // issue -> labels
	// comments are the new review comments per PR number.
	comments map[int][]string
	// ci is trunk CI on a merged PR's merge commit, per PR number.
	ci map[int]prstep.CIResult
	// head is CI on the default branch's head (nil: red).
	head *prstep.CIResult
}

func (h *storyHost) FindPR(branch string) (prstep.PR, bool, error) {
	pr, ok := h.prs[branch]
	return pr, ok, nil
}

func (h *storyHost) OpenPR(req prstep.OpenRequest) (prstep.PR, error) {
	h.opened = append(h.opened, req)
	pr := prstep.PR{Number: len(h.opened), URL: "https://github.com/o/r/pull/" + req.Head, State: "OPEN", Head: req.Head, Base: req.Base, Labels: []string{req.Label}}
	h.prs[req.Head] = pr
	return pr, nil
}

func (h *storyHost) LabelIssue(issue, label string) error {
	h.labels[issue] = append(h.labels[issue], label)
	return nil
}
func (h *storyHost) ReviewComments(n int) ([]string, int, error) { return h.comments[n], 0, nil }

// MergeCommitCI reports trunk CI on PR n's merge commit: green unless the
// test scripted it red (optivem/gh-optivem#322).
func (h *storyHost) MergeCommitCI(n int) (prstep.CIResult, error) {
	if ci, ok := h.ci[n]; ok {
		return ci, nil
	}
	return prstep.CIResult{Green: true, Runs: 1}, nil
}

// HeadCI reports CI on the default branch's head: red unless the test
// scripted it (optivem/gh-optivem#322).
func (h *storyHost) HeadCI() (prstep.CIResult, error) {
	if h.head != nil {
		return *h.head, nil
	}
	return prstep.CIResult{Green: false, Runs: 1, Commit: "head"}, nil
}

func (h *storyHost) LabelPR(int, string) error   { return nil }
func (h *storyHost) CommentPR(int, string) error { return nil }

// storyRepo is an in-memory git: the current branch and whether the work on
// the review branch is committed and ahead of its base.
type storyRepo struct {
	branch    string
	checkouts []string
	ahead     map[string]bool
	remote    map[string]bool
	pushed    []string
	synced    []string
}

func (r *storyRepo) CurrentBranch() (string, error)             { return r.branch, nil }
func (r *storyRepo) HasChanges() (bool, error)                  { return false, nil }
func (r *storyRepo) RemoteBranchExists(b string) (bool, error)  { return r.remote[b], nil }
func (r *storyRepo) LocalBranchAhead(b, _ string) (bool, error) { return r.ahead[b], nil }
func (r *storyRepo) DefaultBranch() (string, error)             { return "main", nil }
func (r *storyRepo) CommitOnBranch(b, base, _ string) error     { r.branch = base; return nil }
func (r *storyRepo) PushBranch(b, base string) error {
	r.pushed = append(r.pushed, b)
	r.branch = base
	return nil
}
func (r *storyRepo) SyncBase(base string) error { r.synced = append(r.synced, base); return nil }
func (r *storyRepo) CheckoutBranch(b string) error {
	r.checkouts = append(r.checkouts, b)
	r.branch = b
	// The layer commits made from here on land on b.
	r.ahead[b] = true
	return nil
}

// storyScripted are the story-path actions the characterize harness does not
// script: recorded, no effect.
var storyScripted = map[string]bool{
	"disable-story-tests": true, "enable-story-tests": true, "apply-ac-policy": true, "resolve-inner-loop": true,
	"resolve-system-start":  true,
	"check-refactor-signal": true, "record-behaviour-base": true, "check-behaviour-unchanged": true,
}

// storyWalk is one story run over change-system-behavior.
type storyWalk struct {
	run  *charRun
	host *storyHost
	repo *storyRepo
	// status is the story ticket's status, which its test side follows
	// (optivem/gh-optivem#392); feedback is the people's comments on the
	// ticket since the tests were last pushed.
	status   string
	feedback []string
}

// runStory walks change-system-behavior for story #1 with the given PRs
// already on the host. setup may adjust the context before the walk.
func runStory(t *testing.T, kind string, prs map[string]prstep.PR, setup func(*statemachine.Context), comments ...map[int][]string) *storyWalk {
	t.Helper()
	return runStoryScripted(t, storyScript{}, kind, prs, setup, comments...)
}

// storyScript scripts a story walk: the test runs' outcomes per suite and
// trunk CI per merged PR number (optivem/gh-optivem#322).
type storyScript struct {
	outcomes map[string][]string
	ci       map[int]prstep.CIResult
	head     *prstep.CIResult
	// fixChanged is what the unexpected-failing-tests fixer edits (its
	// phase-changed-files, newline-joined).
	fixChanged string
	// onWeakFix runs when the story's test writer is re-dispatched as
	// fix-story-weak-assertions (optivem/gh-optivem#369).
	onWeakFix func(ctx *statemachine.Context)
	// status is the ticket's status at the start (default Ready; Tests
	// Approved when the walk's PRs hold a merged tests PR, which stands for
	// the approval until optivem/gh-optivem#397 removes the tests PR), and
	// feedback the comments since the last push (optivem/gh-optivem#392).
	status   string
	feedback []string
}

func runStoryScripted(t *testing.T, script storyScript, kind string, prs map[string]prstep.PR, setup func(*statemachine.Context), comments ...map[int][]string) *storyWalk {
	t.Helper()
	sc := &charScenario{useCases: map[string]*charUseCase{"UC-001": {}}, contractOutcomes: map[string][]string{}, realKind: "simulator"}
	for k, v := range script.outcomes {
		sc.contractOutcomes[k] = v
	}
	eng := newCharEngine(t, sc.realKind)
	w := &storyWalk{
		run:  &charRun{},
		host: &storyHost{prs: map[string]prstep.PR{}, labels: map[string][]string{}, comments: map[int][]string{}, ci: script.ci, head: script.head},
		repo: &storyRepo{branch: "main", ahead: map[string]bool{}, remote: map[string]bool{}},
	}
	w.status, w.feedback = script.status, script.feedback
	for k, v := range prs {
		if k == prstep.StoryBranch("1", prstep.StoryTests) && v.State == "MERGED" {
			// The tests are approved on the ticket, not by a merge.
			if w.status == "" {
				w.status = tracker.StatusTestsApproved
			}
			continue
		}
		w.host.prs[k] = v
		w.repo.remote[k] = true
	}
	if w.status == "" {
		w.status = tracker.StatusReady
	}
	for _, c := range comments {
		for n, bodies := range c {
			w.host.comments[n] = bodies
		}
	}
	step := prstep.Step{Repo: w.repo, Host: w.host}
	b := &charBinder{sc: sc, run: w.run, specced: map[string]bool{}}
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	realActions := actions.New()
	actionCfg := behaviourGuardConfig()
	actionCfg.System.DbMigrationPath = "system/db/migrations"
	actions.RegisterAll(realActions, actions.Deps{Config: actionCfg, Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch name {
			case "resolve-fix-system-start":
				// The real check over the fixer's changed files.
				if err := b.record("action:" + name); err != nil {
					return statemachine.Outcome{Err: err}
				}
				return realActions.Lookup(name)(ctx)
			case "start-review-branch":
				if err := b.record("branch:" + ctx.Params["pr-branch"]); err != nil {
					return statemachine.Outcome{Err: err}
				}
				_, base, err := step.StartNamedBranch(ctx.Params["pr-branch"], ctx.Params["pr-branch"])
				if err != nil {
					return statemachine.Outcome{Err: err}
				}
				ctx.Set("review-base", base)
				return statemachine.Outcome{}
			case "story-stage":
				if err := b.record("action:story-stage"); err != nil {
					return statemachine.Outcome{Err: err}
				}
				if ctx.GetString("ticket-kind") != "story" {
					ctx.Set("story-stage", "none")
					return statemachine.Outcome{}
				}
				// As the real action (optivem/gh-optivem#322): one retry
				// per gate, then the story's own ticket is handed to a
				// person.
				ctx.Set("fix-retries", 1)
				ctx.Set("human-ticket", ctx.GetString("ticket-id"))
				// The test side follows the ticket's status
				// (optivem/gh-optivem#392, actions.TestStoryStage_*).
				switch w.status {
				case tracker.StatusReady:
					ctx.Set("story-stage", prstep.StageTests)
					return statemachine.Outcome{}
				case tracker.StatusTestsInProgress:
					if len(w.feedback) == 0 {
						return statemachine.Outcome{Err: tracker.ErrNoRejectionReason}
					}
					ctx.Set("story-stage", prstep.StageTests)
					ctx.Set("story-fix-run", true)
					ctx.Set("feedback", strings.Join(w.feedback, "\n"))
					return statemachine.Outcome{}
				case tracker.StatusTestsInReview:
					return statemachine.Outcome{Err: &statemachine.WaitingForReviewError{Unit: prstep.StoryTests, PR: "1", Status: w.status}}
				}
				st, err := step.CodeStage(ctx.GetString("ticket-id"))
				if err != nil {
					return statemachine.Outcome{Err: err}
				}
				ctx.Set("story-stage", st.Stage)
				if st.TrunkCI != nil {
					ctx.Set("trunk-ci-green", st.TrunkCI.Green)
					if !st.TrunkCI.Green {
						ctx.Set("trunk-ci-failure", "trunk CI red: "+strings.Join(st.TrunkCI.Failed, ", "))
					}
				}
				if len(st.Feedback) > 0 {
					ctx.Set("feedback", strings.Join(st.Feedback, "\n"))
				}
				return statemachine.Outcome{}
			case "push-story-tests":
				// As the real action (actions.TestPushStoryTests_*): the
				// tests go to trunk, the ticket to Tests In Review, and
				// the run waits for test review.
				if err := b.record("action:" + name); err != nil {
					return statemachine.Outcome{Err: err}
				}
				w.repo.pushed = append(w.repo.pushed, "main")
				w.status = tracker.StatusTestsInReview
				return statemachine.Outcome{Err: &statemachine.WaitingForReviewError{Unit: prstep.StoryTests, PR: "1", Status: w.status}}
			case "open-review-pr":
				if err := b.record("pr:" + ctx.Params["pr-label"] + ":" + ctx.Params["pr-branch"]); err != nil {
					return statemachine.Outcome{Err: err}
				}
				res, err := step.Run(prstep.Request{
					Ticket: ctx.GetString("ticket-id"), Unit: ctx.Unit, Branch: ctx.Params["pr-branch"],
					Base: ctx.Params["pr-base"], Title: ctx.Params["pr-title"], Body: ctx.Params["pr-body"],
					Label: ctx.Params["pr-label"], Message: ctx.Params["message"],
				})
				if err != nil {
					return statemachine.Outcome{Err: err}
				}
				ctx.Set("review-pr-url", res.PR)
				return statemachine.Outcome{}
			}
			if name == "check-weak-assertions" {
				if root := ctx.GetString(storyWeakRootKey); root != "" {
					// The real check over the test's own source tree.
					if err := b.record("action:" + name); err != nil {
						return statemachine.Outcome{Err: err}
					}
					out := testcheck.WeakAssertionsNode(func(c *statemachine.Context) (testcheck.Inputs, error) {
						return testcheck.Inputs{Lang: projectconfig.LangDotnet, Roots: []string{root}, Names: splitNames(c.GetString("test-names"))}, nil
					}, nil)(ctx)
					// As the action's gate (gateTestCheck): a finding
					// stamps the gate false and becomes the failure
					// output, it does not fail the step.
					ctx.Set("weak-assertions-ok", out.Err == nil)
					if out.Err != nil && ctx.GetString(testcheck.CtxKeyWeakAssertionTests) != "" {
						ctx.Set("verify_failure_output", out.Err.Error())
						return statemachine.Outcome{}
					}
					return out
				}
			}
			switch name {
			case "resolve-inner-loop":
				ctx.Set("inner-loop-mode", "none")
			case "resolve-system-start":
				// A code-only change unless the test's setup preset a
				// migration or stub-mapping change (system_start_test.go
				// covers the real check).
				if _, ok := ctx.State["system-start-restart"]; !ok {
					ctx.Set("system-start-restart", false)
				}
			case "apply-ac-policy":
				ctx.Set("criteria-deleted", false)
			case "resolve-test-use-cases":
				// No use case narrows the refactor's verify run.
				ctx.Set("refactor-test-use-cases", "")
			case "check-behaviour-unchanged":
				// The story's refactor keeps behaviour (behaviour_guard_test.go
				// covers the real check).
				ctx.Set("behaviour-unchanged", true)
			case "check-refactor-signal":
				// No static signal unless the test's setup preset one.
				if _, ok := ctx.State["refactor-signal"]; !ok {
					ctx.Set("refactor-signal", false)
				}
			}
			if storyScripted[name] {
				return statemachine.Outcome{Err: b.record("action:" + name)}
			}
			out := b.runAction(ctx, name)
			if out.Err != nil && strings.HasPrefix(out.Err.Error(), "unscripted action") {
				// System-side plumbing the characterize harness does not
				// script: recorded (by runAction), no effect.
				return statemachine.Outcome{}
			}
			return out
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			if name == "unexpected-failing-tests-fixer" && script.fixChanged != "" {
				ctx.Set("phase-changed-files", script.fixChanged)
			}
			if name == "story-test-writer" && ctx.Params["task-name"] == "fix-story-weak-assertions" && script.onWeakFix != nil {
				script.onWeakFix(ctx)
			}
			if name == "story-test-writer" {
				// The story's test side is verified red right after the
				// one dispatch (optivem/gh-optivem#283): its next
				// acceptance run fails.
				b.lastExpectation = "failure"
			}
			return b.runAgent(ctx, name)
		}
	}
	eng.GateFn = func(name string) statemachine.NodeFn {
		fn := realGates.Lookup(name)
		if fn == nil || name != "at-verify-expectation" {
			return fn
		}
		return func(ctx *statemachine.Context) statemachine.Outcome {
			out := fn(ctx)
			b.lastExpectation = out.Value
			return out
		}
	}
	if err := eng.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "1")
	ctx.Set("issue-num", "1")
	ctx.Set("issue-title", "Gift wrap")
	ctx.Set("ticket-kind", kind)
	ctx.Set("use-case-id", "UC-001")
	ctx.Set("acceptance-criteria", "Scenario: UC-001")
	ctx.Set("merged-criteria", "UC-001.1")
	ctx.Set("ticket-has-escc", false)
	ctx.Set("dsl-port-changed", false)
	ctx.Set("system-driver-port-changed", false)
	ctx.Set("external-driver-port-changed", false)
	ctx.Set("test-names", []string{"at_UC-001"})
	if setup != nil {
		setup(ctx)
	}
	w.run.err = eng.RunProcess("change-system-behavior", ctx)
	return w
}

// A story whose test side is verified red and disabled goes to trunk
// (optivem/gh-optivem#392): claimed from Ready, written on the current branch,
// committed, pushed; the ticket goes to Tests In Review and the run ends
// waiting for test review, with no PR, no story branch and no system code.
func TestStoryFlow_PushesTheTestsToTrunk(t *testing.T) {
	w := runStory(t, "story", nil, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) || waiting.Status != tracker.StatusTestsInReview {
		t.Fatalf("run err = %v, want waiting for test review; trail %q", w.run.err, w.run.events)
	}
	if !strings.Contains(waiting.Error(), "waiting for test review") {
		t.Errorf("waiting = %q, want it to say waiting for test review", waiting.Error())
	}
	w.run.wantInOrder(t,
		"action:story-stage",
		"action:move-to-in-progress",
		"agent:story-test-writer",
		"action:disable-story-tests",
		"commit:DISABLED TESTS",
		"action:push-story-tests")
	if last := w.run.events[len(w.run.events)-1]; last != "action:push-story-tests" {
		t.Errorf("the run must end at the push; trail ends %q", last)
	}
	if !slices.Equal(w.repo.pushed, []string{"main"}) || w.status != tracker.StatusTestsInReview {
		t.Errorf("pushed %q, status %q: want trunk and Tests In Review", w.repo.pushed, w.status)
	}
	if len(w.host.opened) != 0 || len(eventsWithPrefix(w.run.events, "branch:")) != 0 {
		t.Errorf("the test side opened PRs %+v or branches %q", w.host.opened, eventsWithPrefix(w.run.events, "branch:"))
	}
	if n := w.run.count("agent:system-implementer"); n != 0 {
		t.Errorf("system-implementer ran %d times before the tests were approved", n)
	}
	if approvals := eventsWithPrefix(w.run.events, "approve:"); len(approvals) != 0 {
		t.Errorf("approvals = %q, want none", approvals)
	}
}

// A story in Tests In Review waits for its test review: the run ends at once,
// no agent, no push (optivem/gh-optivem#392).
func TestStoryFlow_TestsInReviewWaits(t *testing.T) {
	w := runStoryScripted(t, storyScript{status: tracker.StatusTestsInReview}, "story", nil, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) || waiting.Status != tracker.StatusTestsInReview {
		t.Fatalf("run err = %v, want waiting for test review; trail %q", w.run.err, w.run.events)
	}
	if n := len(eventsWithPrefix(w.run.events, "agent:")) + len(w.repo.pushed); n != 0 {
		t.Errorf("a story waiting for test review ran agents or pushed: %q", w.run.events)
	}
}

// A bug keeps the single-branch flow: no story branch, no tests PR; after its
// disabled tests commit it enables them again and goes straight on to the
// system side.
func TestStoryFlow_BugOpensNoTestsPR(t *testing.T) {
	w := runStory(t, "bug", nil, nil)
	w.run.wantInOrder(t, "commit:DISABLED TESTS", "action:enable-story-tests", "action:resolve-channel")
	if prs := eventsWithPrefix(w.run.events, "pr:"); len(prs) != 0 {
		t.Errorf("a bug opened PRs %q", prs)
	}
	if br := eventsWithPrefix(w.run.events, "branch:"); len(br) != 0 {
		t.Errorf("a bug started branches %q", br)
	}
	if n := w.run.count("action:move-to-in-progress"); n != 0 {
		t.Errorf("a bug ran action:move-to-in-progress %d times; story statuses are for stories", n)
	}
}

// A run that starts after the story's tests were approved (Tests Approved,
// optivem/gh-optivem#392) brings trunk in and continues the story on
// story/<issue>-code: no test side, the system side on every channel, then a
// PR labelled `code`; the run ends waiting for review (optivem/gh-optivem#318).
func TestStoryFlow_ResumesAfterTestsApprovedAndOpensCodePR(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) || waiting.PR != "https://github.com/o/r/pull/story/1-code" {
		t.Fatalf("run err = %v, want waiting for the code PR; trail %q", w.run.err, w.run.events)
	}
	if !slices.Equal(w.repo.synced, []string{"main"}) {
		t.Errorf("synced = %q, want trunk (the approved tests) brought in", w.repo.synced)
	}
	w.run.wantInOrder(t,
		"action:story-stage",
		"action:move-to-in-progress",
		"branch:story/1-code",
		"action:enable-story-tests",
		"agent:system-implementer",
		"pr:code:story/1-code")
	if n := w.run.count("agent:story-test-writer"); n != 0 {
		t.Errorf("story-test-writer ran %d times after the tests were approved", n)
	}
	if len(w.host.opened) != 1 || w.host.opened[0].Head != "story/1-code" || w.host.opened[0].Label != prstep.StoryCode {
		t.Errorf("opened = %+v, want one PR on story/1-code labelled code", w.host.opened)
	}
}

// A run that starts after the code PR merged sets the ticket's status from
// trunk CI (MARK_AFTER_MERGE) and ends; it writes nothing (optivem/gh-optivem#346).
func TestStoryFlow_CodePRMergedSetsStatusAfterMerge(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
		"story/1-code":  {Number: 4, URL: "https://github.com/o/r/pull/4", State: "MERGED", Head: "story/1-code", Base: "main"},
	}, nil)
	if w.run.err != nil {
		t.Fatalf("run err = %v; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "action:story-stage", "action:move-after-merge")
	if n := len(eventsWithPrefix(w.run.events, "agent:")) + len(eventsWithPrefix(w.run.events, "pr:")); n != 0 {
		t.Errorf("a done story ran agents or PR steps: %q", w.run.events)
	}
}

// Tests sent back (Tests In Progress with comments since the push) start a
// fix run (optivem/gh-optivem#392): the test side is redone on the current
// branch with the comments as feedback, pushed to trunk again, and the ticket
// goes back to Tests In Review.
func TestStoryFlow_SentBackStartsFixRun(t *testing.T) {
	w := runStoryScripted(t, storyScript{status: tracker.StatusTestsInProgress, feedback: []string{"rename the test"}}, "story", nil, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) || waiting.Status != tracker.StatusTestsInReview {
		t.Fatalf("run err = %v, want waiting for test review again; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "action:story-stage", "action:move-to-in-progress", "agent:story-test-writer", "action:push-story-tests")
	if !slices.Equal(w.repo.pushed, []string{"main"}) || len(w.host.opened) != 0 {
		t.Errorf("pushed %q, opened %+v: want the fix pushed to trunk, no PR", w.repo.pushed, w.host.opened)
	}
	var sawFeedback bool
	for _, d := range w.run.agentParams {
		if d.name == "story-test-writer" && strings.Contains(d.feedback, "rename the test") {
			sawFeedback = true
		}
	}
	if !sawFeedback {
		t.Error("the story-test-writer did not get the comment as feedback")
	}
}

// Sent back with no comment since the push: the run stops before any agent
// and asks for the reason (optivem/gh-optivem#392).
func TestStoryFlow_SentBackWithoutReasonStops(t *testing.T) {
	w := runStoryScripted(t, storyScript{status: tracker.StatusTestsInProgress}, "story", nil, nil)
	if !errors.Is(w.run.err, tracker.ErrNoRejectionReason) {
		t.Fatalf("run err = %v, want the missing reason; trail %q", w.run.err, w.run.events)
	}
	if n := len(eventsWithPrefix(w.run.events, "agent:")); n != 0 {
		t.Errorf("agents ran without a reason: %q", w.run.events)
	}
}

// The story's whole test side is one agent dispatch (optivem/gh-optivem#283):
// the per-layer writers never run, the right-red verify runs once after it,
// and a story without External System Contract Criteria dispatches no
// contract, stub or simulator work.
func TestStoryFlow_TestSideIsOneDispatch(t *testing.T) {
	w := runStory(t, "story", nil, nil)
	if n := w.run.count("agent:story-test-writer"); n != 1 {
		t.Errorf("story-test-writer ran %d times, want once; trail %q", n, w.run.events)
	}
	for _, a := range []string{
		"agent:acceptance-test-writer", "agent:dsl-implementer", "agent:system-driver-adapter-implementer",
		"agent:contract-test-writer", "agent:stub-fidelity-test-writer",
		"agent:external-system-driver-adapter-implementer", "agent:external-system-stub-implementer",
		"agent:external-system-real-simulator-implementer",
	} {
		if n := w.run.count(a); n != 0 {
			t.Errorf("%s ran %d times on the story's test side", a, n)
		}
	}
	var acceptanceRuns int
	for _, r := range w.run.testRuns {
		if strings.HasPrefix(r.suite, "acceptance") {
			acceptanceRuns++
		}
	}
	if acceptanceRuns != 1 {
		t.Errorf("acceptance runs = %d, want one right-red verify; runs %+v", acceptanceRuns, w.run.testRuns)
	}
	w.run.wantInOrder(t, "agent:story-test-writer", "cmd:run-tests", "commit:ACCEPTANCE TESTS", "commit:DISABLED TESTS")
}

// The one dispatch's combined write scope covers every test-side layer and
// lists no system code path (optivem/gh-optivem#283); a story with External
// System Contract Criteria gets its contract work as the separate step before
// it, gated on the criteria.
func TestStoryFlow_TestSideScopeListsNoSystemCode(t *testing.T) {
	eng := loadSnapshot(t)
	node := eng.Processes["write-story-tests"].Nodes["EXECUTE_AGENT"]
	for _, want := range []string{"at-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter"} {
		if !slices.Contains(node.Raw.Write, want) {
			t.Errorf("write-story-tests write = %q, missing %s", node.Raw.Write, want)
		}
	}
	for _, key := range atdd.SystemImplementationPathKeys {
		if slices.Contains(node.Raw.Write, key) || slices.Contains(node.Raw.Read, key) {
			t.Errorf("write-story-tests scope names system code path %s", key)
		}
	}
	csb := eng.Processes["change-system-behavior"]
	wantEdge(t, csb, "IMPLEMENT_EXTERNAL_DRIVERS_IF_NEEDED", "WRITE_STORY_TEST_SIDE", "")
	ext := eng.Processes["implement-external-drivers-if-needed"]
	wantEdge(t, ext, "GATE_TICKET_HAS_ESCC", "IMPLEMENT_EXTERNAL_DRIVERS_END", "ticket-has-escc == false")
}

// The story's refactor step (optivem/gh-optivem#347): with no static signal
// the code PR opens straight after the check, with no refactor, no menu and no
// prompt.
func TestStoryFlow_NoRefactorSignalSkipsTheRefactor(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) {
		t.Fatalf("run err = %v, want waiting for the code PR; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "agent:system-implementer", "action:check-refactor-signal", "pr:code:story/1-code")
	if n := w.run.count("agent:system-refactorer"); n != 0 {
		t.Errorf("system-refactorer ran %d times with no static signal", n)
	}
	if approvals := eventsWithPrefix(w.run.events, "approve:"); len(approvals) != 0 {
		t.Errorf("approvals = %q, want none", approvals)
	}
}

// A static signal refactors the system code on the code branch before the
// code PR opens; no other refactor cycle runs and nothing is asked.
func TestStoryFlow_RefactorSignalRefactorsSystemBeforeTheCodePR(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}, func(ctx *statemachine.Context) { ctx.Set("refactor-signal", true) })
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) {
		t.Fatalf("run err = %v, want waiting for the code PR; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "branch:story/1-code", "agent:system-implementer", "action:check-refactor-signal", "agent:system-refactorer", "pr:code:story/1-code")
	for _, agent := range []string{"agent:test-refactorer", "agent:code-architecture-reviewer"} {
		if n := w.run.count(agent); n != 0 {
			t.Errorf("%s ran %d times in a story", agent, n)
		}
	}
	if approvals := eventsWithPrefix(w.run.events, "approve:"); len(approvals) != 0 {
		t.Errorf("approvals = %q, want none", approvals)
	}
}

// After the system side is written, a code-only change starts the system once
// with a plain `system start`: no separate build and no --restart
// (optivem/gh-optivem#331).
func TestStoryFlow_CodeOnlyChangeStartsTheSystemOnce(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}, nil)
	after := eventsAfterImplementer(t, w.run)
	if slices.Contains(after, "cmd:build-system") || slices.Contains(after, "cmd:start-system-restart") {
		t.Errorf("code-only change ran a build or a restart; trail after the implementer:\n  %s", strings.Join(after, "\n  "))
	}
	w.run.wantInOrder(t, "agent:system-implementer", "action:resolve-system-start", "cmd:start-system", "pr:code:story/1-code")
}

// A system change that touches a migration or stub mappings restarts the
// system instead: a plain start would miss both (optivem/gh-optivem#331).
func TestStoryFlow_MigrationOrStubChangeRestartsTheSystem(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}, func(ctx *statemachine.Context) { ctx.Set("system-start-restart", true) })
	after := eventsAfterImplementer(t, w.run)
	if slices.Contains(after, "cmd:build-system") {
		t.Errorf("restart path ran a separate build; trail after the implementer:\n  %s", strings.Join(after, "\n  "))
	}
	w.run.wantInOrder(t, "agent:system-implementer", "action:resolve-system-start", "cmd:start-system-restart", "pr:code:story/1-code")
}

// A fix pass that changes system code is re-tested against the rebuilt
// service: the loop runs a plain system start between the fixer and the
// re-run; a fix to test code only re-runs the tests (optivem/gh-optivem#332).
func TestStoryFlow_SystemFixIsTestedAgainstTheRebuiltService(t *testing.T) {
	merged := map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}
	cases := []struct {
		name    string
		changed string
		want    string
	}{
		{"system code", "system/monolith/src/Order.java", "cmd:start-system"},
		{"migration", "system/monolith/src/Order.java\nsystem/db/migrations/V2__gift_wrap.sql", "cmd:start-system-restart"},
		{"test code only", "system-test/at/GiftWrapTest.java", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := runStoryScripted(t, storyScript{outcomes: map[string][]string{"acceptance-api": {"fail", "pass"}}, fixChanged: c.changed}, "story", merged, nil)
			fixer := w.run.index("agent:unexpected-failing-tests-fixer")
			if fixer < 0 {
				t.Fatalf("the fixer never ran; err %v, trail:\n  %s", w.run.err, strings.Join(w.run.events, "\n  "))
			}
			after := w.run.events[fixer+1:]
			rerun := slices.Index(after, "cmd:run-tests")
			if rerun < 0 {
				t.Fatalf("no re-run after the fixer; trail:\n  %s", strings.Join(after, "\n  "))
			}
			between := after[:rerun]
			if c.want != "" && !slices.Contains(between, c.want) {
				t.Errorf("%s fix: no %s before the re-run; between: %q", c.name, c.want, between)
			}
			for _, start := range []string{"cmd:start-system", "cmd:start-system-restart"} {
				if start != c.want && slices.Contains(between, start) {
					t.Errorf("%s fix: unexpected %s before the re-run; between: %q", c.name, start, between)
				}
			}
			w.run.wantInOrder(t, "agent:unexpected-failing-tests-fixer", "action:resolve-fix-system-start", "cmd:run-tests", "pr:code:story/1-code")
		})
	}
}

// eventsAfterImplementer is the trail after the system implementer's dispatch.
func eventsAfterImplementer(t *testing.T, run *charRun) []string {
	t.Helper()
	i := run.index("agent:system-implementer")
	if i < 0 {
		t.Fatalf("system-implementer never ran; err %v, trail:\n  %s", run.err, strings.Join(run.events, "\n  "))
	}
	return run.events[i+1:]
}

// No story path reaches the refactor menu or a cycle a story must not run
// (decision 12 of #301): those are their own tickets.
func TestStoryFlow_ReachesNoOtherRefactorCycle(t *testing.T) {
	eng, err := process.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, n := range eng.Processes["change-system-behavior"].Nodes {
		if n.Raw.Binding == "refactor-type-choice" || n.Raw.Process == "refactor" {
			t.Errorf("change-system-behavior node %s still uses the refactor menu", n.Raw.ID)
		}
	}
	sites, _, err := process.AgentDispatchSites(eng)
	if err != nil {
		t.Fatalf("AgentDispatchSites: %v", err)
	}
	forbidden := []string{"refactor", "refactor-test-structure", "redesign-system-structure", "redesign-external-system-structure", "review-code-and-architecture"}
	refactors := 0
	for _, site := range sites {
		i := slices.IndexFunc(site.Path, func(seg string) bool { return strings.HasPrefix(seg, "change-system-behavior@") })
		if i < 0 {
			continue
		}
		for _, seg := range site.Path[i:] {
			proc, _, _ := strings.Cut(seg, "@")
			if slices.Contains(forbidden, proc) {
				t.Errorf("story flow reaches %s via %s", proc, strings.Join(site.Path, " > "))
			}
			if proc == "refactor-system-structure" && site.Agent == "system-refactorer" {
				refactors++
			}
		}
	}
	if refactors == 0 {
		t.Error("the story's refactor step no longer reaches refactor-system-structure")
	}
}

// storyWeakRootKey (test only) names a directory of test source: when set,
// runStory runs the real weak-assertion check over it instead of a no-op.
const storyWeakRootKey = "test-weak-assertion-root"

func splitNames(s string) []string {
	var out []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

const storyWeakSrc = `namespace SystemTests;

public class GiftWrapTest : BaseAcceptanceTest
{
    [Theory]
    public async Task StrongTest(Channel channel)
    {
        await Scenario(channel)
            .When().PlaceOrder().WithGiftWrap()
            .Then().ShouldSucceed()
            .And().Order()
            .HasGiftWrapPrice(5.00m);
    }

    [Theory]
    public async Task SuccessOnlyTest(Channel channel)
    {
        await Scenario(channel)
            .When().PlaceOrder().WithGiftWrap()
            .Then().ShouldSucceed();
    }
}
`

// runStoryWithTests walks the story with the given new tests, checked by the
// real weak-assertion check over storyWeakSrc.
func runStoryWithTests(t *testing.T, names ...string) *storyWalk {
	t.Helper()
	return runStoryWithTestsScripted(t, nil, names...)
}

// runStoryWithTestsScripted is runStoryWithTests with a hook on the
// weak-assertion fixer's dispatch; it gets the test source's path.
func runStoryWithTestsScripted(t *testing.T, onWeakFix func(file string), names ...string) *storyWalk {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "GiftWrapTest.cs")
	if err := os.WriteFile(file, []byte(storyWeakSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	script := storyScript{}
	if onWeakFix != nil {
		script.onWeakFix = func(*statemachine.Context) { onWeakFix(file) }
	}
	return runStoryScripted(t, script, "story", nil, func(ctx *statemachine.Context) {
		ctx.Set(storyWeakRootKey, dir)
		ctx.Set("test-names", strings.Join(names, ","))
	})
}

// The story's verified test side is checked for weak assertions before the
// tests commit (optivem/gh-optivem#350): a test that asserts an outcome goes
// on to the commit and the tests PR.
func TestStoryFlow_StrongTestPassesTheWeakAssertionCheck(t *testing.T) {
	w := runStoryWithTests(t, "StrongTest")
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) {
		t.Fatalf("run err = %v, want waiting for review; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "agent:story-test-writer", "cmd:run-tests", "action:check-weak-assertions", "commit:ACCEPTANCE TESTS", "action:push-story-tests")
	if n := w.run.count("agent:story-test-writer"); n != 1 {
		t.Errorf("story-test-writer ran %d times, want once (no fix)", n)
	}
}

// optivem/gh-optivem#369: a weak test dispatches the story's test writer once
// as fix-story-weak-assertions with the finding, then compile, the red verify
// and the check re-run; a fixed test goes on to the commit and the tests PR.
func TestStoryFlow_WeakTestGetsOneFixThenPasses(t *testing.T) {
	w := runStoryWithTestsScripted(t, func(file string) {
		fixed := strings.Replace(storyWeakSrc, ".Then().ShouldSucceed();", ".Then().ShouldSucceed()\n            .And().Order()\n            .HasGiftWrapPrice(5.00m);", 1)
		if err := os.WriteFile(file, []byte(fixed), 0o644); err != nil {
			t.Fatal(err)
		}
	}, "StrongTest", "SuccessOnlyTest")
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) {
		t.Fatalf("run err = %v, want waiting for review; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t,
		"agent:story-test-writer",
		"action:check-weak-assertions",
		"agent:story-test-writer",
		"cmd:run-tests",
		"action:check-weak-assertions",
		"commit:ACCEPTANCE TESTS",
		"action:push-story-tests",
	)
	if n := w.run.count("agent:story-test-writer"); n != 2 {
		t.Errorf("story-test-writer ran %d times, want 2 (the writer, then one fix)", n)
	}
	var fix agentDispatch
	for _, d := range w.run.agentParams {
		if d.name == "story-test-writer" && d.params["task-name"] == "fix-story-weak-assertions" {
			fix = d
		}
	}
	if fix.name == "" {
		t.Fatalf("no fix-story-weak-assertions dispatch; trail %q", w.run.events)
	}
}

// optivem/gh-optivem#369: a test still weak after the fix hands the story's
// ticket to a person (HandedToHumanError), never fails the step with an
// error; nothing is committed or offered as a tests PR.
func TestStoryFlow_WeakTestAfterTheFixHandsToHuman(t *testing.T) {
	w := runStoryWithTests(t, "StrongTest", "SuccessOnlyTest")
	var handed *statemachine.HandedToHumanError
	if !errors.As(w.run.err, &handed) || handed.Ticket != "1" {
		t.Fatalf("run err = %v, want handed to a person (ticket 1); trail %q", w.run.err, w.run.events)
	}
	if n := w.run.count("agent:story-test-writer"); n != 2 {
		t.Errorf("story-test-writer ran %d times, want 2 (the writer, then one fix)", n)
	}
	if n := w.run.count("action:check-weak-assertions"); n != 2 {
		t.Errorf("check-weak-assertions ran %d times, want 2 (the check, then its re-run)", n)
	}
	if n := w.run.count("human:Check new tests assert an outcome (the fixer's retry)"); n != 1 {
		t.Errorf("hand-off %d times, want 1; trail %q", n, w.run.events)
	}
	if n := w.run.count("commit:ACCEPTANCE TESTS"); n != 0 {
		t.Errorf("tests committed %d times after a weak test", n)
	}
	if len(w.host.opened) != 0 {
		t.Errorf("opened %d PRs after a weak test", len(w.host.opened))
	}
}

// optivem/gh-optivem#322: each story gate retries once with the reason, then
// the story's ticket is labelled human and the story's run ends cleanly
// (HandedToHumanError, the driver's handed-to-human exit 0), never the loop's
// halt.
func TestStoryFlow_GateRetriesOnceThenHandsToHuman(t *testing.T) {
	merged := map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
	}
	cases := []struct {
		name     string
		prs      map[string]prstep.PR
		outcomes map[string][]string
		fixer    string
		gate     string
	}{
		{"test-side verify (tests pass unexpectedly)", nil, map[string][]string{"acceptance": {"pass", "pass", "pass"}}, "agent:unexpected-passing-tests-fixer", "human:Verify tests fail (the fixer's retry)"},
		{"system-side verify (tests still fail)", merged, map[string][]string{"acceptance-api": {"fail", "fail", "fail"}}, "agent:unexpected-failing-tests-fixer", "human:Verify tests pass (the fixer's retry)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := runStoryScripted(t, storyScript{outcomes: c.outcomes}, "story", c.prs, nil)
			var handed *statemachine.HandedToHumanError
			if !errors.As(w.run.err, &handed) || handed.Ticket != "1" {
				t.Fatalf("run err = %v, want handed to a person (ticket 1); trail %q", w.run.err, w.run.events)
			}
			if n := w.run.count(c.fixer); n != 1 {
				t.Errorf("%s ran %d times, want 1 (one retry); trail %q", c.fixer, n, w.run.events)
			}
			if n := w.run.count(c.gate); n != 1 {
				t.Errorf("%s %d times, want 1; trail %q", c.gate, n, w.run.events)
			}
			if strings.Contains(w.run.err.Error(), "FIX_LOOP_EXHAUSTED") {
				t.Errorf("the loop's halt fired: %v", w.run.err)
			}
		})
	}
}

// The scope check (execute-agent's FIX loop) takes the story's fix-retries:
// one fix pass, then hand-to-human.
func TestStoryFlow_ScopeCheckTakesOneRetry(t *testing.T) {
	eng := newCharEngine(t, "simulator")
	fix := eng.Processes["execute-agent"].Nodes["FIX"].Raw
	if fix.MaxVisitsState != "fix-retries" {
		t.Fatalf("execute-agent FIX max-visits-state = %q, want fix-retries", fix.MaxVisitsState)
	}
	if p := eng.Processes["execute-agent"].Nodes[fix.OnMaxVisits].Raw.Process; p != "hand-to-human" {
		t.Errorf("execute-agent FIX on-max-visits calls %q, want hand-to-human", p)
	}
}

// optivem/gh-optivem#322: the code PR merged and trunk CI went red. The run's
// start check (story-stage) gives the story one fix attempt on
// story/<issue>-ci-fix, offered as a code PR; Done is not set.
func TestStoryFlow_TrunkCIRedGetsOneFixAttempt(t *testing.T) {
	w := runStoryScripted(t, storyScript{
		outcomes: map[string][]string{"acceptance": {"fail", "pass"}},
		ci:       map[int]prstep.CIResult{4: {Green: false, Runs: 1, Failed: []string{"commit-stage (failure)"}}},
	}, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
		"story/1-code":  {Number: 4, URL: "https://github.com/o/r/pull/4", State: "MERGED", Head: "story/1-code", Base: "main"},
	}, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) {
		t.Fatalf("run err = %v, want waiting for the CI fix PR; trail %q", w.run.err, w.run.events)
	}
	// The red reproduces locally first; the reproduced failure is the
	// fixer's reason (prepare-ci-fix, actions.TestPrepareCIFix).
	w.run.wantInOrder(t, "action:story-stage", "branch:story/1-ci-fix", "cmd:run-tests", "action:prepare-ci-fix", "agent:unexpected-failing-tests-fixer", "cmd:run-tests", "pr:code:story/1-ci-fix")
	if n := w.run.count("agent:unexpected-failing-tests-fixer"); n != 1 {
		t.Errorf("CI fixer ran %d times, want 1", n)
	}
	if n := w.run.count("action:move-after-merge"); n != 0 {
		t.Errorf("move-after-merge ran %d times while trunk is red", n)
	}
}

// The one CI fix attempt still fails the acceptance suite locally: no second
// fix pass, the ticket goes to a person and no PR opens.
func TestStoryFlow_CIFixFailingLocallyHandsToHuman(t *testing.T) {
	w := runStoryScripted(t, storyScript{
		outcomes: map[string][]string{"acceptance": {"fail", "fail"}},
		ci:       map[int]prstep.CIResult{4: {Green: false, Runs: 1}},
	}, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
		"story/1-code":  {Number: 4, URL: "https://github.com/o/r/pull/4", State: "MERGED", Head: "story/1-code", Base: "main"},
	}, nil)
	var handed *statemachine.HandedToHumanError
	if !errors.As(w.run.err, &handed) {
		t.Fatalf("run err = %v, want handed to a person; trail %q", w.run.err, w.run.events)
	}
	if n := w.run.count("agent:unexpected-failing-tests-fixer"); n != 1 {
		t.Errorf("CI fixer ran %d times, want 1", n)
	}
	if len(w.host.opened) != 0 {
		t.Errorf("opened %d PRs after a failing CI fix", len(w.host.opened))
	}
}

// The CI fix PR merged: green CI on its merge commit sets the status after
// merge (Done); still red, the ticket goes to a person and Done is never set
// (move-after-merge moves a red trunk to Todo).
func TestStoryFlow_TrunkCIAfterTheCIFix(t *testing.T) {
	prs := map[string]prstep.PR{
		"story/1-tests":  {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
		"story/1-code":   {Number: 4, URL: "https://github.com/o/r/pull/4", State: "MERGED", Head: "story/1-code", Base: "main"},
		"story/1-ci-fix": {Number: 5, URL: "https://github.com/o/r/pull/5", State: "MERGED", Head: "story/1-ci-fix", Base: "main"},
	}
	red := prstep.CIResult{Green: false, Runs: 1, Failed: []string{"commit-stage (failure)"}}
	t.Run("green", func(t *testing.T) {
		w := runStoryScripted(t, storyScript{ci: map[int]prstep.CIResult{4: red}}, "story", prs, nil)
		if w.run.err != nil {
			t.Fatalf("run err = %v; trail %q", w.run.err, w.run.events)
		}
		w.run.wantInOrder(t, "action:story-stage", "action:move-after-merge")
		if n := len(eventsWithPrefix(w.run.events, "human:")); n != 0 {
			t.Errorf("handed to a person on green trunk: %q", w.run.events)
		}
	})
	t.Run("still red", func(t *testing.T) {
		w := runStoryScripted(t, storyScript{ci: map[int]prstep.CIResult{4: red, 5: red}}, "story", prs, nil)
		var handed *statemachine.HandedToHumanError
		if !errors.As(w.run.err, &handed) || handed.Ticket != "1" {
			t.Fatalf("run err = %v, want handed to a person; trail %q", w.run.err, w.run.events)
		}
		w.run.wantInOrder(t, "action:story-stage", "action:move-after-merge", "human:Trunk CI after the merge (the CI fix's retry)")
		if n := len(eventsWithPrefix(w.run.events, "agent:")); n != 0 {
			t.Errorf("a spent CI fix ran agents again: %q", w.run.events)
		}
	})
}

// optivem/gh-optivem#322: trunk CI is red but the acceptance suite passes
// locally: the red does not reproduce, so no fixer runs and no PR opens; the
// ticket goes to a person with the failed trunk runs.
func TestStoryFlow_TrunkCIRedNotReproducedHandsToHuman(t *testing.T) {
	w := runStoryScripted(t, storyScript{ci: map[int]prstep.CIResult{4: {Green: false, Runs: 1, Failed: []string{"commit-stage (failure)"}}}}, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
		"story/1-code":  {Number: 4, URL: "https://github.com/o/r/pull/4", State: "MERGED", Head: "story/1-code", Base: "main"},
	}, nil)
	var handed *statemachine.HandedToHumanError
	if !errors.As(w.run.err, &handed) || handed.Ticket != "1" {
		t.Fatalf("run err = %v, want handed to a person; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "branch:story/1-ci-fix", "cmd:run-tests", "human:Trunk CI fix (the red trunk does not reproduce locally)")
	if n := len(eventsWithPrefix(w.run.events, "agent:")); n != 0 {
		t.Errorf("a fixer ran on an unreproduced red: %q", w.run.events)
	}
	if len(w.host.opened) != 0 {
		t.Errorf("opened %d PRs on an unreproduced red", len(w.host.opened))
	}
}

// optivem/gh-optivem#322: the code PR's merge commit is red but the default
// branch's head is green (a person fixed trunk): trunk is green, Done.
func TestStoryFlow_RedMergeCommitGreenHeadIsDone(t *testing.T) {
	w := runStoryScripted(t, storyScript{
		ci:   map[int]prstep.CIResult{4: {Green: false, Runs: 1, Commit: "m"}},
		head: &prstep.CIResult{Green: true, Runs: 1, Commit: "h"},
	}, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "MERGED", Head: "story/1-tests", Base: "main"},
		"story/1-code":  {Number: 4, URL: "https://github.com/o/r/pull/4", State: "MERGED", Head: "story/1-code", Base: "main"},
	}, nil)
	if w.run.err != nil {
		t.Fatalf("run err = %v; trail %q", w.run.err, w.run.events)
	}
	w.run.wantInOrder(t, "action:story-stage", "action:move-after-merge")
	if n := len(eventsWithPrefix(w.run.events, "human:")) + len(eventsWithPrefix(w.run.events, "agent:")); n != 0 {
		t.Errorf("a green head ran a fix or a hand-off: %q", w.run.events)
	}
}

// The story's In review status is set inside open-review-pr once the PR
// exists (optivem/gh-optivem#351); the retired move-to-in-review action is not
// registered, and no flow node may name it (optivem/gh-optivem#356).
func TestNoFlowNodeMovesToInReview(t *testing.T) {
	eng := loadSnapshot(t)
	for pid, proc := range eng.Processes {
		for id, n := range proc.Nodes {
			if n.Raw.Action == "move-to-in-review" {
				t.Errorf("%s/%s still uses the removed move-to-in-review action", pid, id)
			}
		}
	}
}

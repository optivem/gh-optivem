package process_test

// Story flow over two PRs (optivem/gh-optivem#317, #318): the test side goes to
// a tests PR once it is verified red; the walk reuses the characterize harness
// (scripted agents and commands, real gates) and drives the PR step through the
// real prstep.Step over an in-memory git / GitHub.

import (
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/gates"
	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// storyHost is an in-memory GitHub: PRs by head branch, issue labels.
type storyHost struct {
	prs    map[string]prstep.PR
	opened []prstep.OpenRequest
	labels map[string][]string // issue -> labels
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
func (h *storyHost) LabelPR(int, string) error   { return nil }
func (h *storyHost) CommentPR(int, string) error { return nil }

// storyRepo is an in-memory git: the current branch and whether the work on
// the review branch is committed and ahead of its base.
type storyRepo struct {
	branch    string
	checkouts []string
	ahead     map[string]bool
	remote    map[string]bool
	synced    []string
}

func (r *storyRepo) CurrentBranch() (string, error)             { return r.branch, nil }
func (r *storyRepo) HasChanges() (bool, error)                  { return false, nil }
func (r *storyRepo) RemoteBranchExists(b string) (bool, error)  { return r.remote[b], nil }
func (r *storyRepo) LocalBranchAhead(b, _ string) (bool, error) { return r.ahead[b], nil }
func (r *storyRepo) DefaultBranch() (string, error)             { return "main", nil }
func (r *storyRepo) CommitOnBranch(b, base, _ string) error     { r.branch = base; return nil }
func (r *storyRepo) PushBranch(_, base string) error            { r.branch = base; return nil }
func (r *storyRepo) SyncBase(base string) error                 { r.synced = append(r.synced, base); return nil }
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
	"list-pending-tests": true, "remove-pending-tests": true, "apply-ac-policy": true,
}

// storyWalk is one story run over change-system-behavior.
type storyWalk struct {
	run  *charRun
	host *storyHost
	repo *storyRepo
}

// runStory walks change-system-behavior for story #1 with the given PRs
// already on the host. setup may adjust the context before the walk.
func runStory(t *testing.T, kind string, prs map[string]prstep.PR, setup func(*statemachine.Context)) *storyWalk {
	t.Helper()
	sc := &charScenario{useCases: map[string]*charUseCase{"UC-001": {}}, contractOutcomes: map[string][]string{}, realKind: "simulator"}
	eng := newCharEngine(t, sc.realKind)
	w := &storyWalk{
		run:  &charRun{},
		host: &storyHost{prs: map[string]prstep.PR{}, labels: map[string][]string{}},
		repo: &storyRepo{branch: "main", ahead: map[string]bool{}, remote: map[string]bool{}},
	}
	for k, v := range prs {
		w.host.prs[k] = v
		w.repo.remote[k] = true
	}
	step := prstep.Step{Repo: w.repo, Host: w.host}
	b := &charBinder{sc: sc, run: w.run, specced: map[string]bool{}}
	realGates := gates.New()
	gates.RegisterAll(realGates, gates.Deps{})
	eng.ActionFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome {
			switch name {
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
			if storyScripted[name] {
				return statemachine.Outcome{Err: b.record("action:" + name)}
			}
			return b.runAction(ctx, name)
		}
	}
	eng.AgentFn = func(name string) statemachine.NodeFn {
		return func(ctx *statemachine.Context) statemachine.Outcome { return b.runAgent(ctx, name) }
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

// A story whose test side is verified red opens a PR labelled `tests` on
// story/<issue>-tests and the run ends waiting for review, naming the PR, with
// no prompt and no system code written.
func TestStoryFlow_ReachesTheTestsPR(t *testing.T) {
	w := runStory(t, "story", nil, nil)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(w.run.err, &waiting) {
		t.Fatalf("run err = %v, want waiting for review; trail %q", w.run.err, w.run.events)
	}
	if waiting.PR != "https://github.com/o/r/pull/story/1-tests" {
		t.Errorf("waiting names %q, want the tests PR", waiting.PR)
	}
	w.run.wantInOrder(t,
		"branch:story/1-tests",
		"agent:acceptance-test-writer",
		"action:list-pending-tests",
		"commit:PENDING TESTS",
		"pr:tests:story/1-tests")
	if last := w.run.events[len(w.run.events)-1]; last != "pr:tests:story/1-tests" {
		t.Errorf("the run must end at the tests PR; trail ends %q", last)
	}
	if len(w.host.opened) != 1 {
		t.Fatalf("opened %d PRs, want 1: %+v", len(w.host.opened), w.host.opened)
	}
	pr := w.host.opened[0]
	if pr.Head != "story/1-tests" || pr.Base != "main" || pr.Label != prstep.StoryTests || !strings.Contains(pr.Title, "tests") {
		t.Errorf("tests PR = %+v, want story/1-tests -> main labelled tests", pr)
	}
	if n := w.run.count("agent:system-implementer"); n != 0 {
		t.Errorf("system-implementer ran %d times before the tests PR merged", n)
	}
	if approvals := eventsWithPrefix(w.run.events, "approve:"); len(approvals) != 0 {
		t.Errorf("approvals = %q, want none", approvals)
	}
}

// A tests PR closed unmerged labels the ticket `human` and stops the run.
func TestStoryFlow_TestsPRClosedUnmergedLabelsTicketHuman(t *testing.T) {
	w := runStory(t, "story", map[string]prstep.PR{
		"story/1-tests": {Number: 3, URL: "https://github.com/o/r/pull/3", State: "CLOSED", Head: "story/1-tests", Base: "main"},
	}, nil)
	var closed *statemachine.ReviewClosedError
	if !errors.As(w.run.err, &closed) {
		t.Fatalf("run err = %v, want review closed; trail %q", w.run.err, w.run.events)
	}
	if got := w.host.labels["1"]; len(got) != 1 || got[0] != statemachine.HumanLabel {
		t.Errorf("ticket labels = %q, want [human]", got)
	}
	if len(w.host.opened) != 0 {
		t.Errorf("a closed tests PR must not be reopened: %+v", w.host.opened)
	}
}

// A bug keeps the single-branch flow: no story branch, no tests PR; after its
// pending list commit it goes straight on to the system side.
func TestStoryFlow_BugOpensNoTestsPR(t *testing.T) {
	w := runStory(t, "bug", nil, nil)
	w.run.wantInOrder(t, "commit:PENDING TESTS", "action:resolve-channel")
	if prs := eventsWithPrefix(w.run.events, "pr:"); len(prs) != 0 {
		t.Errorf("a bug opened PRs %q", prs)
	}
	if br := eventsWithPrefix(w.run.events, "branch:"); len(br) != 0 {
		t.Errorf("a bug started branches %q", br)
	}
}

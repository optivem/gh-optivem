package actions

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

const prBranch = "atdd/42/characterize--WRITE_SPEC--UC-1"

func prStepCtx() *statemachine.Context {
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "42")
	ctx.Unit = "characterize@WRITE_SPEC@UC-1"
	ctx.Params = map[string]string{
		ParamPRTitle: "Spec for UC-1", ParamPRBody: "Please review", ParamPRLabel: "atdd-review",
	}
	return ctx
}

func prListArgs() []string {
	return []string{"pr", "list", "--head", prBranch, "--state", "all", "--limit", "1",
		"--json", "number,url,state,headRefName,baseRefName,labels"}
}

func TestOpenReviewPR_OpensPRAndEndsWaitingForReview(t *testing.T) {
	gh := newFakeRunner(t, "gh")
	git := newFakeRunner(t, "git")
	gh.on(prListArgs(), []byte("[]"), nil)
	git.on([]string{"rev-parse", "--abbrev-ref", "HEAD"}, []byte("main\n"), nil)
	git.on([]string{"status", "--porcelain"}, []byte("?? spec.md\n"), nil)
	git.on([]string{"rev-parse", "--verify", "--quiet", "refs/heads/" + prBranch}, nil, errors.New("exit 1"))
	git.on([]string{"switch", "-c", prBranch}, nil, nil)
	git.on([]string{"add", "--all"}, nil, nil)
	ctx := prStepCtx()
	eng := &statemachine.Engine{}
	trailers, err := eng.CommitTrailers(ctx)
	if err != nil {
		t.Fatalf("CommitTrailers: %v", err)
	}
	git.on([]string{"commit", "--message", "Spec for UC-1\n\n" + strings.Join(trailers, "\n")}, nil, nil)
	git.on([]string{"push", "--set-upstream", "origin", prBranch}, nil, nil)
	git.on([]string{"switch", "main"}, nil, nil)
	gh.on([]string{"label", "create", "atdd-review"}, nil, nil)
	gh.on([]string{"pr", "create", "--head", prBranch, "--base", "main", "--title", "Spec for UC-1",
		"--body", "Please review", "--label", "atdd-review"}, []byte("https://github.com/o/r/pull/9\n"), nil)

	a := newActions(Deps{Gh: gh, Git: git, Engine: eng, Stdout: &bytes.Buffer{}})
	out := a.openReviewPR(ctx)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(out.Err, &waiting) || waiting.PR != "https://github.com/o/r/pull/9" {
		t.Fatalf("Err = %v, want waiting for review on pull/9", out.Err)
	}
}

func TestOpenReviewPR_MergedPRGoesOn(t *testing.T) {
	gh := newFakeRunner(t, "gh")
	git := newFakeRunner(t, "git")
	gh.on(prListArgs(), []byte(`[{"number":9,"url":"https://github.com/o/r/pull/9","state":"MERGED","baseRefName":"main"}]`), nil)
	git.on([]string{"fetch", "origin", "main"}, nil, nil)
	git.on([]string{"merge", "--ff-only", "FETCH_HEAD"}, nil, nil)
	ctx := prStepCtx()
	a := newActions(Deps{Gh: gh, Git: git, Engine: &statemachine.Engine{}, Stdout: &bytes.Buffer{}})
	if out := a.openReviewPR(ctx); out.Err != nil {
		t.Fatalf("Err = %v", out.Err)
	}
	if got := ctx.GetString(CtxKeyReviewPR); got != "https://github.com/o/r/pull/9" {
		t.Errorf("%s = %q", CtxKeyReviewPR, got)
	}
}

func TestOpenReviewPR_RefusedOutsideAUnit(t *testing.T) {
	ctx := prStepCtx()
	ctx.Unit = ""
	a := newActions(Deps{Gh: newFakeRunner(t, "gh"), Git: newFakeRunner(t, "git"), Stdout: &bytes.Buffer{}})
	if out := a.openReviewPR(ctx); out.Err == nil || !strings.Contains(out.Err.Error(), "resumable unit") {
		t.Errorf("Err = %v, want a resumable-unit refusal", out.Err)
	}
}

func TestOpenReviewPR_IsRegistered(t *testing.T) {
	r := New()
	RegisterAll(r, Deps{Stdout: &bytes.Buffer{}})
	if r.Lookup(ActionOpenReviewPR) == nil {
		t.Errorf("action %q is not registered", ActionOpenReviewPR)
	}
}

// A story's PR names its branch (optivem/gh-optivem#317): no resumable unit
// is needed, and the PR is looked up by that branch.
func TestOpenReviewPR_NamedBranchNeedsNoUnit(t *testing.T) {
	gh := newFakeRunner(t, "gh")
	git := newFakeRunner(t, "git")
	gh.on([]string{"pr", "list", "--head", "story/42-tests", "--state", "all", "--limit", "1",
		"--json", "number,url,state,headRefName,baseRefName,labels"},
		[]byte(`[{"number":5,"url":"https://github.com/o/r/pull/5","state":"OPEN","baseRefName":"main"}]`), nil)
	ctx := prStepCtx()
	ctx.Unit = ""
	ctx.Params[ParamPRBranch] = "story/42-tests"
	// No local fix commit to push.
	git.on([]string{"rev-parse", "--verify", "--quiet", "refs/heads/story/42-tests"}, nil, errors.New("exit 1"))
	a := newActions(Deps{Gh: gh, Git: git, Engine: &statemachine.Engine{}, Stdout: &bytes.Buffer{}})
	out := a.openReviewPR(ctx)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(out.Err, &waiting) || waiting.PR != "https://github.com/o/r/pull/5" {
		t.Fatalf("Err = %v, want waiting for review on pull/5", out.Err)
	}
}

// story-stage (optivem/gh-optivem#318): a non-story is "none"; a story whose
// tests are approved is at "code", with test-names re-derived from the tests
// disabled for it (optivem/gh-optivem#391), not another story's.
func TestStoryStage_Action(t *testing.T) {
	a := newActions(Deps{Gh: newFakeRunner(t, "gh"), Git: newFakeRunner(t, "git"), Stdout: &bytes.Buffer{}})
	ctx := statemachine.NewContext()
	ctx.Set("ticket-kind", "bug")
	if out := a.storyStage(ctx); out.Err != nil || ctx.GetString(CtxKeyStoryStage) != "none" {
		t.Fatalf("bug: stage %q err %v", ctx.GetString(CtxKeyStoryStage), out.Err)
	}

	pa, file := storyTestsActions(t)
	if err := os.WriteFile(file, []byte(strings.Replace(storyTestsJava, "    @Test\n    void shouldA()", "    @Test\n    @Disabled(\"#42\")\n    void shouldA()", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	gh := newFakeRunner(t, "gh")
	git := newFakeRunner(t, "git")
	// Tests Approved on the ticket (optivem/gh-optivem#392): trunk, which
	// holds the tests, is brought in; no PR is read (optivem/gh-optivem#397).
	repo := pa.deps.RepoPath
	git.on([]string{"-C", repo, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, []byte("origin/main"), nil)
	git.on([]string{"-C", repo, "fetch", "origin", "main"}, nil, nil)
	git.on([]string{"-C", repo, "merge", "--ff-only", "FETCH_HEAD"}, nil, nil)
	pa.deps.Gh, pa.deps.Git = gh, git
	pa.deps.Tracker = &commentTracker{status: tracker.StatusTestsApproved}
	ctx = statemachine.NewContext()
	ctx.Set("ticket-kind", "story")
	ctx.Set("ticket-id", "42")
	ctx.Set(CtxKeyIssueHandle, "o/r#42")
	if out := pa.storyStage(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyStoryStage); got != "code" {
		t.Fatalf("stage = %q, want code", got)
	}
	if names, _ := ctx.Get("test-names").([]string); len(names) != 1 || names[0] != "shouldA" {
		t.Fatalf("test-names = %v, want [shouldA]", ctx.Get("test-names"))
	}
	// One retry per gate, then the story's own ticket goes to a person
	// (optivem/gh-optivem#322).
	if got := ctx.Get(CtxKeyFixRetries); got != 1 {
		t.Errorf("fix-retries = %v, want 1", got)
	}
	if got := ctx.GetString(CtxKeyHumanTicket); got != "42" {
		t.Errorf("human-ticket = %q, want the story's ticket 42", got)
	}
}

// optivem/gh-optivem#361: a red commit stage's fix reason carries the failed
// log tail of each failed run, masked like a hand-off and capped at
// handoffFailureMaxLines; a gh error reading a log falls back to the run
// names already in the reason.
func TestTrunkCIFailedLogs(t *testing.T) {
	var long strings.Builder
	for i := 0; i < handoffFailureMaxLines+20; i++ {
		fmt.Fprintf(&long, "early line %d\n", i)
	}
	long.WriteString("acceptance\tRun tests\tAPI_TOKEN=abcdef123456\n")
	long.WriteString("acceptance\tRun tests\tGiftTest.shouldWrap FAILED\n")
	gh := newFakeRunner(t, "gh")
	gh.on([]string{"run", "view", "11", "--log-failed"}, []byte(long.String()), nil)
	gh.on([]string{"run", "view", "12", "--log-failed"}, nil, errors.New("HTTP 404"))
	phase := &bytes.Buffer{}
	a := newActions(Deps{Gh: gh, Stdout: phase})
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyTrunkCIRuns, trunkCIRuns([]prstep.CIRun{{ID: 11, Workflow: "acceptance", Conclusion: "failure"}, {ID: 12, Workflow: "commit-stage", Conclusion: "failure"}}))
	got := a.trunkCIFailedLogs(ctx)
	for _, want := range []string{"failed log of trunk CI run 11 (acceptance)", "GiftTest.shouldWrap FAILED", "API_TOKEN=***"} {
		if !strings.Contains(got, want) {
			t.Errorf("reason misses %q:\n%s", want, got)
		}
	}
	for _, leak := range []string{"abcdef123456", "early line 0\n", "trunk CI run 12 ("} {
		if strings.Contains(got, leak) {
			t.Errorf("reason carries %q:\n%s", leak, got)
		}
	}
	if !strings.Contains(phase.String(), "trunk CI run 12") {
		t.Errorf("phase output = %q, want the unreadable log named", phase.String())
	}
}

// Failed runs keep their ids, so the fix can read their logs.
func TestTrunkCIRuns(t *testing.T) {
	res := prstep.CIResult{Workflows: []prstep.CIRun{{ID: 1, Workflow: "commit", Conclusion: "success"}, {ID: 2, Workflow: "acceptance", Conclusion: "failure"}, {ID: 3, Workflow: "lint", Conclusion: "skipped"}}}
	if got := trunkCIRuns(res.FailedRuns()); got != "2\tacceptance" {
		t.Errorf("trunkCIRuns = %q, want only the failed run", got)
	}
}

package actions

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"reflect"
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

func storyPRList(branch string) []string {
	return []string{"pr", "list", "--head", branch, "--state", "all", "--limit", "1",
		"--json", "number,url,state,headRefName,baseRefName,labels"}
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
	// holds the tests, is brought in and only the code side's PR is read.
	gh.on(storyPRList("story/42-code"), []byte("[]"), nil)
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

// The reason a red trunk carries to the CI fix and the hand-off names the
// failed runs and whether the one fix was spent (optivem/gh-optivem#322).
func TestTrunkCIFailure(t *testing.T) {
	st := prstep.StoryStatus{TrunkCI: &prstep.CIResult{Failed: []string{"commit-stage (failure)"}}}
	if got := trunkCIFailure(st); !strings.Contains(got, "commit-stage (failure)") || !strings.Contains(got, "code PR") {
		t.Errorf("trunkCIFailure = %q", got)
	}
	st.CIFixSpent = true
	if got := trunkCIFailure(st); !strings.Contains(got, "CI fix PR") {
		t.Errorf("spent: trunkCIFailure = %q", got)
	}
}

// storyPRActions scripts a story's PR step: the PR create returns createErr.
func storyPRActions(t *testing.T, label string, createErr error) (actions, *statusTracker, *statemachine.Context) {
	t.Helper()
	gh := newFakeRunner(t, "gh")
	git := newFakeRunner(t, "git")
	gh.on(prListArgs(), []byte("[]"), nil)
	git.on([]string{"rev-parse", "--abbrev-ref", "HEAD"}, []byte("main\n"), nil)
	git.on([]string{"status", "--porcelain"}, []byte("?? at.cs\n"), nil)
	git.on([]string{"rev-parse", "--verify", "--quiet", "refs/heads/" + prBranch}, nil, errors.New("exit 1"))
	git.on([]string{"switch", "-c", prBranch}, nil, nil)
	git.on([]string{"add", "--all"}, nil, nil)
	ctx := prStepCtx()
	ctx.Set("ticket-kind", "story")
	ctx.Set(CtxKeyIssueHandle, "o/r#42")
	ctx.Params[ParamPRLabel] = label
	eng := &statemachine.Engine{}
	trailers, err := eng.CommitTrailers(ctx)
	if err != nil {
		t.Fatalf("CommitTrailers: %v", err)
	}
	git.on([]string{"commit", "--message", "Spec for UC-1\n\n" + strings.Join(trailers, "\n")}, nil, nil)
	git.on([]string{"push", "--set-upstream", "origin", prBranch}, nil, nil)
	git.on([]string{"switch", "main"}, nil, nil)
	gh.on([]string{"label", "create", label}, nil, nil)
	out := []byte("https://github.com/o/r/pull/9\n")
	if createErr != nil {
		out = nil
	}
	gh.on([]string{"pr", "create", "--head", prBranch, "--base", "main", "--title", "Spec for UC-1",
		"--body", "Please review", "--label", label}, out, createErr)
	tk := &statusTracker{}
	return newActions(Deps{Gh: gh, Git: git, Engine: eng, Tracker: tk, Stdout: &bytes.Buffer{}}), tk, ctx
}

// A story's PR opens, then the story is set In review for its side, and the
// run ends waiting for review (optivem/gh-optivem#351).
func TestOpenReviewPR_StoryInReviewOnlyOnceThePROpens(t *testing.T) {
	for side, status := range map[string]string{"tests": tracker.StatusTestsInReview, "code": tracker.StatusDevelopmentDone} {
		a, tk, ctx := storyPRActions(t, side, nil)
		out := a.openReviewPR(ctx)
		var waiting *statemachine.WaitingForReviewError
		if !errors.As(out.Err, &waiting) || !waiting.Opened {
			t.Fatalf("%s: Err = %v, want waiting for review on a PR this run opened", side, out.Err)
		}
		if want := []string{"o/r#42 " + status}; !reflect.DeepEqual(tk.statuses, want) {
			t.Errorf("%s: statuses = %q, want %q", side, tk.statuses, want)
		}
	}
}

// A story's PR that fails to open fails the step and leaves the story where
// the run put it (In progress): never In review with no PR.
func TestOpenReviewPR_StoryFailedOpenStaysInProgress(t *testing.T) {
	a, tk, ctx := storyPRActions(t, "tests", errors.New("gh: HTTP 502"))
	out := a.openReviewPR(ctx)
	if out.Err == nil {
		t.Fatal("a failed PR open: want an error")
	}
	var waiting *statemachine.WaitingForReviewError
	if errors.As(out.Err, &waiting) {
		t.Fatalf("a failed PR open must not wait for review: %v", out.Err)
	}
	if len(tk.statuses) != 0 {
		t.Errorf("statuses = %q, want none (the story stays In progress)", tk.statuses)
	}
}

// optivem/gh-optivem#322: the CI fixer's reason is the trunk context (a
// regression on the default branch after the merge, the failed trunk runs)
// followed by the real local failure, and its changed files are the merged
// change's files; without a local failure it is an error, never a blind fix.
func TestPrepareCIFix(t *testing.T) {
	root := gitRepo(t, baseRepoFiles)
	writeRepoFile(t, root, "system/monolith/Gift.java", "class Gift {}\n")
	commitAll(t, root, "the merged story")
	commit := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	a := newActions(Deps{RepoPath: root, Stdout: &bytes.Buffer{}})
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyTrunkCIFailure, "Trunk CI is red on the merge commit of the story's code PR: commit-stage (failure).")
	ctx.Set(CtxKeyTrunkCICommit, commit)
	if out := a.prepareCIFix(ctx); out.Err == nil {
		t.Fatal("no local failure: want an error")
	}
	ctx.Set("verify_failure_output", "GiftTest.shouldWrap: expected wrapped but was plain")
	if out := a.prepareCIFix(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	got := ctx.GetString("verify_failure_output")
	for _, want := range []string{"regression on the default branch", "commit-stage (failure)", commit, "GiftTest.shouldWrap: expected wrapped but was plain"} {
		if !strings.Contains(got, want) {
			t.Errorf("reason misses %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "gh run") {
		t.Errorf("reason tells the fixer to run gh:\n%s", got)
	}
	if files := ctx.GetString("phase-changed-files"); files != "system/monolith/Gift.java" {
		t.Errorf("phase-changed-files = %q, want the merged change's file", files)
	}
}

// optivem/gh-optivem#361: the CI fixer's reason carries the failed log tail
// of each failed trunk CI run, masked like a hand-off and capped at
// handoffFailureMaxLines; a gh error reading a log falls back to the run
// names already in the reason.
func TestPrepareCIFix_FailedLogTails(t *testing.T) {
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
	ctx.Set(CtxKeyTrunkCIFailure, "Trunk CI is red on the merge commit of the story's code PR: acceptance (failure), commit-stage (failure).")
	ctx.Set(CtxKeyTrunkCIRuns, trunkCIRuns([]prstep.CIRun{{ID: 11, Workflow: "acceptance", Conclusion: "failure"}, {ID: 12, Workflow: "commit-stage", Conclusion: "failure"}}))
	ctx.Set("verify_failure_output", "GiftTest.shouldWrap: expected wrapped but was plain")
	if out := a.prepareCIFix(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	got := ctx.GetString("verify_failure_output")
	for _, want := range []string{"failed log of trunk CI run 11 (acceptance)", "GiftTest.shouldWrap FAILED", "API_TOKEN=***", "commit-stage (failure)"} {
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

// Failed trunk runs keep their ids, so prepare-ci-fix can read their logs.
func TestTrunkCIRuns(t *testing.T) {
	res := prstep.CIResult{Workflows: []prstep.CIRun{{ID: 1, Workflow: "commit", Conclusion: "success"}, {ID: 2, Workflow: "acceptance", Conclusion: "failure"}, {ID: 3, Workflow: "lint", Conclusion: "skipped"}}}
	if got := trunkCIRuns(res.FailedRuns()); got != "2\tacceptance" {
		t.Errorf("trunkCIRuns = %q, want only the failed run", got)
	}
}

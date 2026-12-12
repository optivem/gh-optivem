package actions

import (
	"bytes"
	"errors"
	"strings"
	"testing"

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
	a := newActions(Deps{Gh: gh, Git: git, Engine: &statemachine.Engine{}, Stdout: &bytes.Buffer{}})
	out := a.openReviewPR(ctx)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(out.Err, &waiting) || waiting.PR != "https://github.com/o/r/pull/5" {
		t.Fatalf("Err = %v, want waiting for review on pull/5", out.Err)
	}
}

package actions

import (
	"bytes"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// pickRedo runs pick-next-use-case on root and returns the picked use case
// and its redo suffix.
func pickRedo(t *testing.T, root string, review *fakePickReview) (id, redo string, out *bytes.Buffer) {
	t.Helper()
	out = &bytes.Buffer{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: out, Review: review, UseCaseTickets: &fakeUseCaseTickets{}, Tracker: &useCaseStatusTracker{}})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	if o := a.pickNextUseCase(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if left, _ := ctx.Get(CtxKeyUseCaseLeft).(bool); !left {
		return "", "", out
	}
	return ctx.GetString(CtxKeyUseCaseID), ctx.GetString(CtxKeyUseCaseRedo), out
}

// optivem/gh-optivem#352: a use case whose merged tests PR's tests are no
// longer on the base branch (reverted) is characterized again, by priority
// like any other, under a fresh redo suffix: its units get new ids, so a new
// tests PR opens on a new branch. No person, no manual git work.
func TestPickNextUseCase_RevertedTestsAreRedone(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	review := &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewMerged}}
	id, redo, out := pickRedo(t, root, review)
	if id != "UC-002" || redo != "redo-2" {
		t.Fatalf("picked %q redo %q, want UC-002 redone as redo-2", id, redo)
	}
	if !strings.Contains(out.String(), "Characterizing it again (redo-2)") {
		t.Errorf("output %q does not say UC-002 is redone", out.String())
	}
	if got := UseCaseUnit(CharacterizeTestsUnitPrefix, id, redo); got != CharacterizeTestsUnitPrefix+"UC-002@redo-2" {
		t.Errorf("redo unit = %q", got)
	}

	// The redo's own tests PR merged and reverted too: the next suffix.
	review.prs[CharacterizeTestsUnitPrefix+"UC-002@redo-2"] = statemachine.ReviewMerged
	if id, redo, _ := pickRedo(t, root, review); id != "UC-002" || redo != "redo-3" {
		t.Errorf("picked %q redo %q, want UC-002 redone as redo-3", id, redo)
	}

	// The redo's tests PR is open: the same suffix, so its unit waits on it.
	review.prs[CharacterizeTestsUnitPrefix+"UC-002@redo-3"] = statemachine.ReviewOpen
	if id, redo, _ := pickRedo(t, root, review); id != "UC-002" || redo != "redo-3" {
		t.Errorf("picked %q redo %q, want UC-002 waiting on redo-3", id, redo)
	}

	// Its tests are back on the branch: covered, the next use case goes on
	// with no redo suffix.
	tagUseCase(t, root, "UC-002")
	if id, redo, _ := pickRedo(t, root, review); id != "UC-001" || redo != "" {
		t.Errorf("picked %q redo %q, want UC-001 on its first pass", id, redo)
	}
}

// A call that starts on a redo's review branch resumes that use case with
// its redo suffix.
func TestReviewBranchUseCase_Redo(t *testing.T) {
	git := newFakeRunner(t, "git")
	git.on([]string{"rev-parse", "--abbrev-ref", "HEAD"}, []byte("atdd/characterize/characterize-use-case--USE_CASE_TESTS--UC-002--redo-2\n"), nil)
	a := newActions(Deps{Git: git, Stdout: &bytes.Buffer{}})
	id, redo, ok, err := a.reviewBranchUseCase("characterize", []string{"UC-001", "UC-002"})
	if err != nil || !ok || id != "UC-002" || redo != "redo-2" {
		t.Errorf("got %q %q %v %v, want UC-002 redo-2", id, redo, ok, err)
	}
}

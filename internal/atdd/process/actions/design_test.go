package actions

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/intake"
	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// The person keeps or clears the drafter's flag at the criteria review
// (optivem/gh-optivem#557).
func TestConfirmDesign(t *testing.T) {
	const plain = "## Description\n\nPay.\n"
	flagged := tracker.SetDesignNote(plain, "### Boundaries\n\nmine", "")
	for name, c := range map[string]struct {
		body, boundaries, answer string
		flagged                  bool
		wantIn                   string
	}{
		"kept":                {plain, "new module: payments", "", true, "- new module: payments"},
		"cleared":             {plain, "new module: payments", "n", false, ""},
		"cleared again":       {flagged, "new module: payments", "no", false, ""},
		"kept, note is there": {flagged, "new module: payments", "y", true, "mine"},
		"no boundary":         {plain, "", "", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			tk := &fakeTracker{body: c.body}
			ctx := storyCtx()
			ctx.Set(CtxKeyDesignBoundaries, c.boundaries)
			p := &fakePrompter{answers: []string{c.answer}}
			out := newActions(Deps{Tracker: tk, Prompter: p, Stdout: &bytes.Buffer{}}).confirmUseCaseAndRelated(ctx)
			if out.Err != nil {
				t.Fatal(out.Err)
			}
			got := c.body
			if len(tk.written) > 0 {
				got = tk.written[len(tk.written)-1]
			}
			if intake.HasSection(got, intake.SectionDesignNote) != c.flagged || !strings.Contains(got, c.wantIn) {
				t.Errorf("body:\n%s", got)
			}
		})
	}
}

// A yes on a story whose design was approved before reviews it again, with the
// boundaries the drafter found now.
func TestConfirmDesign_ReopensAnApprovedDesign(t *testing.T) {
	tk := &fakeTracker{body: tracker.SetDesignNote("## Description\n\nPay.\n", "### Boundaries\n\n- new module: payments\n\n### Dependencies\n\nNone", "docs/adr/1-pay.md")}
	ctx := storyCtx()
	ctx.Set(CtxKeyDesignBoundaries, "new module: payments\nchanged API: POST /orders")
	out := newActions(Deps{Tracker: tk, Prompter: &fakePrompter{answers: []string{"y"}}, Stdout: &bytes.Buffer{}}).confirmUseCaseAndRelated(ctx)
	if out.Err != nil || len(tk.written) != 1 {
		t.Fatalf("%v, written %q", out.Err, tk.written)
	}
	want := "### Boundaries\n\n- new module: payments\n- changed API: POST /orders\n\n### Dependencies\n\nNone"
	if note, _ := tracker.DesignNote(tk.written[0]); note != want || !tracker.DesignPending(tk.written[0]) {
		t.Errorf("body:\n%s", tk.written[0])
	}
}

func TestCodeSideStage_FlaggedStoryWaitsForItsDesign(t *testing.T) {
	for _, status := range []string{tracker.StatusTestsApproved, tracker.StatusDesignDrafted, tracker.StatusDesignInReview} {
		tk := &commentTracker{status: status}
		tk.body = tracker.SetDesignNote("", tracker.NewDesignNote([]string{"new module"}), "")
		out := newActions(Deps{Tracker: tk, Stdout: &bytes.Buffer{}}).storyStage(storyCtx())
		var waiting *statemachine.WaitingForReviewError
		if !errors.As(out.Err, &waiting) || !strings.Contains(out.Err.Error(), "waiting for design review") {
			t.Errorf("%s: err = %v", status, out.Err)
		}
		var want []string
		if status == tracker.StatusTestsApproved {
			want = []string{"claim o/r#1 Acceptance Tests Approved -> Design Drafted"}
		}
		if !slices.Equal(tk.statuses, want) {
			t.Errorf("%s: moves %q, want %q", status, tk.statuses, want)
		}
	}
}

func TestCodeSide_ApprovedDesignIsClaimedFromItsStatus(t *testing.T) {
	git := newFakeRunner(t, "git")
	git.on([]string{"-C", "repo", "symbolic-ref", "--short", "refs/remotes/origin/HEAD"}, []byte("origin/main"), nil)
	git.on([]string{"-C", "repo", "fetch", "origin", "main"}, nil, nil)
	git.on([]string{"-C", "repo", "merge", "--ff-only", "FETCH_HEAD"}, nil, nil)
	tk := &commentTracker{status: tracker.StatusDesignApproved}
	a := newActions(Deps{Tracker: tk, Git: git, RepoPath: "repo", Stdout: &bytes.Buffer{}})
	ctx := storyCtx()
	if out := a.storyStage(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if out := a.moveToInProgress(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if want := []string{"claim o/r#1 Design Approved -> Code In Progress"}; !slices.Equal(tk.statuses, want) {
		t.Errorf("moves %q, want %q", tk.statuses, want)
	}
}

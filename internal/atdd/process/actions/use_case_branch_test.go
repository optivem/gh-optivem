package actions

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/kickoff"
)

const orderNarrative = "docs/use-cases/UC-002-place-order.md"

// stoppedRun is a repo with an origin whose call stopped mid-tests on UC-002's
// review branch, which is checked out with the first layer committed. UC-001 has
// a lower priority.
func stoppedRun(t *testing.T) (root, base, branch string) {
	t.Helper()
	root = useCaseRepo(t)
	runGit(t, root, "config", "user.name", "t")
	runGit(t, root, "config", "user.email", "t@example.com")
	runGit(t, root, "config", "commit.gpgsign", "false")
	approveUseCases(t, root, useCaseDiagram("UC-001=2", "UC-002=1"))
	base = strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"))
	branch = prstep.BranchName("characterize", CharacterizeTestsUnitPrefix+"UC-002")
	runGit(t, root, "switch", "-q", "-c", branch)
	tagUseCase(t, root, "UC-002")
	commitAll(t, root, "ACCEPTANCE TESTS (UC-002)")
	return root, base, branch
}

// redraft changes UC-002's narrative, as another round of its agent does.
func redraft(t *testing.T, root string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, orderNarrative))
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(data), "- UC-002.1: An order is placed.", "- UC-002.1: An order is placed and confirmed.", 1)
	if changed == string(data) {
		t.Fatal("nothing changed")
	}
	writeRepoFile(t, root, orderNarrative, changed)
}

// approveOrder approves UC-002's narrative as it is, and commits that.
func approveOrder(t *testing.T, root string) {
	t.Helper()
	l := kickoff.Layout{Root: root, UseCases: loopConfig().UseCasesPath()}
	prog, err := kickoff.LoadProgress(l)
	if err != nil {
		t.Fatal(err)
	}
	approveNarrative(t, l, prog, "UC-002")
	if err := prog.Save(l); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "UC-002 narrative approved")
}

func deleteOrderCriteria(t *testing.T, root string) {
	t.Helper()
	ctx := statemachine.NewContext()
	ctx.Set(CtxKeyUseCaseID, "UC-002")
	if o := loopActions(root).deleteUseCaseCriteria(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
}

func wantSays(t *testing.T, err error, wants ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one that says %q", wants)
	}
	for _, w := range wants {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("err = %v, want it to say %q", err, w)
		}
	}
}

// With nothing changed, the call goes on on the checked out review branch: before
// the criteria are deleted there, and after it, committed or not.
func TestReviewBranch_ResumesWithNothingChanged(t *testing.T) {
	root, base, _ := stoppedRun(t)
	resumes := func(when string) {
		t.Helper()
		if picked, out, err := approvedCall(t, root); err != nil || picked != "UC-002" || !strings.Contains(out, "resuming") {
			t.Fatalf("%s: picked %q, %v; want UC-002 resumed\n%s", when, picked, err, out)
		}
	}
	resumes("mid-tests")
	deleteOrderCriteria(t, root)
	resumes("criteria deleted, not committed")
	commitAll(t, root, "CRITERIA DELETION (UC-002)")
	resumes("criteria deleted and committed")
	// Another change on the base branch is none of the narrative.
	runGit(t, root, "switch", "-q", base)
	if picked, _, err := approvedCall(t, root); err != nil || picked != "UC-002" {
		t.Fatalf("from the base: picked %q, %v; want UC-002", picked, err)
	}
	writeRepoFile(t, root, "README.md", "changed\n")
	commitAll(t, root, "unrelated")
	if picked, _, err := approvedCall(t, root); err != nil || picked != "UC-002" {
		t.Fatalf("from the changed base: picked %q, %v; want UC-002", picked, err)
	}
}

// Stopped mid-tests, then drafted again: no test is written from a text nobody
// approved, nor added to the tests of the old one once it is approved.
func TestReviewBranch_CheckedOutWithAnotherNarrative(t *testing.T) {
	root, base, branch := stoppedRun(t)
	redraft(t, root)
	_, _, err := approvedCall(t, root)
	wantSays(t, err, "UC-002 is refused: its final narrative is not approved (changed since its approval); run `gh optivem use-case UC-002` first", branch, "earlier version")
	approveOrder(t, root)
	_, _, err = approvedCall(t, root)
	wantSays(t, err, "UC-002 is refused", branch, "earlier version", "switch to "+base, "pull request", "delete the branch")
}

// The approved narrative changed on the base branch while the review branch, with
// the old one, is checked out.
func TestReviewBranch_CheckedOutBaseHasAnotherNarrative(t *testing.T) {
	root, base, branch := stoppedRun(t)
	runGit(t, root, "switch", "-q", base)
	redraft(t, root)
	approveOrder(t, root)
	runGit(t, root, "switch", "-q", branch)
	_, _, err := approvedCall(t, root)
	wantSays(t, err, "UC-002 is refused", branch, "earlier version")
}

// Handed to a person, who corrects and approves the narrative on the base branch:
// the old review branch is not taken up again, and the next use case is. With the
// branch deleted, the use case starts afresh.
func TestReviewBranch_NarrativeCorrectedOnBase(t *testing.T) {
	for _, where := range []string{"local", "origin"} {
		t.Run(where, func(t *testing.T) {
			root, base, branch := stoppedRun(t)
			runGit(t, root, "push", "-q", "origin", branch)
			runGit(t, root, "switch", "-q", base)
			if where == "origin" {
				runGit(t, root, "branch", "-q", "-D", branch)
			}
			redraft(t, root)
			approveOrder(t, root)
			picked, out, err := approvedCall(t, root)
			if err != nil || picked != "UC-001" {
				t.Fatalf("picked %q, %v; want UC-001, UC-002's review branch is outdated\n%s", picked, err, out)
			}
			wantSays(t, errors.New(out), "UC-002 is refused", branch, "earlier version", "delete the branch")
			if where == "local" {
				runGit(t, root, "branch", "-q", "-D", branch)
			}
			runGit(t, root, "push", "-q", "origin", "--delete", branch)
			if picked, out, err := approvedCall(t, root); err != nil || picked != "UC-002" {
				t.Fatalf("picked %q, %v; want UC-002 started afresh\n%s", picked, err, out)
			}
		})
	}
}

// A narrative changed on the review branch itself was approved by nobody.
func TestReviewBranch_NarrativeChangedOnTheBranch(t *testing.T) {
	root, base, branch := stoppedRun(t)
	redraft(t, root)
	commitAll(t, root, "narrative")
	runGit(t, root, "switch", "-q", base)
	picked, out, err := approvedCall(t, root)
	if err != nil || picked != "UC-001" || !strings.Contains(out, branch) {
		t.Fatalf("picked %q, %v; want UC-001 and %s named\n%s", picked, err, branch, out)
	}
}

// An approved narrative that no commit holds would be missing where the review
// branch starts.
func TestPickNextUseCase_ApprovedNarrativeNotCommitted(t *testing.T) {
	root, base, branch := stoppedRun(t)
	runGit(t, root, "switch", "-q", base)
	runGit(t, root, "branch", "-q", "-D", branch)
	redraft(t, root)
	approveOrder(t, root)
	runGit(t, root, "reset", "-q", "--soft", "HEAD~1")
	picked, out, err := approvedCall(t, root)
	if err != nil || picked != "UC-001" || !strings.Contains(out, "UC-002 is refused: its approved narrative is not committed yet; commit "+orderNarrative+" first.") {
		t.Fatalf("picked %q, %v\n%s", picked, err, out)
	}
}

// A section a later step can't read refuses its use case alone, before a test is
// written.
func TestPickNextUseCase_SectionsThatCannotBeRead(t *testing.T) {
	for name, section := range map[string]string{
		"External System Contract Criteria": "## External System Contract Criteria\nExternal System: ERP\n  Shared (stub + real):\n    Gven products\n    Thn no\n",
		"Suspicious behaviour":              "## Suspicious behaviour\n- A price is clamped.\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := useCaseRepo(t)
			body, _, _ := strings.Cut(useCaseWithESCC, "## External System Contract Criteria")
			writeRepoFile(t, root, orderNarrative, body+section)
			approveUseCases(t, root, useCaseDiagram("UC-001=2", "UC-002=1"))
			picked, out, err := approvedCall(t, root)
			if err != nil || picked != "UC-001" {
				t.Fatalf("picked %q, %v; want UC-001\n%s", picked, err, out)
			}
			wantSays(t, errors.New(out), "UC-002 is refused", name, "run `gh optivem use-case narrative UC-002 --feedback")
		})
	}
}

// The commit of the criteria deletion fails its retry: the deletion is parked, and
// the base branch stays clean for the next use case.
func TestHandToHuman_ParksTheCriteriaDeletion(t *testing.T) {
	root, base, _ := stoppedRun(t)
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Handoff: &fakeHandoff{}})
	ctx := recordedCtx(t, a)
	for k, v := range handoffCtx("https://github.com/o/r/issues/5").State {
		ctx.Set(k, v)
	}
	ctx.Set(CtxKeyUseCaseID, "UC-002")
	ctx.Set(CtxKeyReviewBase, base)
	ctx.Params = handoffCtx("").Params
	deleteOrderCriteria(t, root)
	writeRepoFile(t, root, "docs/use-cases/UC-001-browse-products.md", useCaseWithoutESCC+"\nThe user's own edit.\n")
	var handed *statemachine.HandedToHumanError
	if o := a.handToHuman(ctx); !errors.As(o.Err, &handed) {
		t.Fatalf("err = %v, want HandedToHumanError", o.Err)
	}
	if got := strings.TrimSpace(runGit(t, root, "status", "--porcelain")); got != "M docs/use-cases/UC-001-browse-products.md" {
		t.Errorf("left on %s: %q, want only the user's own edit", base, got)
	}
	if got := strings.TrimSpace(runGit(t, root, "show", "--name-only", "--format=", handed.Branch)); got != orderNarrative {
		t.Errorf("parked on %s: %q, want %s", handed.Branch, got, orderNarrative)
	}
}

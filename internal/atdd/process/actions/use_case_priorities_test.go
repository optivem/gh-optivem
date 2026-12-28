package actions

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
	"github.com/optivem/gh-optivem/internal/spec"
)

// useCaseDiagram renders a use-cases.md whose diagram declares each use case
// and whose priorities table gives each "UC-NNN=P" its priority P.
func useCaseDiagram(prios ...string) string {
	var rows []string
	var ids []string
	for _, p := range prios {
		id, prio, _ := strings.Cut(p, "=")
		ids = append(ids, id)
		rows = append(rows, fmt.Sprintf("| %s | Use case %s | %s | because |", id, id, prio))
	}
	return diagramWith(ids, rows)
}

// diagramWith renders a use-cases.md whose mermaid diagram declares ids and
// whose priorities table holds rows verbatim.
func diagramWith(ids, rows []string) string {
	var b strings.Builder
	b.WriteString("# Use cases\n\n## Orders\n\n```mermaid\nflowchart LR\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "    %s([%s Title])\n", id, id)
	}
	b.WriteString("```\n\n## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n")
	for _, r := range rows {
		b.WriteString(r + "\n")
	}
	return b.String()
}

// withDependencies adds the dependencies section with the given edges
// ("UC-A>UC-B": UC-B needs data UC-A creates).
func withDependencies(diagram string, edges ...string) string {
	var b strings.Builder
	b.WriteString(diagram + "\n## Use case dependencies\n\n```mermaid\nflowchart LR\n")
	for _, e := range edges {
		from, to, _ := strings.Cut(e, ">")
		b.WriteString("    " + from + " -->|\"needs it\"| " + to + "\n")
	}
	b.WriteString("```\n")
	return b.String()
}

// The order is by priority; a use case without a usable one comes after the
// others, by number, and is named. Dependencies go first in both.
func TestUseCaseList_Order(t *testing.T) {
	for name, tc := range map[string]struct {
		diagram string
		order   string
		notes   []string
	}{
		"by priority":  {useCaseDiagram("UC-001=3", "UC-002=1", "UC-003=2", "UC-004=2"), "UC-002 UC-003 UC-004 UC-001", nil},
		"some without": {useCaseDiagram("UC-001=", "UC-002=high", "UC-003=2", "UC-004=0"), "UC-003 UC-001 UC-002 UC-004", []string{"\"high\" of UC-002", "\"0\" of UC-004", "after the others: UC-001, UC-002, UC-004"}},
		"none":         {diagramWith([]string{"UC-010", "UC-002"}, nil), "UC-002 UC-010", []string{"No use case has a priority"}},
		"dependency":   {withDependencies(useCaseDiagram("UC-001=1", "UC-002=2", "UC-003="), "UC-003>UC-001"), "UC-003 UC-001 UC-002", []string{"after the others: UC-003"}},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := parseUseCaseList(tc.diagram)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(l.order(nil), " "); got != tc.order {
				t.Errorf("order = %s, want %s", got, tc.order)
			}
			if len(l.notes) != len(tc.notes) {
				t.Fatalf("notes = %q, want %d", l.notes, len(tc.notes))
			}
			for i, want := range tc.notes {
				if !strings.Contains(l.notes[i], want) {
					t.Errorf("note %q lacks %q", l.notes[i], want)
				}
			}
		})
	}
	for want, edges := range map[string][]string{
		"dependency cycle: UC-001 --> UC-002 --> UC-001": {"UC-001>UC-002", "UC-002>UC-001"},
		"UC-001 depends on UC-009":                       {"UC-009>UC-001"},
	} {
		if _, err := parseUseCaseList(withDependencies(useCaseDiagram("UC-001=1", "UC-002=2"), edges...)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

// The list as kickoff writes it, with the sections it keeps, reads without a
// note.
func TestUseCaseList_KickoffsOwnForm(t *testing.T) {
	list := spec.ParseUseCaseList("# Use cases\n\n| Use case | Area | Who | External systems |\n|---|---|---|---|\n| UC-001 Place Order | Orders | Customer | None |\n| UC-002 Browse | Orders | Customer | None |\n\n## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n| UC-001 | Place Order | 2 | money |\n| UC-002 | Browse | 1 | first |\n\n## Use case dependencies\n\n```mermaid\nflowchart LR\n    UC-001[\"Place Order\"]\n    UC-002[\"Browse\"]\n    UC-001 -->|\"orders\"| UC-002\n```\n")
	if len(list.Problems) > 0 {
		t.Fatal(list.Problems)
	}
	l, err := parseUseCaseList(list.Render(spec.SystemContext{Users: []spec.SystemContextEntry{{Name: "Customer"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(l.order(nil), " "); got != "UC-001 UC-002" || len(l.notes) != 0 || l.deps.Titles["UC-002"] != "Browse" {
		t.Errorf("order = %s, notes = %q, titles = %v", got, l.notes, l.deps.Titles)
	}
}

// fakePickReview answers pick-next-use-case's tests PR lookups.
type fakePickReview struct {
	prs    map[string]statemachine.ReviewStatus
	asked  []string
	merged []string
	// onMerge lands the merged PR's tests on the branch (Merged's sync).
	onMerge func(unit string)
}

func (f *fakePickReview) UnitReview(_, unit string) (statemachine.Review, error) {
	f.asked = append(f.asked, unit)
	return statemachine.Review{Status: f.prs[unit], URL: "https://github.com/o/r/pull/" + unit}, nil
}

func (f *fakePickReview) Merged(_ string, r statemachine.Review) error {
	f.merged = append(f.merged, r.URL)
	if f.onMerge != nil {
		f.onMerge(strings.TrimPrefix(r.URL, "https://github.com/o/r/pull/"))
	}
	return nil
}

func (f *fakePickReview) ClosedUnmerged(string, statemachine.Review) error { return nil }

// pick runs pick-next-use-case on root and returns the picked use case ("" when
// none is left).
func pick(t *testing.T, root string, review *fakePickReview) (string, *bytes.Buffer) {
	t.Helper()
	out := &bytes.Buffer{}
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: out, Review: review, UseCaseTickets: &fakeUseCaseTickets{}, Tracker: &useCaseStatusTracker{}})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	if o := a.pickNextUseCase(ctx); o.Err != nil {
		t.Fatal(o.Err)
	}
	if left, _ := ctx.Get(CtxKeyUseCaseLeft).(bool); !left {
		return "", out
	}
	return ctx.GetString(CtxKeyUseCaseID), out
}

func tagUseCase(t *testing.T, root, id string) {
	t.Helper()
	c := strings.ReplaceAll(id, "-", "")
	writeRepoFile(t, root, "system-test/at/"+c+"Test.java", taggedJavaTest(c+"Test", map[string]string{"should" + c: id + ".1"}))
}

// optivem/gh-optivem#306: each call picks the highest-priority use case with
// no tests yet (ties by UC number), skipping covered ones, and asks GitHub
// only about the picked one's tests PR.
func TestPickNextUseCase_ByPriorityThenSkipsCovered(t *testing.T) {
	root := useCaseRepo(t)
	approveUseCases(t, root, useCaseDiagram("UC-001=3", "UC-002=1", "UC-003=2", "UC-004=2"))
	review := &fakePickReview{}
	if got, _ := pick(t, root, review); got != "UC-002" {
		t.Errorf("picked %q, want UC-002 (priority 1)", got)
	}
	if want := []string{CharacterizeTestsUnitPrefix + "UC-002"}; !slices.Equal(review.asked, want) {
		t.Errorf("tests PR lookups = %q, want %q", review.asked, want)
	}
	tagUseCase(t, root, "UC-002")
	if got, _ := pick(t, root, &fakePickReview{}); got != "UC-003" {
		t.Errorf("picked %q with UC-002 covered, want UC-003 (priority 2, before UC-004)", got)
	}
}

// A use case whose tests PR is merged but not yet on the branch is covered:
// the merge is brought in and the next one is picked.
func TestPickNextUseCase_MergedTestsPRIsCovered(t *testing.T) {
	root := useCaseRepo(t)
	approveUseCases(t, root, useCaseDiagram("UC-001=2", "UC-002=1"))
	review := &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewMerged}}
	review.onMerge = func(string) { tagUseCase(t, root, "UC-002") }
	if got, _ := pick(t, root, review); got != "UC-001" {
		t.Errorf("picked %q, want UC-001 (UC-002's tests PR is merged)", got)
	}
	if len(review.merged) != 1 {
		t.Errorf("merged PRs brought in = %q, want UC-002's", review.merged)
	}
	// A merged tests PR whose tests are not on the branch after the merge is
	// brought in is redone: TestPickNextUseCase_RevertedTestsAreRedone
	// (optivem/gh-optivem#352).
	// An open tests PR keeps its use case picked (the tests unit waits on it).
	root = useCaseRepo(t)
	approveUseCases(t, root, useCaseDiagram("UC-001=2", "UC-002=1"))
	review = &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewOpen}}
	if got, _ := pick(t, root, review); got != "UC-002" {
		t.Errorf("picked %q, want UC-002 (its tests PR is still open)", got)
	}
}

// An uncovered dependency goes first, whatever its priority.
func TestPickNextUseCase_DependencyFirst(t *testing.T) {
	root := useCaseRepo(t)
	approveUseCases(t, root, withDependencies(useCaseDiagram("UC-001=3", "UC-002=1", "UC-003=4"), "UC-003>UC-002"))
	if got, _ := pick(t, root, &fakePickReview{}); got != "UC-003" {
		t.Errorf("picked %q, want UC-003 (UC-002 needs it)", got)
	}
}

// A call with every use case covered says so and picks nothing.
func TestPickNextUseCase_AllCovered(t *testing.T) {
	root := useCaseRepo(t)
	approveUseCases(t, root, useCaseDiagram("UC-001=1", "UC-002=2"))
	tagUseCase(t, root, "UC-001")
	tagUseCase(t, root, "UC-002")
	review := &fakePickReview{}
	got, out := pick(t, root, review)
	if got != "" {
		t.Errorf("picked %q, want none", got)
	}
	if !strings.Contains(out.String(), "Every use case is covered") {
		t.Errorf("output %q does not say every use case is covered", out.String())
	}
	if len(review.asked) != 0 {
		t.Errorf("tests PR lookups = %q, want none", review.asked)
	}
}

// Fix (optivem/gh-optivem#306 review): a run that crashed mid-tests left the
// use case's review branch checked out, with its tagged tests committed on
// it. The re-run resumes that use case (it is not covered: its tests are not
// on the base branch), even though a higher-priority one is uncovered; back
// on the base branch the same tests do not exist and it is picked by
// priority again.
func TestPickNextUseCase_ResumesTheCheckedOutReviewBranch(t *testing.T) {
	root := useCaseRepo(t)
	approveUseCases(t, root, useCaseDiagram("UC-001=1", "UC-002=2"))
	commitAll(t, root, "diagram")
	base := strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD"))
	origin := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, root, "init", "--bare", "-q", origin)
	runGit(t, root, "remote", "add", "origin", origin)
	runGit(t, root, "push", "-q", "origin", base)
	runGit(t, root, "remote", "set-head", "origin", base)
	branch := prstep.BranchName("characterize", CharacterizeTestsUnitPrefix+"UC-002")
	runGit(t, root, "switch", "-q", "-c", branch)
	tagUseCase(t, root, "UC-002")
	commitAll(t, root, "ACCEPTANCE TESTS (UC-002)")

	review := &fakePickReview{}
	got, out := pick(t, root, review)
	if got != "UC-002" {
		t.Fatalf("picked %q on UC-002's review branch, want UC-002 resumed", got)
	}
	if !strings.Contains(out.String(), "resuming") {
		t.Errorf("output %q does not say it resumes", out.String())
	}
	if len(review.asked) != 0 {
		t.Errorf("tests PR lookups = %q, want none (the branch decides)", review.asked)
	}
	resumeOpensTestsPR(t, root, branch, base)

	runGit(t, root, "switch", "-q", base)
	if got, _ := pick(t, root, &fakePickReview{}); got != "UC-001" {
		t.Errorf("picked %q on the base branch, want UC-001 (priority 1)", got)
	}
}

// resumeOpensTestsPR runs the resumed tests unit's branch steps on root (the
// review branch checked out): start-review-branch keeps the branch and takes
// origin's default branch as the base, and the PR step pushes it and opens
// the tests PR against that base, leaving the base checked out.
func resumeOpensTestsPR(t *testing.T, root, branch, base string) {
	t.Helper()
	gh := newFakeRunner(t, "gh")
	gh.on([]string{"pr", "list", "--head", branch, "--state", "all", "--limit", "1",
		"--json", "number,url,state,headRefName,baseRefName,labels"}, []byte("[]"), nil)
	gh.on([]string{"pr", "create", "--head", branch, "--base", base, "--title", "Characterize UC-002: tests",
		"--body", "tests"}, []byte("https://github.com/o/r/pull/12\n"), nil)
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Gh: gh, Engine: &statemachine.Engine{}})
	ctx := statemachine.NewContext()
	ctx.Set("ticket-id", "characterize")
	ctx.Unit = CharacterizeTestsUnitPrefix + "UC-002"
	if out := a.startReviewBranch(ctx); out.Err != nil {
		t.Fatal(out.Err)
	}
	if got := ctx.GetString(CtxKeyReviewBase); got != base {
		t.Fatalf("review-base = %q, want %q", got, base)
	}
	ctx.Params = map[string]string{ParamPRTitle: "Characterize UC-002: tests", ParamPRBody: "tests", ParamPRBase: base}
	out := a.openReviewPR(ctx)
	var waiting *statemachine.WaitingForReviewError
	if !errors.As(out.Err, &waiting) || waiting.PR != "https://github.com/o/r/pull/12" {
		t.Fatalf("Err = %v, want waiting for review on pull/12", out.Err)
	}
	if b := strings.TrimSpace(runGit(t, root, "rev-parse", "--abbrev-ref", "HEAD")); b != base {
		t.Errorf("checked out %s after the PR step, want %s", b, base)
	}
	if strings.TrimSpace(runGit(t, root, "ls-remote", "--heads", "origin", branch)) == "" {
		t.Errorf("review branch %s was not pushed", branch)
	}
}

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
	b.WriteString("# Use cases\n\n| Entry point | Use case |\n|---|---|\n| GET /x | UC-099 |\n\n```mermaid\nflowchart LR\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "    %s([%s Title])\n", id, id)
	}
	b.WriteString("```\n\n## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n")
	for _, r := range rows {
		b.WriteString(r + "\n")
	}
	b.WriteString("\n## Notes\n\n| UC-009 | Not a priority row | 1 | ignored |\n")
	return b.String()
}

func TestParseUseCasePriorities(t *testing.T) {
	ps, err := ParseUseCasePriorities(useCaseDiagram("UC-001=2", "UC-002=1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0] != (UseCasePriority{ID: "UC-001", Title: "Use case UC-001", Priority: 2}) || ps[1].Priority != 1 {
		t.Errorf("priorities = %+v", ps)
	}
	for name, c := range map[string]struct{ content, wantErr string }{
		"no section":  {"# Use cases\n", "no \"## Use case priorities\" section"},
		"empty table": {"## Use case priorities\n\n| Use case | Title | Priority | Why |\n|---|---|---|---|\n", "lists no use case"},
		"duplicate":   {useCaseDiagram("UC-001=1", "UC-001=2"), "UC-001 is listed twice"},
		"no diagram":  {"## Use case priorities\n\n| UC-001 | T | 1 | x |\n", "no use case diagram"},
		// Cross-check against the diagram.
		"missing from table": {diagramWith([]string{"UC-001", "UC-002"}, []string{"| UC-001 | T | 1 | x |"}), "UC-002 of the use case diagram have no row"},
		"not in diagram":     {diagramWith([]string{"UC-001"}, []string{"| UC-001 | T | 1 | x |", "| UC-003 | T | 2 | x |"}), "UC-003 is in the"},
	} {
		if _, err := ParseUseCasePriorities(c.content); err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%s: err = %v, want %q", name, err, c.wantErr)
		}
	}
}

// A use case row that does not parse is an error naming the row, never
// skipped (a skipped row would drop its use case from the baseline).
func TestParseUseCasePriorities_BadRowIsAnError(t *testing.T) {
	for _, prio := range []string{"P1", "high", "1.5", "", "0", "-1"} {
		row := "| UC-002 | Place Order | " + prio + " | why |"
		content := diagramWith([]string{"UC-001", "UC-002"}, []string{"| UC-001 | Browse | 1 | why |", row})
		_, err := ParseUseCasePriorities(content)
		if err == nil || !strings.Contains(err.Error(), row) {
			t.Errorf("priority %q: err = %v, want an error naming the row %q", prio, err, row)
		}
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
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=3", "UC-002=1", "UC-003=2", "UC-004=2"))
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
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	review := &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewMerged}}
	review.onMerge = func(string) { tagUseCase(t, root, "UC-002") }
	if got, _ := pick(t, root, review); got != "UC-001" {
		t.Errorf("picked %q, want UC-001 (UC-002's tests PR is merged)", got)
	}
	if len(review.merged) != 1 {
		t.Errorf("merged PRs brought in = %q, want UC-002's", review.merged)
	}
	// optivem/gh-optivem#339: a merged tests PR whose tests are not on the
	// branch after the merge is brought in (reverted, or an old run's PR)
	// does not cover the use case: it is skipped, not picked, for a person.
	root = useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	review = &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewMerged}}
	got, out := pick(t, root, review)
	if got != "UC-001" {
		t.Errorf("picked %q, want UC-001 (UC-002 waits for a person)", got)
	}
	if !strings.Contains(out.String(), "none of its tests are on the base branch") {
		t.Errorf("output %q does not say UC-002's tests are missing", out.String())
	}
	tagUseCase(t, root, "UC-001")
	// With only the stale use case left, the call fails loudly, naming it:
	// never "every use case is covered".
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: review, UseCaseTickets: &fakeUseCaseTickets{}, Tracker: &useCaseStatusTracker{}})
	ctx := layerCtx(t, root, "", "")
	ctx.Set("ticket-id", "characterize")
	if o := a.pickNextUseCase(ctx); o.Err == nil || !strings.Contains(o.Err.Error(), "UC-002 is not covered") {
		t.Errorf("err = %v; want UC-002 named as not covered", o.Err)
	}
	// An open tests PR keeps its use case picked (the tests unit waits on it).
	root = useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=2", "UC-002=1"))
	review = &fakePickReview{prs: map[string]statemachine.ReviewStatus{CharacterizeTestsUnitPrefix + "UC-002": statemachine.ReviewOpen}}
	if got, _ := pick(t, root, review); got != "UC-002" {
		t.Errorf("picked %q, want UC-002 (its tests PR is still open)", got)
	}
}

// An uncovered dependency goes first, whatever its priority.
func TestPickNextUseCase_DependencyFirst(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", withDependencies(useCaseDiagram("UC-001=3", "UC-002=1", "UC-003=4"), "UC-003>UC-002"))
	if got, _ := pick(t, root, &fakePickReview{}); got != "UC-003" {
		t.Errorf("picked %q, want UC-003 (UC-002 needs it)", got)
	}
}

// A call with every use case covered says so and picks nothing.
func TestPickNextUseCase_AllCovered(t *testing.T) {
	root := useCaseRepo(t)
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1", "UC-002=2"))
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

func TestPickNextUseCase_Errors(t *testing.T) {
	root := useCaseRepo(t)
	a := newActions(Deps{Config: loopConfig(), RepoPath: root, Stdout: &bytes.Buffer{}, Review: &fakePickReview{}})
	if out := a.pickNextUseCase(statemachine.NewContext()); out.Err == nil || !strings.Contains(out.Err.Error(), "use-cases.md not found") {
		t.Errorf("no diagram: err = %v", out.Err)
	}
	// A use case file the priorities table does not list.
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1"))
	if out := a.pickNextUseCase(statemachine.NewContext()); out.Err == nil || !strings.Contains(out.Err.Error(), "UC-002") {
		t.Errorf("undeclared use case: err = %v", out.Err)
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
	writeRepoFile(t, root, "docs/use-cases/use-cases.md", useCaseDiagram("UC-001=1", "UC-002=2"))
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

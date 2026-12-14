package prstep

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// commentHost is a fakeHost whose PRs carry new review comments.
type commentHost struct {
	*fakeHost
	comments map[int][]string
}

func (h commentHost) ReviewComments(number int) ([]string, int, error) {
	return h.comments[number], 0, nil
}

func TestStoryStage(t *testing.T) {
	tests, code := StoryBranch("42", StoryTests), StoryBranch("42", StoryCode)
	open := func(n int, head string) PR {
		return PR{Number: n, URL: "https://github.com/o/r/pull/" + head, State: "OPEN", Head: head, Base: "main"}
	}
	merged := func(head string) PR {
		return PR{Number: 1, URL: "u/" + head, State: "MERGED", Head: head, Base: "main"}
	}

	t.Run("no PR: write the tests", func(t *testing.T) {
		st, err := (Step{Repo: &fakeRepo{}, Host: commentHost{fakeHost: &fakeHost{}}}).StoryStage("42")
		if err != nil || st.Stage != StageTests || st.Branch != tests || len(st.Feedback) != 0 {
			t.Fatalf("StoryStage = %+v, %v", st, err)
		}
	})
	t.Run("open tests PR without comments waits", func(t *testing.T) {
		host := commentHost{fakeHost: &fakeHost{prs: map[string]PR{tests: open(3, tests)}}}
		_, err := (Step{Repo: &fakeRepo{}, Host: host}).StoryStage("42")
		var w *statemachine.WaitingForReviewError
		if !errors.As(err, &w) {
			t.Fatalf("err = %v, want waiting", err)
		}
	})
	t.Run("review comment on the tests PR starts a fix run", func(t *testing.T) {
		host := commentHost{fakeHost: &fakeHost{prs: map[string]PR{tests: open(3, tests)}}, comments: map[int][]string{3: {"rename the test"}}}
		st, err := (Step{Repo: &fakeRepo{}, Host: host}).StoryStage("42")
		if err != nil || st.Stage != StageTests || st.Branch != tests || !slices.Equal(st.Feedback, []string{"rename the test"}) {
			t.Fatalf("StoryStage = %+v, %v", st, err)
		}
	})
	t.Run("merged tests PR: write the code on the code branch", func(t *testing.T) {
		repo := &fakeRepo{branch: "main"}
		host := commentHost{fakeHost: &fakeHost{prs: map[string]PR{tests: merged(tests)}}}
		st, err := (Step{Repo: repo, Host: host}).StoryStage("42")
		if err != nil || st.Stage != StageCode || st.Branch != code {
			t.Fatalf("StoryStage = %+v, %v", st, err)
		}
		if !slices.Equal(repo.synced, []string{"main"}) {
			t.Errorf("synced = %q, want the merge brought in", repo.synced)
		}
	})
	t.Run("review comment on the code PR starts a fix run", func(t *testing.T) {
		host := commentHost{fakeHost: &fakeHost{prs: map[string]PR{tests: merged(tests), code: open(4, code)}}, comments: map[int][]string{4: {"extract a method"}}}
		st, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host}).StoryStage("42")
		if err != nil || st.Stage != StageCode || len(st.Feedback) != 1 {
			t.Fatalf("StoryStage = %+v, %v", st, err)
		}
	})
	t.Run("both merged: done", func(t *testing.T) {
		host := commentHost{fakeHost: &fakeHost{prs: map[string]PR{tests: merged(tests), code: merged(code)}}}
		st, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host}).StoryStage("42")
		if err != nil || st.Stage != StageDone {
			t.Fatalf("StoryStage = %+v, %v", st, err)
		}
	})
}

func TestNewReviewComments(t *testing.T) {
	view := []byte(`{
		"commits":[{"committedDate":"2026-12-10T10:00:00Z"}],
		"comments":[
			{"body":"old","createdAt":"2026-12-10T09:00:00Z","author":{"login":"owner"},"authorAssociation":"OWNER"},
			{"body":"new","createdAt":"2026-12-10T11:00:00Z","author":{"login":"owner"},"authorAssociation":"OWNER"},
			{"body":"spam from outside","createdAt":"2026-12-10T11:00:00Z","author":{"login":"stranger"},"authorAssociation":"NONE"},
			{"body":"coverage dropped","createdAt":"2026-12-10T11:00:00Z","author":{"login":"codecov[bot]"},"authorAssociation":"NONE"},
			{"body":" ","createdAt":"2026-12-10T12:00:00Z","author":{"login":"owner"},"authorAssociation":"OWNER"}],
		"reviews":[{"body":"please fix","submittedAt":"2026-12-10T11:30:00Z","author":{"login":"m"},"authorAssociation":"MEMBER"}]}`)
	inline := []byte(`[
		{"body":"rename this","path":"src/A.java","line":12,"created_at":"2026-12-10T11:40:00Z","author_association":"COLLABORATOR","user":{"login":"c","type":"User"}},
		{"body":"stale line note","path":"src/A.java","line":3,"created_at":"2026-12-10T09:40:00Z","author_association":"OWNER","user":{"login":"owner","type":"User"}},
		{"body":"bot nit","path":"src/A.java","line":4,"created_at":"2026-12-10T11:40:00Z","author_association":"MEMBER","user":{"login":"copilot","type":"Bot"}}]`)
	got, err := newReviewComments(view, inline)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"new", "please fix", "src/A.java:12: rename this"}
	if !slices.Equal(got.Kept, want) || got.Ignored != 3 {
		t.Fatalf("newReviewComments = %+v, want kept %q and 3 ignored", got, want)
	}
}

// A review made only of inline comments starts a fix run.
func TestNewReviewComments_InlineOnly(t *testing.T) {
	view := []byte(`{"commits":[{"committedDate":"2026-12-10T10:00:00Z"}],"comments":[],"reviews":[{"body":"","submittedAt":"2026-12-10T11:00:00Z","author":{"login":"o"},"authorAssociation":"OWNER"}]}`)
	inline := []byte(`[{"body":"use a constant","path":"src/B.ts","line":7,"created_at":"2026-12-10T11:00:00Z","author_association":"OWNER","user":{"login":"o","type":"User"}}]`)
	got, err := newReviewComments(view, inline)
	if err != nil || !slices.Equal(got.Kept, []string{"src/B.ts:7: use a constant"}) {
		t.Fatalf("newReviewComments = %+v, %v", got, err)
	}
}

// The inline list is paginated (gh api --paginate prints one array per
// page): a new comment on the second page still counts, and a broken page is
// an error.
func TestNewReviewComments_InlinePaginated(t *testing.T) {
	view := []byte(`{"commits":[{"committedDate":"2026-12-10T10:00:00Z"}],"comments":[],"reviews":[]}`)
	inline := []byte(`[{"body":"old","path":"a.go","line":1,"created_at":"2026-12-09T11:00:00Z","author_association":"OWNER","user":{"login":"o","type":"User"}}]
[{"body":"newest","path":"b.go","line":2,"created_at":"2026-12-10T11:00:00Z","author_association":"MEMBER","user":{"login":"m","type":"User"}}]`)
	got, err := newReviewComments(view, inline)
	if err != nil || !slices.Equal(got.Kept, []string{"b.go:2: newest"}) {
		t.Fatalf("newReviewComments = %+v, %v", got, err)
	}
	if _, err := newReviewComments(view, []byte(`[] [{"body":`)); err == nil {
		t.Fatal("a broken page must be an error")
	}
}

// A failed read is an error, never "no comments".
func TestGhHostReviewComments_FailedReadIsAnError(t *testing.T) {
	gh := &recRunner{answers: map[string]string{"pr view": `{"commits":[],"comments":[],"reviews":[]}`}, fail: map[string]bool{"api": true}}
	if _, _, err := (GhHost{Gh: gh}).ReviewComments(5); err == nil {
		t.Fatal("a failed inline-comment read must be an error")
	}
}

// ciHost is a fakeHost that reports trunk CI on a merged PR's merge commit.
type ciHost struct {
	*fakeHost
	ci    CIResult
	asked []int
}

func (h *ciHost) MergeCommitCI(number int) (CIResult, error) {
	h.asked = append(h.asked, number)
	return h.ci, nil
}

// The code PR merged: StoryStage waits for CI on its merge commit in the same
// step and reports it (optivem/gh-optivem#346).
func TestStoryStage_DoneReadsTrunkCI(t *testing.T) {
	tests, code := StoryBranch("42", StoryTests), StoryBranch("42", StoryCode)
	for _, green := range []bool{true, false} {
		host := &ciHost{fakeHost: &fakeHost{prs: map[string]PR{
			tests: {Number: 3, URL: "u/3", State: "MERGED", Head: tests, Base: "main"},
			code:  {Number: 7, URL: "u/7", State: "MERGED", Head: code, Base: "main"},
		}}, ci: CIResult{Green: green, Runs: 1}}
		st, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host}).StoryStage("42")
		// Red: one fix attempt on the ci-fix branch (optivem/gh-optivem#322).
		want, branch := StageDone, ""
		if !green {
			want, branch = StageCIFix, StoryBranch("42", StoryCIFix)
		}
		if err != nil || st.Stage != want || st.Branch != branch || st.TrunkCI == nil || st.TrunkCI.Green != green {
			t.Fatalf("StoryStage = %+v, %v; want %s with trunk CI green=%v", st, err, want, green)
		}
		if !slices.Equal(host.asked, []int{7}) {
			t.Errorf("asked CI of %v, want the code PR #7", host.asked)
		}
	}
}

func TestGhHost_MergeCommitCI(t *testing.T) {
	list := "run list --commit abc --json databaseId,name,status,conclusion --limit 100"
	t.Run("watches a running run, then green", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			"pr view 7 --json mergeCommit": {`{"mergeCommit":{"oid":"abc"}}`},
			list: {`[{"databaseId":5,"name":"commit","status":"in_progress"}]`,
				`[{"databaseId":5,"name":"commit","status":"completed","conclusion":"success"},{"databaseId":6,"name":"lint","status":"completed","conclusion":"skipped"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.MergeCommitCI(7)
		if err != nil || !res.Green || res.Runs != 2 {
			t.Fatalf("MergeCommitCI = %+v, %v", res, err)
		}
		if !slices.Contains(gh.calls, "run watch 5 --interval 30") {
			t.Errorf("calls = %q, want the running run watched", gh.calls)
		}
	})
	t.Run("a failed run is red", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			"pr view 7 --json mergeCommit": {`{"mergeCommit":{"oid":"abc"}}`},
			list:                           {`[{"databaseId":5,"name":"commit","status":"completed","conclusion":"failure"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.MergeCommitCI(7)
		if err != nil || res.Green || !slices.Equal(res.Failed, []string{"commit (failure)"}) {
			t.Fatalf("MergeCommitCI = %+v, %v", res, err)
		}
	})
	t.Run("no run starts: an error, never green", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			"pr view 7 --json mergeCommit": {`{"mergeCommit":{"oid":"abc"}}`},
			list:                           {`[]`},
		}}
		waits := 0
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) { waits++ }}.MergeCommitCI(7)
		if err == nil || res.Green || waits != ciAppearTries-1 {
			t.Fatalf("MergeCommitCI = %+v, %v after %d waits, want an error", res, err, waits)
		}
	})
	t.Run("a run that starts after the first ones finish is counted", func(t *testing.T) {
		gh := &seqRunner{answers: map[string][]string{
			"pr view 7 --json mergeCommit": {`{"mergeCommit":{"oid":"abc"}}`},
			list: {`[{"databaseId":5,"name":"commit","status":"completed","conclusion":"success"}]`,
				`[{"databaseId":5,"name":"commit","status":"completed","conclusion":"success"},{"databaseId":6,"name":"acceptance","status":"completed","conclusion":"failure"}]`},
		}}
		res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.MergeCommitCI(7)
		if err != nil || res.Green || !slices.Equal(res.Failed, []string{"acceptance (failure)"}) {
			t.Fatalf("MergeCommitCI = %+v, %v, want the late run counted", res, err)
		}
	})
}

// seqRunner answers each exact argv with its next canned output (the last one
// repeats) and records the calls.
type seqRunner struct {
	answers map[string][]string
	calls   []string
}

func (r *seqRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	r.calls = append(r.calls, line)
	outs := r.answers[line]
	if len(outs) == 0 {
		return nil, nil
	}
	out := outs[0]
	if len(outs) > 1 {
		r.answers[line] = outs[1:]
	}
	return []byte(out), nil
}

// optivem/gh-optivem#322: once the story's one CI fix PR is merged, StoryStage
// reads CI on its merge commit and reports done (the fix spent); an open one
// waits for review and one closed unmerged labels the ticket human.
func TestStoryStage_CIFix(t *testing.T) {
	tests, code, fix := StoryBranch("42", StoryTests), StoryBranch("42", StoryCode), StoryBranch("42", StoryCIFix)
	prs := func(state string) map[string]PR {
		return map[string]PR{
			tests: {Number: 3, URL: "u/3", State: "MERGED", Head: tests, Base: "main"},
			code:  {Number: 7, URL: "u/7", State: "MERGED", Head: code, Base: "main"},
			fix:   {Number: 8, URL: "u/8", State: state, Head: fix, Base: "main"},
		}
	}
	for _, green := range []bool{true, false} {
		host := &ciByPR{fakeHost: &fakeHost{prs: prs("MERGED")}, ci: map[int]CIResult{7: {Green: false, Runs: 1}, 8: {Green: green, Runs: 1}}}
		st, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host}).StoryStage("42")
		if err != nil || st.Stage != StageDone || !st.CIFixSpent || st.TrunkCI == nil || st.TrunkCI.Green != green {
			t.Fatalf("StoryStage = %+v, %v; want done, fix spent, trunk CI green=%v", st, err, green)
		}
	}
	host := &ciByPR{fakeHost: &fakeHost{prs: prs("OPEN")}, ci: map[int]CIResult{7: {Green: false, Runs: 1}}}
	var waiting *statemachine.WaitingForReviewError
	if _, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host}).StoryStage("42"); !errors.As(err, &waiting) || waiting.Unit != fix {
		t.Fatalf("open CI fix PR: err = %v, want waiting on %s", err, fix)
	}
	host = &ciByPR{fakeHost: &fakeHost{prs: prs("CLOSED")}, ci: map[int]CIResult{7: {Green: false, Runs: 1}}}
	var closed *statemachine.ReviewClosedError
	if _, err := (Step{Repo: &fakeRepo{branch: "main", remote: map[string]bool{fix: true}}, Host: host}).StoryStage("42"); !errors.As(err, &closed) || !slices.Contains(host.labelled, "42:human") {
		t.Fatalf("closed CI fix PR: err = %v, labelled %v; want closed and the ticket labelled human", err, host.labelled)
	}
}

// ciByPR reports trunk CI per merged PR number.
type ciByPR struct {
	*fakeHost
	ci map[int]CIResult
}

func (h *ciByPR) MergeCommitCI(number int) (CIResult, error) { return h.ci[number], nil }

// headCIHost reports CI per merged PR and on the default branch's head.
type headCIHost struct {
	*ciByPR
	head    CIResult
	headErr error
}

func (h *headCIHost) HeadCI() (CIResult, error) { return h.head, h.headErr }

// optivem/gh-optivem#322: a red merge commit is checked against the default
// branch's current head: green there is Done (trunk was fixed after the
// merge); red there too keeps the CI fix path; a read error is an error,
// never green.
func TestStoryStage_RedMergeCommitReadsTheCurrentHead(t *testing.T) {
	tests, code := StoryBranch("42", StoryTests), StoryBranch("42", StoryCode)
	prs := map[string]PR{
		tests: {Number: 3, URL: "u/3", State: "MERGED", Head: tests, Base: "main"},
		code:  {Number: 7, URL: "u/7", State: "MERGED", Head: code, Base: "main"},
	}
	host := func(head CIResult, err error) *headCIHost {
		return &headCIHost{ciByPR: &ciByPR{fakeHost: &fakeHost{prs: prs}, ci: map[int]CIResult{7: {Green: false, Runs: 1, Commit: "m"}}}, head: head, headErr: err}
	}
	st, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host(CIResult{Green: true, Runs: 1, Commit: "h"}, nil)}).StoryStage("42")
	if err != nil || st.Stage != StageDone || st.TrunkCI == nil || !st.TrunkCI.Green {
		t.Fatalf("green head: StoryStage = %+v, %v; want done, green", st, err)
	}
	st, err = (Step{Repo: &fakeRepo{branch: "main"}, Host: host(CIResult{Green: false, Runs: 1, Commit: "h"}, nil)}).StoryStage("42")
	if err != nil || st.Stage != StageCIFix || st.TrunkCI == nil || st.TrunkCI.Green {
		t.Fatalf("red head: StoryStage = %+v, %v; want ci-fix, red", st, err)
	}
	if _, err := (Step{Repo: &fakeRepo{branch: "main"}, Host: host(CIResult{}, errors.New("gh down"))}).StoryStage("42"); err == nil {
		t.Fatal("a failed head read must be an error")
	}
}

// HeadCI reads the default branch, its head commit and CI on it.
func TestGhHost_HeadCI(t *testing.T) {
	gh := &seqRunner{answers: map[string][]string{
		"repo view --json defaultBranchRef":                                         {`{"defaultBranchRef":{"name":"main"}}`},
		"api repos/{owner}/{repo}/commits/main --jq .sha":                           {"h1\n"},
		"run list --commit h1 --json databaseId,name,status,conclusion --limit 100": {`[{"databaseId":5,"name":"commit","status":"completed","conclusion":"success"}]`},
	}}
	res, err := GhHost{Gh: gh, Wait: func(time.Duration) {}}.HeadCI()
	if err != nil || !res.Green || res.Commit != "h1" {
		t.Fatalf("HeadCI = %+v, %v", res, err)
	}
}

// optivem/gh-optivem#363: a green head counts only when every workflow that
// failed on the merge commit has a successful, non-skipped run on it.
func TestStoryStage_GreenHeadNeedsTheFailedWorkflows(t *testing.T) {
	tests, code := StoryBranch("42", StoryTests), StoryBranch("42", StoryCode)
	prs := map[string]PR{
		tests: {Number: 3, URL: "u/3", State: "MERGED", Head: tests, Base: "main"},
		code:  {Number: 7, URL: "u/7", State: "MERGED", Head: code, Base: "main"},
	}
	red := CIResult{Green: false, Runs: 1, Commit: "m", Failed: []string{"acceptance (failure)"}, FailedWorkflows: []string{"acceptance"}}
	head := func(runs ...CIRun) CIResult {
		return CIResult{Green: true, Runs: len(runs), Commit: "h", Workflows: runs}
	}
	cases := []struct {
		name      string
		red       CIResult
		head      CIResult
		wantGreen bool
	}{
		{"same workflow green on head", red, head(CIRun{ID: 1, Workflow: "acceptance", Conclusion: "success"}), true},
		{"different workflow only", red, head(CIRun{ID: 1, Workflow: "commit", Conclusion: "success"}), false},
		{"all skipped", red, head(CIRun{ID: 1, Workflow: "acceptance", Conclusion: "skipped"}, CIRun{ID: 2, Workflow: "commit", Conclusion: "skipped"}), false},
		{"no failed names recorded", CIResult{Green: false, Runs: 1, Commit: "m"}, head(CIRun{ID: 1, Workflow: "commit", Conclusion: "skipped"}), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var log []string
			host := &headCIHost{ciByPR: &ciByPR{fakeHost: &fakeHost{prs: prs}, ci: map[int]CIResult{7: c.red}}, head: c.head}
			step := Step{Repo: &fakeRepo{branch: "main"}, Host: host, Logf: func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }}
			st, err := step.StoryStage("42")
			if err != nil || st.TrunkCI == nil {
				t.Fatalf("StoryStage = %+v, %v", st, err)
			}
			if c.wantGreen {
				if st.Stage != StageDone || !st.TrunkCI.Green {
					t.Fatalf("StoryStage = %+v; want done, green", st)
				}
				return
			}
			if st.Stage != StageCIFix || st.TrunkCI.Green {
				t.Fatalf("StoryStage = %+v; want ci-fix, red", st)
			}
			if !slices.ContainsFunc(log, func(l string) bool { return strings.Contains(l, "acceptance failed on the merge commit") }) {
				t.Errorf("log = %q, want a line naming the missing workflow", log)
			}
		})
	}
}

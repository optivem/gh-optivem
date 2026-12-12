package prstep

import (
	"errors"
	"slices"
	"testing"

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

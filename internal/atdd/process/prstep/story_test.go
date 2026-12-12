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

func (h commentHost) ReviewComments(number int) ([]string, error) { return h.comments[number], nil }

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
	got, err := newReviewComments([]byte(`{
		"commits":[{"committedDate":"2026-12-10T10:00:00Z"}],
		"comments":[{"body":"old","createdAt":"2026-12-10T09:00:00Z"},{"body":"new","createdAt":"2026-12-10T11:00:00Z"},{"body":" ","createdAt":"2026-12-10T12:00:00Z"}],
		"reviews":[{"body":"please fix","submittedAt":"2026-12-10T11:30:00Z"}]}`))
	if err != nil || !slices.Equal(got, []string{"new", "please fix"}) {
		t.Fatalf("newReviewComments = %q, %v", got, err)
	}
}

package tracker_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// fakeTracker is a no-op implementation that the compiler validates
// against the Tracker interface. Updates to the interface that break
// implementers will fail this file's build.
type fakeTracker struct{}

func (fakeTracker) FindIssue(context.Context, string) (tracker.Issue, error) {
	return tracker.Issue{}, nil
}
func (fakeTracker) SetStatus(context.Context, string, string) error     { return nil }
func (fakeTracker) Claim(context.Context, string, string, string) error { return nil }
func (fakeTracker) Verify(context.Context) error                        { return nil }
func (fakeTracker) Classify(context.Context, tracker.Issue) (string, bool, error) {
	return "", false, nil
}
func (fakeTracker) Subtypes(context.Context, tracker.Issue) ([]string, error) {
	return nil, nil
}
func (fakeTracker) ReadBody(context.Context, tracker.Issue) (string, error) {
	return "", nil
}
func (fakeTracker) CreateIssue(context.Context, string, tracker.NewIssue) (tracker.Issue, bool, error) {
	return tracker.Issue{}, false, nil
}
func (fakeTracker) LinkBlocker(context.Context, string, string) error      { return nil }
func (fakeTracker) WriteBody(context.Context, tracker.Issue, string) error { return nil }

// TestTrackerInterfaceContract is a compile-time assertion that
// fakeTracker satisfies tracker.Tracker. The runtime body never
// exercises the value; the assignment alone does the check.
func TestTrackerInterfaceContract(t *testing.T) {
	var _ tracker.Tracker = fakeTracker{}
}

// TestStatusAfterMerge pins the post-merge rule: green CI on trunk is
// Done, red CI sends the ticket back to Ready.
func TestStatusAfterMerge(t *testing.T) {
	if got := tracker.StatusAfterMerge(true); got != tracker.StatusDone {
		t.Errorf("StatusAfterMerge(true) = %q, want %q", got, tracker.StatusDone)
	}
	if got := tracker.StatusAfterMerge(false); got != tracker.StatusReady {
		t.Errorf("StatusAfterMerge(false) = %q, want %q", got, tracker.StatusReady)
	}
}

// TestCanonical pins the ten statuses (optivem/gh-optivem#389): each is
// accepted in any case, and the retired names are rejected with an error that
// names the canonical ones.
func TestCanonical(t *testing.T) {
	want := []string{"Backlog", "In Refinement", "Ready", "Tests In Progress", "Tests In Review",
		"Tests Approved", "Code In Progress", "Development Done", "In Acceptance", "Done"}
	if !slices.Equal(tracker.Statuses, want) {
		t.Fatalf("Statuses = %q, want %q", tracker.Statuses, want)
	}
	for _, s := range want {
		for _, in := range []string{s, strings.ToUpper(s), " " + strings.ToLower(s) + " "} {
			if got, err := tracker.Canonical(in); err != nil || got != s {
				t.Errorf("Canonical(%q) = %q, %v; want %q", in, got, err, s)
			}
		}
	}
	for _, old := range []string{"Todo", "In progress", "In review", "In review (tests)", "In review (code)", "tests", "code", ""} {
		_, err := tracker.Canonical(old)
		if !errors.Is(err, tracker.ErrUnknownStatus) {
			t.Errorf("Canonical(%q): want ErrUnknownStatus, got %v", old, err)
			continue
		}
		for _, s := range want {
			if !strings.Contains(err.Error(), `"`+s+`"`) {
				t.Errorf("Canonical(%q) error %q does not name %q", old, err, s)
			}
		}
	}
}

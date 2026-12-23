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

// TestCanonical pins the statuses of the story flow (optivem/gh-optivem#468):
// each is accepted in any case, and the retired and renamed names are rejected
// with an error that names the canonical ones.
func TestCanonical(t *testing.T) {
	want := []string{
		// queues and the statuses that hold a ticket between them
		"Backlog", "Selection In Review", "Selected",
		"Business Needs In Preparation", "Business Needs Prepared",
		"Business Needs In Discovery", "Business Needs Discovered",
		"Acceptance Criteria In Progress", "Acceptance Criteria Drafted",
		"Acceptance Criteria In Review", "Acceptance Criteria Approved",
		"Acceptance Tests In Progress", "Acceptance Tests Drafted",
		"Acceptance Tests In Review", "Acceptance Tests Blocked",
		"Acceptance Tests Fix In Progress", "Acceptance Tests Approved",
		"Design Drafted", "Design In Review", "Design Approved",
		"Code In Progress", "Code Blocked", "Code Fix In Progress",
		"Development Done", "In Acceptance Stage", "Acceptance Stage Passed",
		"In QA Stage", "QA Stage Passed", "In Production Stage", "Done",
	}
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
	// The old name of a status that was only renamed stays readable (#587).
	if got, err := tracker.Canonical(" acceptance criteria prepared "); err != nil || got != tracker.StatusBusinessNeedsPrepared {
		t.Errorf("Canonical(Acceptance Criteria Prepared) = %q, %v; want Business Needs Prepared", got, err)
	}
	for _, old := range []string{"Todo", "In progress", "In review", "In review (tests)", "In review (code)", "tests", "code", "",
		"Ready", "In Refinement", "Tests In Progress", "Tests In Review", "Tests Approved", "In Acceptance"} {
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

// TestRenamedStatuses pins the migration of an older board's statuses
// (optivem/gh-optivem#468): each old name maps to a canonical status, and the
// names the story flow keeps are not renamed.
func TestRenamedStatuses(t *testing.T) {
	want := map[string]string{
		"Ready":             "Acceptance Criteria Approved",
		"Tests In Progress": "Acceptance Tests In Progress",
		"Tests In Review":   "Acceptance Tests In Review",
		"Tests Approved":    "Acceptance Tests Approved",
		"In Acceptance":     "In Acceptance Stage",
		"In Refinement":     "Acceptance Criteria In Progress",

		"Acceptance Criteria Prepared": "Business Needs Prepared",
	}
	if len(tracker.RenamedStatuses) != len(want) {
		t.Fatalf("RenamedStatuses has %d entries, want %d", len(tracker.RenamedStatuses), len(want))
	}
	for _, r := range tracker.RenamedStatuses {
		if want[r.Old] != r.New {
			t.Errorf("%q -> %q, want %q", r.Old, r.New, want[r.Old])
		}
		if c, err := tracker.Canonical(r.New); err != nil || c != r.New {
			t.Errorf("%q is not canonical: %v", r.New, err)
		}
	}
}

func TestSlug(t *testing.T) {
	if got := tracker.Slug(" Acceptance Tests Fix In Progress "); got != "acceptance-tests-fix-in-progress" {
		t.Errorf("Slug = %q", got)
	}
}

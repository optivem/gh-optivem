package github

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// TestMigrateStatuses_MovesRenamedStatusLabels: an open issue at a status the
// story flow renamed (optivem/gh-optivem#468) is moved to the new status (its
// native status and label, the old label removed); other issues and pull
// requests are left alone, and a second run moves nothing.
func TestMigrateStatuses_MovesRenamedStatusLabels(t *testing.T) {
	const out = `{"number":42,"title":"a","html_url":"u/42","labels":[{"name":"P1"},{"name":"status:tests-in-review"}],"status":{"name":"In review"}}
{"number":43,"title":"pr","html_url":"u/43","pull_request":{"url":"x"},"labels":[{"name":"status:ready"}]}
{"number":44,"title":"b","html_url":"u/44","labels":[{"name":"status:code-in-progress"}],"status":{"name":"In progress"}}
{"number":45,"title":"c","html_url":"u/45","labels":[],"status":{"name":"Backlog"}}
`
	gh := newFakeRunner(t)
	gh.on(listArgs, []byte(out), nil)
	gh.on(patchStatusArgs("In review"), issueJSON(42, "P1", "status:tests-in-review"), nil)
	gh.on(addLabelArgs("status:acceptance-tests-in-review"), []byte(`{}`), nil)
	gh.on(removeLabelArgs("status:tests-in-review"), []byte(`{}`), nil)
	var msg strings.Builder
	n, err := mustNew(t, repoURL, gh).MigrateStatuses(context.Background(), &msg)
	if err != nil || n != 1 {
		t.Fatalf("MigrateStatuses = %d, %v; want 1 moved", n, err)
	}
	want := [][]string{listArgs, patchStatusArgs("In review"), addLabelArgs("status:acceptance-tests-in-review"), removeLabelArgs("status:tests-in-review")}
	if len(gh.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", gh.calls, want)
	}
	for i := range want {
		if joinArgs(gh.calls[i]) != joinArgs(want[i]) {
			t.Errorf("call %d = %v, want %v", i, gh.calls[i], want[i])
		}
	}
	if !strings.Contains(msg.String(), "optivem/shop#42: status:tests-in-review -> Acceptance Tests In Review") {
		t.Errorf("message = %q", msg.String())
	}

	// A second run finds only migrated issues and moves none.
	again := newFakeRunner(t)
	again.on(listArgs, []byte(`{"number":42,"title":"a","html_url":"u/42","labels":[{"name":"status:acceptance-tests-in-review"}]}`+"\n"), nil)
	if n, err := mustNew(t, repoURL, again).MigrateStatuses(context.Background(), &msg); err != nil || n != 0 || len(again.calls) != 1 {
		t.Errorf("second run = %d, %v, calls %v; want nothing moved", n, err, again.calls)
	}
}

// Acceptance Criteria Drafted is a live status again (optivem/gh-optivem#587),
// so a ticket there is not moved.
func TestMigrateStatuses_DraftedCriteriaStay(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(listArgs, []byte(`{"number":42,"title":"a","html_url":"u/42","labels":[{"name":"status:acceptance-criteria-drafted"}]}`+"\n"), nil)
	if n, err := mustNew(t, repoURL, gh).MigrateStatuses(context.Background(), &strings.Builder{}); err != nil || n != 0 || len(gh.calls) != 1 {
		t.Errorf("MigrateStatuses = %d, %v, calls %v; want nothing moved", n, err, gh.calls)
	}
}

// Every renamed status's old label is migrated to its new status.
func TestMigrateStatuses_EveryRenamedStatus(t *testing.T) {
	for _, r := range tracker.RenamedStatuses {
		old := StatusLabelPrefix + tracker.Slug(r.Old)
		native, label, err := StatusMapping(r.New)
		if err != nil {
			t.Fatal(err)
		}
		gh := newFakeRunner(t)
		gh.on(listArgs, []byte(`{"number":42,"title":"a","html_url":"u/42","labels":[{"name":"`+old+`"}]}`+"\n"), nil)
		gh.on(patchStatusArgs(native), issueJSON(42, old), nil)
		gh.on(addLabelArgs(label), []byte(`{}`), nil)
		gh.on(removeLabelArgs(old), []byte(`{}`), nil)
		if n, err := mustNew(t, repoURL, gh).MigrateStatuses(context.Background(), &strings.Builder{}); err != nil || n != 1 {
			t.Errorf("%s: MigrateStatuses = %d, %v; want 1 moved", r.Old, n, err)
		}
	}
}

// A ticket still at an old label is not read as any status: a claim fails
// and points at the migration.
func TestClaim_RenamedStatusLabelPointsAtTheMigration(t *testing.T) {
	gh := claimRunner(t, issueJSON(42, "status:ready"))
	err := mustNew(t, repoURL, gh).Claim(context.Background(), "optivem/shop#42", tracker.StatusAcceptanceCriteriaApproved, tracker.StatusAcceptanceTestsInProgress)
	if err == nil || errors.Is(err, tracker.ErrClaimLost) || !strings.Contains(err.Error(), "gh optivem migrate statuses") {
		t.Fatalf("err = %v, want the migration hint", err)
	}
}

// A failed listing is an error, never "nothing to migrate".
func TestMigrateStatuses_ListFailureFailsLoudly(t *testing.T) {
	gh := newFakeRunner(t)
	gh.on(listArgs, nil, errors.New("HTTP 403"))
	if _, err := mustNew(t, repoURL, gh).MigrateStatuses(context.Background(), &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want the listing failure", err)
	}
}

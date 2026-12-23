package github

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

var listArgs = []string{"api", "-H", apiVersionHeader, "--paginate",
	"repos/optivem/shop/issues?state=open&sort=created&direction=asc&per_page=100", "--jq", ".[]"}

// listOut has one open issue per labelled status (the label decides, whatever
// the native status), a pull request, an issue in native Backlog with no
// label and one with no status at all.
const listOut = `{"number":3,"title":"a","html_url":"https://github.com/optivem/shop/issues/3","labels":[{"name":"status:acceptance-criteria-approved"}],"status":{"name":"Todo"}}
{"number":4,"title":"pr","html_url":"https://github.com/optivem/shop/pull/4","pull_request":{"url":"x"},"labels":[{"name":"status:acceptance-criteria-approved"}],"status":{"name":"Todo"}}
{"number":5,"title":"b","html_url":"https://github.com/optivem/shop/issues/5","labels":[{"name":"P1"},{"name":"status:acceptance-tests-in-review"}],"status":{"name":"In review"}}
{"number":6,"title":"c","html_url":"https://github.com/optivem/shop/issues/6","labels":[{"name":"status:development-done"}],"status":{"name":"In progress"}}
{"number":8,"title":"e","html_url":"https://github.com/optivem/shop/issues/8","labels":[{"name":"status:acceptance-criteria-in-progress"}],"status":{"name":"In progress"}}
{"number":9,"title":"f","html_url":"https://github.com/optivem/shop/issues/9","labels":[{"name":"status:acceptance-tests-in-progress"}],"status":{"name":"In progress"}}
{"number":10,"title":"g","html_url":"https://github.com/optivem/shop/issues/10","labels":[{"name":"status:acceptance-tests-approved"}],"status":{"name":"Todo"}}
{"number":11,"title":"h","html_url":"https://github.com/optivem/shop/issues/11","labels":[{"name":"status:code-in-progress"}],"status":{"name":"In progress"}}
{"number":12,"title":"i","html_url":"https://github.com/optivem/shop/issues/12","labels":[{"name":"status:in-acceptance-stage"}],"status":{"name":"In progress"}}
{"number":13,"title":"j","html_url":"https://github.com/optivem/shop/issues/13","labels":[],"status":{"name":"Backlog"}}
{"number":7,"title":"d","html_url":"https://github.com/optivem/shop/issues/7","labels":[]}
`

func TestListByStatus_ReadsTheStatusLabel(t *testing.T) {
	f := newFakeRunner(t)
	f.on(listArgs, []byte(listOut), nil)
	tr, err := New(repoURL, f)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		tracker.StatusBacklog:                      {"13"},
		tracker.StatusAcceptanceCriteriaInProgress: {"8"},
		tracker.StatusReady:                        {"3"},
		tracker.StatusTestsInProgress:              {"9"},
		tracker.StatusTestsInReview:                {"5"},
		tracker.StatusTestsApproved:                {"10"},
		tracker.StatusCodeInProgress:               {"11"},
		tracker.StatusDevelopmentDone:              {"6"},
		tracker.StatusInAcceptance:                 {"12"},
		tracker.StatusDone:                         nil,
	}
	// Every other status lists nothing.
	for _, status := range tracker.Statuses {
		want := cases[status]
		got, err := tr.ListByStatus(context.Background(), status)
		if err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		var ids []string
		for _, i := range got {
			ids = append(ids, i.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s: got %v, want %v", status, ids, want)
		}
	}
	if got, _ := tr.ListByStatus(context.Background(), tracker.StatusReady); got[0].Handle != "optivem/shop#3" {
		t.Errorf("handle = %q, want optivem/shop#3", got[0].Handle)
	}
}

func TestListByStatus_FailedListingIsAnError(t *testing.T) {
	f := newFakeRunner(t)
	f.on(listArgs, nil, errors.New("HTTP 403"))
	tr, _ := New(repoURL, f)
	if _, err := tr.ListByStatus(context.Background(), tracker.StatusReady); err == nil {
		t.Fatal("want an error for a failed listing, got an empty queue")
	}
}

func TestListByStatus_UnknownStatus(t *testing.T) {
	tr, _ := New(repoURL, newFakeRunner(t))
	for _, s := range []string{"Shipped", "Todo", "In review (tests)", "In review (code)"} {
		if _, err := tr.ListByStatus(context.Background(), s); !errors.Is(err, ErrUnknownStatus) {
			t.Fatalf("%q: err = %v, want ErrUnknownStatus", s, err)
		}
	}
}

var regressionArgs = []string{"api", "-H", apiVersionHeader, "--paginate",
	"repos/optivem/shop/issues?state=open&labels=regression&sort=created&direction=asc&per_page=100", "--jq", ".[]"}

// Open regression bugs: the labelled open issues, never a pull request, none
// when the listing is empty, and an error (never "none open") when it fails
// (optivem/gh-optivem#395).
func TestOpenRegressions(t *testing.T) {
	out := `{"number":21,"title":"Regression: shouldA","html_url":"https://github.com/optivem/shop/issues/21","labels":[{"name":"regression"},{"name":"P0"}]}
{"number":22,"title":"pr","html_url":"https://github.com/optivem/shop/pull/22","pull_request":{"url":"x"},"labels":[{"name":"regression"}]}
`
	f := newFakeRunner(t)
	f.on(regressionArgs, []byte(out), nil)
	tr, _ := New(repoURL, f)
	got, err := tr.OpenRegressions(context.Background())
	if err != nil || len(got) != 1 || got[0].Handle != "optivem/shop#21" || got[0].Title != "Regression: shouldA" {
		t.Fatalf("OpenRegressions = %v, %v; want only optivem/shop#21", got, err)
	}

	f = newFakeRunner(t)
	f.on(regressionArgs, nil, nil)
	tr, _ = New(repoURL, f)
	if got, err := tr.OpenRegressions(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("none open: got %v, %v", got, err)
	}

	f = newFakeRunner(t)
	f.on(regressionArgs, nil, errors.New("HTTP 403"))
	tr, _ = New(repoURL, f)
	if _, err := tr.OpenRegressions(context.Background()); err == nil {
		t.Error("a failed listing must be an error, not none open")
	}
}

// TestListByStatus_OrdersByPriorityThenOldest: P0 first, an unlabelled issue
// counts as P2, and within a priority the listing's oldest-first order stays.
func TestListByStatus_OrdersByPriorityThenOldest(t *testing.T) {
	const out = `{"number":1,"title":"a","html_url":"u/1","labels":[{"name":"P3"},{"name":"status:acceptance-criteria-approved"}]}
{"number":2,"title":"b","html_url":"u/2","labels":[{"name":"status:acceptance-criteria-approved"}]}
{"number":3,"title":"c","html_url":"u/3","labels":[{"name":"status:acceptance-criteria-approved"},{"name":"P0"}]}
{"number":4,"title":"d","html_url":"u/4","labels":[{"name":"P2"},{"name":"status:acceptance-criteria-approved"}]}
{"number":5,"title":"e","html_url":"u/5","labels":[{"name":"P1"},{"name":"status:acceptance-criteria-approved"}]}
{"number":6,"title":"f","html_url":"u/6","labels":[{"name":"P0"},{"name":"status:acceptance-criteria-approved"}]}
`
	f := newFakeRunner(t)
	f.on(listArgs, []byte(out), nil)
	tr, err := New(repoURL, f)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tr.ListByStatus(context.Background(), tracker.StatusReady)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, i := range got {
		ids = append(ids, i.ID)
	}
	if want := []string{"3", "6", "5", "2", "4", "1"}; !slices.Equal(ids, want) {
		t.Errorf("order = %v, want %v", ids, want)
	}
}

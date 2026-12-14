package github

import (
	"context"
	"errors"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

var listArgs = []string{"api", "-H", apiVersionHeader, "--paginate",
	"repos/optivem/shop/issues?state=open&sort=created&direction=asc&per_page=100", "--jq", ".[]"}

const listOut = `{"number":3,"title":"a","html_url":"https://github.com/optivem/shop/issues/3","labels":[],"status":{"name":"Todo"}}
{"number":4,"title":"pr","html_url":"https://github.com/optivem/shop/pull/4","pull_request":{"url":"x"},"labels":[],"status":{"name":"Todo"}}
{"number":5,"title":"b","html_url":"https://github.com/optivem/shop/issues/5","labels":[{"name":"tests"}],"status":{"name":"In review"}}
{"number":6,"title":"c","html_url":"https://github.com/optivem/shop/issues/6","labels":[{"name":"code"}],"status":{"name":"In review"}}
{"number":7,"title":"d","html_url":"https://github.com/optivem/shop/issues/7","labels":[]}
`

func TestListByStatus_FiltersByNativeStatusAndReviewLabel(t *testing.T) {
	f := newFakeRunner(t)
	f.on(listArgs, []byte(listOut), nil)
	tr, err := New(repoURL, f)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		tracker.StatusTodo:          {"3"},
		tracker.StatusInReviewTests: {"5"},
		tracker.StatusInReviewCode:  {"6"},
		tracker.StatusDone:          nil,
	}
	for status, want := range cases {
		got, err := tr.ListByStatus(context.Background(), status)
		if err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		var ids []string
		for _, i := range got {
			ids = append(ids, i.ID)
		}
		if len(ids) != len(want) || (len(want) > 0 && ids[0] != want[0]) {
			t.Errorf("%s: got %v, want %v", status, ids, want)
		}
	}
	if got, _ := tr.ListByStatus(context.Background(), tracker.StatusTodo); got[0].Handle != "optivem/shop#3" {
		t.Errorf("handle = %q, want optivem/shop#3", got[0].Handle)
	}
}

func TestListByStatus_FailedListingIsAnError(t *testing.T) {
	f := newFakeRunner(t)
	f.on(listArgs, nil, errors.New("HTTP 403"))
	tr, _ := New(repoURL, f)
	if _, err := tr.ListByStatus(context.Background(), tracker.StatusTodo); err == nil {
		t.Fatal("want an error for a failed listing, got an empty queue")
	}
}

func TestListByStatus_UnknownStatus(t *testing.T) {
	tr, _ := New(repoURL, newFakeRunner(t))
	if _, err := tr.ListByStatus(context.Background(), "Shipped"); !errors.Is(err, ErrUnknownStatus) {
		t.Fatalf("err = %v, want ErrUnknownStatus", err)
	}
}

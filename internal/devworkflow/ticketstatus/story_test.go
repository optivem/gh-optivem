package ticketstatus

import (
	"context"
	"errors"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

func TestStoryStatus(t *testing.T) {
	if s, err := StoryStatus([]string{"bug", "status:development-done"}); err != nil || s != StatusDevelopmentDone {
		t.Fatalf("got %q, %v", s, err)
	}
	if s, err := StoryStatus([]string{"bug"}); err != nil || s != "" {
		t.Fatalf("no status label: got %q, %v", s, err)
	}
	if _, err := StoryStatus([]string{"status:nope"}); err == nil {
		t.Fatal("unknown label must fail")
	}
	if _, err := StoryStatus([]string{"status:acceptance-criteria-approved", "status:in-acceptance-stage"}); err == nil {
		t.Fatal("two labels must fail")
	}
}

func TestRecordedTestsAndCountAcceptanceFailed(t *testing.T) {
	cs := []tracker.Comment{
		{Body: "Acceptance failed: http://run/1"},
		{Body: tracker.FormatStoryTests("#5", "abc", []string{"shouldA", "shouldB"})},
		{Body: "  Acceptance failed: http://run/2\n\nThis story's acceptance tests failed"},
		{Body: "nice"},
	}
	names, ok := RecordedTests(cs)
	if !ok || len(names) != 2 || names[1] != "shouldB" {
		t.Fatalf("got %v %v", names, ok)
	}
	if n := CountAcceptanceFailed(cs); n != 2 {
		t.Fatalf("count %d", n)
	}
	if _, ok := RecordedTests(cs[:1]); ok {
		t.Fatal("no Story tests comment")
	}
}

func TestEnsureLabel(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("repos/o/r/labels/P0", "{}", nil)
	if err := EnsureLabel(context.Background(), gh, "o/r", "P0", "b60205", "d"); err != nil || gh.called("-X POST") {
		t.Fatalf("existing label: %v %v", err, gh.calls)
	}
	gh = &fakeGh{t: t}
	gh.on("-X POST repos/o/r/labels", "{}", nil)
	gh.on("repos/o/r/labels/regression", "", errors.New("gh api: HTTP 404: Not Found"))
	if err := EnsureLabel(context.Background(), gh, "o/r", "regression", "b60205", "d"); err != nil || !gh.called("-X POST repos/o/r/labels -f name=regression") {
		t.Fatalf("missing label: %v %v", err, gh.calls)
	}
	gh = &fakeGh{t: t}
	gh.on("repos/o/r/labels/x", "", errors.New("gh api: HTTP 403"))
	if err := EnsureLabel(context.Background(), gh, "o/r", "x", "b60205", "d"); err == nil {
		t.Fatal("403 must fail")
	}
}

func TestCreateIssue(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("-X POST repos/o/r/issues", `{"number":42}`, nil)
	ref, err := CreateIssue(context.Background(), gh, "o/r", NewIssue{Title: "T", Body: "B", Type: "Bug", Labels: []string{"regression", "P0"}})
	if err != nil || ref != (Ref{"o", "r", 42}) || !gh.called("-f type=Bug -f labels[]=regression -f labels[]=P0") {
		t.Fatalf("got %v %v %v", ref, err, gh.calls)
	}
	gh = &fakeGh{t: t}
	gh.on("-X POST repos/o/r/issues", `{}`, nil)
	if _, err := CreateIssue(context.Background(), gh, "o/r", NewIssue{Title: "T"}); err == nil {
		t.Fatal("no number must fail")
	}
}

func TestListOpenInStatusFailsLoudly(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("issues?state=open", "", errors.New("gh api: HTTP 502"))
	if _, err := ListOpenInStatus(context.Background(), gh, "o/r", StatusInAcceptance); err == nil {
		t.Fatal("a failed listing is never an empty list")
	}
	gh = &fakeGh{t: t}
	gh.on("issues?state=open", `{"number":3,"labels":[{"name":"status:in-acceptance-stage"}]}`+"\n"+`{"number":4,"labels":[{"name":"status:acceptance-criteria-approved"}]}`, nil)
	refs, err := ListOpenInStatus(context.Background(), gh, "o/r", StatusInAcceptance)
	if err != nil || len(refs) != 1 || refs[0] != (Ref{"o", "r", 3}) {
		t.Fatalf("got %v %v", refs, err)
	}
}

// A re-run attempt keeps its run (optivem/gh-optivem#400): failures count by
// distinct run URL, attempts and a trailing slash aside.
func TestAcceptanceFailedRuns_DistinctRunURLs(t *testing.T) {
	cs := []tracker.Comment{
		{Body: "Acceptance failed: https://github.com/o/r/actions/runs/7\n\nfailed"},
		{Body: "Acceptance failed: https://github.com/o/r/actions/runs/7/attempts/2"},
		{Body: "Acceptance failed: https://github.com/o/r/actions/runs/7/"},
		{Body: "Acceptance failed: https://github.com/o/r/actions/runs/8"},
		{Body: "Acceptance passed: https://github.com/o/r/actions/runs/9"},
	}
	if n := CountAcceptanceFailed(cs); n != 2 {
		t.Errorf("count = %d, want 2 distinct runs", n)
	}
	if !AcceptanceFailedFor(cs, "https://github.com/o/r/actions/runs/7/attempts/3") || AcceptanceFailedFor(cs, "https://github.com/o/r/actions/runs/9") {
		t.Error("AcceptanceFailedFor: want run 7 recorded (any attempt), run 9 not")
	}
}

// The regression Bug already open for a run is found by its body's run URL
// (optivem/gh-optivem#400); a pull request, an unlabelled issue or another
// run's Bug is not it, and a failed listing is an error, never "none".
func TestOpenRegressionForRun(t *testing.T) {
	gh := &fakeGh{t: t}
	gh.on("issues?state=open", `{"number":3,"labels":[{"name":"regression"}],"body":"The acceptance run http://run/6 failed on tests"}`+"\n"+
		`{"number":4,"labels":[{"name":"regression"}],"pull_request":{},"body":"The acceptance run http://run/7 failed"}`+"\n"+
		`{"number":5,"labels":[{"name":"bug"}],"body":"The acceptance run http://run/7 failed"}`+"\n"+
		`{"number":6,"labels":[{"name":"regression"}],"body":"The acceptance run http://run/7 failed on tests"}`, nil)
	ref, found, err := OpenRegressionForRun(context.Background(), gh, "o/r", "http://run/7/attempts/2")
	if err != nil || !found || ref != (Ref{"o", "r", 6}) {
		t.Errorf("run 7 = %v %v %v, want o/r#6", ref, found, err)
	}
	if _, found, err := OpenRegressionForRun(context.Background(), gh, "o/r", "http://run/8"); err != nil || found {
		t.Errorf("run 8 = %v %v, want none", found, err)
	}
	gh = &fakeGh{t: t}
	gh.on("issues?state=open", "", errors.New("gh api: HTTP 502"))
	if _, _, err := OpenRegressionForRun(context.Background(), gh, "o/r", "http://run/7"); err == nil {
		t.Error("a failed listing must be an error")
	}
}

// Every ticket's recorded tests come from one listing of the repo's comments:
// the first Story tests comment of each ticket, and a failed or unparseable
// listing is an error, never "none" (optivem/gh-optivem#559).
func TestAllRecordedTests(t *testing.T) {
	comment := func(n, test string) string {
		return `{"issue_url":"https://api.github.com/repos/o/r/issues/` + n + `","body":"### Story tests\n\n` + "```text" + `\n` + test + `\n` + "```" + `\n"}`
	}
	gh := &fakeGh{t: t}
	gh.on("repos/o/r/issues/comments?", comment("12", "a.Cart#adds")+"\n"+comment("3", "pays")+"\n"+comment("12", "a.Cart#later")+"\n"+
		`{"issue_url":"https://api.github.com/repos/o/r/issues/4","body":"see ### Story tests"}`, nil)
	got, err := AllRecordedTests(context.Background(), gh, "o/r")
	if err != nil || len(got) != 2 || got[0].Ref != (Ref{"o", "r", 3}) || got[1].Ref != (Ref{"o", "r", 12}) || len(got[1].Tests) != 1 {
		t.Fatalf("got %+v %v", got, err)
	}
	for _, tc := range []struct {
		of                 TicketTests
		test               FailedTest
		matches, qualified bool
	}{
		{got[1], FailedTest{Classname: "a.Cart", Name: "adds"}, true, true},
		{got[1], FailedTest{Classname: "a.Other", Name: "adds"}, false, false},
		{got[0], FailedTest{Classname: "a.Any", Name: "pays"}, true, false},
	} {
		if m, q := tc.of.Records(tc.test); m != tc.matches || q != tc.qualified {
			t.Errorf("%v records %v = %v %v", tc.of, tc.test, m, q)
		}
	}
	for _, bad := range []struct {
		out string
		err error
	}{{"", errors.New("gh api: HTTP 502")}, {"not json", nil}} {
		gh = &fakeGh{t: t}
		gh.on("repos/o/r/issues/comments?", bad.out, bad.err)
		if got, err := AllRecordedTests(context.Background(), gh, "o/r"); err == nil {
			t.Errorf("%+v: want an error, got %v", bad, got)
		}
	}
}

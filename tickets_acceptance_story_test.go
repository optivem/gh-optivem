package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"
)

// Stories in batches (optivem/gh-optivem#394): a stateful fake GitHub with
// issues, their labels and comments, and the repo's labels.

type fakeStory struct {
	labels   []string
	closed   bool
	comments []string
	body     string
	parent   int
}

type storyGh struct {
	issues     map[int]*fakeStory
	repoLabels map[string]bool
	fail       map[string]error // substring of argv -> error
	calls      []string
	created    []string // argv of each filed issue
}

var issueNumRE = regexp.MustCompile(`issues/(\d+)`)

func (f *storyGh) issue(line string) (int, *fakeStory) {
	m := issueNumRE.FindStringSubmatch(line)
	if m == nil {
		return 0, nil
	}
	n, _ := strconv.Atoi(m[1])
	return n, f.issues[n]
}

func (f *storyGh) json(n int, s *fakeStory) []byte {
	labels := []map[string]string{}
	for _, l := range s.labels {
		labels = append(labels, map[string]string{"name": l})
	}
	state := "open"
	if s.closed {
		state = "closed"
	}
	b, _ := json.Marshal(map[string]any{"number": n, "title": "t", "state": state, "labels": labels, "body": s.body, "repository_url": "https://api.github.com/repos/o/r"})
	return b
}

func argValue(args []string, prefix string) string {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return strings.TrimPrefix(a, prefix)
		}
	}
	return ""
}

func (f *storyGh) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for sub, err := range f.fail {
		if strings.Contains(line, sub) {
			return nil, err
		}
	}
	post := strings.Contains(line, "-X POST")
	switch {
	case strings.Contains(line, "issues?state=open"):
		var lines []string
		for n := 1; n <= 200; n++ {
			if s := f.issues[n]; s != nil && !s.closed {
				lines = append(lines, string(f.json(n, s)))
			}
		}
		return []byte(strings.Join(lines, "\n")), nil
	case post && strings.HasSuffix(args[3], "/issues"):
		f.created = append(f.created, line)
		n := 100 + len(f.created)
		f.issues[n] = &fakeStory{body: argValue(args, "body=")}
		for _, a := range args {
			if l, ok := strings.CutPrefix(a, "labels[]="); ok {
				f.issues[n].labels = append(f.issues[n].labels, l)
			}
		}
		return []byte(fmt.Sprintf(`{"number":%d}`, n)), nil
	case post && strings.HasSuffix(args[3], "/labels") && !strings.Contains(args[3], "issues/"):
		f.repoLabels[argValue(args, "name=")] = true
		return []byte(`{}`), nil
	case strings.Contains(line, "repos/o/r/labels/"):
		if f.repoLabels[line[strings.LastIndex(line, "/")+1:]] {
			return []byte(`{}`), nil
		}
		return nil, errors.New("gh api: HTTP 404: Not Found")
	}
	if strings.Contains(line, "repos/o/r/issues/comments?") {
		var lines []string
		for n := 1; n <= 200; n++ {
			if s := f.issues[n]; s != nil {
				for _, c := range s.comments {
					b, _ := json.Marshal(map[string]any{"issue_url": fmt.Sprintf("https://api.github.com/repos/o/r/issues/%d", n), "body": c})
					lines = append(lines, string(b))
				}
			}
		}
		return []byte(strings.Join(lines, "\n")), nil
	}
	n, s := f.issue(line)
	if s == nil {
		return nil, errors.New("gh api: HTTP 404: Not Found")
	}
	switch {
	case strings.HasSuffix(line, "/parent"):
		if s.parent == 0 {
			return nil, errors.New("gh api: HTTP 404: Not Found")
		}
		return f.json(s.parent, f.issues[s.parent]), nil
	case strings.Contains(line, "/sub_issues"):
		var lines []string
		for i := 1; i <= 200; i++ {
			if sub := f.issues[i]; sub != nil && sub.parent == n {
				lines = append(lines, string(f.json(i, sub)))
			}
		}
		return []byte(strings.Join(lines, "\n")), nil
	case strings.Contains(line, "/comments") && post:
		s.comments = append(s.comments, argValue(args, "body="))
		return []byte(`{"id":1}`), nil
	case strings.Contains(line, "/comments"):
		var lines []string
		for i, c := range s.comments {
			b, _ := json.Marshal(map[string]any{"id": i + 1, "body": c, "created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z"})
			lines = append(lines, string(b))
		}
		return []byte(strings.Join(lines, "\n")), nil
	case post && strings.Contains(line, "/labels"):
		l := argValue(args, "labels[]=")
		if !slices.Contains(s.labels, l) {
			s.labels = append(s.labels, l)
		}
		return []byte(`[]`), nil
	case strings.Contains(line, "-X DELETE"):
		l := line[strings.LastIndex(line, "/")+1:]
		s.labels = slices.DeleteFunc(s.labels, func(x string) bool { return x == l })
		return []byte(`[]`), nil
	case strings.Contains(line, "state=closed"):
		s.closed = true
	case strings.Contains(line, "state=open"):
		s.closed = false
	}
	return f.json(n, s), nil
}

func (f *storyGh) status(t *testing.T, n int) string {
	t.Helper()
	var labels []string
	for _, l := range f.issues[n].labels {
		if strings.HasPrefix(l, "status:") {
			labels = append(labels, l)
		}
	}
	return strings.Join(labels, ",")
}

func (f *storyGh) hasLabel(n int, l string) bool { return slices.Contains(f.issues[n].labels, l) }

func storyTests(names ...string) string { return tracker.FormatStoryTests("#x", "abc", names) }

func storyDeps(msgs []string, gh *storyGh) (*acceptanceDeps, *bytes.Buffer) {
	var out bytes.Buffer
	if gh.repoLabels == nil {
		gh.repoLabels = map[string]bool{}
	}
	return &acceptanceDeps{
		gh: gh, repo: "o/r", out: &out,
		commitMessages: func(string) ([]string, error) { return msgs, nil },
		previousRunSHA: func(string, string) (string, error) { return "", nil },
		branch:         "main",
		commitExists:   func(string) bool { return true },
		shallow:        func() (bool, error) { return false, nil },
	}, &out
}

func junitDir(name string) string {
	return filepath.Join("internal", "devworkflow", "ticketstatus", "testdata", "junit", name)
}

func TestAcceptanceStartMovesDevelopmentDoneStoriesOnly(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:development-done"}},
		2: {labels: []string{"status:acceptance-tests-in-review"}}, // its tests' commit is in the range
		3: {labels: []string{"status:in-acceptance-stage"}},        // from an earlier run, commit older than --since
		4: {},                                                      // a plain ticket: as before
	}}
	d, out := storyDeps([]string{"Code (#1)", "Tests (#2)", "Fix (#4)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{1: "status:in-acceptance-stage", 2: "status:acceptance-tests-in-review", 3: "status:in-acceptance-stage", 4: "status:in-acceptance-stage"} {
		if got := gh.status(t, n); got != want {
			t.Errorf("#%d: %q, want %q", n, got, want)
		}
	}
	for _, want := range []string{"o/r#1 -> In Acceptance", "o/r#2 is Acceptance Tests In Review, not Development Done: skipped", "o/r#3 is still In Acceptance from an earlier run", "o/r#3 is already In Acceptance", "o/r#4 -> In Acceptance"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("out lacks %q:\n%s", want, out.String())
		}
	}
}

func TestAcceptancePassClosesTheVersionWithItsLastStory(t *testing.T) {
	for name, tc := range map[string]struct {
		fail   map[string]error
		other  bool // another story is still open
		closed bool
		want   string
	}{
		"the last stories": {closed: true, want: "o/r#9 closed: every story of this use case version is done"},
		"one is open":      {other: true, want: "o/r#2 -> Done"},
		"it can't close":   {fail: map[string]error{"issues/9 -f state=closed": errors.New("HTTP 403")}, want: "warning: o/r#2 is closed, but the epic of its use case version could not be checked or closed"},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &storyGh{fail: tc.fail, issues: map[int]*fakeStory{
				1: {labels: []string{"status:in-acceptance-stage"}, parent: 9},
				2: {labels: []string{"status:in-acceptance-stage"}, parent: 9},
				3: {closed: !tc.other, parent: 9},
				9: {labels: []string{"epic", "use-case-version"}},
			}}
			d, out := storyDeps([]string{"Code (#1)", "Code (#2)"}, gh)
			if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "http://run/1"}); err != nil {
				t.Fatal(err)
			}
			if !gh.issues[1].closed || !gh.issues[2].closed || gh.issues[9].closed != tc.closed || !strings.Contains(out.String(), tc.want) {
				t.Errorf("epic closed: %v\n%s", gh.issues[9].closed, out)
			}
			if strings.Count(out.String(), "o/r#9 closed") > 1 {
				t.Errorf("closed twice:\n%s", out)
			}
		})
	}
}

func TestAcceptancePassMovesInAcceptanceStoriesToDone(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}},
		2: {labels: []string{"status:code-in-progress"}},
		3: {labels: []string{"status:in-acceptance-stage"}}, // older than --since
	}}
	d, _ := storyDeps([]string{"Code (#1)", "(#2)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "http://run/9"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 3} {
		s := gh.issues[n]
		if gh.status(t, n) != "" || !s.closed || !slices.Contains(s.comments, "Acceptance passed: http://run/9") {
			t.Errorf("#%d: %+v", n, s)
		}
	}
	if gh.status(t, 2) != "status:code-in-progress" || gh.issues[2].closed || len(gh.issues[2].comments) != 0 {
		t.Errorf("#2 must not move: %+v", gh.issues[2])
	}
}

func TestAcceptanceFailSendsBackOnlyTheStoryWhoseTestFailed(t *testing.T) {
	for _, lang := range []struct{ dir, failing, passing string }{
		{"java", "shouldRejectInvalidQuantity", "shouldCancelOrder"},
		{"dotnet", "ShouldApplyDiscount", "ShouldShipOrder"},
		{"playwright", "should place an order (guest)", "should cancel an order"},
	} {
		t.Run(lang.dir, func(t *testing.T) {
			gh := &storyGh{issues: map[int]*fakeStory{
				1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests(lang.failing, "other")}},
				2: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests(lang.passing)}},
			}}
			// Every other failing test in the fixture is on a story's list, so no regression.
			others := map[string][]string{"java": {"shouldPlaceOrder"}, "dotnet": {"ShouldRefundOrder"}}[lang.dir]
			if others != nil {
				gh.issues[3] = &fakeStory{labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests(others...)}}
			}
			d, out := storyDeps([]string{"Code (#1)", "Code (#2)"}, gh)
			if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/7", Results: junitDir(lang.dir)}); err != nil {
				t.Fatal(err)
			}
			if gh.status(t, 1) != "status:code-in-progress" {
				t.Errorf("#1 status %q", gh.status(t, 1))
			}
			last := gh.issues[1].comments[len(gh.issues[1].comments)-1]
			if !strings.HasPrefix(last, "Acceptance failed: http://run/7") || !strings.Contains(last, lang.failing) || gh.hasLabel(1, "human") {
				t.Errorf("#1 comment %q labels %v", last, gh.issues[1].labels)
			}
			if gh.status(t, 2) != "status:in-acceptance-stage" || len(gh.issues[2].comments) != 1 {
				t.Errorf("#2 must stay In Acceptance: %+v", gh.issues[2])
			}
			if len(gh.created) != 0 {
				t.Errorf("no regression expected: %v", gh.created)
			}
			if !strings.Contains(out.String(), "o/r#2 stays In Acceptance") {
				t.Errorf("out %s", out.String())
			}
		})
	}
}

func TestAcceptanceFailSecondSendBackGetsHumanLabel(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("shouldPlaceOrder", "shouldRejectInvalidQuantity"), "Acceptance failed: http://run/1\n\nThis story's acceptance tests failed"}},
	}}
	d, _ := storyDeps(nil, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/2", Results: junitDir("java")}); err != nil {
		t.Fatal(err)
	}
	if gh.status(t, 1) != "status:code-in-progress" || !gh.hasLabel(1, "human") || !gh.repoLabels["human"] {
		t.Errorf("#1: %+v repo labels %v", gh.issues[1], gh.repoLabels)
	}
}

func TestAcceptanceFailFilesOneRegressionForUnownedTests(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("ShouldApplyDiscount")}},
	}, repoLabels: map[string]bool{"P0": true}}
	d, out := storyDeps([]string{"(#1)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/3", Results: junitDir("dotnet")}); err != nil {
		t.Fatal(err)
	}
	if len(gh.created) != 1 {
		t.Fatalf("want one regression ticket, got %v", gh.created)
	}
	c := gh.created[0]
	if !strings.Contains(c, "title=Regression: Shop.AcceptanceTests.OrderTests.ShouldRefundOrder") || !strings.Contains(c, "type=Bug") ||
		!strings.Contains(c, "labels[]=regression") || !strings.Contains(c, "labels[]=P0") || !strings.Contains(c, "http://run/3") || strings.Contains(c, "ShouldApplyDiscount") {
		t.Errorf("filed %q", c)
	}
	if !gh.repoLabels["regression"] || gh.status(t, 101) != "status:acceptance-criteria-approved" {
		t.Errorf("label created %v, bug status %q", gh.repoLabels, gh.status(t, 101))
	}
	if gh.status(t, 1) != "status:code-in-progress" || !strings.Contains(out.String(), "o/r#101 filed") {
		t.Errorf("#1 %q out %s", gh.status(t, 1), out.String())
	}
}

func TestAcceptanceFailWithNoStoriesFilesRegression(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{}}
	d, _ := storyDeps([]string{"no refs"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "u", Results: junitDir("playwright")}); err != nil {
		t.Fatal(err)
	}
	if len(gh.created) != 1 || !strings.Contains(gh.created[0], "Regression: Orders › should place an order (guest)") {
		t.Errorf("created %v", gh.created)
	}
}

func TestAcceptanceFailReopensAPlainTicketToReady(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{5: {closed: true, comments: []string{storyTests("should place an order (guest)")}}}}
	d, _ := storyDeps([]string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/1", Results: junitDir("playwright")}); err != nil {
		t.Fatal(err)
	}
	s := gh.issues[5]
	if s.closed || gh.status(t, 5) != "status:acceptance-criteria-approved" || !strings.HasPrefix(s.comments[len(s.comments)-1], "Acceptance failed: http://run/1") {
		t.Errorf("#5: %+v", s)
	}
}

func TestAcceptanceFailNeverGuesses(t *testing.T) {
	for name, dir := range map[string]string{
		"no results":   "",
		"unparseable":  junitDir("malformed"),
		"not junit":    junitDir("notjunit"),
		"missing":      junitDir("nope"),
		"none failing": junitDir("passing"),
	} {
		gh := &storyGh{issues: map[int]*fakeStory{1: {labels: []string{"status:in-acceptance-stage"}}}}
		d, _ := storyDeps([]string{"(#1)"}, gh)
		err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "u", Results: dir})
		if err == nil || (dir != "" && !strings.Contains(err.Error(), dir)) || (dir == "" && !strings.Contains(err.Error(), "--results")) {
			t.Errorf("%s: got %v", name, err)
		}
		if len(gh.calls) != 0 {
			t.Errorf("%s: no ticket may be read or moved: %v", name, gh.calls)
		}
	}
}

func TestAcceptanceGitHubFailuresStopTheRun(t *testing.T) {
	for _, sub := range []string{"issues?state=open", "/comments?per_page", "repos/o/r/labels/regression", "-X POST repos/o/r/issues -f title"} {
		gh := &storyGh{issues: map[int]*fakeStory{
			1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("nothing")}},
		}, fail: map[string]error{sub: errors.New("gh api: HTTP 502")}}
		d, _ := storyDeps([]string{"(#1)"}, gh)
		if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "u", Results: junitDir("java")}); err == nil {
			t.Errorf("%s: a 502 must fail the run", sub)
		}
	}
	gh := &storyGh{issues: map[int]*fakeStory{1: {labels: []string{"status:in-acceptance-stage", "status:acceptance-criteria-approved"}}}}
	d, _ := storyDeps([]string{"(#1)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "u"}); err == nil {
		t.Error("two status labels must fail: the status cannot be told")
	}
}

func TestRegressionTitle(t *testing.T) {
	if got := regressionTitle([]string{"a", "b", "c", "d", "e"}); got != "Regression: a, b, c and 2 more" {
		t.Errorf("got %q", got)
	}
	if got := regressionTitle([]string{strings.Repeat("x", 400)}); len([]rune(got)) != 250 {
		t.Errorf("len %d", len([]rune(got)))
	}
}

// Two classes share a method name (optivem/gh-optivem#401): the story that
// recorded OrderTest#place goes back for OrderTest only, and the failing
// CartTest.place, on no story's list, files a regression. A story whose old
// comment records the bare name "place" stops the run naming both classes,
// with nothing moved.
func TestAcceptanceFailMatchesOnClassAndName(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("com.shop.acceptance.OrderTest#place")}},
	}, repoLabels: map[string]bool{"P0": true}}
	d, _ := storyDeps([]string{"Code (#1)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/9", Results: junitDir("twoclasses")}); err != nil {
		t.Fatal(err)
	}
	last := gh.issues[1].comments[len(gh.issues[1].comments)-1]
	if gh.status(t, 1) != "status:code-in-progress" || !strings.Contains(last, "OrderTest") || strings.Contains(last, "CartTest") {
		t.Errorf("#1 status %q comment %q", gh.status(t, 1), last)
	}
	if len(gh.created) != 1 || !strings.Contains(gh.created[0], "com.shop.acceptance.CartTest") || strings.Contains(gh.created[0], "OrderTest") {
		t.Errorf("want one regression for CartTest.place, got %v", gh.created)
	}

	old := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("place")}},
	}}
	d, _ = storyDeps([]string{"Code (#1)"}, old)
	err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/9", Results: junitDir("twoclasses")})
	if err == nil || !strings.Contains(err.Error(), "com.shop.acceptance.CartTest") || !strings.Contains(err.Error(), "com.shop.acceptance.OrderTest") {
		t.Errorf("bare place over two classes: err = %v, want one naming both", err)
	}
	if old.status(t, 1) != "status:in-acceptance-stage" || len(old.issues[1].comments) != 1 || len(old.created) != 0 {
		t.Errorf("nothing may move on an ambiguous match: %+v created %v", old.issues[1], old.created)
	}
}

// A re-run of the same workflow run (optivem/gh-optivem#400) keeps its run
// URL: the second fail moves nothing more, posts no second comment, adds no
// human label and files no second regression Bug.
func TestAcceptanceFailRerunOfTheSameRunChangesNothing(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("ShouldApplyDiscount")}},
	}, repoLabels: map[string]bool{"P0": true}}
	for i, run := range []string{"https://github.com/o/r/actions/runs/7", "https://github.com/o/r/actions/runs/7/attempts/2"} {
		d, out := storyDeps([]string{"Code (#1)"}, gh)
		if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: run, Results: junitDir("dotnet")}); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
		if i == 1 && (!strings.Contains(out.String(), "already records this run's failure") || !strings.Contains(out.String(), "already filed for this run")) {
			t.Errorf("re-run out: %s", out.String())
		}
	}
	failedComments := 0
	for _, c := range gh.issues[1].comments {
		if strings.HasPrefix(c, "Acceptance failed") {
			failedComments++
		}
	}
	if failedComments != 1 || gh.hasLabel(1, "human") || gh.status(t, 1) != "status:code-in-progress" {
		t.Errorf("#1 after a re-run: %d Acceptance failed comments, labels %v; want one, no human label, Code In Progress", failedComments, gh.issues[1].labels)
	}
	if len(gh.created) != 1 {
		t.Errorf("regression bugs filed: %d, want one", len(gh.created))
	}
}

// The send-back count counts distinct run URLs (optivem/gh-optivem#400): two
// comments of one run are one send-back, so a second real failure is what
// adds the human label.
func TestAcceptanceFailCountsDistinctRuns(t *testing.T) {
	failed := "Acceptance failed: http://run/1\n\nThis story's acceptance tests failed"
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("shouldPlaceOrder", "shouldRejectInvalidQuantity"), failed, failed}},
	}}
	d, out := storyDeps(nil, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/2", Results: junitDir("java")}); err != nil {
		t.Fatal(err)
	}
	last := gh.issues[1].comments[len(gh.issues[1].comments)-1]
	if !strings.Contains(last, "send-back 2") || !gh.hasLabel(1, "human") || !strings.Contains(out.String(), "sent back 2 times") {
		t.Errorf("#1: last comment %q labels %v out %s; want send-back 2 with the human label", last, gh.issues[1].labels, out.String())
	}
}

// optivem/gh-optivem#535: a plain ticket is reopened only when one of its own
// recorded tests failed in the run.
func TestAcceptanceFailLeavesPlainTicketsWhoseTestsDidNotFail(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {closed: true},                                                      // no recorded tests
		2: {closed: true, comments: []string{storyTests("shouldCancelOrder")}}, // its test passed
		3: {closed: true, comments: []string{storyTests("shouldPlaceOrder")}},  // its test failed
	}}
	d, out := storyDeps([]string{"(#1) (#2) (#3)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/1", Results: junitDir("java")}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2} {
		if s := gh.issues[n]; !s.closed || gh.status(t, n) != "" || len(s.comments) != n-1 {
			t.Errorf("#%d must be left alone: %+v", n, s)
		}
	}
	for _, want := range []string{"o/r#1 left alone: it has no recorded acceptance tests", "o/r#2 left alone: none of its tests failed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("out lacks %q:\n%s", want, out.String())
		}
	}
	s := gh.issues[3]
	last := s.comments[len(s.comments)-1]
	if s.closed || gh.status(t, 3) != "status:acceptance-criteria-approved" || !strings.HasPrefix(last, "Acceptance failed: http://run/1") || !strings.Contains(last, "shouldPlaceOrder") {
		t.Errorf("#3 must be reopened: %+v", s)
	}
	// The other failing test is on no ticket's list: one regression Bug.
	if len(gh.created) != 1 || !strings.Contains(gh.created[0], "shouldRejectInvalidQuantity") || strings.Contains(gh.created[0], "shouldPlaceOrder") {
		t.Errorf("created %v", gh.created)
	}
}

func TestAcceptanceFailVerifiedPlainTicketsTestIsARegression(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		5: {closed: true, comments: []string{storyTests("shouldPlaceOrder", "shouldRejectInvalidQuantity"), "Acceptance passed: http://run/0"}},
	}}
	d, out := storyDeps([]string{"(#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/1", Results: junitDir("java")}); err != nil {
		t.Fatal(err)
	}
	if !gh.issues[5].closed || !strings.Contains(out.String(), "verified by an earlier successful run") {
		t.Errorf("#5 %+v out %s", gh.issues[5], out.String())
	}
	if len(gh.created) != 1 || !strings.Contains(gh.created[0], "shouldPlaceOrder") {
		t.Errorf("created %v", gh.created)
	}
}

// The regression Bug names each failing test's own story and every story that
// entered the run, by status (optivem/gh-optivem#559).
func TestAcceptanceFailRegressionNamesTheTestsStoryAndTheRunsStories(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{
		1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("Shop.AcceptanceTests.OrderTests#ShouldApplyDiscount")}}, // sent back
		2: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("ShouldShipOrder")}},                                     // in no commit
		3: {labels: []string{"status:code-in-progress"}},                                                                                           // in a commit, not in the run
		4: {closed: true, comments: []string{storyTests("Shop.AcceptanceTests.OrderTests#ShouldRefundOrder")}},                                     // shipped earlier
		5: {closed: true, comments: []string{storyTests("Shop.AcceptanceTests.OtherTests#ShouldRefundOrder")}},                                     // same name, other class
		6: {closed: true, comments: []string{storyTests("ShouldRefundOrder")}},                                                                     // name only: #4 is certain
	}}
	d, _ := storyDeps([]string{"(#1) (#3)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/3", Results: junitDir("dotnet")}); err != nil {
		t.Fatal(err)
	}
	if len(gh.created) != 1 {
		t.Fatalf("want one regression ticket, got %v", gh.created)
	}
	body := gh.issues[101].body
	for _, want := range []string{
		"- `Shop.AcceptanceTests.OrderTests.ShouldRefundOrder`: o/r#4\n",
		"User stories that entered this run",
		"\n- o/r#1\n- o/r#2\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	for _, no := range []string{"o/r#3", "o/r#5", "o/r#6"} {
		if strings.Contains(body, no) {
			t.Errorf("body names %s:\n%s", no, body)
		}
	}
	if gh.status(t, 1) != "status:code-in-progress" {
		t.Errorf("#1 must still be sent back: %q", gh.status(t, 1))
	}
}

func TestAcceptanceFailRegressionSaysWhatItDoesNotKnow(t *testing.T) {
	for name, tc := range map[string]struct {
		issues map[int]*fakeStory
		want   []string
	}{
		"no owner, no story": {map[int]*fakeStory{}, []string{"no Story tests list in o/r names it", "No user story entered this run"}},
		"a name with no class": {map[int]*fakeStory{4: {closed: true, comments: []string{storyTests("ShouldRefundOrder", "ShouldApplyDiscount")}}},
			[]string{"OrderTests.ShouldRefundOrder`: o/r#4 (matched on the test's name only"}},
	} {
		t.Run(name, func(t *testing.T) {
			gh := &storyGh{issues: tc.issues}
			d, _ := storyDeps(nil, gh)
			if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/3", Results: junitDir("dotnet")}); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !strings.Contains(gh.issues[101].body, want) {
					t.Errorf("body lacks %q:\n%s", want, gh.issues[101].body)
				}
			}
		})
	}
}

// A read that fails stops the command naming the run: no Bug with an empty or
// partial list, and no story moved, so a re-run still sees every story.
func TestAcceptanceFailUnreadableStoriesFileNoRegression(t *testing.T) {
	for name, sub := range map[string]string{
		"the stories by status": "issues?state=open",
		"one story":             "repos/o/r/issues/2",
		"a story's comments":    "issues/2/comments",
		"the recorded tests":    "issues/comments?",
	} {
		t.Run(name, func(t *testing.T) {
			gh := &storyGh{fail: map[string]error{sub: errors.New("gh api: HTTP 502")}, issues: map[int]*fakeStory{
				1: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("ShouldApplyDiscount")}},
				2: {labels: []string{"status:in-acceptance-stage"}, comments: []string{storyTests("ShouldShipOrder")}},
			}}
			d, _ := storyDeps([]string{"(#1)"}, gh)
			err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/3", Results: junitDir("dotnet")})
			if err == nil || !strings.Contains(err.Error(), "http://run/3") || !strings.Contains(err.Error(), "502") {
				t.Errorf("want an error naming the run and the cause, got %v", err)
			}
			if len(gh.created) != 0 || gh.status(t, 1) != "status:in-acceptance-stage" {
				t.Errorf("filed %v, #1 %q", gh.created, gh.status(t, 1))
			}
		})
	}
}

func TestAcceptanceFailUnreadableCommitRangeNamesTheRun(t *testing.T) {
	gh := &storyGh{issues: map[int]*fakeStory{}}
	d, _ := storyDeps(nil, gh)
	d.commitMessages = func(string) ([]string, error) { return nil, errors.New("git log failed") }
	err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/3", Results: junitDir("dotnet")})
	if err == nil || !strings.Contains(err.Error(), "http://run/3") || !strings.Contains(err.Error(), "git log failed") || len(gh.created) != 0 {
		t.Errorf("want an error naming the run and no Bug, got %v, filed %v", err, gh.created)
	}
}

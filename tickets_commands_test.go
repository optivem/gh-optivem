package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

type ticketsFakeGh struct {
	calls    []string
	notFound map[string]bool // substring of argv -> answer HTTP 404
	fail     map[string]error
	closed   map[int]bool     // issue numbers whose state is closed
	comments map[int][]string // issue number -> existing comment bodies
}

func (f *ticketsFakeGh) Run(_ context.Context, args ...string) ([]byte, error) {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for sub, err := range f.fail {
		if strings.Contains(line, sub) {
			return nil, err
		}
	}
	for sub := range f.notFound {
		if strings.Contains(line, sub) {
			return nil, errors.New("gh api: HTTP 404: Not Found")
		}
	}
	if strings.Contains(line, "-X POST repos/o/r/issues ") {
		return []byte(`{"number":99}`), nil
	}
	if strings.Contains(line, "-X") {
		return []byte(`{}`), nil
	}
	if j := strings.Index(line, "/issues/"); j >= 0 && strings.Contains(line, "/comments") {
		num, _ := strconv.Atoi(strings.SplitN(line[j+len("/issues/"):], "/", 2)[0])
		var out []string
		for i, c := range f.comments[num] {
			b, _ := json.Marshal(map[string]any{"id": i + 1, "body": c, "created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z"})
			out = append(out, string(b))
		}
		return []byte(strings.Join(out, "\n")), nil
	}
	i := strings.LastIndex(line, "/issues/")
	if i < 0 {
		return []byte(`{}`), nil
	}
	n, err := strconv.Atoi(line[i+len("/issues/"):])
	if err != nil {
		return []byte(`{}`), nil
	}
	if n == 7 {
		return []byte(`{"number":7,"state":"open","pull_request":{"url":"x"}}`), nil
	}
	state := "open"
	if f.closed[n] {
		state = "closed"
	}
	return []byte(fmt.Sprintf(`{"number":%d,"state":%q,"status":{"name":"In progress"}}`, n, state)), nil
}

func (f *ticketsFakeGh) called(sub string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

// ticketsDeps builds deps for a repo with no .claude/optivem.json: the
// command reads no settings (optivem/gh-optivem#274).
func ticketsDeps(t *testing.T, msgs []string, gh *ticketsFakeGh) (*acceptanceDeps, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	return &acceptanceDeps{
		gh: gh, repo: "o/r", out: &out,
		commitMessages: func(string) ([]string, error) { return msgs, nil },
		previousRunSHA: func(string, string) (string, error) { return "", nil },
		branch:         "main",
		commitExists:   func(string) bool { return true },
		shallow:        func() (bool, error) { return false, nil },
	}, &out
}

const setStatus = "-X PATCH repos/o/r/issues/5 -f status="

func TestAcceptanceStartSetsInAcceptanceWithoutSettings(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, out := ticketsDeps(t, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	if !gh.called(setStatus+"In progress") || !gh.called("labels[]=status:in-acceptance-stage") || gh.called("comments") || gh.called("-f state=") {
		t.Errorf("calls: %v", gh.calls)
	}
	if !strings.Contains(out.String(), "o/r#5 -> In Acceptance") {
		t.Errorf("out %q", out.String())
	}
}

func TestAcceptanceStartSkipsClosedTicket(t *testing.T) {
	gh := &ticketsFakeGh{closed: map[int]bool{5: true}}
	d, out := ticketsDeps(t, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	if gh.called("-X") || !strings.Contains(out.String(), "o/r#5 is closed, skipped") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}
}

func TestAcceptancePassSetsDoneAndCloses(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "http://run/1"}); err != nil {
		t.Fatal(err)
	}
	if !gh.called(setStatus+"Done") || !gh.called("body=Acceptance passed: http://run/1") || !gh.called("-X PATCH repos/o/r/issues/5 -f state=closed") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestAcceptancePassOnClosedTicketDoesNotCloseAgain(t *testing.T) {
	gh := &ticketsFakeGh{closed: map[int]bool{5: true}}
	d, _ := ticketsDeps(t, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "u"}); err != nil {
		t.Fatal(err)
	}
	if !gh.called(setStatus+"Done") || gh.called("state=closed") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestAcceptanceSkipsMissingIssueButFailsOnAuth(t *testing.T) {
	gh := &ticketsFakeGh{notFound: map[string]bool{"issues/123456": true}}
	d, out := ticketsDeps(t, []string{"color #123456 and (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "o/r#123456 does not exist, skipped") || !gh.called(setStatus+"In progress") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}

	gh = &ticketsFakeGh{fail: map[string]error{"-f status=": errors.New("gh api: HTTP 403")}}
	d, _ = ticketsDeps(t, []string{"(#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err == nil {
		t.Fatal("403 must fail the run")
	}
}

func TestAcceptanceErrors(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, []string{"(#5)"}, gh)
	for name, o := range map[string]acceptanceOptions{
		"bad action":           {Action: "nope"},
		"pass without url":     {Action: "pass"},
		"fail without url":     {Action: "fail"},
		"fail without results": {Action: "fail", RunURL: "u"},
	} {
		if err := acceptanceRun(context.Background(), d, o); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	d, _ = ticketsDeps(t, []string{"(#5)"}, gh)
	d.repo = ""
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err == nil {
		t.Error("bare ref with empty repo must fail")
	}
}

func TestAcceptanceNoRefsAndSinceResolution(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, out := ticketsDeps(t, []string{"no refs"}, gh)
	var gotSince string
	d.commitMessages = func(s string) ([]string, error) { gotSince = s; return []string{"no refs"}, nil }
	d.previousRunSHA = func(string, string) (string, error) { return "abc123", nil }
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc"}); err != nil {
		t.Fatal(err)
	}
	if gotSince != "abc123" || gh.called("-X") || !strings.Contains(out.String(), "nothing to do") {
		t.Errorf("since %q calls %v out %q", gotSince, gh.calls, out.String())
	}
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Since: "def"}); err != nil || gotSince != "def" {
		t.Errorf("explicit since: %q %v", gotSince, err)
	}
	d.previousRunSHA = func(string, string) (string, error) { return "", errors.New("HTTP 500") }
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc"}); err == nil {
		t.Error("run lookup failure must fail")
	}
}

func TestAcceptanceSkipsPullRequests(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, out := ticketsDeps(t, []string{"Merge pull request #7 from a/b\n\nFix (#7) and (#5)"}, gh)
	// "Merge pull request #7" is dropped by the parser; "(#7)" is a PR by REST.
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "u"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "o/r#7 is a pull request") || gh.called("issues/7 -f") || gh.called("issues/7/comments") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}
	if !gh.called(setStatus + "Done") {
		t.Errorf("issue 5 must still be processed: %v", gh.calls)
	}
}

func TestAcceptanceCrossRepoNotFoundFails(t *testing.T) {
	gh := &ticketsFakeGh{notFound: map[string]bool{"repos/x/y/issues/9": true}}
	d, _ := ticketsDeps(t, []string{"x/y#9"}, gh)
	err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"})
	if err == nil || !strings.Contains(err.Error(), "x/y") || !strings.Contains(err.Error(), "token") {
		t.Fatalf("got %v", err)
	}
}

func TestAcceptanceUnreachablePreviousSHA(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, []string{"(#5)"}, gh)
	d.previousRunSHA = func(wf, br string) (string, error) {
		if br != "main" {
			t.Errorf("branch = %q", br)
		}
		return "abc", nil
	}
	d.commitExists = func(string) bool { return false }
	d.shallow = func() (bool, error) { return true, nil }
	err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc.yml"})
	if err == nil || !strings.Contains(err.Error(), "fetch-depth: 0") {
		t.Fatalf("got %v", err)
	}
	d.branch = "HEAD"
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc.yml"}); err == nil {
		t.Fatal("detached HEAD must fail")
	}
}

func TestPickPreviousSHAAndDefaultWorkflow(t *testing.T) {
	data := []byte(`[{"headSha":"a1","headBranch":"feat"},{"headSha":"b2","headBranch":"main"},{"headSha":"c3","headBranch":"main"}]`)
	if got, err := pickPreviousSHA(data, "main"); err != nil || got != "b2" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, _ := pickPreviousSHA(data, "other"); got != "" {
		t.Fatalf("got %q", got)
	}
	if _, err := pickPreviousSHA([]byte("<html>"), "main"); err == nil {
		t.Fatal("want parse error")
	}
	if got := defaultWorkflow("o/r/.github/workflows/acc.yml@refs/heads/main", "Acceptance"); got != "acc.yml" {
		t.Fatalf("got %q", got)
	}
	if got := defaultWorkflow("", "Acceptance"); got != "Acceptance" {
		t.Fatalf("got %q", got)
	}
}

func plainFail(t *testing.T, gh *ticketsFakeGh, run string) *bytes.Buffer {
	t.Helper()
	d, out := ticketsDeps(t, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: run, Results: junitDir("java")}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAcceptanceFailReopensAndCommentsOnce(t *testing.T) {
	gh := &ticketsFakeGh{closed: map[int]bool{5: true}, comments: map[int][]string{5: {storyTests("shouldPlaceOrder")}}}
	plainFail(t, gh, "http://run/1")
	if !gh.called("state=open") || !gh.called("body=Acceptance failed: http://run/1") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestAcceptanceFailSkipsTicketAlreadyFailed(t *testing.T) {
	gh := &ticketsFakeGh{comments: map[int][]string{5: {storyTests("shouldPlaceOrder"), "Acceptance failed: http://run/1"}}}
	out := plainFail(t, gh, "http://run/1")
	if touched5(gh) || !strings.Contains(out.String(), "already records this run's failure") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}
}

func TestAcceptanceFailMovesTicketBackWhenALaterRunFails(t *testing.T) {
	gh := &ticketsFakeGh{comments: map[int][]string{5: {storyTests("shouldPlaceOrder"), "Acceptance failed: http://run/1"}}}
	out := plainFail(t, gh, "http://run/2")
	if !strings.Contains(out.String(), "o/r#5 -> ") || !gh.called("body=Acceptance failed: http://run/2") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}
}

func TestAcceptanceFailDoesNotReopenVerifiedTicket(t *testing.T) {
	gh := &ticketsFakeGh{closed: map[int]bool{5: true}, comments: map[int][]string{5: {"Acceptance passed: http://run/0"}}}
	out := plainFail(t, gh, "http://run/2")
	if touched5(gh) || !strings.Contains(out.String(), "verified by an earlier successful run") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}
}

func TestAcceptancePassDoesNotCommentOnClosedOrAlreadyPassed(t *testing.T) {
	for name, gh := range map[string]*ticketsFakeGh{
		"closed":         {closed: map[int]bool{5: true}},
		"already passed": {comments: map[int][]string{5: {"Acceptance passed: http://run/0"}}},
	} {
		d, _ := ticketsDeps(t, []string{"Fix (#5)"}, gh)
		if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "u"}); err != nil {
			t.Fatal(name, err)
		}
		if gh.called("-f body=") || gh.called("body=Acceptance") {
			t.Errorf("%s: commented: %v", name, gh.calls)
		}
	}
}

// touched5 reports whether the fake saw a write on issue 5.
func touched5(gh *ticketsFakeGh) bool {
	for _, c := range gh.calls {
		if strings.Contains(c, "-X") && strings.Contains(c, "issues/5") {
			return true
		}
	}
	return false
}

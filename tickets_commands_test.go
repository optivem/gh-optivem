package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type ticketsFakeGh struct {
	calls    []string
	notFound map[string]bool // substring of argv -> answer HTTP 404
	fail     map[string]error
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
	switch {
	case strings.HasSuffix(line, "/issues/7"):
		return []byte(`{"number":7,"pull_request":{"url":"x"}}`), nil
	case strings.HasPrefix(line, "api repos/") && strings.Contains(line, "/issues/") && !strings.Contains(line, "labels") && !strings.Contains(line, "-X"):
		return []byte(`{"number":1}`), nil
	case strings.Contains(line, "per_page=100"):
		return []byte(`[{"name":"status: in-acceptance"}]`), nil
	case strings.Contains(line, "api graphql"):
		// board lookup: no board, so labels are used
		return []byte(`{"data":{"repository":{"projectsV2":{"nodes":[]}}}}`), nil
	}
	return []byte(`{}`), nil
}

func (f *ticketsFakeGh) called(sub string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func ticketsDeps(t *testing.T, settings string, msgs []string, gh *ticketsFakeGh) (*acceptanceDeps, *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".claude", "optivem.json"), []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &acceptanceDeps{
		gh: gh, repo: "o/r", repoRoot: root, out: &out,
		commitMessages: func(string) ([]string, error) { return msgs, nil },
		previousRunSHA: func(string, string) (string, error) { return "", nil },
		branch:         "main",
		commitExists:   func(string) bool { return true },
		shallow:        func() (bool, error) { return false, nil },
	}, &out
}

const withQa = `{"statusSource":"labels","statuses":{"inAcceptance":"In Acceptance","inQa":"In QA"}}`
const noQa = `{"statusSource":"labels","statuses":{"inAcceptance":"In Acceptance"}}`

func TestAcceptanceStart(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, withQa, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	if gh.called("comments") || gh.called("PATCH") {
		t.Errorf("start must not comment or close: %v", gh.calls)
	}
}

func TestAcceptancePassToQaDoesNotClose(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, withQa, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "http://run/1"}); err != nil {
		t.Fatal(err)
	}
	if !gh.called("labels[]=status: in-qa") || !gh.called("body=Acceptance passed: http://run/1") || gh.called("PATCH") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestAcceptancePassToDoneCloses(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, noQa, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "http://run/1"}); err != nil {
		t.Fatal(err)
	}
	if !gh.called("labels[]=status: done") || !gh.called("-X PATCH repos/o/r/issues/5 -f state=closed") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestAcceptanceFailBackToReady(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, withQa, []string{"Fix (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "fail", RunURL: "http://run/1"}); err != nil {
		t.Fatal(err)
	}
	if !gh.called("labels[]=status: ready") || !gh.called("body=Acceptance failed: http://run/1") {
		t.Errorf("calls: %v", gh.calls)
	}
}

func TestAcceptanceSkipsMissingIssueButFailsOnAuth(t *testing.T) {
	gh := &ticketsFakeGh{notFound: map[string]bool{"issues/123456": true}}
	d, out := ticketsDeps(t, withQa, []string{"color #123456 and (#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "o/r#123456 does not exist, skipped") || !gh.called("issues/5/labels") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}

	gh = &ticketsFakeGh{fail: map[string]error{"per_page=100": errors.New("gh api: HTTP 403")}}
	d, _ = ticketsDeps(t, withQa, []string{"(#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err == nil {
		t.Fatal("403 must fail the run")
	}
}

func TestAcceptanceErrors(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, withQa, []string{"(#5)"}, gh)
	for name, o := range map[string]acceptanceOptions{
		"bad action":       {Action: "nope"},
		"pass without url": {Action: "pass"},
		"fail without url": {Action: "fail"},
	} {
		if err := acceptanceRun(context.Background(), d, o); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	d, _ = ticketsDeps(t, `{"statuses":{}}`, []string{"(#5)"}, gh)
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err == nil {
		t.Error("missing inAcceptance must fail")
	}
	d, _ = ticketsDeps(t, withQa, []string{"(#5)"}, gh)
	d.repo = ""
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"}); err == nil {
		t.Error("bare ref with empty repo must fail")
	}
}

func TestAcceptanceNoRefsAndSinceResolution(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, out := ticketsDeps(t, withQa, []string{"no refs"}, gh)
	var gotSince string
	d.commitMessages = func(s string) ([]string, error) { gotSince = s; return []string{"no refs"}, nil }
	d.previousRunSHA = func(string, string) (string, error) { return "abc123", nil }
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc"}); err != nil {
		t.Fatal(err)
	}
	if gotSince != "abc123" || len(gh.calls) != 0 || !strings.Contains(out.String(), "nothing to do") {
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
	d, out := ticketsDeps(t, withQa, []string{"Merge pull request #7 from a/b\n\nFix (#7) and (#5)"}, gh)
	// "Merge pull request #7" is dropped by the parser; "(#7)" is a PR by REST.
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "pass", RunURL: "u"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "o/r#7 is a pull request") || gh.called("issues/7/labels") || gh.called("issues/7/comments") {
		t.Errorf("out %q calls %v", out.String(), gh.calls)
	}
	if !gh.called("issues/5/labels") {
		t.Errorf("issue 5 must still be processed: %v", gh.calls)
	}
}

func TestAcceptanceCrossRepoNotFoundFails(t *testing.T) {
	gh := &ticketsFakeGh{notFound: map[string]bool{"repos/x/y/issues/9": true}}
	d, _ := ticketsDeps(t, withQa, []string{"x/y#9"}, gh)
	err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start"})
	if err == nil || !strings.Contains(err.Error(), "x/y") || !strings.Contains(err.Error(), "token") {
		t.Fatalf("got %v", err)
	}
}

func TestAcceptanceUnreachablePreviousSHA(t *testing.T) {
	gh := &ticketsFakeGh{}
	d, _ := ticketsDeps(t, withQa, []string{"(#5)"}, gh)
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

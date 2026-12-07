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
		previousRunSHA: func(string) (string, error) { return "", nil },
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
	gh := &ticketsFakeGh{notFound: map[string]bool{"issues/123456/labels": true}}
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
	d.previousRunSHA = func(string) (string, error) { return "abc123", nil }
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc"}); err != nil {
		t.Fatal(err)
	}
	if gotSince != "abc123" || len(gh.calls) != 0 || !strings.Contains(out.String(), "nothing to do") {
		t.Errorf("since %q calls %v out %q", gotSince, gh.calls, out.String())
	}
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Since: "def"}); err != nil || gotSince != "def" {
		t.Errorf("explicit since: %q %v", gotSince, err)
	}
	d.previousRunSHA = func(string) (string, error) { return "", errors.New("HTTP 500") }
	if err := acceptanceRun(context.Background(), d, acceptanceOptions{Action: "start", Workflow: "acc"}); err == nil {
		t.Error("run lookup failure must fail")
	}
}

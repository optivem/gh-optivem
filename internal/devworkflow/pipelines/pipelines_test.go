package pipelines

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// stub answers a path by the first key it contains; others are empty objects.
// A value starting with "!" is an error.
func stub(answers ...[2]string) API {
	return func(path string) ([]byte, error) {
		for _, a := range answers {
			if strings.Contains(path, a[0]) {
				if msg, ok := strings.CutPrefix(a[1], "!"); ok {
					return nil, errors.New(msg)
				}
				return []byte(a[1]), nil
			}
		}
		return []byte(`{}`), nil
	}
}

func run(id int, conclusion string) string {
	return fmt.Sprintf(`{"workflow_runs":[{"id":%d,"conclusion":%q,"html_url":"u%d","updated_at":"2026-01-01T00:00:00Z"}]}`, id, conclusion, id)
}

func workflows(items ...string) [2]string {
	return [2]string{"actions/workflows?", `{"workflows":[` + strings.Join(items, ",") + `]}`}
}

func wf(id int, file, state string) string {
	return fmt.Sprintf(`{"id":%d,"name":"%s name","state":%q,"path":".github/workflows/%s.yml"}`, id, file, state, file)
}

func cloneWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range files {
		if err := os.WriteFile(filepath.Join(dir, ".github", "workflows", f+".yml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func withBranch(api API) API {
	return func(path string) ([]byte, error) {
		if path == "repos/o/r" {
			return []byte(`{"default_branch":"trunk"}`), nil
		}
		return api(path)
	}
}

func TestRead_WhichWorkflowsAndWhichRuns(t *testing.T) {
	dir := cloneWith(t, map[string]string{
		"ci":      "on: [push, workflow_dispatch]\n",
		"release": "on:\n  push:\n    tags: ['v*']\n",
		"called":  "on:\n  workflow_call:\n  workflow_dispatch:\n",
	})
	var mu sync.Mutex
	paths := map[string]string{}
	inner := stub(
		workflows(wf(1, "ci", "active"), wf(2, "release", "active"), wf(3, "called", "active"),
			wf(4, "_reusable", "active"), wf(5, "old", "disabled_manually"), wf(6, "pipeline-bug", "disabled_manually")),
		[2]string{"workflows/1/runs", run(11, "failure")},
		[2]string{"workflows/2/runs", run(12, "success")},
	)
	rep := Read(withBranch(func(p string) ([]byte, error) {
		for _, id := range []string{"1", "2", "3", "4", "5", "6"} {
			if strings.Contains(p, "workflows/"+id+"/runs") {
				mu.Lock()
				paths[id] = p
				mu.Unlock()
			}
		}
		return inner(p)
	}), "o/r", dir)
	if len(rep.Errors) != 0 {
		t.Fatalf("errors: %v", rep.Errors)
	}
	var got []string
	for _, r := range rep.Runs {
		got = append(got, fmt.Sprintf("%s/%s/%s/%v", r.File, r.Role, r.State, r.Enabled))
	}
	want := "ci/pipeline/fail/true release/pipeline/pass/true pipeline-bug/watcher/none/false"
	if strings.Join(got, " ") != want {
		t.Errorf("got %v, want %s", got, want)
	}
	for id, p := range paths {
		if !strings.Contains(p, "exclude_pull_requests=true") || !strings.Contains(p, "status=completed") {
			t.Errorf("workflow %s read with %s", id, p)
		}
		if onTrunk := strings.Contains(p, "branch=trunk"); onTrunk != (id == "1") {
			t.Errorf("workflow %s: default branch only = %v (%s)", id, onTrunk, p)
		}
	}
}

func TestRead_RedConclusions(t *testing.T) {
	for conclusion, want := range map[string]string{
		"failure": StateFail, "timed_out": StateFail, "startup_failure": StateFail, "action_required": StateFail,
		"success": StatePass, "cancelled": StatePass, "skipped": StatePass, "neutral": StatePass,
	} {
		rep := Read(withBranch(stub(workflows(wf(1, "ci", "active")), [2]string{"workflows/1/runs", run(1, conclusion)})), "o/r", "")
		if len(rep.Runs) != 1 || rep.Runs[0].State != want || *rep.Runs[0].Conclusion != conclusion {
			t.Errorf("%s: got %+v", conclusion, rep.Runs)
		}
	}
}

func TestRead_NoCloneTakesTheTagRunOfATagWorkflow(t *testing.T) {
	rep := Read(withBranch(stub(workflows(wf(1, "release", "active")),
		[2]string{"event=push", `{"workflow_runs":[{"id":1,"conclusion":"success","head_branch":"topic"},{"id":2,"conclusion":"failure","head_branch":"v1.2.0"}]}`},
	)), "o/r", "")
	if len(rep.Runs) != 1 || rep.Runs[0].ID != 2 || rep.Runs[0].State != StateFail {
		t.Errorf("got %+v", rep)
	}
}

// pagedRuns answers a workflow's runs per page: the given events, newest first,
// the run id counting from 1. Only push runs failed.
func pagedRuns(t *testing.T, path string, events []string) string {
	t.Helper()
	u, err := url.Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	size, page := 30, 1
	fmt.Sscan(u.Query().Get("per_page"), &size)
	fmt.Sscan(u.Query().Get("page"), &page)
	var runs []string
	for i := (page - 1) * size; i < min(page*size, len(events)); i++ {
		conclusion := "success"
		if events[i] == "push" {
			conclusion = "failure"
		}
		runs = append(runs, fmt.Sprintf(`{"id":%d,"event":%q,"conclusion":%q}`, i+1, events[i], conclusion))
	}
	return `{"workflow_runs":[` + strings.Join(runs, ",") + `]}`
}

func TestRead_PullRequestRunsAreNotThePipeline(t *testing.T) {
	prs := func(n int) []string { return slices.Repeat([]string{"pull_request", "pull_request_target"}, n) }
	dir := cloneWith(t, map[string]string{"ci": "on:\n  pull_request:\n  push:\n    tags: ['v*']\n"})
	for _, tc := range []struct {
		name   string
		events []string
		want   string // state, or "unknown"
	}{
		{"a green pull request run over a red tag run", append(prs(1), "push"), StateFail},
		{"the red run on a later page", append(prs(20), "push"), StateFail},
		{"only pull request runs", prs(2), StateNone},
		{"only pull request runs within the limit", append(prs(500), "push"), "unknown"},
	} {
		rep := Read(withBranch(func(p string) ([]byte, error) {
			if strings.Contains(p, "workflows/1/runs") {
				return []byte(pagedRuns(t, p, tc.events)), nil
			}
			return stub(workflows(wf(1, "ci", "active")))(p)
		}), "o/r", dir)
		got := "unknown"
		if len(rep.Runs) == 1 && len(rep.Errors) == 0 {
			got = rep.Runs[0].State
		} else if len(rep.Runs) != 0 || len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "pull request") {
			got = fmt.Sprintf("%+v", rep)
		}
		if got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestRead_Failures(t *testing.T) {
	rep := Read(stub([2]string{"actions/workflows?", "!HTTP 404: Not Found"}), "o/r", "")
	if !rep.Unreadable || len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "404") {
		t.Errorf("unlisted workflows: %+v", rep)
	}
	rep = Read(withBranch(stub(workflows(wf(1, "ci", "active"), wf(2, "b", "active")), [2]string{"workflows/1/runs", "!boom"})), "o/r", "")
	if rep.Unreadable || len(rep.Errors) != 1 || len(rep.Runs) != 1 {
		t.Errorf("one unread workflow: %+v", rep)
	}
	dir := cloneWith(t, map[string]string{"ci": "name: x\n"})
	rep = Read(withBranch(stub(workflows(wf(1, "ci", "active")))), "o/r", dir)
	if len(rep.Errors) != 1 || !strings.Contains(rep.Errors[0], "triggers of ci") {
		t.Errorf("a workflow file with no triggers: %+v", rep)
	}
	if rep = Read(stub(), "o/r", ""); rep.Unreadable || len(rep.Errors)+len(rep.Runs) != 0 {
		t.Errorf("no workflows: %+v", rep)
	}
}

func TestTracking(t *testing.T) {
	r := Run{File: "gh-acceptance-stage", Name: "Acceptance", ID: 77}
	list := func(titles ...string) func() ([]Issue, error) {
		return func() ([]Issue, error) {
			var is []Issue
			for i, title := range titles {
				is = append(is, Issue{Number: i + 1, Title: title})
			}
			return is, nil
		}
	}
	cited := `{"items":[{"number":9,"repository_url":"https://api.github.com/repos/o/other","author_association":"MEMBER"},
		{"number":8,"repository_url":"https://api.github.com/repos/o/r","author_association":"NONE"}]}`
	fails := func() ([]Issue, error) { return nil, errors.New("HTTP 502") }
	for _, tc := range []struct {
		name    string
		api     API
		open    func() ([]Issue, error)
		want    string
		unknown bool
	}{
		{"cites the run id, trusted authors only", stub([2]string{"search/issues", cited}), fails, "o/other#9", false},
		{"titled after the file", stub(), list("other", "Pipeline red: gh Acceptance Stage"), "o/r#2", false},
		{"a mere mention is not tracking", stub(), list("Speed up gh-acceptance-stage", "Pipeline red: Acceptances"), "", false},
		{"a failed search is unknown", stub([2]string{"search/issues", "!HTTP 422"}), list(), "", true},
		{"a partial search is unknown", stub([2]string{"search/issues", `{"incomplete_results":true,"items":[]}`}), list(), "", true},
		{"a title still answers it", stub([2]string{"search/issues", "!HTTP 422"}), list("Pipeline red: Acceptance"), "o/r#1", false},
		{"a failed listing is unknown", stub(), fails, "", true},
	} {
		got, err := Tracking(tc.api, "o/r", r, tc.open)
		if strings.Join(got, ",") != tc.want || (err != nil) != tc.unknown {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
}

func TestWaiting(t *testing.T) {
	now := time.Date(2026, 1, 2, 6, 30, 0, 0, time.UTC)
	runs := `{"workflow_runs":[
		{"id":1,"workflow_id":5,"html_url":"u1","created_at":"2026-01-02T00:00:00Z","event":"push"},
		{"id":2,"workflow_id":5,"html_url":"u2","created_at":"2026-01-01T00:00:00Z","event":"push"},
		{"id":3,"workflow_id":6,"html_url":"u3","created_at":"2026-01-01T00:00:00Z","event":"pull_request"}]}`
	pending := [2]string{"runs/1/pending_deployments", `[{"environment":{"name":"prod"}}]`}
	got, err := Waiting(stub([2]string{"status=waiting", runs}, pending), "o/r", now)
	if err != nil || len(got) != 1 || got[0] != (Wait{WorkflowID: 5, Environment: "prod", Hours: 6, URL: "u1"}) {
		t.Errorf("got %+v, %v", got, err)
	}
	// The waiting run of workflow 6 is on the second page.
	full := `{"workflow_runs":[` + strings.TrimSuffix(strings.Repeat(`{"id":9,"workflow_id":5,"event":"pull_request"},`, perPage), ",") + `]}`
	got, err = Waiting(stub([2]string{"&page=2", strings.ReplaceAll(runs, "pull_request", "push")}, [2]string{"status=waiting", full},
		pending, [2]string{"runs/3/pending_deployments", pending[1]}), "o/r", now)
	if err != nil || len(got) != 2 {
		t.Errorf("second page: got %+v, %v", got, err)
	}
	if _, err := Waiting(stub([2]string{"status=waiting", "!HTTP 500"}), "o/r", now); err == nil {
		t.Error("a failed read must be an error")
	}
}

// What ToWatch lists is what Watched wants watched.
func TestToWatch(t *testing.T) {
	dir := cloneWith(t, map[string]string{
		"ci": "name: CI\non: push\n", "b": "on: push\n", "twin": "name: CI\non: push\n",
		"_reuse": "name: reuse\non:\n  workflow_call:\n", "both": "name: both\non: [workflow_call, workflow_dispatch]\n",
		"pipeline-bug": "name: pipeline-bug\non: push\n", "implement": "on: push\n",
	})
	got, err := ToWatch(dir)
	if err != nil || strings.Join(got, "|") != ".github/workflows/b.yml|both|CI" {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := ToWatch(t.TempDir()); err != nil || got != nil {
		t.Errorf("no workflows: got %q, %v", got, err)
	}
}

func TestWatched(t *testing.T) {
	const watcher = "on:\n  workflow_run:\n    workflows: %s\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"nothing to watch", map[string]string{"implement": "on: push\n", "reuse": "on: workflow_call\n"}, "none"},
		{"no watcher", map[string]string{"ci": "name: CI\non: push\n"}, "missing"},
		{"all watched", map[string]string{"ci": "name: CI\non: push\n", "pipeline-bug": fmt.Sprintf(watcher, `["CI"]`)}, "ok"},
		{"some unwatched, one unnamed", map[string]string{"ci": "name: CI\non: push\n", "b": "on: push\n", "pipeline-bug": fmt.Sprintf(watcher, "Gone")}, "ok .github/workflows/b.yml CI"},
		{"watches nothing", map[string]string{"ci": "name: CI\non: push\n", "pipeline-bug": "on: push\n"}, "unreadable"},
	} {
		state, unwatched := Watched(cloneWith(t, tc.files))
		if got := strings.TrimSpace(state + " " + strings.Join(unwatched, " ")); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

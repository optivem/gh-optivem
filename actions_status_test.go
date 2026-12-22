package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/pipelines"
)

// ghStub answers a GitHub path by the first key it contains; "!" marks an
// error, anything else is an empty object.
func ghStub(answers ...[2]string) pipelines.API {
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

var actionsAnswers = [][2]string{
	{"o/gone/actions/workflows?", "!HTTP 404: Not Found"},
	{"o/shop/actions/workflows?", `{"workflows":[
		{"id":1,"name":"CI","state":"active","path":".github/workflows/ci.yml"},
		{"id":2,"name":"Prod","state":"active","path":".github/workflows/prod.yml"},
		{"id":3,"name":"Nightly","state":"active","path":".github/workflows/nightly.yml"},
		{"id":4,"name":"Lint","state":"active","path":".github/workflows/lint.yml"}]}`},
	{"o/ok/actions/workflows?", `{"workflows":[{"id":1,"name":"CI","state":"active","path":".github/workflows/ci.yml"}]}`},
	{"o/shop/actions/workflows/1/", `{"workflow_runs":[{"id":11,"conclusion":"timed_out","html_url":"https://x/11","updated_at":"2026-01-01T00:00:00Z"}]}`},
	{"o/shop/actions/workflows/3/", `{"workflow_runs":[{"id":13,"conclusion":"failure","html_url":"https://x/13"}]}`},
	{"o/shop/actions/workflows/4/", `{"workflow_runs":[{"id":14,"conclusion":"startup_failure","html_url":"https://x/14"}]}`},
	{"workflows/", `{"workflow_runs":[{"id":12,"conclusion":"success","html_url":"https://x/12"}]}`},
	{"o/shop/actions/runs?status=waiting", `{"workflow_runs":[{"id":20,"workflow_id":2,"html_url":"https://x/20","created_at":"2026-01-01T00:00:00Z","event":"push"}]}`},
	{"runs/20/pending_deployments", `[{"environment":{"name":"production"}}]`},
	{"%2214%22", "!HTTP 422"}, // the search for the Lint run
	{"o/shop/issues?", `[{"number":7,"title":"Pipeline red: CI"}]`},
	{"repos/o/", `{"default_branch":"main"}`},
}

func readStub(names ...string) []repoStatus {
	var targets []actionsTarget
	for _, n := range names {
		targets = append(targets, actionsTarget{NWO: "o/" + n, Label: n})
	}
	return readActionsStatus(ghStub(actionsAnswers...), targets, time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC))
}

func TestActionsStatus_Report(t *testing.T) {
	var b strings.Builder
	err := printActionsStatus(&b, readStub("shop", "ok"))
	if err != nil {
		t.Errorf("red pipelines are no error: %v", err)
	}
	for _, want := range []string{
		"❌ shop — 0 passing, 3 failing, 1 waiting for approval",
		"CI  timed_out  https://x/11  tracked by o/shop#7",
		"Nightly  failure  https://x/13  untracked\n",
		"Lint  startup_failure  https://x/14  tracking unknown (",
		"Prod  waiting for approval of production for 5 h  https://x/20",
		"✅ ok — 1 passing",
		"Summary: 1 passing, 1 failing, 0 no workflows, 0 not read",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
}

func TestActionsStatus_UnreadableRepoIsAnError(t *testing.T) {
	repos := readStub("gone", "ok")
	repos = append(repos, readRepoStatus(ghStub(), actionsTarget{Dir: "x", Label: "x", Err: errors.New("no remote")}, time.Now()))
	var b strings.Builder
	err := printActionsStatus(&b, repos)
	if err == nil || !strings.Contains(err.Error(), "o/gone, x") {
		t.Errorf("want a non-zero exit naming both, got %v", err)
	}
	if out := b.String(); !strings.Contains(out, "gone — error: could not list the workflows: HTTP 404") ||
		!strings.Contains(out, "no remote") || strings.Contains(out, "— no workflows") {
		t.Errorf("got:\n%s", out)
	}
}

func TestActionsStatus_JSON(t *testing.T) {
	var b strings.Builder
	if err := writeActionsJSON(&b, readStub("shop", "gone")); err == nil {
		t.Error("an unreadable repo must exit non-zero with --json too")
	}
	var got struct {
		Repos []struct {
			Repo      string
			Errors    []string
			Workflows []map[string]any
		}
	}
	if err := json.Unmarshal([]byte(b.String()), &got); err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if len(got.Repos) != 2 || len(got.Repos[1].Errors) != 1 || len(got.Repos[0].Workflows) != 4 {
		t.Fatalf("got %+v", got)
	}
	ci, prod, nightly, lint := got.Repos[0].Workflows[0], got.Repos[0].Workflows[1], got.Repos[0].Workflows[2], got.Repos[0].Workflows[3]
	for k, want := range map[string]any{"file": "ci", "name": "CI", "enabled": true, "state": "fail", "conclusion": "timed_out", "url": "https://x/11", "at": "2026-01-01T00:00:00Z"} {
		if ci[k] != want {
			t.Errorf("ci %s = %v, want %v", k, ci[k], want)
		}
	}
	if tr, _ := ci["tracking"].([]any); len(tr) != 1 || tr[0] != "o/shop#7" {
		t.Errorf("ci tracking: %v", ci["tracking"])
	}
	if tr, ok := nightly["tracking"].([]any); !ok || len(tr) != 0 {
		t.Errorf("untracked must be an empty list, got %v", nightly["tracking"])
	}
	if _, ok := lint["tracking"]; ok || lint["trackingError"] == nil {
		t.Errorf("unknown tracking: %v", lint)
	}
	if w, _ := prod["waiting"].(map[string]any); prod["state"] != "waiting" || w["environment"] != "production" || w["hours"] != 5.0 {
		t.Errorf("waiting: %v", prod)
	}
}

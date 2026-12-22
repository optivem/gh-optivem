package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/optivem/gh-optivem/internal/devworkflow/dashboard"
)

// emptyGitHub answers every read with nothing, or fails the paths holding bad.
func emptyGitHub(bad string) dashboard.GitHub {
	return dashboard.GitHub{
		Get: func(path string) ([]byte, error) {
			switch {
			case bad != "" && strings.Contains(path, bad):
				return nil, errors.New("HTTP 502")
			case strings.Contains(path, "/actions/"):
				return []byte(`{}`), nil
			}
			return []byte(`[]`), nil
		},
		GraphQL: func(string) ([]byte, error) { return nil, errors.New("unused") },
		Rate:    func() ([]byte, error) { return nil, errors.New("offline") },
	}
}

func dashboardRepo(t *testing.T, settings string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := filepath.Join(t.TempDir(), "solo")
	initTestRepo(t, repo)
	mustGit(t, repo, "remote", "add", "origin", "https://github.com/o/solo.git")
	mustGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".claude", "optivem.json"), settings)
	t.Chdir(repo)
	return repo
}

func exitOf(err error) int {
	if err == nil {
		return 0
	}
	return exitCodeOf(err)
}

func TestDashboard_WritesThePageAndRerendersIt(t *testing.T) {
	dashboardRepo(t, `{"dashboard":{"timezone":"Europe/Berlin","readyLow":4}}`)
	out := filepath.Join(t.TempDir(), "site", "index.html")
	opts := dashboardOptions{Out: out, JSON: true, Now: "2026-01-02T12:00:00Z"}
	if err := runDashboard(opts, emptyGitHub(""), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(filepath.Dir(out), "calls.log"))
	if !strings.Contains(string(log), "\tok\trepos/o/solo/issues?state=open") || !strings.Contains(string(log), "rate limit before: unknown") {
		t.Errorf("calls.log:\n%s", log)
	}
	var checks map[string]dashboard.Check
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(out), "checks.json"))
	if err := json.Unmarshal(data, &checks); err != nil || checks["Setup"].Color != "red" {
		t.Errorf("checks.json: %v, %s", err, data)
	}
	saved, _ := os.ReadFile(out + ".json")
	if !strings.Contains(string(saved), `"readyLow":4`) || !strings.Contains(string(saved), " CE") {
		t.Errorf("the settings are not in the data: %s", saved)
	}

	again := filepath.Join(t.TempDir(), "index.html")
	calls := emptyGitHub("repos") // any call would fail
	if err := runDashboard(dashboardOptions{Out: again, From: out + ".json"}, calls, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(again)
	if strings.Replace(string(got), " · re-rendered from saved data", "", 1) != string(page) {
		t.Error("--from must give the same page but for the footer note")
	}
}

func TestDashboard_ExitCodes(t *testing.T) {
	repo := dashboardRepo(t, `{}`)
	out := filepath.Join(t.TempDir(), "index.html")
	run := func(opts dashboardOptions, bad string) int {
		return exitOf(runDashboard(opts, emptyGitHub(bad), io.Discard, io.Discard))
	}
	if got := run(dashboardOptions{Out: out}, ""); got != 0 {
		t.Errorf("whole: %d", got)
	}
	if got := run(dashboardOptions{Out: out}, "/labels"); got != 3 {
		t.Errorf("a failed read: %d, want 3", got)
	}
	if got := run(dashboardOptions{Out: repo}, ""); got != 1 { // a directory
		t.Errorf("not written: %d, want 1", got)
	}
	if got := run(dashboardOptions{Out: out, Repos: []string{"nope"}}, ""); got != 1 {
		t.Errorf("unknown repo: %d, want 1", got)
	}
	if got := run(dashboardOptions{Out: out, From: filepath.Join(repo, "seed.txt")}, ""); got != 1 {
		t.Errorf("not a data file: %d, want 1", got)
	}
	if got := run(dashboardOptions{Out: out, Now: "yesterday"}, ""); got != 2 {
		t.Errorf("bad --now: %d, want 2", got)
	}
	for _, args := range [][]string{{"dashboard", "--nope"}, {"dashboard", "extra"}} {
		root := newRootCmd()
		root.SetArgs(args)
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		if got := exitOf(root.Execute()); got != 2 {
			t.Errorf("%v: %d, want 2", args, got)
		}
	}
}

func TestDashboard_NotifiesOnceWhenACheckTurnsRed(t *testing.T) {
	dashboardRepo(t, `{}`)
	sent, status := 0, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	t.Setenv(ntfyEnv, srv.URL)
	out := filepath.Join(t.TempDir(), "index.html")
	states := filepath.Join(filepath.Dir(out), "checks.json")
	build := func() int {
		return exitOf(runDashboard(dashboardOptions{Out: out, Previous: states}, emptyGitHub(""), io.Discard, io.Discard))
	}
	if code := build(); code != 0 || sent != 0 {
		t.Errorf("first build: exit %d, %d sent", code, sent)
	}
	if code := build(); code != 0 || sent != 0 {
		t.Errorf("still red: exit %d, %d sent", code, sent)
	}
	writeFile(t, states, `{"Setup":{"s":"green","one":""}}`)
	if code := build(); code != 0 || sent != 1 {
		t.Errorf("turned red: exit %d, %d sent, want 1", code, sent)
	}
	writeFile(t, states, `{"Setup":{"s":"green","one":""}}`)
	status = http.StatusInternalServerError
	if code := build(); code != 3 {
		t.Errorf("a notification not sent: exit %d, want 3", code)
	}
}

package dashboard

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/optivem/gh-optivem/internal/devworkflow/pluginsettings"
)

var fixtureNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.ReplaceAll(string(b), "\r\n", "\n"))
}

func parse(t *testing.T, data []byte) Saved {
	t.Helper()
	s, err := ParseSaved(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The data and pages in testdata were written by the plugin's dashboard.sh
// (--json, then --from). The page must be the same but for the footer's
// "Made by"; so must the check states.
func TestRender_SamePageAsTheScript(t *testing.T) {
	const scriptMadeBy = "Made by <code>scripts/dashboard.sh</code> of the optivem plugin:"
	for data, golden := range map[string][2]string{
		"data.json":        {"page.html", "checks.json"},
		"data-errors.json": {"page-errors.html", "checks-errors.json"},
	} {
		saved := parse(t, readFixture(t, data))
		page, err := Render(saved, saved.Now(time.Time{}), true)
		if err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		want := strings.Replace(string(readFixture(t, golden[0])), scriptMadeBy, "Made by <code>gh optivem dashboard</code>:", 1)
		if page.HTML != want {
			got, wanted := strings.Split(page.HTML, "\n"), strings.Split(want, "\n")
			for i := range min(len(got), len(wanted)) {
				if got[i] != wanted[i] {
					t.Fatalf("%s: line %d\n got: %s\nwant: %s", data, i+1, got[i], wanted[i])
				}
			}
			t.Fatalf("%s: %d lines, want %d", data, len(got), len(wanted))
		}
		var checks map[string]Check
		if err := json.Unmarshal(readFixture(t, golden[1]), &checks); err != nil {
			t.Fatal(err)
		}
		if len(checks) == 0 || !reflect.DeepEqual(page.Checks, checks) {
			t.Errorf("%s: checks\n got: %v\nwant: %v", data, page.Checks, checks)
		}
	}
}

func git(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// fixtureClone makes a clone of o/<name> under root with the given files.
func fixtureClone(t *testing.T, root, name string, files map[string]string) Repo {
	t.Helper()
	dir := filepath.Join(root, name)
	git(t, "init", "-q", dir)
	git(t, "-C", dir, "remote", "add", "origin", "https://github.com/o/"+name+".git")
	git(t, "-C", dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	for f, body := range files {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Repo{Slug: "o/" + name, Dir: dir}
}

func isolateHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

// fixtureScope is the workspace the script's data.json was collected from.
func fixtureScope(t *testing.T) Scope {
	t.Helper()
	isolateHome(t)
	root := t.TempDir()
	api := fixtureClone(t, root, "api", map[string]string{
		".github/workflows/ci.yml": "name: CI\non: push\n",
		".claude/optivem.json":     `{"homeRepo": "o/api", "dashboard": {"readyLow": 3}}`,
	})
	web := fixtureClone(t, root, "web", map[string]string{
		".github/workflows/deploy.yml":       "name: Deploy\non: push\n",
		".github/workflows/other.yml":        "name: Other\non: push\n",
		".github/workflows/deploy-tag.yml":   "name: Deploy tag\non:\n  push:\n    tags:\n      - \"v*\"\n  workflow_dispatch:\n",
		".github/workflows/pipeline-bug.yml": "name: pipeline-bug\non:\n  workflow_run:\n    workflows: [\"Other\"]\n    types: [completed]\n",
	})
	return Scope{Text: "2 repos by --repo", Repos: []Repo{api, web}}
}

// fixtureGitHub answers from testdata/github.json: a path exactly, or a
// workflow's runs whatever their filter. Others are empty.
func fixtureGitHub(t *testing.T) GitHub {
	t.Helper()
	var answers map[string]json.RawMessage
	if err := json.Unmarshal(readFixture(t, "github.json"), &answers); err != nil {
		t.Fatal(err)
	}
	return GitHub{
		Get: func(path string) ([]byte, error) {
			if a, ok := answers[path]; ok {
				return a, nil
			}
			base, _, _ := strings.Cut(path, "?")
			if a, ok := answers[base]; ok {
				return a, nil
			}
			if strings.Contains(path, "/actions/") {
				return []byte(`{}`), nil
			}
			return []byte(`[]`), nil
		},
		GraphQL: func(string) ([]byte, error) { return answers["graphql"], nil },
		Rate:    func() ([]byte, error) { return answers["rate_limit"], nil },
	}
}

func collectFixture(t *testing.T, gh GitHub, scope Scope) Collected {
	t.Helper()
	settings, err := pluginsettings.Load(scope.Repos[0].Dir)
	if err != nil {
		t.Fatal(err)
	}
	return Collect(gh, scope, Options{Settings: settings, Generated: "2026-12-10 12:00", Now: fixtureNow})
}

// From the same GitHub answers, the collected data is what the script saved.
func TestCollect_SameDataAsTheScript(t *testing.T) {
	got := collectFixture(t, fixtureGitHub(t), fixtureScope(t))
	_, data, err := ToSaved(got.Data)
	if err != nil {
		t.Fatal(err)
	}
	have, want := parse(t, data), parse(t, readFixture(t, "data.json"))
	if have["calls"] != want["calls"] {
		t.Errorf("calls: %v, want %v", have["calls"], want["calls"])
	}
	for _, s := range []Saved{have, want} {
		delete(s, "seconds")
		delete(s, "callList")
		// A count the renderer does not read on closed run tickets.
		for _, r := range s["runsClosed"].([]any) {
			delete(r.(map[string]any), "total")
			delete(r.(map[string]any), "done")
		}
		for _, r := range s["repos"].([]any) {
			for _, i := range r.(map[string]any)["issues"].([]any) {
				if b, ok := i.(map[string]any)["blockers"].([]any); ok && len(b) == 0 {
					delete(i.(map[string]any), "blockers")
				}
			}
		}
	}
	for k := range want {
		if !reflect.DeepEqual(have[k], want[k]) {
			g, _ := json.MarshalIndent(have[k], "", " ")
			w, _ := json.MarshalIndent(want[k], "", " ")
			t.Errorf("%s:\n got: %s\nwant: %s", k, g, w)
		}
	}
	if got.RateNote != "rate limit before: 4900 5000 1796940000; after: 4900 5000 1796940000" {
		t.Errorf("rate note: %q", got.RateNote)
	}
}

func TestCollect_FailedReadsAreErrors(t *testing.T) {
	gh := fixtureGitHub(t)
	inner := gh.Get
	gh.Get = func(path string) ([]byte, error) {
		for _, bad := range []string{"o/web/issues?state=open", "o/web/actions/workflows?", "o/web/labels", "o/api/issues?state=open&labels=run"} {
			if strings.Contains(path, bad) {
				return nil, errors.New("HTTP 502")
			}
		}
		return inner(path)
	}
	gh.GraphQL = func(string) ([]byte, error) { return nil, errors.New("HTTP 403") }
	scope := fixtureScope(t)
	scope.Missing = []string{"gone"}
	d := collectFixture(t, gh, scope).Data
	if errs := strings.Join(d.Repos[1].Errors, "\n"); strings.Count(errs, "\n") != 2 || !strings.Contains(errs, "open issues") ||
		!strings.Contains(errs, "workflows") || !strings.Contains(errs, "labels") || d.Repos[1].Setup.MissingLabels != nil {
		t.Errorf("web: %q, %+v", errs, d.Repos[1].Setup)
	}
	if d.RunsError == "" || len(d.Repos) != 3 || d.Repos[2].Repo != "gone" || len(d.Repos[2].Errors) != 1 {
		t.Errorf("runs error %q, repos %+v", d.RunsError, d.Repos)
	}
	// GraphQL refused: the blockers come from REST.
	for _, i := range d.Repos[0].Issues {
		if i.N == 5 && !reflect.DeepEqual(i.Blockers, []Blocker{{Ref: "o/web#1", Labels: []string{"human"}}}) {
			t.Errorf("blockers of #5: %+v", i.Blockers)
		}
	}
	saved, _, err := ToSaved(d)
	if err != nil {
		t.Fatal(err)
	}
	if lines := ReadErrors(saved); len(lines) != 3 {
		t.Errorf("read errors: %q", lines)
	}
	if page, err := Render(saved, fixtureNow, false); err != nil || page.Checks["Setup"].Color != "red" {
		t.Errorf("the page must still render: %v, %v", page.Checks, err)
	}
}

func TestScope(t *testing.T) {
	isolateHome(t)
	root := t.TempDir()
	api := fixtureClone(t, root, "api", nil)
	home := fixtureClone(t, root, "home", map[string]string{ScopeFile: `{"repos": ["home", "o/api", "gone"]}`})
	none := pluginsettings.Settings{}
	// The scope file is found from its own repo and from a clone beside it.
	for _, top := range []string{home.Dir, api.Dir} {
		s, err := DefaultScope(top, none)
		if err != nil || s.Text != "3 repos from scope.json" || !reflect.DeepEqual(s.Repos, []Repo{home, api}) || !reflect.DeepEqual(s.Missing, []string{"gone"}) {
			t.Errorf("from %s: %+v, %v", top, s, err)
		}
	}
	for _, name := range []string{"api", "o/api", api.Dir} {
		s, err := NamedScope(home.Dir, none, []string{name})
		if err != nil || len(s.Repos) != 1 || s.Repos[0].Slug != "o/api" || s.Text != "1 repo by --repo" {
			t.Errorf("--repo %s: %+v, %v", name, s, err)
		}
	}
	for _, name := range []string{"nope", "x/api"} {
		if _, err := NamedScope(home.Dir, none, []string{name}); err == nil {
			t.Errorf("--repo %s must fail", name)
		}
	}
	alone := fixtureClone(t, t.TempDir(), "solo", nil)
	if s, err := DefaultScope(alone.Dir, none); err != nil || s.Text != "the current repo" || len(s.Repos) != 1 {
		t.Errorf("no scope file: %+v, %v", s, err)
	}
	fixtureClone(t, root, "other", map[string]string{ScopeFile: `{"repos": ["api"]}`})
	if _, err := DefaultScope(api.Dir, none); err == nil {
		t.Error("two scope files must be an error")
	}
}

func TestPreviousAndNotify(t *testing.T) {
	var titles, bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checks.json":
			io.WriteString(w, `{"Trunk":{"s":"red","one":"x"},"Setup":{"s":"yellow","one":"y"}}`)
		case "/topic":
			b, _ := io.ReadAll(r.Body)
			titles, bodies = append(titles, r.Header.Get("Title")), append(bodies, string(b))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	previous, note := Previous(srv.URL + "/checks.json")
	if note != "" {
		t.Fatal(note)
	}
	now := map[string]Check{"Trunk": {"red", "still"}, "Setup": {"red", "2 repos"}, "Stale": {"yellow", "z"}, "Watchers": {"red", "new"}}
	if got := TurnedRed(previous, now); !reflect.DeepEqual(got, []string{"Setup", "Watchers"}) {
		t.Errorf("turned red: %v", got)
	}
	if err := Notify(srv.URL+"/topic", "Setup", "2 repos"); err != nil || titles[0] != "Optivem Flow: Setup is red" || bodies[0] != "2 repos" {
		t.Errorf("notify: %v %v %v", err, titles, bodies)
	}
	if err := Notify(srv.URL+"/secret", "Setup", "x"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a refused notification is an error that hides the topic, got %v", err)
	}
	for src, want := range map[string]string{srv.URL + "/none": "404", "": "no previous states", filepath.Join(t.TempDir(), "x"): "no previous states at"} {
		if c, note := Previous(src); c != nil || !strings.Contains(note, want) {
			t.Errorf("%q: %v, %q", src, c, note)
		}
	}
}

// No repo is cloned and there is no tracking repo: nothing is asked of GitHub,
// and the page still shows what could not be read.
func TestCollect_NoGitHubCallStillRenders(t *testing.T) {
	isolateHome(t)
	c := Collect(fixtureGitHub(t), Scope{Text: "scope.json", Missing: []string{"gone"}}, Options{Generated: "2026-12-10 12:00", Now: fixtureNow})
	saved, _, err := ToSaved(c.Data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(saved, fixtureNow, false); err != nil {
		t.Errorf("the page must still render: %v", err)
	}
	if lines := ReadErrors(saved); len(lines) != 1 {
		t.Errorf("read errors: %q", lines)
	}
}

// The page can be public: a settings error must not show a local path.
func TestCollect_SettingsErrorHasNoLocalPath(t *testing.T) {
	scope := fixtureScope(t)
	web := scope.Repos[1]
	if err := os.MkdirAll(filepath.Join(web.Dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(web.Dir, ".claude", "optivem.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	errs := strings.Join(collectFixture(t, fixtureGitHub(t), scope).Data.Repos[1].Errors, "\n")
	if !strings.Contains(errs, "could not read the settings") || strings.Contains(errs, filepath.Dir(web.Dir)) || strings.Contains(errs, "optivem.json:") {
		t.Errorf("errors: %q", errs)
	}
}

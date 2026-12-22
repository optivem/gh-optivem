package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeWorkspaceRemote stands in for gh/git: no network, clones are a mkdir.
type fakeWorkspaceRemote struct {
	existing  map[string]bool
	origins   map[string]string
	lookupErr error
	cloned    []string
}

func (f *fakeWorkspaceRemote) RepoExists(nwo string) (bool, error) {
	if f.lookupErr != nil {
		return false, f.lookupErr
	}
	return f.existing[nwo], nil
}

func (f *fakeWorkspaceRemote) Clone(nwo, dir string) error {
	f.cloned = append(f.cloned, nwo)
	return os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
}

func (f *fakeWorkspaceRemote) OriginNWO(dir string) (string, error) {
	if nwo, ok := f.origins[filepath.Base(dir)]; ok {
		return nwo, nil
	}
	return "", errors.New("no origin")
}

const sampleWorkspace = `{
	// the academy workspace
	"folders": [
		{
			"name": "home",
			"path": "home"
		},
		/* tooling */
		{
			"name": "shop",
			"path": "shop" // the sample app
		}
	],
	"settings": {
		"files.eol": "\n"
	}
}
`

func writeSampleWorkspace(t *testing.T, body string) (root, wsFile string) {
	t.Helper()
	root = t.TempDir()
	wsFile = filepath.Join(root, "test.code-workspace")
	if err := os.WriteFile(wsFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"home", "shop"} {
		if err := os.MkdirAll(filepath.Join(root, r, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, wsFile
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWorkspaceAdd_ClonesAndAppendsAtEnd(t *testing.T) {
	root, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{existing: map[string]bool{"acme/greeter": true}}
	var out bytes.Buffer
	if err := runWorkspaceAdd(wsFile, "acme/greeter", remote, &out); err != nil {
		t.Fatalf("add: %v", err)
	}
	if len(remote.cloned) != 1 || remote.cloned[0] != "acme/greeter" {
		t.Errorf("cloned = %v", remote.cloned)
	}
	if _, err := os.Stat(filepath.Join(root, "greeter", ".git")); err != nil {
		t.Errorf("clone dir missing: %v", err)
	}
	want := strings.Replace(sampleWorkspace, `"path": "shop" // the sample app
		}
	],`, `"path": "shop" // the sample app
		},
		{
			"name": "greeter",
			"path": "greeter"
		}
	],`, 1)
	if got := readFile(t, wsFile); got != want {
		t.Errorf("workspace file:\n%s\nwant:\n%s", got, want)
	}
}

func TestWorkspaceAdd_BareNameInfersOwner(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{
		existing: map[string]bool{"acme/greeter": true},
		origins:  map[string]string{"shop": "acme/shop"},
	}
	if err := runWorkspaceAdd(wsFile, "greeter", remote, &bytes.Buffer{}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if len(remote.cloned) != 1 || remote.cloned[0] != "acme/greeter" {
		t.Errorf("cloned = %v", remote.cloned)
	}
}

func TestWorkspaceAdd_AlreadyClonedSkipsClone(t *testing.T) {
	root, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	if err := os.MkdirAll(filepath.Join(root, "greeter", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	remote := &fakeWorkspaceRemote{}
	if err := runWorkspaceAdd(wsFile, "acme/greeter", remote, &bytes.Buffer{}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if len(remote.cloned) != 0 {
		t.Errorf("cloned = %v, want none", remote.cloned)
	}
	if !strings.Contains(readFile(t, wsFile), `"path": "greeter"`) {
		t.Error("entry not appended")
	}
}

func TestWorkspaceAdd_KeepsTrailingCommaAndCRLF(t *testing.T) {
	body := strings.ReplaceAll("{\n  \"folders\": [\n    {\n      \"name\": \"home\",\n      \"path\": \"home\"\n    },\n  ]\n}\n", "\n", "\r\n")
	_, wsFile := writeSampleWorkspace(t, body)
	remote := &fakeWorkspaceRemote{existing: map[string]bool{"acme/greeter": true}}
	if err := runWorkspaceAdd(wsFile, "acme/greeter", remote, &bytes.Buffer{}); err != nil {
		t.Fatalf("add: %v", err)
	}
	want := strings.ReplaceAll("{\n  \"folders\": [\n    {\n      \"name\": \"home\",\n      \"path\": \"home\"\n    },\n    {\n      \"name\": \"greeter\",\n      \"path\": \"greeter\"\n    },\n  ]\n}\n", "\n", "\r\n")
	if got := readFile(t, wsFile); got != want {
		t.Errorf("workspace file:\n%q\nwant:\n%q", got, want)
	}
}

func TestWorkspaceAdd_RepoNotFound(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{}
	err := runWorkspaceAdd(wsFile, "acme/nope", remote, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "repo acme/nope not found on GitHub") {
		t.Fatalf("want not-found error, got %v", err)
	}
	if readFile(t, wsFile) != sampleWorkspace {
		t.Error("workspace file changed on failure")
	}
}

func TestWorkspaceAdd_LookupFailureIsNotNotFound(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{lookupErr: errors.New("HTTP 401")}
	err := runWorkspaceAdd(wsFile, "acme/greeter", remote, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "could not look up") {
		t.Fatalf("want lookup error, got %v", err)
	}
}

func TestWorkspaceAdd_AlreadyPresent(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{existing: map[string]bool{"acme/shop": true}}
	err := runWorkspaceAdd(wsFile, "acme/shop", remote, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "already in the folders") {
		t.Fatalf("want already-present error, got %v", err)
	}
	if len(remote.cloned) != 0 {
		t.Errorf("cloned = %v, want none", remote.cloned)
	}
}

func TestWorkspaceAdd_InvalidArg(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	for _, arg := range []string{"a/b/c", "..", "acme/"} {
		if err := runWorkspaceAdd(wsFile, arg, &fakeWorkspaceRemote{}, &bytes.Buffer{}); err == nil {
			t.Errorf("%q: want error", arg)
		}
	}
}

func TestWorkspaceRemove_LastEntryKeepsCloneAndFormatting(t *testing.T) {
	root, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	var out bytes.Buffer
	if err := runWorkspaceRemove(wsFile, "shop", &out); err != nil {
		t.Fatalf("remove: %v", err)
	}
	want := `{
	// the academy workspace
	"folders": [
		{
			"name": "home",
			"path": "home"
		}
		/* tooling */
	],
	"settings": {
		"files.eol": "\n"
	}
}
`
	if got := readFile(t, wsFile); got != want {
		t.Errorf("workspace file:\n%s\nwant:\n%s", got, want)
	}
	clone := filepath.Join(root, "shop")
	if _, err := os.Stat(clone); err != nil {
		t.Errorf("clone was removed: %v", err)
	}
	if !strings.Contains(out.String(), clone) {
		t.Errorf("output %q does not name the clone path %s", out.String(), clone)
	}
}

func TestWorkspaceRemove_FirstEntry(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	if err := runWorkspaceRemove(wsFile, "home", &bytes.Buffer{}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	want := `{
	// the academy workspace
	"folders": [
		/* tooling */
		{
			"name": "shop",
			"path": "shop" // the sample app
		}
	],
	"settings": {
		"files.eol": "\n"
	}
}
`
	if got := readFile(t, wsFile); got != want {
		t.Errorf("workspace file:\n%s\nwant:\n%s", got, want)
	}
}

func TestWorkspaceRemove_NotPresent(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	err := runWorkspaceRemove(wsFile, "greeter", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "is not in the folders") {
		t.Fatalf("want not-present error, got %v", err)
	}
	if readFile(t, wsFile) != sampleWorkspace {
		t.Error("workspace file changed on failure")
	}
}

func TestWorkspaceAddThenRemove_RoundTrips(t *testing.T) {
	_, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{existing: map[string]bool{"acme/greeter": true}}
	if err := runWorkspaceAdd(wsFile, "acme/greeter", remote, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := runWorkspaceRemove(wsFile, "greeter", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, wsFile); got != sampleWorkspace {
		t.Errorf("round trip changed the file:\n%s", got)
	}
}

func TestWorkspaceCmd_MultipleWorkspaceFilesFails(t *testing.T) {
	root, _ := writeSampleWorkspace(t, sampleWorkspace)
	if err := os.WriteFile(filepath.Join(root, "other.code-workspace"), []byte(sampleWorkspace), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := workspaceFlagValue
	t.Cleanup(func() { workspaceFlagValue = prev })
	root2 := newRootCmd()
	root2.SetArgs([]string{"workspace", "remove", "shop", "--workspace=" + root})
	root2.SetOut(&bytes.Buffer{})
	root2.SetErr(&bytes.Buffer{})
	err := root2.Execute()
	if err == nil || !strings.Contains(err.Error(), "multiple *.code-workspace files") {
		t.Fatalf("want multiple-files error, got %v", err)
	}
}

func TestNwoFromRemoteURL(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/acme/shop.git": "acme/shop",
		"https://github.com/acme/shop":     "acme/shop",
		"git@github.com:acme/shop.git":     "acme/shop",

		"ssh://git@github.com:22/acme/shop":          "acme/shop",
		"ssh://git@ssh.github.com:443/acme/shop.git": "acme/shop",
		"git@ssh.github.com:acme/shop.git":           "acme/shop",
		"https://www.github.com/acme/shop":           "acme/shop",
		"https://token@GitHub.com/acme/shop.git":     "acme/shop",
		"git@github.com:123/shop.git":                "123/shop",
	} {
		got, err := nwoFromRemoteURL(url)
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", url, got, err, want)
		}
	}
	if _, err := nwoFromRemoteURL("https://gitlab.com/acme/shop"); err == nil {
		t.Error("want error for a non-GitHub remote")
	}
	for _, url := range []string{"https://notgithub.com/acme/shop", "git@github-work:acme/shop.git", "https://proxy.example/github.com/acme/shop"} {
		if got, err := nwoFromRemoteURL(url); err == nil {
			t.Errorf("%s: want an error, got %q", url, got)
		}
	}
}

func TestWorkspaceAddRemove_UpdatesScopeJSON(t *testing.T) {
	root, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	scope := filepath.Join(root, "home", "scope.json")
	if err := os.WriteFile(scope, []byte("{\n  \"repos\": [\n    \"home\"\n  ]\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remote := &fakeWorkspaceRemote{existing: map[string]bool{"acme/api": true}}
	var out bytes.Buffer
	if err := runWorkspaceAdd(wsFile, "acme/api", remote, &out); err != nil {
		t.Fatalf("add: %v", err)
	}
	if got, want := readFile(t, scope), "{\n  \"repos\": [\n    \"home\",\n    \"api\"\n  ]\n}\n"; got != want {
		t.Errorf("scope.json after add:\n%s\nwant:\n%s", got, want)
	}
	if err := runWorkspaceRemove(wsFile, "api", &out); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got, want := readFile(t, scope), "{\n  \"repos\": [\n    \"home\"\n  ]\n}\n"; got != want {
		t.Errorf("scope.json after remove:\n%s\nwant:\n%s", got, want)
	}
}

func TestWorkspaceAddRemove_WithoutScopeJSONUnchanged(t *testing.T) {
	root, wsFile := writeSampleWorkspace(t, sampleWorkspace)
	remote := &fakeWorkspaceRemote{existing: map[string]bool{"acme/api": true}}
	var out bytes.Buffer
	if err := runWorkspaceAdd(wsFile, "acme/api", remote, &out); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := runWorkspaceRemove(wsFile, "api", &out); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if strings.Contains(out.String(), "scope.json") {
		t.Errorf("output mentions scope.json: %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(root, "home", "scope.json")); err == nil {
		t.Error("scope.json was created")
	}
}

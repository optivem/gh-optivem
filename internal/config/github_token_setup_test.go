package config

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	oldToken  = "ghp_oldSECRET"
	goodToken = "ghp_goodSECRET"
	badToken  = "ghp_badSECRET"
)

// fakeTokenSetup accepts goodToken, rejects every other one, and records what
// was stored and printed.
type fakeTokenSetup struct {
	tokenSetup
	stored  map[string]string
	output  strings.Builder
	prompts int
}

func newFakeTokenSetup(t *testing.T, env map[string]string, answers ...string) *fakeTokenSetup {
	t.Helper()
	stubShellSleep(t)
	f := &fakeTokenSetup{stored: map[string]string{}}
	f.tokenSetup = tokenSetup{
		client: newTestClient(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Host == "ghcr.io" {
				_, _ = io.WriteString(w, `{"token":"jwt"}`)
				return
			}
			if req.Header.Get("Authorization") != "Bearer "+goodToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("X-OAuth-Scopes", "repo, workflow, write:packages, delete:packages")
			_, _ = io.WriteString(w, `{"login":"test-user"}`)
		}),
		value:       func(name string) string { return env[name] },
		interactive: func() bool { return true },
		readSecret: func(string) (string, error) {
			if f.prompts >= len(answers) {
				return "", errors.New("unexpected prompt")
			}
			f.prompts++
			return answers[f.prompts-1], nil
		},
		canStore: func() error { return nil },
		store: func(name, value string) (string, string, error) {
			f.stored[name] = value
			return "the fake store", "", nil
		},
		setenv: func(string, string) error { return nil },
		say:    func(format string, args ...any) { fmt.Fprintf(&f.output, format+"\n", args...) },
	}
	return f
}

// assertNoSecret fails when a token value shows up in the output or the error.
func (f *fakeTokenSetup) assertNoSecret(t *testing.T, err error) {
	t.Helper()
	all := f.output.String()
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, "SECRET") {
		t.Errorf("a token value leaked:\n%s", all)
	}
}

func TestTokenSetup_StoresACheckedToken(t *testing.T) {
	f := newFakeTokenSetup(t, map[string]string{"WORKFLOW_TOKEN": oldToken, "REPO_TOKEN": goodToken, "GHCR_TOKEN": goodToken}, " "+goodToken+" ")
	err := f.run()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(f.stored) != 1 || f.stored["WORKFLOW_TOKEN"] != goodToken || f.prompts != 1 {
		t.Errorf("stored %d token(s) after %d prompt(s), want only WORKFLOW_TOKEN", len(f.stored), f.prompts)
	}
	for _, want := range []string{newTokenLink("WORKFLOW_TOKEN"), "Restart VS Code and your terminals"} {
		if !strings.Contains(f.output.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, f.output.String())
		}
	}
	f.assertNoSecret(t, err)
}

func TestTokenSetup_NeverStoresARejectedToken(t *testing.T) {
	f := newFakeTokenSetup(t, nil, badToken, "not-a-tokenSECRET", "")
	err := f.run()
	if err == nil || !strings.Contains(err.Error(), "WORKFLOW_TOKEN") || !strings.Contains(err.Error(), "REPO_TOKEN") {
		t.Fatalf("error = %v, want both rejected tokens named", err)
	}
	if len(f.stored) != 0 {
		t.Errorf("stored %d token(s), want none", len(f.stored))
	}
	f.assertNoSecret(t, err)
}

func TestTokenSetup_DoesNotPromptWithoutATerminal(t *testing.T) {
	f := newFakeTokenSetup(t, nil)
	f.interactive = func() bool { return false }
	if err := f.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if f.prompts != 0 || !strings.Contains(f.output.String(), "not a terminal") {
		t.Errorf("prompts = %d, output:\n%s", f.prompts, f.output.String())
	}
}

func TestTokenStore_WindowsKeepsTheTokenOutOfTheArguments(t *testing.T) {
	var gotStdin string
	var gotArgs []string
	s := tokenStore{goos: "windows", run: func(stdin, name string, args ...string) (string, error) {
		gotStdin, gotArgs = stdin, append([]string{name}, args...)
		return "", nil
	}}
	if _, _, err := s.save("REPO_TOKEN", goodToken); err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(strings.Join(gotArgs, " "), goodToken) || gotStdin != goodToken+"\n" {
		t.Error("the token must go in on stdin only")
	}
}

func TestTokenStore_ProfileReplacesTheExportLine(t *testing.T) {
	home := t.TempDir()
	profile := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(profile, []byte("alias a=b\nexport REPO_TOKEN=old\nexport OTHER=1"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := tokenStore{goos: "linux", shell: "/bin/zsh", homeDir: func() (string, error) { return home, nil }}
	where, _, err := s.save("REPO_TOKEN", goodToken)
	if err != nil || where != profile {
		t.Fatalf("save: where = %q, err = %v", where, err)
	}
	got, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if want := "alias a=b\nexport OTHER=1\nexport REPO_TOKEN=" + goodToken + "\n"; string(got) != want {
		t.Errorf("profile = %q, want %q", got, want)
	}
}

func TestTokenStore_ProfilePath(t *testing.T) {
	home := func() (string, error) { return "h", nil }
	cases := []struct{ goos, shell, want string }{
		{"linux", "/bin/bash", ".bashrc"},
		{"darwin", "/bin/bash", ".bash_profile"}, // none of the three exists
		{"darwin", "/bin/zsh", ".zshrc"},
		{"linux", "/bin/dash", ".profile"},
	}
	for _, c := range cases {
		got, err := tokenStore{goos: c.goos, shell: c.shell, homeDir: home}.profilePath()
		if err != nil || got != filepath.Join("h", c.want) {
			t.Errorf("profilePath(%s, %s) = %q, %v", c.goos, c.shell, got, err)
		}
	}
}

func TestTokenStore_MacBashUsesTheProfileBashReads(t *testing.T) {
	cases := []struct {
		exists []string
		want   string
	}{
		{nil, ".bash_profile"},
		{[]string{".profile"}, ".profile"},
		{[]string{".bash_login", ".profile"}, ".bash_login"},
		{[]string{".bash_profile", ".bash_login", ".profile"}, ".bash_profile"},
	}
	for _, c := range cases {
		home := t.TempDir()
		for _, f := range c.exists {
			if err := os.WriteFile(filepath.Join(home, f), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s := tokenStore{goos: "darwin", shell: "/bin/bash", homeDir: func() (string, error) { return home, nil }}
		if got, err := s.profilePath(); err != nil || got != filepath.Join(home, c.want) {
			t.Errorf("with %v: profilePath = %q, %v; want %s", c.exists, got, err, c.want)
		}
	}
}

func TestTokenStore_SupportedShells(t *testing.T) {
	for _, shell := range []string{"/bin/zsh", "/bin/bash", "/bin/sh", "/bin/dash", "/bin/ksh"} {
		if err := (tokenStore{goos: "linux", shell: shell}).supported(); err != nil {
			t.Errorf("%s: %v", shell, err)
		}
	}
	for _, shell := range []string{"", "/usr/bin/fish", "/bin/tcsh", "/usr/bin/nu", "/usr/bin/pwsh"} {
		s := tokenStore{goos: "linux", shell: shell, homeDir: func() (string, error) {
			t.Fatal("no profile may be looked for")
			return "", nil
		}}
		if _, _, err := s.save("REPO_TOKEN", goodToken); err == nil {
			t.Errorf("%q: want an error", shell)
		}
	}
	if err := (tokenStore{goos: "windows"}).supported(); err != nil {
		t.Errorf("windows: %v", err)
	}
}

func TestWriteProfileExport_KeepsLinesThatSetMore(t *testing.T) {
	profile := filepath.Join(t.TempDir(), ".profile")
	kept := "export REPO_TOKEN=x; export OTHER=y\nexport REPO_TOKEN=x GHCR_TOKEN=y\nexport REPO_TOKEN=x \\\n  OTHER=z\n"
	replaced := "export REPO_TOKEN='x'\nexport REPO_TOKEN=\"x\" # mine\n"
	if err := os.WriteFile(profile, []byte(kept+replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeProfileExport(profile, "REPO_TOKEN", goodToken); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if want := kept + "export REPO_TOKEN=" + goodToken + "\n"; string(got) != want {
		t.Errorf("profile = %q, want %q", got, want)
	}
}

func TestWriteProfileExport_OnlyTheOwnerCanReadIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix file modes")
	}
	profile := filepath.Join(t.TempDir(), ".profile")
	if err := os.WriteFile(profile, []byte("a=b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(profile, 0o644); err != nil {
		t.Fatal(err)
	}
	for i, wantTightened := range []bool{true, false} {
		tightened, err := writeProfileExport(profile, "REPO_TOKEN", goodToken)
		if err != nil || tightened != wantTightened {
			t.Fatalf("write %d: tightened = %v, err = %v", i, tightened, err)
		}
		info, err := os.Stat(profile)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %o, want 600", info.Mode().Perm())
		}
	}
}

// allButWorkflow leaves WORKFLOW_TOKEN as the one token to renew.
func allButWorkflow() map[string]string {
	return map[string]string{"REPO_TOKEN": goodToken, "GHCR_TOKEN": goodToken}
}

func TestTokenSetup_DoesNotStoreAnUnderScopedOrUncheckedToken(t *testing.T) {
	cases := []struct {
		name   string
		answer func(w http.ResponseWriter)
		err    error
	}{
		{name: "under-scoped", answer: func(w http.ResponseWriter) { w.Header().Set("X-OAuth-Scopes", "repo") }},
		{name: "5xx", answer: func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }},
		{name: "network", err: errors.New("connection refused")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeTokenSetup(t, allButWorkflow(), badToken)
			happy := f.client.Transport
			f.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Authorization") != "Bearer "+badToken {
					return happy.RoundTrip(req)
				}
				if c.err != nil {
					return nil, c.err
				}
				rec := httptest.NewRecorder()
				c.answer(rec)
				return rec.Result(), nil
			})}
			err := f.run()
			if err == nil || len(f.stored) != 0 {
				t.Fatalf("error = %v, stored %d token(s); want an error and none stored", err, len(f.stored))
			}
			f.assertNoSecret(t, err)
		})
	}
}

func TestTokenSetup_GHCRExchange(t *testing.T) {
	cases := []struct {
		status      int
		wantPrompts int
		wantErr     bool
	}{
		{http.StatusForbidden, 1, false},
		{http.StatusBadGateway, 0, true},
	}
	for _, c := range cases {
		f := newFakeTokenSetup(t, map[string]string{"WORKFLOW_TOKEN": goodToken, "REPO_TOKEN": goodToken, "GHCR_TOKEN": goodToken}, "")
		happy := f.client.Transport
		f.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != "ghcr.io" {
				return happy.RoundTrip(req)
			}
			rec := httptest.NewRecorder()
			rec.WriteHeader(c.status)
			return rec.Result(), nil
		})}
		err := f.run()
		if (err != nil) != c.wantErr || f.prompts != c.wantPrompts {
			t.Errorf("exchange %d: err = %v, prompts = %d", c.status, err, f.prompts)
		}
		f.assertNoSecret(t, err)
	}
}

func TestTokenSetup_UnsupportedShellAsksForNothing(t *testing.T) {
	f := newFakeTokenSetup(t, nil)
	f.canStore = tokenStore{goos: "linux", shell: "/usr/bin/fish"}.supported
	if err := f.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	out := f.output.String()
	for _, want := range []string{newTokenLink("GHCR_TOKEN"), "fish is not supported", "set -Ux"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if f.prompts != 0 || strings.Contains(out, "saved.") {
		t.Errorf("prompts = %d, output:\n%s", f.prompts, out)
	}
}

func TestTokenSetup_StoreFailureStillReportsTheSavedOnes(t *testing.T) {
	f := newFakeTokenSetup(t, nil, goodToken, goodToken)
	f.store = func(name, _ string) (string, string, error) {
		if name == "REPO_TOKEN" {
			return "", "", errors.New("disk full")
		}
		return "the fake store", "", nil
	}
	err := f.run()
	if err == nil || !strings.Contains(err.Error(), "REPO_TOKEN") {
		t.Fatalf("error = %v, want REPO_TOKEN named", err)
	}
	if want := "Saved WORKFLOW_TOKEN to the fake store. Restart"; !strings.Contains(f.output.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, f.output.String())
	}
	f.assertNoSecret(t, err)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

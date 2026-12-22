package config

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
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
		store: func(name, value string) (string, error) {
			f.stored[name] = value
			return "the fake store", nil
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
	if _, err := s.save("REPO_TOKEN", goodToken); err != nil {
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
	where, err := s.save("REPO_TOKEN", goodToken)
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
		{"darwin", "/bin/bash", ".bash_profile"},
		{"darwin", "/bin/zsh", ".zshrc"},
		{"linux", "/bin/dash", ".profile"},
	}
	for _, c := range cases {
		got, err := tokenStore{goos: c.goos, shell: c.shell, homeDir: home}.profilePath()
		if err != nil || got != filepath.Join("h", c.want) {
			t.Errorf("profilePath(%s, %s) = %q, %v", c.goos, c.shell, got, err)
		}
	}
	if _, err := (tokenStore{shell: "/usr/bin/fish", homeDir: home}).profilePath(); err == nil {
		t.Error("fish: want an error")
	}
}

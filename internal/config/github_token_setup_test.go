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
	"time"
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
		current:     func(name string) (string, string, error) { return env[name], "", nil },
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
	for _, want := range []string{"this computer holds an old value", "Restart VS Code and your terminals"} {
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

// wantAll fails for each of wants that out lacks.
func wantAll(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// answerFor makes GitHub answer the token value with answer, any other as before.
func (f *fakeTokenSetup) answerFor(value string, answer func(w http.ResponseWriter)) {
	happy := f.client.Transport
	f.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "ghcr.io" || req.Header.Get("Authorization") != "Bearer "+value {
			return happy.RoundTrip(req)
		}
		rec := httptest.NewRecorder()
		answer(rec)
		return rec.Result(), nil
	})}
}

func expiringAnswer(w http.ResponseWriter) {
	w.Header().Set("X-OAuth-Scopes", "repo, workflow")
	w.Header().Set(githubTokenExpirationHeader, time.Now().Add(5*24*time.Hour).UTC().Format(githubTokenExpirationLayout))
	_, _ = io.WriteString(w, `{"login":"test-user"}`)
}

func TestTokenSetup_RejectedAsksForTheCurrentValueThenAdvisesRegenerating(t *testing.T) {
	env := allButWorkflow()
	env["WORKFLOW_TOKEN"] = oldToken
	f := newFakeTokenSetup(t, env)
	var prompts []string
	f.readSecret = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		if len(prompts) == 2 && !strings.Contains(f.output.String(), "Regenerate token") {
			t.Error("no regenerate advice before the second prompt")
		}
		if len(prompts) == 1 && strings.Contains(f.output.String(), "Regenerate token") {
			t.Error("advised to regenerate before asking for the current value")
		}
		return "", nil
	}
	if err := f.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[0], "current value of WORKFLOW_TOKEN") {
		t.Errorf("prompts = %q", prompts)
	}
	wantAll(t, f.output.String(), "may still show the token as valid", tokensURL+" -> click WORKFLOW_TOKEN", "stops the old value everywhere", "GitHub Actions secrets")
	f.assertNoSecret(t, nil)
}

func TestTokenSetup_MissingScopeSaysToTickItFirst(t *testing.T) {
	env := allButWorkflow()
	env["WORKFLOW_TOKEN"] = badToken
	f := newFakeTokenSetup(t, env, "")
	f.answerFor(badToken, func(w http.ResponseWriter) { w.Header().Set("X-OAuth-Scopes", "repo") })
	if err := f.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	wantAll(t, f.output.String(), "Tick the missing scope(s) workflow on the existing token first", "click WORKFLOW_TOKEN", "stops the old value everywhere")
	f.assertNoSecret(t, nil)
}

func TestTokenSetup_ExpiringAdvisesRegeneratingAndSavesAnExpiringNewValue(t *testing.T) {
	env := allButWorkflow()
	env["WORKFLOW_TOKEN"] = badToken
	f := newFakeTokenSetup(t, env, badToken)
	f.answerFor(badToken, expiringAnswer)
	err := f.run()
	if err != nil || f.stored["WORKFLOW_TOKEN"] != badToken {
		t.Fatalf("run: %v, stored %d token(s); want the expiring one saved", err, len(f.stored))
	}
	wantAll(t, f.output.String(), `click WORKFLOW_TOKEN -> "Regenerate token"`, "Warning: WORKFLOW_TOKEN expires within 14 days")
	f.assertNoSecret(t, err)
}

func TestTokenSetup_NotSetLinksTheNewTokenForm(t *testing.T) {
	f := newFakeTokenSetup(t, allButWorkflow(), "")
	if err := f.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	wantAll(t, f.output.String(), "WORKFLOW_TOKEN was not found on this computer", newTokenLink("WORKFLOW_TOKEN"))
	if strings.Contains(f.output.String(), "Regenerat") {
		t.Errorf("advised to regenerate a token that is not set:\n%s", f.output.String())
	}
}

func TestTokenSetup_UnreadableSavedValueFails(t *testing.T) {
	f := newFakeTokenSetup(t, nil)
	f.current = func(string) (string, string, error) { return "", "", errors.New("registry: access denied") }
	if err := f.run(); err == nil || !strings.Contains(err.Error(), "access denied") || f.prompts != 0 {
		t.Errorf("error = %v, prompts = %d; want the reason and no prompt", err, f.prompts)
	}
}

func TestTokenStore_CurrentReadsTheUserEnvironmentOnWindows(t *testing.T) {
	store := func(goos, env, saved string, readErr error) tokenStore {
		return tokenStore{goos: goos, getenv: func(string) string { return env },
			read: func(string, ...string) (string, error) { return saved, readErr }}
	}
	cases := []struct {
		name, goos, env, saved, want, note string
	}{
		{"newer saved value", "windows", oldToken, goodToken, goodToken, "another copy"},
		{"same value", "windows", oldToken, oldToken, oldToken, ""},
		{"no user variable", "windows", oldToken, "", oldToken, "not saved in your user environment"},
		{"not set anywhere", "windows", "", "", "", ""},
		{"not Windows", "linux", oldToken, goodToken, oldToken, ""},
	}
	for _, c := range cases {
		got, note, err := store(c.goos, c.env, c.saved, nil).current("REPO_TOKEN")
		if err != nil || got != c.want || (c.note == "") != (note == "") || !strings.Contains(note, c.note) {
			t.Errorf("%s: note = %q, err = %v, right value = %v", c.name, note, err, got == c.want)
		}
	}
	if _, _, err := store("windows", "", "", errors.New("access denied")).current("REPO_TOKEN"); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Errorf("unreadable: error = %v", err)
	}
}

func TestUseSavedTokens(t *testing.T) {
	s := tokenStore{goos: "windows", getenv: func(string) string { return oldToken },
		read: func(string, ...string) (string, error) { return goodToken, nil }}
	set := map[string]string{}
	var warned []string
	err := useSavedTokens(s, func(name, value string) error { set[name] = value; return nil }, func(w string) { warned = append(warned, w) })
	if err != nil || len(set) != 3 || set["REPO_TOKEN"] != goodToken || len(warned) != 3 {
		t.Errorf("err = %v, set %d, warned %d", err, len(set), len(warned))
	}
	if strings.Contains(strings.Join(warned, " "), "SECRET") {
		t.Error("a token value leaked")
	}
}

func TestVerifyTokenMessages(t *testing.T) {
	msg := rejectedTokenError("REPO_TOKEN").Error()
	wantAll(t, msg, "may still show the token as valid", `click REPO_TOKEN -> "Regenerate token"`, "stops the old value everywhere")
}

func TestTokenSetup_UncheckableCurrentValueGetsNoRegenerateAdvice(t *testing.T) {
	const current = "ghp_currentSECRET"
	cases := []struct {
		name     string
		github   int
		ghcr     int
		network  bool
		tokenVar string
	}{
		{name: "network", network: true, tokenVar: "WORKFLOW_TOKEN"},
		{name: "unexpected status", github: http.StatusForbidden, tokenVar: "WORKFLOW_TOKEN"},
		{name: "ghcr.io 5xx", ghcr: http.StatusBadGateway, tokenVar: "GHCR_TOKEN"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{"WORKFLOW_TOKEN": goodToken, "REPO_TOKEN": goodToken, "GHCR_TOKEN": goodToken}
			env[c.tokenVar] = oldToken
			f := newFakeTokenSetup(t, env, current)
			happy := f.client.Transport
			f.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				_, password, _ := req.BasicAuth()
				rec := httptest.NewRecorder()
				switch {
				case req.URL.Host == "ghcr.io" && password == current:
					rec.WriteHeader(c.ghcr)
				case req.Header.Get("Authorization") != "Bearer "+current:
					return happy.RoundTrip(req)
				case c.network:
					return nil, errors.New("connection refused")
				case c.github != 0:
					rec.WriteHeader(c.github)
				default:
					rec.Header().Set("X-OAuth-Scopes", "write:packages, delete:packages")
					_, _ = io.WriteString(rec, `{"login":"test-user"}`)
				}
				return rec.Result(), nil
			})}
			err := f.run()
			if err == nil || !strings.Contains(err.Error(), c.tokenVar+": could not check") || len(f.stored) != 0 || f.prompts != 1 {
				t.Errorf("err = %v, stored %d, prompts %d; want one prompt, nothing stored and a failure", err, len(f.stored), f.prompts)
			}
			wantAll(t, f.output.String(), "could not be checked")
			if strings.Contains(f.output.String(), "Regenerat") {
				t.Errorf("advised to regenerate a value that may be good:\n%s", f.output.String())
			}
			f.assertNoSecret(t, err)
		})
	}
}

func TestUseSavedTokens_AnnouncesTheTerminalsCopy(t *testing.T) {
	s := tokenStore{goos: "windows", getenv: func(string) string { return oldToken },
		read: func(string, ...string) (string, error) { return "", nil }}
	var warned []string
	if err := useSavedTokens(s, func(string, string) error { return nil }, func(w string) { warned = append(warned, w) }); err != nil {
		t.Fatal(err)
	}
	wantAll(t, strings.Join(warned, "\n"), "REPO_TOKEN is not saved in your user environment; checking this terminal's copy")
}

func TestUseSavedTokens_UnreadableValueFails(t *testing.T) {
	s := tokenStore{goos: "windows", getenv: func(string) string { return oldToken },
		read: func(string, ...string) (string, error) { return "", errors.New("access denied") }}
	err := useSavedTokens(s, func(string, string) error { t.Error("nothing may be set"); return nil }, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Errorf("error = %v, want the reason", err)
	}
}

func TestTokenSetup_UsesTheSavedValueOfAStaleTerminal(t *testing.T) {
	f := newFakeTokenSetup(t, nil)
	f.current = tokenStore{goos: "windows", getenv: func(string) string { return oldToken },
		read: func(string, ...string) (string, error) { return goodToken, nil }}.current
	set := map[string]string{}
	f.setenv = func(name, value string) error { set[name] = value; return nil }
	err := f.run()
	if err != nil || f.prompts != 0 || set["REPO_TOKEN"] != goodToken {
		t.Fatalf("err = %v, prompts = %d; want the saved value checked and used", err, f.prompts)
	}
	wantAll(t, f.output.String(), "REPO_TOKEN: this terminal has another copy than the saved value")
	f.assertNoSecret(t, err)
}

func TestVerifyMessages_MissingScopeExpiringNotSetAndRefused(t *testing.T) {
	stubShellSleep(t)
	var warn, ok string
	underScoped := githubAnswer(200, map[string]string{"X-OAuth-Scopes": "repo"})
	err := verifyGitHubToken(underScoped, "t", "WORKFLOW_TOKEN", &warn, &ok)
	if err == nil {
		t.Fatal("missing scope: want an error")
	}
	wantAll(t, err.Error(), "Tick the missing scope(s) workflow on the existing token first", "click WORKFLOW_TOKEN")
	if err = verifyGHCRToken(underScoped, "t", &warn, &ok); err == nil {
		t.Fatal("GHCR missing scope: want an error")
	}
	wantAll(t, err.Error(), "on the existing token first", "click GHCR_TOKEN")

	expiry := time.Now().Add(5 * 24 * time.Hour).UTC().Format(githubTokenExpirationLayout)
	expiring := githubAnswer(200, map[string]string{"X-OAuth-Scopes": "repo", githubTokenExpirationHeader: expiry})
	if err := verifyGitHubToken(expiring, "t", "REPO_TOKEN", &warn, &ok); err != nil {
		t.Fatal(err)
	}
	wantAll(t, warn, `click REPO_TOKEN -> "Regenerate token"`, "stops the old value everywhere")

	wantAll(t, missingEnvHint("REPO_TOKEN"), "not found on this computer", newTokenLink("REPO_TOKEN"))

	happy := newFakeTokenSetup(t, nil).client
	refusing := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "ghcr.io" {
			return happy.Transport.RoundTrip(req)
		}
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusForbidden)
		return rec.Result(), nil
	})}
	if err = verifyGHCRToken(refusing, goodToken, &warn, &ok); err == nil {
		t.Fatal("refused: want an error")
	}
	wantAll(t, err.Error(), `click GHCR_TOKEN -> "Regenerate token"`, "stops the old value everywhere")
}

// initTokens runs readInitTokens in a terminal that holds oldToken as every
// GitHub token, against a fake user environment answering saved and readErr.
func initTokens(t *testing.T, saved string, readErr error) (envTokens, string, error) {
	t.Helper()
	for _, name := range []string{"GHCR_TOKEN", "WORKFLOW_TOKEN", "REPO_TOKEN"} {
		t.Setenv(name, oldToken)
	}
	s := tokenStore{goos: "windows", getenv: os.Getenv,
		read: func(string, ...string) (string, error) { return saved, readErr }}
	var warned []string
	e, err := readInitTokens(s, os.Setenv, func(w string) { warned = append(warned, w) })
	return e, strings.Join(warned, "\n"), err
}

func TestReadInitTokens_UsesTheSavedValueOfAStaleTerminal(t *testing.T) {
	e, warned, err := initTokens(t, goodToken, nil)
	if err != nil || e.ghcrToken != goodToken || e.workflowToken != goodToken || e.repoToken != goodToken {
		t.Errorf("err = %v; want the saved value of every GitHub token", err)
	}
	if os.Getenv("REPO_TOKEN") != goodToken {
		t.Error("the rest of the run does not see the saved value")
	}
	wantAll(t, warned, "GHCR_TOKEN: this terminal has another copy than the saved value",
		"WORKFLOW_TOKEN: this terminal has another copy", "REPO_TOKEN: this terminal has another copy")
	if strings.Contains(warned, "SECRET") {
		t.Error("a token value leaked")
	}
}

func TestReadInitTokens_NoSavedValueKeepsTheProcessEnvironment(t *testing.T) {
	e, warned, err := initTokens(t, "", nil)
	if err != nil || e.ghcrToken != oldToken || e.workflowToken != oldToken || e.repoToken != oldToken {
		t.Errorf("err = %v; want this process's values", err)
	}
	wantAll(t, warned, "REPO_TOKEN is not saved in your user environment")
}

func TestReadInitTokens_UnreadableValueFails(t *testing.T) {
	e, _, err := initTokens(t, "", errors.New("access denied"))
	if err == nil || !strings.Contains(err.Error(), "access denied") || e != (envTokens{}) {
		t.Errorf("error = %v, want the reason and no tokens", err)
	}
}

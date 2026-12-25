package config

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// savedTokenStore is a Windows token store whose user environment answers
// saved and readErr for every token.
func savedTokenStore(saved string, readErr error) tokenStore {
	return tokenStore{goos: "windows", getenv: os.Getenv,
		read: func(string, ...string) (string, error) { return saved, readErr }}
}

// setTerminal gives this process every credential, with token as each of the
// GitHub tokens ("" for not set).
func setTerminal(t *testing.T, token string) {
	t.Helper()
	for _, name := range []string{"DOCKERHUB_USERNAME", "DOCKERHUB_TOKEN", "SONAR_TOKEN"} {
		t.Setenv(name, "some-other-value")
	}
	for _, name := range []string{"GHCR_TOKEN", "WORKFLOW_TOKEN", "REPO_TOKEN"} {
		t.Setenv(name, token)
	}
}

func TestShowEnvironment_ReadsWhatVerifyChecks(t *testing.T) {
	linux := savedTokenStore(goodToken, nil)
	linux.goos = "linux"
	for _, c := range []struct {
		name, terminal string
		store          tokenStore
		want, note     string
	}{
		{"stale terminal", oldToken, savedTokenStore(goodToken, nil), renderEnvValue(goodToken, true), "REPO_TOKEN: this terminal has another copy than the saved value"},
		{"not in the terminal", "", savedTokenStore(goodToken, nil), renderEnvValue(goodToken, true), "REPO_TOKEN: this terminal has another copy"},
		{"no saved value", oldToken, savedTokenStore("", nil), renderEnvValue(oldToken, true), "REPO_TOKEN is not saved in your user environment"},
		{"CI", oldToken, linux, renderEnvValue(oldToken, true), ""},
		{"not set", "", savedTokenStore("", nil), "NOT SET", ""},
		{"unreadable", oldToken, savedTokenStore("", errors.New("access denied")), "NOT READABLE: reading REPO_TOKEN from your user environment: access denied", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setTerminal(t, c.terminal)
			var out strings.Builder
			var warned []string
			showEnvironment(c.store, &out, func(w string) { warned = append(warned, w) })
			wantAll(t, out.String(), "REPO_TOKEN="+c.want+"\n", "DOCKERHUB_USERNAME=some-other-value\n")
			wantAll(t, strings.Join(warned, "\n"), c.note)
			if c.note == "" && len(warned) > 0 {
				t.Errorf("unexpected note: %v", warned)
			}
		})
	}
}

func TestMissingRequiredEnvVars_ReadsWhatVerifyChecks(t *testing.T) {
	github := []string{"GHCR_TOKEN", "WORKFLOW_TOKEN", "REPO_TOKEN"}
	linux := savedTokenStore(goodToken, nil)
	linux.goos = "linux"
	for _, c := range []struct {
		name, terminal string
		store          tokenStore
		missing        []string
		note, err      string
		used           string // REPO_TOKEN in the rest of the run
	}{
		{"stale terminal", oldToken, savedTokenStore(goodToken, nil), nil, "REPO_TOKEN: this terminal has another copy", "", goodToken},
		{"only saved", "", savedTokenStore(goodToken, nil), nil, "REPO_TOKEN: this terminal has another copy", "", goodToken},
		{"no saved value", oldToken, savedTokenStore("", nil), nil, "REPO_TOKEN is not saved in your user environment", "", oldToken},
		{"nowhere", "", savedTokenStore("", nil), github, "", "", ""},
		{"CI", oldToken, linux, nil, "", "", oldToken},
		{"CI, not set", "", linux, github, "", "", ""},
		{"unreadable", "", savedTokenStore("", errors.New("access denied")), nil, "", "reading REPO_TOKEN from your user environment: access denied", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setTerminal(t, c.terminal)
			var warned []string
			missing, err := missingRequiredEnvVars(c.store, os.Setenv, func(w string) { warned = append(warned, w) })
			if !slices.Equal(missing, c.missing) {
				t.Errorf("missing = %v, want %v", missing, c.missing)
			}
			if (err != nil) != (c.err != "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Errorf("error = %v, want %q", err, c.err)
			}
			wantAll(t, strings.Join(warned, "\n"), c.note)
			if c.note == "" && len(warned) > 0 {
				t.Errorf("unexpected note: %v", warned)
			}
			if os.Getenv("REPO_TOKEN") != c.used {
				t.Error("the rest of the run holds another REPO_TOKEN than the one checked")
			}
		})
	}
	t.Run("unreadable, with another variable missing", func(t *testing.T) {
		setTerminal(t, oldToken)
		t.Setenv("SONAR_TOKEN", "")
		missing, err := missingRequiredEnvVars(savedTokenStore("", errors.New("access denied")), os.Setenv, func(string) {})
		if !slices.Equal(missing, []string{"SONAR_TOKEN"}) || err == nil {
			t.Errorf("got %v, %v; want SONAR_TOKEN and the read error", missing, err)
		}
	})
}

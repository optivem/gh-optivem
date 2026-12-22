package config

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestNewTokenLink(t *testing.T) {
	cases := map[string]string{
		"WORKFLOW_TOKEN": "https://github.com/settings/tokens/new?scopes=repo,workflow&description=WORKFLOW_TOKEN%20for%20gh%20optivem",
		"REPO_TOKEN":     "https://github.com/settings/tokens/new?scopes=repo&description=REPO_TOKEN%20for%20gh%20optivem",
		"GHCR_TOKEN":     "https://github.com/settings/tokens/new?scopes=write:packages,read:packages,delete:packages&description=GHCR_TOKEN%20for%20gh%20optivem",
	}
	for name, want := range cases {
		if got := newTokenLink(name); got != want {
			t.Errorf("newTokenLink(%s) = %q, want %q", name, got, want)
		}
	}
}

// githubAnswer answers /user with the status and headers given.
func githubAnswer(status int, headers map[string]string) *http.Client {
	return newTestClient(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"login":"test-user"}`)
	})
}

func TestCheckGitHubToken_States(t *testing.T) {
	stubShellSleep(t)
	in := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(githubTokenExpirationLayout) }
	const day = 24 * time.Hour
	all := "repo, workflow"
	cases := []struct {
		name    string
		token   string
		status  int
		headers map[string]string
		want    tokenState
		says    string
	}{
		{"not set", "", 200, nil, tokenNotSet, "not set"},
		{"rejected", "t", 401, nil, tokenRejected, "expired or revoked"},
		{"missing scope", "t", 200, map[string]string{"X-OAuth-Scopes": "repo"}, tokenMissingScope, "workflow"},
		{"no scopes at all", "t", 200, map[string]string{"X-OAuth-Scopes": ""}, tokenMissingScope, "it has: none"},
		{"expiring", "t", 200, map[string]string{"X-OAuth-Scopes": all, githubTokenExpirationHeader: in(13 * day)}, tokenExpiring, "expires within 14 days"},
		{"valid with expiry", "t", 200, map[string]string{"X-OAuth-Scopes": all, githubTokenExpirationHeader: in(60 * day)}, tokenValid, "valid until "},
		{"valid without expiry", "t", 200, map[string]string{"X-OAuth-Scopes": all}, tokenValid, "no expiry date"},
		{"fine-grained", "t", 200, nil, tokenValid, "valid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := checkGitHubToken(githubAnswer(tc.status, tc.headers), "WORKFLOW_TOKEN", tc.token)
			if err != nil {
				t.Fatalf("checkGitHubToken: %v", err)
			}
			if st.state != tc.want {
				t.Errorf("state = %d, want %d", st.state, tc.want)
			}
			if !strings.Contains(st.describe(), tc.says) {
				t.Errorf("describe() = %q, want it to contain %q", st.describe(), tc.says)
			}
		})
	}
}

func TestCheckGitHubToken_UnexpectedStatusIsAnError(t *testing.T) {
	stubShellSleep(t)
	if _, err := checkGitHubToken(githubAnswer(http.StatusForbidden, nil), "REPO_TOKEN", "t"); err == nil {
		t.Fatal("expected an error for HTTP 403")
	}
}

func TestCheckGitHubToken_WritePackagesImpliesRead(t *testing.T) {
	client := githubAnswer(200, map[string]string{"X-OAuth-Scopes": "write:packages, delete:packages"})
	st, err := checkGitHubToken(client, "GHCR_TOKEN", "t")
	if err != nil || st.state != tokenValid {
		t.Fatalf("state = %d, missing %v, err %v; want valid", st.state, st.missing, err)
	}
}

func TestVerifyGitHubToken_FailureCarriesTheLink(t *testing.T) {
	stubShellSleep(t)
	var warn, ok string
	err := verifyGitHubToken(githubAnswer(200, map[string]string{"X-OAuth-Scopes": "repo"}), "t", "WORKFLOW_TOKEN", &warn, &ok)
	if err == nil || !strings.Contains(err.Error(), newTokenLink("WORKFLOW_TOKEN")) {
		t.Fatalf("error = %v, want the new-token link", err)
	}
}

func TestVerifyGitHubToken_ExpiringPassesWithLink(t *testing.T) {
	var warn, ok string
	expiry := time.Now().Add(5 * 24 * time.Hour).UTC().Format(githubTokenExpirationLayout)
	client := githubAnswer(200, map[string]string{"X-OAuth-Scopes": "repo", githubTokenExpirationHeader: expiry})
	if err := verifyGitHubToken(client, "t", "REPO_TOKEN", &warn, &ok); err != nil {
		t.Fatalf("verifyGitHubToken: %v", err)
	}
	if !strings.Contains(warn, newTokenLink("REPO_TOKEN")) || !strings.HasPrefix(ok, "valid until ") {
		t.Errorf("warn = %q, ok = %q", warn, ok)
	}
}

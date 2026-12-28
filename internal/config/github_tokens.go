// The GitHub tokens gh-optivem reads (WORKFLOW_TOKEN, REPO_TOKEN, GHCR_TOKEN):
// the scopes each needs, the link that opens GitHub's new-token form with them
// ticked, and the one check of a token's state that `environment verify` and
// `environment setup` share.
package config

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// githubTokenSpec is one GitHub token and the classic scopes it needs, as
// listed in docs/setup.md.
type githubTokenSpec struct {
	name   string
	scopes []string
}

var githubTokenSpecs = []githubTokenSpec{
	{"WORKFLOW_TOKEN", []string{"repo", "workflow"}},
	{"REPO_TOKEN", []string{"repo"}},
	{"GHCR_TOKEN", []string{"write:packages", "read:packages", "delete:packages"}},
}

// verifyTokenSpec is the token of the gh-acceptance pipeline and the meta
// stages: they scaffold test repos (repo), push their workflow files (workflow)
// and delete those repos (delete_repo). It is not in githubTokenSpecs, because
// this computer does not need it.
var verifyTokenSpec = githubTokenSpec{"VERIFY_TOKEN", []string{"repo", "workflow", "delete_repo"}}

// githubTokenScopes returns the scopes the named token needs.
func githubTokenScopes(name string) []string {
	if name == verifyTokenSpec.name {
		return verifyTokenSpec.scopes
	}
	for _, s := range githubTokenSpecs {
		if s.name == name {
			return s.scopes
		}
	}
	return nil
}

// newTokenLink is GitHub's new classic token form with the scopes ticked.
func newTokenLink(name string) string {
	return fmt.Sprintf("https://github.com/settings/tokens/new?scopes=%s&description=%s",
		strings.Join(githubTokenScopes(name), ","), url.PathEscape(name+" for gh optivem"))
}

// tokensURL lists the user's classic tokens, where one is edited or regenerated.
const tokensURL = "https://github.com/settings/tokens"

// rejectedNote explains a 401: it is about the stored value, not the token.
const rejectedNote = "GitHub rejects the value stored on this computer. The token list may still show the token as valid: " +
	"then this computer holds an old value to replace."

// renewAdvice says, line by line, what to do about the named token in state
// st. A token that exists is regenerated (it keeps its name and scopes) or
// given the missing scope; only one that is not set starts from the new-token
// form.
func renewAdvice(name string, st githubTokenStatus) []string {
	if st.state == tokenNotSet {
		return []string{fmt.Sprintf("%s was not found on this computer. Make a new one, the scopes are ticked: %s", name, newTokenLink(name))}
	}
	var lines []string
	if st.state == tokenMissingScope {
		lines = append(lines,
			fmt.Sprintf("Tick the missing scope(s) %s on the existing token first: %s -> click %s -> tick them -> Update token (the value stays the same).",
				strings.Join(st.missing, ", "), tokensURL, name),
			`Don't have its value? Then click "Regenerate token" there.`)
	} else {
		lines = append(lines, fmt.Sprintf(`Regenerate the existing token (it keeps its name and scopes): %s -> click %s -> "Regenerate token".`, tokensURL, name))
	}
	return append(lines,
		"Regenerating stops the old value everywhere: update your other computers and any GitHub Actions secrets that use it.",
		fmt.Sprintf("No %s in the list? Make a new one, the scopes are ticked: %s", name, newTokenLink(name)))
}

// tokenState is what GitHub says about a token.
type tokenState int

const (
	tokenValid tokenState = iota
	tokenExpiring
	tokenNotSet
	tokenRejected
	tokenMissingScope
)

// tokenExpiringWindow is how close to its expiry a token counts as expiring.
const tokenExpiringWindow = 14 * 24 * time.Hour

type githubTokenStatus struct {
	state tokenState
	// missing lists the needed scopes the token lacks; scopes is what it has.
	missing []string
	scopes  string
	// scopesUnreported is set for a token GitHub accepts without saying what
	// scopes it has (a fine-grained one).
	scopesUnreported bool
	// expiresAt is zero when GitHub reports no expiry, or one that cannot be
	// read; expiryRaw then holds the unread value.
	expiresAt time.Time
	expiryRaw string
	// login is the account the token belongs to.
	login string
}

// expiry says until when the token is good.
func (s githubTokenStatus) expiry() string {
	switch {
	case !s.expiresAt.IsZero():
		return "valid until " + s.expiresAt.Format("2006-01-02")
	case s.expiryRaw != "":
		return "valid, expires " + s.expiryRaw
	}
	return "valid, no expiry date"
}

// describe is the one-line state of the token.
func (s githubTokenStatus) describe() string {
	switch s.state {
	case tokenNotSet:
		return "not set"
	case tokenRejected:
		return "expired or revoked (GitHub says 401)"
	case tokenMissingScope:
		return fmt.Sprintf("missing the scope(s) %s (it has: %s)", strings.Join(s.missing, ", "), orNone(s.scopes))
	case tokenExpiring:
		return fmt.Sprintf("expires within %d days (%s)", int(tokenExpiringWindow.Hours()/24), s.expiry())
	}
	return s.expiry()
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// parseTokenExpiry reads GitHub's token expiration header, which names the
// zone either as an abbreviation or as an offset.
func parseTokenExpiry(raw string) (time.Time, bool) {
	for _, layout := range []string{githubTokenExpirationLayout, "2006-01-02 15:04:05 -0700"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// checkGitHubToken asks GitHub about the named token. An error means its state
// could not be determined (network, unexpected HTTP status); it never carries
// the token value.
func checkGitHubToken(client *http.Client, name, value string) (githubTokenStatus, error) {
	if value == "" {
		return githubTokenStatus{state: tokenNotSet}, nil
	}
	resp, err := githubUserAuthCheck(client, value)
	if err != nil {
		return githubTokenStatus{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return githubTokenStatus{state: tokenRejected}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return githubTokenStatus{}, fmt.Errorf("unexpected HTTP %d from GitHub", resp.StatusCode)
	}

	st := githubTokenStatus{state: tokenValid}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return githubTokenStatus{}, fmt.Errorf(errFmtNetwork, err)
	}
	var user struct {
		Login string `json:"login"`
	}
	// An unreadable body leaves login empty; only the GHCR exchange needs it,
	// and it fails on an empty one.
	_ = json.Unmarshal(body, &user)
	st.login = user.Login

	if raw := resp.Header.Get(githubTokenExpirationHeader); raw != "" {
		if at, ok := parseTokenExpiry(raw); ok {
			st.expiresAt = at
			if time.Until(at) <= tokenExpiringWindow {
				st.state = tokenExpiring
			}
		} else {
			st.expiryRaw = raw
		}
	}

	// X-OAuth-Scopes is comma-separated for classic PATs (e.g. "repo, workflow")
	// and absent for fine-grained tokens. Those are valid here, with
	// scopesUnreported set: on this computer later steps surface a clearer error
	// if a permission is missing, and `setup --org` refuses them.
	if _, classic := resp.Header[http.CanonicalHeaderKey("X-OAuth-Scopes")]; !classic {
		st.scopesUnreported = true
		return st, nil
	}
	st.scopes = resp.Header.Get("X-OAuth-Scopes")
	for _, want := range githubTokenScopes(name) {
		// write:packages implies read:packages.
		implied := want == "read:packages" && scopeContains(st.scopes, "write:packages")
		if !implied && !scopeContains(st.scopes, want) {
			st.missing = append(st.missing, want)
		}
	}
	if len(st.missing) > 0 {
		st.state = tokenMissingScope
	}
	return st, nil
}

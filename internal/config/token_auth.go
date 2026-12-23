// Package config — environment verification: local-tool presence + token
// authentication.
//
// VerifyEnvironment is the single entry point. It runs three classes of
// check in one pass:
//
//   - Local-tool presence (gh CLI auth, actionlint) — always runs, since
//     these have no dependency on env-var values. See tool_checks.go.
//   - Env-var presence — collects every missing required variable.
//   - Live provider auth — POST/GET against Docker Hub, SonarCloud, and
//     GitHub /user for each token, in parallel. Only runs when all env
//     vars are present (each call needs its token value).
//
// All failures are collected and surfaced together, so the user fixes
// everything in one pass instead of fix-one-rerun-discover-next.
//
// Note: provider checks run from the user's local IP, not the GitHub
// Actions runner IP that will later execute the scaffolded workflows. A
// token valid here can still be rate-limited from the runner side (Docker
// Hub free tier in particular). This catches the common cases —
// expired/revoked PATs, wrong username, missing scopes — not IP-based
// throttling.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/shell"
)

// ghCLILabel is the check name under which the gh CLI probes are reported.
const ghCLILabel = "gh CLI"

// tokenAuthTimeout is the per-request cap. Providers usually answer in
// <500ms; anything over this means a network problem the user needs to
// resolve before scaffolding anyway.
const tokenAuthTimeout = 10 * time.Second

// Shared error format strings so failures across providers look identical.
const (
	errFmtBuildRequest = "build request: %w"
	errFmtNetwork      = "network error: %w"
)

type checkResult struct {
	name string // e.g. "gh CLI", "DOCKERHUB_TOKEN"
	err  error  // nil on success
}

// verifyDockerHubAuth posts username+token to Docker Hub's login endpoint.
// A valid PAT returns 200 with a JWT; anything else is an auth failure.
//
// Wrapped in shell.RetryWithPolicy so a transient 5xx / network blip from
// hub.docker.com doesn't kill the verify pass — same regex/backoff bash
// gh-retry / sonar-retry use. 4xx (incl. 401) is hard-fail and surfaces
// immediately as today.
func verifyDockerHubAuth(client *http.Client, username, token string) error {
	body, _ := json.Marshal(map[string]string{"username": username, "password": token})

	var statusCode int
	var respBody []byte
	_, retryErr := shell.RetryWithPolicy(
		shell.RetryTransient(), shell.RetryHardFail(), "dockerhub-retry",
		func() (string, error) {
			req, err := http.NewRequest("POST", "https://hub.docker.com/v2/users/login", strings.NewReader(string(body)))
			if err != nil {
				return "", fmt.Errorf(errFmtBuildRequest, err)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return err.Error(), fmt.Errorf(errFmtNetwork, err)
			}
			defer resp.Body.Close()
			statusCode = resp.StatusCode
			respBody, _ = io.ReadAll(resp.Body)
			summary := fmt.Sprintf("HTTP %d\n%s", statusCode, string(respBody))
			if statusCode >= 500 {
				return summary, fmt.Errorf("HTTP %d from Docker Hub", statusCode)
			}
			return summary, nil
		})
	if retryErr != nil && statusCode == 0 {
		return retryErr
	}

	switch statusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return fmt.Errorf("Docker Hub rejected credentials (HTTP 401).\n    "+
			"Check DOCKERHUB_USERNAME (%q) matches the owner of DOCKERHUB_TOKEN,\n    "+
			"and that the PAT is Active at https://app.docker.com/settings/personal-access-tokens\n    "+
			"(Read-only access is enough)", username)
	default:
		return fmt.Errorf("unexpected HTTP %d from Docker Hub: %s", statusCode, truncate(string(respBody), 200))
	}
}

// verifySonarToken calls SonarCloud's token validation endpoint.
// A revoked/wrong token returns {"valid":false} with HTTP 200, not an error
// status, so we need to parse the body.
//
// Wrapped in shell.RetryWithPolicy so a transient 5xx / network blip from
// sonarcloud.io doesn't kill the verify pass.
func verifySonarToken(client *http.Client, token string) error {
	var statusCode int
	var respBody []byte
	_, retryErr := shell.RetryWithPolicy(
		shell.RetryTransient(), shell.RetryHardFail(), "sonar-retry",
		func() (string, error) {
			req, err := http.NewRequest("GET", "https://sonarcloud.io/api/authentication/validate", nil)
			if err != nil {
				return "", fmt.Errorf(errFmtBuildRequest, err)
			}
			// Bearer token auth, consistent with the other SonarCloud callers.
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := client.Do(req)
			if err != nil {
				return err.Error(), fmt.Errorf(errFmtNetwork, err)
			}
			defer resp.Body.Close()
			statusCode = resp.StatusCode
			respBody, _ = io.ReadAll(resp.Body)
			summary := fmt.Sprintf("HTTP %d\n%s", statusCode, string(respBody))
			if statusCode >= 500 {
				return summary, fmt.Errorf("HTTP %d from SonarCloud", statusCode)
			}
			return summary, nil
		})
	if retryErr != nil && statusCode == 0 {
		return retryErr
	}

	if statusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP %d from SonarCloud", statusCode)
	}
	var v struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal(respBody, &v); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	if !v.Valid {
		return fmt.Errorf("SonarCloud token is not valid (expired or revoked).\n    " +
			"Generate a new one at https://sonarcloud.io/account/security " +
			"and set it as SONAR_TOKEN")
	}
	return nil
}

// githubUserAuthCheck calls GitHub's /user endpoint with the given Bearer
// token. Two retry layers compose:
//
//   - Inner (shell.RetryWithPolicy): retries 5xx / network transients with the
//     standard 4-attempt 5s/15s/45s backoff. A successful 401 still returns to
//     the outer layer for the per-token-throttle 401-retry below.
//   - Outer (one-shot 401-retry): when concurrent matrix jobs hit
//     api.github.com with the same PAT, GitHub's per-token throttling can
//     return a transient 401 (rather than 429/403) even though the token is
//     valid. Without this, a single transient miss kills the whole acceptance
//     job; one retry makes that vanishingly rare.
//
// Caller is responsible for closing the returned response body.
func githubUserAuthCheck(client *http.Client, token string) (*http.Response, error) {
	do := func() (*http.Response, error) {
		var statusCode int
		var hdrs http.Header
		var respBody []byte
		_, retryErr := shell.RetryWithPolicy(
			shell.RetryTransient(), shell.RetryHardFail(), "github-auth-retry",
			func() (string, error) {
				req, err := http.NewRequest("GET", "https://api.github.com/user", nil)
				if err != nil {
					return "", fmt.Errorf(errFmtBuildRequest, err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Accept", "application/vnd.github+json")
				resp, err := client.Do(req)
				if err != nil {
					return err.Error(), fmt.Errorf(errFmtNetwork, err)
				}
				defer resp.Body.Close()
				statusCode = resp.StatusCode
				hdrs = resp.Header
				respBody, _ = io.ReadAll(resp.Body)
				summary := fmt.Sprintf("HTTP %d\n%s", statusCode, string(respBody))
				if statusCode >= 500 {
					return summary, fmt.Errorf("HTTP %d from GitHub", statusCode)
				}
				return summary, nil
			})
		if retryErr != nil && statusCode == 0 {
			return nil, retryErr
		}
		// Reconstruct a response so the outer caller can keep using
		// resp.Header.Get / resp.Body.Close / resp.StatusCode unchanged.
		return &http.Response{
			StatusCode: statusCode,
			Header:     hdrs,
			Body:       io.NopCloser(strings.NewReader(string(respBody))),
		}, nil
	}

	resp, err := do()
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}
	resp.Body.Close()

	// 2-5s jittered backoff so concurrent retriers don't re-collide.
	time.Sleep(2*time.Second + time.Duration(rand.IntN(3001))*time.Millisecond)

	return do()
}

// verifyGitHubToken checks the named token's state with GitHub (see
// checkGitHubToken) and fails when it is rejected or lacks a needed scope.
//
// warn receives any expiry advisory (via expiryWarning) so the caller can
// print it after the category's OK/FAIL lines instead of mid-check; left
// untouched (empty) when there's nothing to report. ok receives the word for
// the passing line, which says until when the token is valid.
func verifyGitHubToken(client *http.Client, token, name string, warn, ok *string) error {
	st, err := checkGitHubToken(client, name, token)
	if err != nil {
		return err
	}
	switch st.state {
	case tokenRejected:
		return rejectedTokenError(name)
	case tokenMissingScope:
		return fmt.Errorf("%s is missing required scope(s) %s (current scopes: %s).\n    %s",
			name, strings.Join(st.missing, " + "), orNone(st.scopes), adviceBlock(name, st))
	}
	*warn = expiryWarning(st, name)
	*ok = st.expiry()
	return nil
}

// adviceBlock is renewAdvice as the indented lines of an error or warning.
func adviceBlock(name string, st githubTokenStatus) string {
	return strings.Join(renewAdvice(name, st), "\n    ")
}

func rejectedTokenError(name string) error {
	return fmt.Errorf("GitHub rejected %s (HTTP 401 — token expired or revoked).\n    %s\n    %s\n    "+
		"Then set it as %s, or run `gh optivem environment setup`",
		name, rejectedNote, adviceBlock(name, githubTokenStatus{state: tokenRejected}), name)
}

// verifyGHCRToken validates the GHCR_TOKEN as a GitHub PAT via the GitHub
// API, confirms it carries the 'write:packages' (which implies
// 'read:packages') scope required to pull/push images from GHCR and the
// 'delete:packages' scope the scaffolded cleanup.yml deletes versions with, then
// exercises the actual ghcr.io OCI bearer-token exchange the runtime
// pipelines depend on (see ghcrOCITokenExchange) — the api.github.com check
// alone can pass for a token that ghcr.io's own auth flow still rejects.
//
// warn and ok are as in verifyGitHubToken.
func verifyGHCRToken(client *http.Client, token string, warn, ok *string) error {
	const name = "GHCR_TOKEN"
	st, err := checkGitHubToken(client, name, token)
	if err != nil {
		return err
	}
	switch st.state {
	case tokenRejected:
		return rejectedTokenError(name)
	case tokenMissingScope:
		// The scaffolded cleanup.yml deletes GHCR package versions with this
		// token; without delete:packages its real (non-dry-run) deletes get a 403.
		if len(st.missing) == 1 && st.missing[0] == "delete:packages" {
			return fmt.Errorf("GHCR_TOKEN is missing the delete:packages scope (current scopes: %s).\n    "+
				"The scaffolded cleanup workflow deletes GHCR package versions with it.\n    %s",
				orNone(st.scopes), adviceBlock(name, st))
		}
		return fmt.Errorf("GHCR_TOKEN is missing required package scopes %s (current scopes: %s).\n    %s",
			strings.Join(st.missing, " + "), orNone(st.scopes), adviceBlock(name, st))
	}

	*warn = expiryWarning(st, name)
	*ok = st.expiry()
	err = ghcrTokenExchange(client, token, st.login)
	// Only a refusal is about the token; then it is renewed like any other.
	var refused ghcrTokenRefused
	if errors.As(err, &refused) {
		return fmt.Errorf("%w\n    %s", err, adviceBlock(name, st))
	}
	return err
}

// ghcrTokenExchange runs ghcrOCITokenExchange for the token's account.
func ghcrTokenExchange(client *http.Client, token, login string) error {
	if login == "" {
		return fmt.Errorf("could not determine the GitHub account for GHCR_TOKEN (empty /user response) — " +
			"cannot verify the ghcr.io token exchange")
	}
	return ghcrOCITokenExchange(client, token, login)
}

// ghcrOCITokenExchange performs the same ghcr.io OCI bearer-token exchange
// the runtime pipelines rely on (academy/actions/shared/ghcr-probe.sh:38-49),
// so a token that fails the real registry auth flow is caught here instead
// of only in a scheduled CI run.
//
// The scope path is scopeOwner + a fixed "probe" placeholder repo, not a
// real package — confirmed live against ghcr.io/token that the exchange
// issues a bearer identically whether the scoped repo exists or not (a
// missing package fails the later manifest request, not the token exchange
// itself), so no real target package is needed to validate the token.
func ghcrOCITokenExchange(client *http.Client, token, scopeOwner string) error {
	url := fmt.Sprintf("https://ghcr.io/token?service=ghcr.io&scope=repository:%s/probe:pull", scopeOwner)

	var statusCode int
	var respBody []byte
	_, retryErr := shell.RetryWithPolicy(
		shell.RetryTransient(), shell.RetryHardFail(), "ghcr-token-exchange-retry",
		func() (string, error) {
			req, err := http.NewRequest("GET", url, nil)
			if err != nil {
				return "", fmt.Errorf(errFmtBuildRequest, err)
			}
			req.SetBasicAuth("x-access-token", token)
			resp, err := client.Do(req)
			if err != nil {
				return err.Error(), fmt.Errorf(errFmtNetwork, err)
			}
			defer resp.Body.Close()
			statusCode = resp.StatusCode
			respBody, _ = io.ReadAll(resp.Body)
			summary := fmt.Sprintf("HTTP %d\n%s", statusCode, string(respBody))
			if statusCode >= 500 {
				return summary, fmt.Errorf("HTTP %d from ghcr.io", statusCode)
			}
			return summary, nil
		})
	if retryErr != nil && statusCode == 0 {
		return retryErr
	}

	var body struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(respBody, &body)
	if body.Token == "" {
		err := fmt.Errorf("Failed to obtain a GHCR registry token from ghcr.io (HTTP %d) — the OCI token "+
			"exchange the runtime pipelines depend on returned no bearer.\n    "+
			"Verify GHCR_TOKEN carries write:packages + read:packages + delete:packages scopes and is not expired/revoked\n    "+
			"at https://github.com/settings/tokens\n    Response: %s",
			statusCode, truncate(string(respBody), 200))
		// Only an answer about the token itself says it is bad; a 5xx or a
		// rate limit leaves its state unknown.
		switch statusCode {
		case http.StatusOK, http.StatusUnauthorized, http.StatusForbidden:
			return ghcrTokenRefused{err}
		}
		return err
	}
	return nil
}

// ghcrTokenRefused marks a token exchange that ghcr.io answered by refusing
// the token.
type ghcrTokenRefused struct{ error }

// githubTokenExpirationHeader is set by GitHub on classic-PAT responses
// (absent for fine-grained tokens and OAuth apps).
const githubTokenExpirationHeader = "github-authentication-token-expiration"

// githubTokenExpirationLayout matches GitHub's documented format, e.g.
// "2026-07-08 00:00:00 UTC".
const githubTokenExpirationLayout = "2006-01-02 15:04:05 MST"

// expiryWarnThreshold bounds how far out an expiry date is even worth
// surfacing. Below this, a token 2+ months from expiring would log a WARN
// line on every single run — noise the user has to re-dismiss every time,
// for a date with nothing actionable about it yet.
const expiryWarnThreshold = 30 * 24 * time.Hour

// expiryWarning returns a warning message once the token is within
// expiryWarnThreshold of expiring — escalated, with the renewal advice, inside
// tokenExpiringWindow. Returns "" when there's nothing to report: no expiry
// (never expires, fine-grained token, unreadable header) or one still further
// out than the threshold.
//
// Returns rather than logs directly so the caller can hold every check's
// warning until its whole category (e.g. "Environment variables:") has
// printed its OK/FAIL lines — otherwise a fast-resolving check's warning
// would print out of order, ahead of a still-running sibling's pass/fail
// line, since these run concurrently under runChecks.
func expiryWarning(st githubTokenStatus, name string) string {
	if st.expiresAt.IsZero() {
		return ""
	}
	until := time.Until(st.expiresAt)
	if until > expiryWarnThreshold {
		return ""
	}
	if st.state == tokenExpiring {
		return fmt.Sprintf("%s expires %s (in %s) — rotate it soon; this backs a cron-scheduled pipeline "+
			"that will start failing silently once it lapses.\n    %s",
			name, st.expiresAt.Format("2006-01-02"), until.Round(time.Hour), adviceBlock(name, st))
	}
	return fmt.Sprintf("%s expires %s.", name, st.expiresAt.Format("2006-01-02"))
}

// VerifyEnvironment runs every readiness check the gh-optivem CLI needs
// before scaffolding can succeed:
//
//   - Local-tool presence (gh CLI auth, actionlint, bash, docker) — see
//     tool_checks.go. bash and docker are unconditional: every scaffold
//     runs shell commands and runs its system locally through
//     `docker compose`, whatever it deploys to.
//   - Per-language toolchains (npm / dotnet / java), in the versions the
//     template's template.yaml names — gated on `langs`; nil/empty `langs`
//     skips this class entirely, and the read of template.yaml with it.
//     With `langs` populated, each unique entry adds one check that runs in
//     the same parallel fan-out as the rest (toolchainChecks).
//   - Required env-var presence: DOCKERHUB_TOKEN, SONAR_TOKEN, GHCR_TOKEN,
//     WORKFLOW_TOKEN, REPO_TOKEN, plus DOCKERHUB_USERNAME (an account
//     name, not a token).
//   - Live provider auth for each token (parallel HTTP calls).
//
// Local-tool checks always run, since they have no env-var dependency.
// Live HTTP checks only run when all required env vars are present — each
// call needs its token value — but missing-var errors are aggregated
// alongside any tool-check failures so the user sees everything broken in
// one pass.
//
// Workflow-only inputs (e.g. VERIFY_TOKEN, used by the gh-acceptance
// meta-test for `gh api` calls) are out of scope — those are validated by
// the workflow's own preflight steps.
//
// Designed to be invoked from a CI preflight job — fails fast before the
// scaffolding matrix fans out, so a single missing tool or expired
// credential surfaces once instead of once per matrix combo.
//
// Returns nil on full success, otherwise an aggregated error listing every
// failure. On nil return, prints one success line per check via the log
// package (caller is responsible for log.Init).
func VerifyEnvironment(langs []string) error {
	if err := useSavedTokens(newTokenStore(), os.Setenv, log.Warn); err != nil {
		return err
	}
	return verifyEnvironmentWithClient(toolchainChecks(langs), &http.Client{Timeout: tokenAuthTimeout})
}

// VerifyInitEnvironment is VerifyEnvironment for init: the toolchains of
// langs must be installed, in whatever version. template is the manifest init
// scaffolds from; its versions, if it names any, fill the install hints.
func VerifyInitEnvironment(langs []string, template *TemplateManifest) error {
	return verifyEnvironmentWithClient(compilerChecksFor(langs, template), &http.Client{Timeout: tokenAuthTimeout})
}

// verifyEnvironmentWithClient is the testable form of VerifyEnvironment: the
// caller supplies the *http.Client used for every live provider auth call.
// Tests substitute a fakeRoundTripper (see token_auth_test.go) so the
// aggregated-failure surface can be exercised without real network. The
// public VerifyEnvironment and VerifyInitEnvironment are one-line wrappers that
// inject the default timeout-bounded client. langChecks are the per-language
// toolchain checks, run with the other tool checks.
func verifyEnvironmentWithClient(langChecks []check, client *http.Client) error {
	log.Info("Verifying environment...")

	// Phase 1: local tool / compiler presence. These have no dependency on
	// env-var values, and run — and are reported — before anything
	// credential-related: a user fixes their toolchain first, then worries
	// about secrets, so the check order matches that.
	// `check` is package-level (see tool_checks.go) so compilerChecksFor can
	// return []check directly.
	//
	// scopeResults is populated by verifyGhAuth (in requiredGhScopes order)
	// but printed as its own "Scopes:" section below, once every tool check
	// has settled — not interleaved mid-check the way it used to be, and not
	// nested under "gh CLI" either, since a gh scope is conceptually
	// its own kind of thing (an auth grant, not a tool).
	//
	// scopeErr holds the missing-scope error, if any, separately from the
	// "gh CLI: authenticated" check's own return value: the Scopes: section
	// already names each missing scope on its own line, so folding the same
	// fact into that check's pass/fail would print it a second time as its
	// generic FAIL line. It's still added to toolFailures below (without
	// going through that generic line) so the aggregated summary keeps the
	// "Grant them: gh auth refresh -s ..." instruction.
	var scopeResults []scopeStatus
	var scopeErr error
	toolChecks := []check{
		// installed / authenticated are siblings (like docker's
		// installed/running below) so a missing binary and a bad auth are
		// two distinguishable lines instead of one check's error message
		// trying to cover both.
		{ghCLILabel, verifyGhInstalled, "installed"},
		{ghCLILabel, func() error { return verifyGhAuth(&scopeResults, &scopeErr) }, "authenticated"},
		{"actionlint", verifyActionlint, "installed"},
		{"bash", verifyBash, "installed"},
		// docker is unconditional, not deploy-target-gated: every scaffold
		// runs its system locally through `docker compose`, whatever it
		// deploys to. Installed/running are siblings (see verifyDockerInstalled)
		// so "not installed" and "installed but not usable" are distinguishable.
		{"docker", verifyDockerInstalled, "installed"},
		{"docker", verifyDockerRunning, "running"},
	}
	// claude runs every ATDD agent as a subprocess, so `implement` needs it —
	// but CI runners scaffold without ever implementing, and have no claude.
	// Opt out there with GH_OPTIVEM_SKIP_CLAUDE_CHECK; the skip is logged so a
	// green verify never hides a silently dropped check.
	skipClaude, err := claudeCheckSkipped()
	if err != nil {
		return err
	}
	if skipClaude {
		log.Info("Skipping claude check (" + skipClaudeCheckEnv + " set).")
	} else {
		toolChecks = append(toolChecks, check{"claude", verifyClaude, "installed"})
	}
	toolChecks = append(toolChecks, langChecks...)

	log.Section("Tools:")
	toolFailures := runChecks(toolChecks)

	// scopeResults is empty when gh never got far enough to report scopes
	// (not found, not authenticated, or a token type that carries none) —
	// nothing to show as its own section in that case.
	logScopeResults(scopeResults)
	if scopeErr != nil {
		toolFailures = append(toolFailures, checkResult{name: ghCLILabel, err: scopeErr})
	}

	// Phase 2: environment variables — presence first, then live provider
	// auth for whichever tokens are required. Runs only after every tool
	// check has completed, so both the check order and the reported failure
	// order are "tools, then scopes, then environment variables".
	e := readEnvTokens()

	// requiredEnvVars is the single source shared with the presence-only
	// preflight check (MissingRequiredEnvVars), so both surfaces agree on
	// which credentials count as required.
	missing := missingRequiredEnvNames()

	// The GitHub tokens that are set are always checked, so each one's state
	// and expiry show even while another variable is missing. The other
	// providers' checks only run when every required env var is present.
	// Missing-var errors are reported separately in the aggregated error below.
	//
	// ghcrWarn/workflowWarn/repoWarn collect any expiry advisory (see
	// expiryWarning) instead of it logging mid-check, so every warning
	// prints together, below the category's OK/FAIL lines, instead of
	// racing ahead of a still-running sibling check's pass/fail line.
	var envChecks []check
	var ghcrWarn, workflowWarn, repoWarn string
	// addTokenCheck lets a check replace its passing word with the expiry.
	// runChecks reads okWord only after every check has returned.
	addTokenCheck := func(name string, fn func(ok *string) error) {
		i := len(envChecks)
		envChecks = append(envChecks, check{name: name, okWord: "valid"})
		envChecks[i].fn = func() error { return fn(&envChecks[i].okWord) }
	}
	if len(missing) == 0 {
		envChecks = []check{
			{"DOCKERHUB_TOKEN", func() error { return verifyDockerHubAuth(client, e.dockerHubUsername, e.dockerHubToken) }, "valid"},
			{"SONAR_TOKEN", func() error { return verifySonarToken(client, e.sonarToken) }, "valid"},
		}
	}
	if e.ghcrToken != "" {
		addTokenCheck("GHCR_TOKEN", func(ok *string) error { return verifyGHCRToken(client, e.ghcrToken, &ghcrWarn, ok) })
	}
	if e.workflowToken != "" {
		addTokenCheck("WORKFLOW_TOKEN", func(ok *string) error {
			return verifyGitHubToken(client, e.workflowToken, "WORKFLOW_TOKEN", &workflowWarn, ok)
		})
	}
	if e.repoToken != "" {
		addTokenCheck("REPO_TOKEN", func(ok *string) error {
			return verifyGitHubToken(client, e.repoToken, "REPO_TOKEN", &repoWarn, ok)
		})
	}

	var unsetTokens []string
	for _, name := range missing {
		if githubTokenScopes(name) != nil {
			unsetTokens = append(unsetTokens, name)
		}
	}
	if len(envChecks) > 0 || len(unsetTokens) > 0 {
		log.Section("Environment variables:")
	}
	for _, name := range unsetTokens {
		log.Errorf("  %s: not found on this computer - create one: %s", name, newTokenLink(name))
	}

	envFailures := runChecks(envChecks)

	// Printed after every env-var check's OK/FAIL line, in check-list order,
	// rather than as each check's own goroutine resolves — otherwise a fast
	// token (e.g. GHCR_TOKEN) can log its expiry warning before a
	// still-running sibling (e.g. SONAR_TOKEN) has even printed its OK line.
	logNonEmptyWarnings(ghcrWarn, workflowWarn, repoWarn)

	failures := append(toolFailures, envFailures...)
	if len(missing) == 0 && len(failures) == 0 {
		return nil
	}
	return buildEnvVerifyError(missing, failures)
}

// logScopeResults prints the "Scopes:" section; nothing is printed when empty.
func logScopeResults(scopeResults []scopeStatus) {
	if len(scopeResults) == 0 {
		return
	}
	log.Section("Scopes:")
	for _, s := range scopeResults {
		if s.granted {
			log.Successf("  %s: granted", s.name)
		} else {
			log.Errorf("  %s: missing", s.name)
		}
	}
}

// missingRequiredEnvNames returns the names of required env vars that are unset.
func missingRequiredEnvNames() []string {
	var missing []string
	for _, r := range requiredEnvVars() {
		if r.val == "" {
			missing = append(missing, r.name)
		}
	}
	return missing
}

// logNonEmptyWarnings logs each non-empty warning in order.
func logNonEmptyWarnings(warnings ...string) {
	for _, w := range warnings {
		if w != "" {
			log.Warn(w)
		}
	}
}

// runChecks runs the given checks concurrently among themselves, logs one
// pass/fail line per check (in the order given) — OK with okWord on
// success, FAIL with the error's first line on failure — and returns the
// failures in that same order. The inline FAIL line is a summary only; the
// full multi-line error (repair command, command output, etc.) still runs
// through buildEnvVerifyError into the aggregated closing report, so nothing
// is lost by truncating to one line here. Splitting the tool and
// environment-variable phases into two separate runChecks calls (rather
// than one combined batch) is what makes tool checks complete — and
// report — before any environment-variable check starts.
func runChecks(checks []check) []checkResult {
	results := make([]checkResult, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		go func(i int, c check) {
			defer wg.Done()
			results[i] = checkResult{name: c.name, err: c.fn()}
		}(i, c)
	}
	wg.Wait()

	var failures []checkResult
	for i, r := range results {
		if r.err == nil {
			log.Successf("  %s: %s", r.name, checks[i].okWord)
			continue
		}
		failures = append(failures, r)
		firstLine, _, _ := strings.Cut(r.err.Error(), "\n")
		log.Errorf("  %s: %s", r.name, firstLine)
	}
	return failures
}

func buildEnvVerifyError(missing []string, failures []checkResult) error {
	var b strings.Builder
	if len(failures) > 0 {
		fmt.Fprintf(&b, "Verification failed for %d check(s):\n\nERROR DETAILS:\n", len(failures))
		for _, f := range failures {
			b.WriteString("\n  ")
			b.WriteString(f.name)
			b.WriteString(": ")
			b.WriteString(f.err.Error())
		}
	}
	if len(missing) > 0 {
		if len(failures) > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "Missing required environment variable(s): %s\n", strings.Join(missing, ", "))
		for _, name := range missing {
			b.WriteString("\n")
			b.WriteString(missingEnvHint(name))
		}
	}
	return errors.New(b.String())
}

func scopeContains(scopesHeader, want string) bool {
	for _, s := range strings.Split(scopesHeader, ",") {
		if strings.TrimSpace(s) == want {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

const (
	envRequiredSuffix = " environment variable is required: it was not found on this computer.\n"
)

// missingEnvHint returns a multi-line hint explaining what the named env var
// is used for and how to create it. Returns a string (no exit) so callers can
// aggregate hints for several missing vars into one error and surface them
// together — fix-all-at-once instead of fix-one-rerun-discover-next.
func missingEnvHint(name string) string {
	switch name {
	case "GHCR_TOKEN":
		return name + envRequiredSuffix +
			"  The scaffolded repo's acceptance/prod stages use it to tag images in GHCR.\n" +
			"  Create a Personal Access Token (classic) with write:packages + read:packages + delete:packages scopes:\n" +
			"  " + newTokenLink(name)
	case "WORKFLOW_TOKEN":
		return name + envRequiredSuffix +
			"  The scaffolded repo's acceptance/QA/prod stages use it to push release tags\n" +
			"  (default GITHUB_TOKEN cannot push tags whose commit diffs workflow files).\n" +
			"  Create a Personal Access Token (classic) with repo + workflow scopes:\n" +
			"  " + newTokenLink(name)
	case "REPO_TOKEN":
		return name + envRequiredSuffix +
			"  In multitier+multirepo scaffolds, the system-level prod-stage uses it to read\n" +
			"  each component repo's VERSION file via the GitHub API (cross-repo Contents:read).\n" +
			"  Create a Personal Access Token (classic) with repo scope:\n" +
			"  " + newTokenLink(name)
	default:
		return fmt.Sprintf("%s environment variable is required", name)
	}
}

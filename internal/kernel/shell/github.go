// Package shell provides GitHub CLI wrapper and subprocess helpers.
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/optivem/gh-optivem/internal/kernel/log"
	"github.com/optivem/gh-optivem/internal/kernel/pathx"
	"github.com/optivem/gh-optivem/internal/kernel/spinner"
)

const (
	rateLimitThreshold = 50
	pollMaxDuration    = 60 * time.Minute

	// watchMaxDuration bounds the primary `gh run watch` wait. GitHub can hold
	// a run object in a non-terminal state long after its last job finishes —
	// 49m and 40m observed on 2026-08-11 (runs 31501646364 / 31506724695, for
	// ~1m of real job time each) — and `gh run watch` returns only when the
	// object flips. Without a bound the CLI waits on GitHub's bookkeeping
	// rather than on the work, silently, until an outer timeout kills it.
	//
	// These two per-phase bounds are necessary but NOT sufficient on their own.
	// They are relative to when each phase starts, so they say nothing about
	// when the process as a whole runs out of time. That gap is what
	// hardDeadline closes — see its doc for the failure it was written for.
	watchMaxDuration = 30 * time.Minute

	// watchHeartbeatInterval is how often a live watch prints a progress line.
	// Coarse enough not to spam a 10-minute stage, frequent enough that a
	// stall is visible within minutes instead of only in hindsight.
	watchHeartbeatInterval = 5 * time.Minute

	// commandKillGrace bounds how long RunWithDeadline waits, after killing a
	// timed-out process, for its inherited stdout/stderr pipes to close — so a
	// surviving grandchild cannot re-introduce the hang the deadline removes.
	commandKillGrace = 10 * time.Second

	errMsgInvalidCommand = "invalid command %q: %w"
	errMsgEmptyCommand   = "empty command"
)

// nowFn is the clock seam for bounded waits (watch deadline, poll deadline,
// elapsed-time reporting). Package-level so tests can install a fake clock and
// reach a 60-minute deadline in microseconds instead of 60 real minutes.
var nowFn = time.Now

// hardDeadlineEnv names the wall-clock budget, in whole minutes, that the
// harness running gh-optivem gives this process before killing it outright.
// The scaffold verifier's harness is `go test -timeout 2h`
// (.github/actions/acceptance-test/action.yml), which exports this var derived
// from that same timeout so the two cannot drift apart.
const hardDeadlineEnv = "GH_OPTIVEM_HARD_DEADLINE_MINUTES"

// processStart anchors the hard deadline. Package init is the closest
// observable moment to process start for both entrypoints that matter: the
// `gh optivem` binary and the scaffold verifier, which drives this same code
// under `go test`. Anchoring at first *use* instead would restart the budget
// partway through a run — reintroducing the exact overrun hardDeadline exists
// to prevent.
var processStart = time.Now()

var (
	hardDeadlineOnce sync.Once
	hardDeadlineAt   time.Time // zero when no hard deadline is configured
)

// hardDeadlineFn is the seam tests swap to pin a deadline without touching the
// environment. It exists because a sync.Once cannot be reset without copying a
// lock, so the resolution — not the cached value — is what has to be swappable.
var hardDeadlineFn = resolveHardDeadline

// hardDeadline reports the instant by which this process must already have
// reported its own failure, and whether such a deadline is configured at all.
//
// Why a process-wide bound is needed on top of the per-phase ones: each phase
// bound is measured from when that phase starts, so the worst case is not
// watchMaxDuration + pollMaxDuration — it is that sum plus however far into the
// run the stall began. On 2026-08-26 (run 32976603425, job 98212141832) a
// cleanup watch started 42m25s into a `go test -timeout 2h`; watch expired
// correctly at 30m, polling would have raised its loud, actionable error at
// 16:33, and `go test` panicked at 16:20 — twelve minutes early. The operator
// got `panic: test timed out after 2h0m0s` and a goroutine dump instead of the
// run URL and the elapsed time. The bounds were right; the origin was wrong.
//
// Clamping every phase to this deadline restores the invariant the per-phase
// bounds were meant to give: gh-optivem always speaks before the harness kills
// it, from any start offset. Unset (local dev, end-user `gh optivem` runs)
// means no clamp and today's behaviour verbatim.
func hardDeadline() (time.Time, bool) { return hardDeadlineFn() }

func resolveHardDeadline() (time.Time, bool) {
	hardDeadlineOnce.Do(func() {
		raw := strings.TrimSpace(os.Getenv(hardDeadlineEnv))
		if raw == "" {
			return
		}
		mins, err := strconv.Atoi(raw)
		if err != nil || mins <= 0 {
			log.Warnf("Ignoring %s=%q: want a positive whole number of minutes; continuing with per-phase bounds only", hardDeadlineEnv, raw)
			return
		}
		hardDeadlineAt = processStart.Add(time.Duration(mins) * time.Minute)
	})
	return hardDeadlineAt, !hardDeadlineAt.IsZero()
}

// boundedDeadline clamps one phase's own deadline to the process-wide hard
// deadline, so no single wait can outlive the harness timing us. The result can
// be in the past when the budget is already spent; callers treat that as an
// immediately-expired phase, which is correct — it routes straight to the loud
// error rather than starting a wait that can never finish in time.
func boundedDeadline(own time.Time) time.Time {
	if hard, ok := hardDeadline(); ok && hard.Before(own) {
		return hard
	}
	return own
}

// ErrCommandDeadlineExceeded is wrapped into the error RunWithDeadline returns
// when a command is killed for outrunning its wall-clock bound. Callers use
// errors.Is to tell "the external system never answered" apart from "the
// command answered, with a failure" — the two need different recovery.
var ErrCommandDeadlineExceeded = errors.New("command deadline exceeded")

// RateLimitExceeded is returned when a gh command fails due to rate limiting.
type RateLimitExceeded struct {
	Msg string
}

func (e *RateLimitExceeded) Error() string { return e.Msg }

// Run executes a shell command.
// When check=false, non-rate-limit failures are logged (not swallowed silently)
// but still return a nil error so callers can continue. Rate-limit errors are
// always returned regardless of check so callers can back off.
func Run(cmdStr string, check bool, cwd string) (string, error) {
	parts, err := splitCommand(cmdStr)
	if err != nil {
		return "", fmt.Errorf(errMsgInvalidCommand, cmdStr, err)
	}
	if len(parts) == 0 {
		return "", errors.New(errMsgEmptyCommand)
	}
	cmd := exec.Command(pathx.NormalizeExe(parts[0]), parts[1:]...)
	if cwd != "" {
		cmd.Dir = cwd
	}

	out, err := cmd.CombinedOutput()
	output := string(out)

	if err != nil {
		return commandFailure(cmdStr, output, err, check)
	}
	return output, nil
}

// commandFailure applies the package's shared post-run failure policy, used by
// every Run* variant so they cannot drift: a rate-limit signature always
// surfaces as a typed RateLimitExceeded (callers need to back off regardless of
// check), any other failure is returned when check is set and otherwise logged
// — never silently swallowed.
func commandFailure(cmdStr, output string, err error, check bool) (string, error) {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "rate limit") || strings.Contains(lower, "api rate limit exceeded") {
		return output, &RateLimitExceeded{Msg: fmt.Sprintf("GitHub API rate limit exceeded. Command: %s\n%s", cmdStr, output)}
	}
	if check {
		return output, fmt.Errorf("command failed: %s: %w\n%s", cmdStr, err, output)
	}
	log.Warnf("command failed (check=false, continuing): %s: %v\n%s", cmdStr, err, warnTail(output))
	return output, nil
}

// warnOutputLimit bounds the command output a failure warning prints: a failed
// `gh run view --log-failed` once dumped a 13.7 MB run log into the warning.
const warnOutputLimit = 2000

// warnTail returns output when it fits warnOutputLimit, else its last
// warnOutputLimit bytes after a note saying how much was left out.
func warnTail(output string) string {
	if len(output) <= warnOutputLimit {
		return output
	}
	return fmt.Sprintf("[... %d bytes left out ...]\n%s", len(output)-warnOutputLimit, output[len(output)-warnOutputLimit:])
}

// RunWithDeadline is Run with a hard wall-clock bound: if the command has not
// exited within timeout, the subprocess is killed and the returned error wraps
// ErrCommandDeadlineExceeded. Use it for waits whose duration is dictated by an
// external system rather than by local work — `gh run watch` is the motivating
// case, since it returns only once GitHub flips the run object to a terminal
// state and that flip has been observed to lag ~49m past the last job.
//
// Killing matters as much as timing out: abandoning the goroutine would leave
// an orphaned `gh` behind (the incident log ends with "Terminate orphan
// process: pid (23650) (gh)"), so the context kills the process and WaitDelay
// bounds the wait on its pipes.
func RunWithDeadline(cmdStr string, check bool, cwd string, timeout time.Duration) (string, error) {
	parts, err := splitCommand(cmdStr)
	if err != nil {
		return "", fmt.Errorf(errMsgInvalidCommand, cmdStr, err)
	}
	if len(parts) == 0 {
		return "", errors.New(errMsgEmptyCommand)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, pathx.NormalizeExe(parts[0]), parts[1:]...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.WaitDelay = commandKillGrace

	out, runErr := cmd.CombinedOutput()
	output := string(out)

	// Check the context first: a killed process also reports a run error, and
	// the deadline is the more actionable of the two explanations.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return output, fmt.Errorf("%w: %s did not finish within %s", ErrCommandDeadlineExceeded, cmdStr, timeout)
	}
	if runErr != nil {
		return commandFailure(cmdStr, output, runErr, check)
	}
	return output, nil
}

// RunStdin is like Run but pipes stdin to the process. Use when an argument
// would contain a secret (token, password) that must not appear in the
// command line — passing it via stdin keeps it out of error messages, retry
// logging, and process lists (argv is readable by other local users on most
// systems, and any error surfaces the full cmdStr). cmdStr is the command
// as it should appear in logs; it never includes the stdin value.
func RunStdin(cmdStr, stdin string, check bool, cwd string) (string, error) {
	parts, err := splitCommand(cmdStr)
	if err != nil {
		return "", fmt.Errorf(errMsgInvalidCommand, cmdStr, err)
	}
	if len(parts) == 0 {
		return "", errors.New(errMsgEmptyCommand)
	}
	cmd := exec.Command(pathx.NormalizeExe(parts[0]), parts[1:]...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Stdin = strings.NewReader(stdin)

	out, err := cmd.CombinedOutput()
	output := string(out)

	if err != nil {
		return commandFailure(cmdStr, output, err, check)
	}
	return output, nil
}

// MustRun executes an external command and aborts the program on failure.
// Use for external system calls (gh, git, etc.) where partial failure must
// not be silently swallowed.
func MustRun(cmdStr, cwd string) string {
	out, err := Run(cmdStr, true, cwd)
	if err != nil {
		log.Fatalf("%v", err)
	}
	return out
}

// RunCapture runs a command and captures stdout separately. On failure, stderr
// is captured and included in the returned error so the caller has context.
func RunCapture(cmdStr, cwd string) (string, error) {
	parts, err := splitCommand(cmdStr)
	if err != nil {
		return "", fmt.Errorf(errMsgInvalidCommand, cmdStr, err)
	}
	if len(parts) == 0 {
		return "", errors.New(errMsgEmptyCommand)
	}
	cmd := exec.Command(pathx.NormalizeExe(parts[0]), parts[1:]...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	stdoutStr := strings.TrimSpace(string(out))
	if err != nil {
		stderrStr := strings.TrimSpace(stderr.String())
		if stderrStr != "" {
			return stdoutStr, fmt.Errorf("%w: %s", err, stderrStr)
		}
		return stdoutStr, err
	}
	return stdoutStr, nil
}

// RunPassthrough runs a command with stdout/stderr passed through to the
// terminal. Output is also captured in-memory and folded into the returned
// error on failure so the caller's FATAL line is self-contained — the live
// stream may have scrolled off or been redirected to a log file the user
// does not look at.
func RunPassthrough(cmdStr, cwd string) error {
	parts, err := splitCommand(cmdStr)
	if err != nil {
		return fmt.Errorf(errMsgInvalidCommand, cmdStr, err)
	}
	if len(parts) == 0 {
		return errors.New(errMsgEmptyCommand)
	}
	cmd := exec.Command(pathx.NormalizeExe(parts[0]), parts[1:]...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	var buf bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &buf)
	cmd.Stderr = io.MultiWriter(os.Stderr, &buf)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w\noutput:\n%s", cmdStr, err, buf.String())
	}
	return nil
}

// splitCommand splits a command string into parts, respecting quotes.
// Inside double quotes, \" and \\ are honored as escape sequences so that
// callers using fmt.Sprintf("%q", s) — which emits Go-style escaping — do
// not have an embedded \" prematurely terminate the quoted run. Inside
// single quotes, content is fully literal (POSIX semantics).
// Returns an error if the input has an unterminated quote.
func splitCommand(s string) ([]string, error) {
	var parts []string
	var current strings.Builder
	inQuote := false
	quoteChar := byte(0)

	flush := func() {
		if current.Len() > 0 {
			parts = append(parts, current.String())
			current.Reset()
		}
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		if tryEscape(s, i, inQuote, quoteChar, &current) {
			i++
			continue
		}
		switch {
		case inQuote && c == quoteChar:
			inQuote = false
		case inQuote:
			current.WriteByte(c)
		case c == '"' || c == '\'':
			inQuote = true
			quoteChar = c
		case c == ' ' || c == '\t':
			flush()
		default:
			current.WriteByte(c)
		}
	}
	if inQuote {
		return nil, fmt.Errorf("unterminated %c quote", quoteChar)
	}
	flush()
	return parts, nil
}

// tryEscape handles \" and \\ inside a double-quoted run. Returns true and
// writes the unescaped byte when an escape was consumed; the caller must then
// advance past the trailing byte. Returns false in all other cases.
func tryEscape(s string, i int, inQuote bool, quoteChar byte, out *strings.Builder) bool {
	if !inQuote || quoteChar != '"' || s[i] != '\\' || i+1 >= len(s) {
		return false
	}
	next := s[i+1]
	if next != '"' && next != '\\' {
		return false
	}
	out.WriteByte(next)
	return true
}

// CheckRateLimit checks the GitHub API rate limit and waits if low.
func CheckRateLimit() {
	out, err := RunCaptureWithRetry("gh api rate_limit --jq .resources.core", "")
	if err != nil {
		log.Warnf("rate limit check failed (continuing without wait): %v", err)
		return
	}

	var data struct {
		Remaining int   `json:"remaining"`
		Reset     int64 `json:"reset"`
	}
	if err := json.Unmarshal([]byte(out), &data); err != nil {
		log.Warnf("rate limit response unparseable (continuing without wait): %v; raw=%q", err, out)
		return
	}

	if data.Remaining < rateLimitThreshold {
		waitSecs := data.Reset - time.Now().Unix() + 5
		if waitSecs > 0 {
			waitForRateLimitReset(data.Remaining, waitSecs)
		} else {
			log.Infof("Rate limit low (%d remaining) but reset is imminent.", data.Remaining)
		}
	}
}

// waitForRateLimitReset sleeps for waitSecs while showing a live spinner so
// the user can see the process is alive (waits can be tens of minutes). The
// status text counts down remaining seconds, updated each second.
func waitForRateLimitReset(remaining int, waitSecs int64) {
	msg := fmt.Sprintf("Rate limit low (%d remaining) — waiting for reset", remaining)
	s := spinner.Start(msg)
	defer s.Stop()

	deadline := time.Now().Add(time.Duration(waitSecs) * time.Second)
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		left := time.Until(deadline).Round(time.Second)
		if left <= 0 {
			return
		}
		s.Update(fmt.Sprintf("%s remaining", left))
		<-ticker.C
	}
}

// GitHub wraps gh CLI calls for a specific repo.
type GitHub struct {
	Repo string
	// MinRunID, when positive, makes the run-watching helpers ignore every run
	// whose ID is not strictly greater. A repository that existed before init
	// already has runs, so "the newest run of this workflow" would otherwise be
	// a stale one from before this scaffold. Run IDs grow monotonically.
	MinRunID int64
}

func NewGitHub(fullRepo string) *GitHub {
	return &GitHub{Repo: fullRepo}
}

func (g *GitHub) ForRepo(fullRepo string) *GitHub {
	return &GitHub{Repo: fullRepo}
}

// WithMinRunID returns a copy of g that only accepts runs newer than id.
func (g *GitHub) WithMinRunID(id int64) *GitHub {
	c := *g
	c.MinRunID = id
	return &c
}

// LatestRunID returns the ID of the newest workflow run in the repository, or 0
// when it has none. Any failure to list is returned: an unreadable run history
// is not the same as an empty one.
func (g *GitHub) LatestRunID() (int64, error) {
	out, err := RunCaptureWithRetry(g.latestRunListCmd(""), "")
	if err != nil {
		return 0, fmt.Errorf("cannot list workflow runs of %s: %w", g.Repo, err)
	}
	return parseRunID(out)
}

func parseRunID(out string) (int64, error) {
	s := strings.TrimSpace(out)
	if s == "" || s == "null" {
		return 0, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unexpected run id %q", s)
	}
	return id, nil
}

func (g *GitHub) run(cmd string) (string, error) {
	return RunWithRetry(fmt.Sprintf("gh %s --repo %s", cmd, g.Repo), true, "")
}

// mustRun is the GitHub-struct companion to MustRun. Auto-prepends `gh` and
// `--repo g.Repo`. Aborts the program on failure.
func (g *GitHub) mustRun(cmd string) string {
	out, err := g.run(cmd)
	if err != nil {
		log.Fatalf("%v", err)
	}
	return out
}

// IsRepoNotFound reports whether a gh repo view failure means the repo doesn't
// exist (vs a transient failure like network / auth / rate limit). Exported
// so the runtime preflight can share the same "is this 404 vs transient?"
// rule without re-implementing string sniffing.
func IsRepoNotFound(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "could not resolve to a repository") ||
		strings.Contains(lower, "not found") ||
		strings.Contains(lower, "404")
}

// RepoExists reports whether a GitHub repo with the given slug
// (owner/name) is visible to the authenticated `gh` CLI. Returns
// (true, nil) on success, (false, nil) when gh reports the repo
// doesn't exist, and (false, err) for transient failures (network,
// auth, rate limit) so callers can distinguish "definitely missing"
// from "couldn't tell."
//
// Shells out the same way init's CreateRepo does — kept in this package
// (not duplicated in preflight) so there's a single source of truth for
// the gh-repo existence check and its 404-vs-transient classification.
func RepoExists(slug string) (bool, error) {
	out, err := RunWithRetry(fmt.Sprintf("gh repo view %s --json name", slug), true, "")
	if err == nil {
		return true, nil
	}
	var rle *RateLimitExceeded
	if errors.As(err, &rle) {
		return false, err
	}
	if IsRepoNotFound(out) {
		return false, nil
	}
	return false, fmt.Errorf("gh repo view %s: %w\n%s", slug, err, out)
}

func (g *GitHub) CreateRepo() {
	exists, err := RepoExists(g.Repo)
	if err != nil {
		log.Fatalf("failed to check if repository %s exists: %v", g.Repo, err)
	}
	if exists {
		log.Fatalf("Repository %s already exists -- pass --overwrite to scaffold into an existing repo", g.Repo)
	}
	g.createRepoAdoptingLostAttempt()
	g.waitForRepoVisible()
}

// repoCreateNameTaken matches the response `gh repo create` returns when the
// name is already taken on the target account:
//
//	GraphQL: Name already exists on this account (createRepository)
//
// Pinned by TestCreateRepo_AdoptsRepoCreatedOnLostAttempt in github_test.go —
// if GitHub changes the wording, that test fails and we update the regex
// deliberately, instead of silently reverting to an abort.
var repoCreateNameTaken = regexp.MustCompile(`(?i)name already exists`)

// createRepoAdoptingLostAttempt shells out to `gh repo create`, retrying on the
// shared transient policy, and adopts a repo that a lost attempt already made.
//
// `gh repo create` is a NON-idempotent write. When a transient swallows the
// response of an attempt that actually succeeded on GitHub's side, the retry
// necessarily comes back "Name already exists on this account" — wording that
// matches neither retryTransient nor retryHardFail, so the shared classifier
// hard-fails and the whole scaffold aborts over a repo that exists and is
// ours. That is exactly what killed acceptance run 32874584907 (job
// 97898649633): the `-system` repo's create retried once, then fatalled.
//
// So a name-taken response is not a verdict on its own — re-check reality.
// CreateRepo's pre-flight established the name was free moments ago, so a repo
// visible NOW is the one our lost attempt created: adopt it and let
// waitForRepoVisible take over. Deliberately NOT fixed by widening
// retryTransient — for a genuine collision against a real pre-existing repo
// this must still fail loud, and reclassifying the phrase globally would make
// every other caller swallow it too.
//
// Neither indeterminate outcome is coerced into success, per the fail-loud rule
// for existence probes: a re-check that couldn't tell (auth, network,
// unexpected status) and a re-check that definitively 404s while gh insists the
// name is taken both abort, each naming the repo and what was contradictory.
func (g *GitHub) createRepoAdoptingLostAttempt() {
	out, err := RunWithRetry("gh repo create "+g.Repo+" --public", true, "")
	if err == nil {
		return
	}
	if !repoCreateNameTaken.MatchString(out) {
		log.Fatalf("%v", err)
	}

	exists, checkErr := RepoExists(g.Repo)
	if checkErr != nil {
		log.Fatalf("gh reports the name %s is already taken, but re-checking whether it exists failed: %v",
			g.Repo, checkErr)
	}
	if !exists {
		log.Fatalf("gh reports the name %s is already taken, but the repository is not visible -- "+
			"the name may be reserved or held by an account this token cannot see: %v\n%s",
			g.Repo, err, out)
	}
	log.Warnf("Adopting %s: a create attempt succeeded but its response was lost to a transient "+
		"(the pre-flight check found the name free, and the repository exists now)", g.Repo)
}

// waitForRepoVisible polls gh repo view until the repo resolves via GraphQL.
// Closes a race between gh repo create (REST, returns on primary write) and
// gh repo clone's GraphQL resolve step — the GraphQL index can lag behind the
// primary by a few seconds, causing clone to fail with "Could not resolve to
// a Repository" for a repo that was just created successfully.
func (g *GitHub) waitForRepoVisible() {
	const maxAttempts = 15
	const pollDelay = 1 * time.Second
	viewCmd := fmt.Sprintf("gh repo view %s --json name", g.Repo)

	sp := spinner.Start(fmt.Sprintf("Waiting for %s to become visible via GraphQL", g.Repo))
	defer sp.Stop()

	var out string
	var err error
	for i := 1; i <= maxAttempts; i++ {
		out, err = RunWithRetry(viewCmd, true, "")
		if err == nil {
			return
		}
		var rle *RateLimitExceeded
		if errors.As(err, &rle) {
			log.Fatalf("rate limit hit while waiting for %s to become visible: %v", g.Repo, err)
		}
		sp.Update(fmt.Sprintf("attempt %d/%d", i, maxAttempts))
		if i < maxAttempts {
			sleepFn(pollDelay)
		}
	}
	log.Fatalf("repository %s did not become visible within %ds after creation: %v\n%s",
		g.Repo, maxAttempts, err, out)
}

func (g *GitHub) CreateEnvironment(name string) {
	MustRunWithRetry(fmt.Sprintf("gh api repos/%s/environments/%s -X PUT", g.Repo, name), "")
}

// LabelCreate creates (or updates) a repo label. `--force` makes the call
// idempotent: re-running updates color/description without erroring on
// existing labels.
func (g *GitHub) LabelCreate(name, color, description string) {
	cmd := fmt.Sprintf("gh label create %s --repo %s --color %s --description %q --force",
		name, g.Repo, color, description)
	MustRunWithRetry(cmd, "")
}

func (g *GitHub) SecretSet(name, value string) {
	// Pass the secret via stdin (gh reads stdin when --body is omitted) so it
	// never appears in the command line — argv is readable by other local users
	// on most systems, and any error from `gh secret set` would surface the full
	// cmdStr into logs, retry chatter, and the auto-filed bug report body.
	// Note: `--body -` does NOT mean stdin — gh would store the literal "-".
	MustRunStdinWithRetry(
		fmt.Sprintf("gh secret set %s --repo %s", name, g.Repo),
		value, "")
}

func (g *GitHub) VariableSet(name, value string) {
	MustRunWithRetry(fmt.Sprintf("gh variable set %s --body %s --repo %s", name, value, g.Repo), "")
}

// VariableNames lists the names of the repo-level GitHub Actions variables.
// A failure to list is returned, not treated as "no variables": an unreadable
// variable list is not the same as an empty one.
func (g *GitHub) VariableNames() ([]string, error) {
	out, err := RunCaptureWithRetry(fmt.Sprintf("gh variable list --repo %s --json name --jq .[].name", g.Repo), "")
	if err != nil {
		return nil, fmt.Errorf("cannot list Actions variables of %s: %w", g.Repo, err)
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func (g *GitHub) Clone(dest string) {
	MustRunWithRetry(fmt.Sprintf("gh repo clone %s %s", g.Repo, dest), "")
	if _, err := os.Stat(filepath.Join(dest, ".git")); err != nil {
		log.Fatalf("clone of %s to %s produced no .git directory: %v", g.Repo, dest, err)
	}
}

func (g *GitHub) WorkflowRun(workflow string, fields map[string]string) {
	// Sort keys so the constructed command is deterministic — helps logs,
	// tests, and retry-idempotency reasoning.
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var fieldArgs string
	for _, k := range keys {
		fieldArgs += fmt.Sprintf(" -f %s=%s", k, fields[k])
	}
	g.mustRun(fmt.Sprintf("workflow run %s%s", workflow, fieldArgs))
}

// Appear-poll bounds shared by the run-watching helpers: how long we wait for
// a triggered run to become visible via `gh run list` before giving up
// (runAppearAttempts × runAppearPollSecs).
const (
	runAppearPollSecs = 10
	runAppearAttempts = 6
)

// maxReDispatches bounds how many times RunWatchPushWorkflow re-fires a
// push-triggered workflow via workflow_dispatch when GitHub drops the original
// push trigger (see RunWatchPushWorkflow for the failure mode).
const maxReDispatches = 2

// latestRunListCmd builds the `gh run list` command that returns the newest
// run's databaseId for workflow (or the repo-wide newest run when workflow is
// empty).
func (g *GitHub) latestRunListCmd(workflow string) string {
	if workflow != "" {
		return fmt.Sprintf("gh run list --repo %s --workflow %s --limit 1 --json databaseId --jq .[0].databaseId", g.Repo, workflow)
	}
	return fmt.Sprintf("gh run list --repo %s --limit 1 --json databaseId --jq .[0].databaseId", g.Repo)
}

// isNewRun reports whether the run ID in out is newer than MinRunID. An
// unparseable ID counts as not new, so the poll keeps waiting and ends in the
// normal "run did not appear" path rather than watching a run of unknown age.
func (g *GitHub) isNewRun(out string) bool {
	if g.MinRunID <= 0 {
		return true
	}
	id, err := parseRunID(out)
	return err == nil && id > g.MinRunID
}

// waitForRunToAppear polls (runAppearAttempts × runAppearPollSecs) for the
// newest run of workflow to become visible and returns its run ID. The bool is
// false when no run shows up within the window. The per-poll `gh run list` is
// retry-wrapped so a transient (504, rate limit) does not end the poll early.
func (g *GitHub) waitForRunToAppear(workflow string) (string, bool) {
	listCmd := g.latestRunListCmd(workflow)
	sp := spinner.Start(fmt.Sprintf("Waiting for workflow run to appear (%s, polling every %ds)", workflow, runAppearPollSecs))
	defer sp.Stop()

	for attempt := 1; attempt <= runAppearAttempts; attempt++ {
		out, err := RunCaptureWithRetry(listCmd, "")
		if err == nil && strings.TrimSpace(out) != "" && g.isNewRun(out) {
			return strings.TrimSpace(out), true
		}
		sp.Update(fmt.Sprintf("attempt %d/%d", attempt, runAppearAttempts))
		if attempt < runAppearAttempts {
			sleepFn(runAppearPollSecs * time.Second)
		}
	}
	return "", false
}

// hasRecentStartupFailure reports whether the repo has any recent run with a
// startup_failure conclusion. This is the signature of a GitHub-side workflow
// build failure — on a freshly created repo's first push, the Actions
// subsystem occasionally fails to build the run graph and emits one synthetic
// startup_failure run while creating none of the real workflow runs. Used to
// distinguish that recoverable infra flake from a genuinely missing trigger.
func (g *GitHub) hasRecentStartupFailure() bool {
	cmd := fmt.Sprintf("gh run list --repo %s --status startup_failure --limit 1 --json databaseId --jq .[0].databaseId", g.Repo)
	out, err := RunCaptureWithRetry(cmd, "")
	return err == nil && strings.TrimSpace(out) != ""
}

// isTransientBadCredentials reports whether a failed gh command's combined
// output carries GitHub's per-token-throttle signature — an HTTP 401 "Bad
// credentials" returned (instead of 429/403) when concurrent jobs hammer
// api.github.com with the same PAT. The token is valid; a retry clears it.
// Mirrors the substring-detection style of Run's rate-limit check (above).
func isTransientBadCredentials(out string) bool {
	return strings.Contains(strings.ToLower(out), "bad credentials")
}

// watchRunID streams a known run to completion. Two recovery paths layer on top
// of the plain `gh run watch`:
//
//   - Transient 401 "Bad credentials": GitHub's per-token throttle can return a
//     401 (instead of 429/403) when concurrent matrix jobs hit api.github.com
//     with the same PAT — the token is valid and a retry clears it (see
//     isTransientBadCredentials). We retry the watch on the canonical backoff
//     schedule. This narrowly overrides the package-wide hard-fail-on-4xx rule
//     (classifyError / retryHardFail in retry.go) for the watch path only,
//     mirroring how MustRunPostCreatePush overrides it for the post-create push
//     window; the global rule must stay so check-* probes keep failing loud on
//     4xx. Same transient is mitigated on the /user auth path by
//     githubUserAuthCheck (internal/config/token_auth.go).
//   - Rate limit: falls back to status polling (pollRunUntilComplete).
//   - Watch deadline (watchMaxDuration): GitHub can hold a run object
//     non-terminal long after its jobs finish, and `gh run watch` blocks until
//     it flips. On expiry the subprocess is killed and we fall back to the same
//     bounded polling; if that expires too, we fail loud (never silently pass).
//
// The watch runs via watchRunFn (the RunWithDeadline seam) so retry- and
// deadline-path tests can stub it without a real subprocess.
func (g *GitHub) watchRunID(runID string, intervalSecs int) error {
	runURL := g.runURL(runID)
	started := nowFn()
	deadline := boundedDeadline(started.Add(watchMaxDuration))
	budget := deadline.Sub(started).Round(time.Second)
	log.Successf("Watching workflow run (polling every %ds, %s watch deadline): %s", intervalSecs, budget, runURL)

	err := g.runBoundedWatch(runID, runURL, intervalSecs, started, deadline, budget)
	if err == nil {
		return nil
	}

	var rle *RateLimitExceeded
	switch {
	case errors.As(err, &rle):
		return g.pollAfterWatch(runID, runURL, started,
			fmt.Sprintf("rate limit hit while watching run %s", runID))
	case errors.Is(err, ErrCommandDeadlineExceeded):
		return g.pollAfterWatch(runID, runURL, started,
			fmt.Sprintf("watch deadline of %s expired for run %s without GitHub reporting a terminal state", budget, runID))
	default:
		return err
	}
}

// runURL is the human-facing URL for a run. Every watch-path message carries
// it, because it is the one thing an operator needs when a watch fails and the
// only way to tell a GitHub-side stall from a genuinely failing workflow.
func (g *GitHub) runURL(runID string) string {
	return fmt.Sprintf("https://github.com/%s/actions/runs/%s", g.Repo, runID)
}

// watchRunFn executes the bounded `gh run watch`. Package-level so tests can
// drive the deadline → polling → loud-failure sequence without a real
// subprocess (see SetWatchRunFnForTest).
var watchRunFn = RunWithDeadline

// runBoundedWatch runs `gh run watch` under the effective watch budget, with a
// heartbeat so the wait is visible while it happens. The deadline spans the
// whole retry loop, not each attempt: the budget is "how long we are willing to
// wait for this run", and a 401 retry spends the same budget rather than
// resetting it. deadline is already clamped to the process-wide hard deadline
// by the caller; budget is that deadline expressed as a duration, for messages.
func (g *GitHub) runBoundedWatch(runID, runURL string, intervalSecs int, started, deadline time.Time, budget time.Duration) error {
	watchCmd := fmt.Sprintf("gh run watch %s --repo %s --exit-status --interval %d", runID, g.Repo, intervalSecs)

	sp := spinner.Start(fmt.Sprintf("Watching workflow run %s", runID))
	defer sp.Stop()
	stopHeartbeat := startWatchHeartbeat(sp, runURL, started, budget)
	defer stopHeartbeat()

	_, err := runWithRetryLoop(
		func() (string, error) {
			remaining := deadline.Sub(nowFn())
			if remaining <= 0 {
				return "", fmt.Errorf("%w: gh run watch for run %s exceeded %s", ErrCommandDeadlineExceeded, runID, budget)
			}
			return watchRunFn(watchCmd, true, "", remaining)
		},
		func(out string, err error) bool {
			// Rate limit and deadline expiry both route to the polling fallback
			// in watchRunID — retrying the watch would only re-spend a budget
			// that has already proved insufficient. Retry only on the transient
			// 401 "Bad credentials" signature.
			var rle *RateLimitExceeded
			if errors.As(err, &rle) || errors.Is(err, ErrCommandDeadlineExceeded) {
				return false
			}
			return isTransientBadCredentials(out)
		},
		defaultRetryAttempts,
		defaultRetryDelays,
		"gh-watch-retry",
	)
	return err
}

// logStillWaiting emits the one progress line that makes an in-flight stall
// visible, and returns the elapsed time so the caller can also update its
// spinner. Shared by both waiting phases so their output cannot drift.
//
// The spinner alone is not enough: GitHub Actions logs are non-TTY, so the
// animated line never renders and the whole wait reads as a blank stretch —
// exactly the silence that hid a 49-minute GitHub-side stall (zero log output
// from 14:27:45 to 15:18:00 on 2026-08-11) and then a 47m47s one in the poll
// phase, which had no heartbeat at all (15:33:00 to 16:20:48 on 2026-08-26).
// The log line is what makes a stall visible as it happens; the spinner update
// is for TTY.
func logStillWaiting(gerund, boundName, runURL string, started time.Time, budget time.Duration) time.Duration {
	el := elapsedSince(started)
	log.Infof("Still %s %s — %s elapsed of a %s %s", gerund, runURL, el, budget, boundName)
	return el
}

// stillWaitingFn is the seam the heartbeat writes through, so a test can assert
// that a stall is actually being reported without capturing stdout. Same shape
// as the nowFn / sleepFn / watchRunFn seams above.
var stillWaitingFn = logStillWaiting

// startWatchHeartbeat prints a periodic progress line for a watch in flight and
// returns an idempotent stop func. The watch blocks in a subprocess, so its
// heartbeat has to run on a real ticker in its own goroutine; the poll phase is
// a loop and beats inline on the nowFn/sleepFn seams instead.
func startWatchHeartbeat(sp *spinner.Spinner, runURL string, started time.Time, budget time.Duration) func() {
	done := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)
		t := time.NewTicker(watchHeartbeatInterval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				sp.Update(fmt.Sprintf("%s elapsed", stillWaitingFn("watching", "watch deadline", runURL, started, budget)))
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-finished
		})
	}
}

// pollAfterWatch runs the bounded polling fallback after the watch gave up, and
// on failure reports the run URL plus total elapsed time across both phases so
// the operator gets the link without grepping the log.
//
// Per the repo's fail-loud convention this never coerces a non-answer into
// success: an exhausted watch + exhausted poll is an error, and every caller
// (verify.go's handleWorkflowResult) fatals on it.
func (g *GitHub) pollAfterWatch(runID, runURL string, started time.Time, reason string) error {
	log.Warnf("Switching to polling mode — %s: %s", reason, runURL)
	if err := g.pollRunUntilComplete(runID); err != nil {
		return fmt.Errorf("workflow run %s never reported a terminal state: %w (%s; %s elapsed across watch + polling)",
			runURL, err, reason, elapsedSince(started))
	}
	return nil
}

// elapsedSince reports wall time since t on the nowFn seam, rounded to the
// second so error messages stay readable.
func elapsedSince(t time.Time) time.Duration {
	return nowFn().Sub(t).Round(time.Second)
}

// RunWatchWorkflow watches the latest run of a workflow the caller has already
// dispatched via workflow_dispatch. Waits up to
// (runAppearAttempts × runAppearPollSecs) for the run to appear; intervalSecs
// controls `gh run watch`'s polling frequency. If the watch hits a rate limit
// mid-stream it falls back to manual polling.
//
// fields must be the same inputs the caller dispatched with, because a recovery
// re-dispatch replays them verbatim. Passing nil where the original dispatch
// had inputs would re-fire the workflow with its defaults — for cleanup.yml
// that turns a `dry-run=true` probe into a real cleanup.
func (g *GitHub) RunWatchWorkflow(workflow string, fields map[string]string, intervalSecs int) error {
	return g.watchWithReDispatch(workflow, fields, intervalSecs, false)
}

// RunWatchPushWorkflow watches a workflow whose run is triggered by a push
// (e.g. the commit-stage workflows fired by the scaffold's initial push),
// recovering from GitHub's first-push trigger drop: on a freshly created
// repo's first push the Actions subsystem can fail to build the run graph —
// emitting a startup_failure or simply dropping the trigger silently — so the
// expected push-triggered run never appears.
//
// When the run does not appear within the appear-window, this re-fires the
// workflow via workflow_dispatch, bounded to maxReDispatches. The on.push
// paths: filter is validated statically before push (VerifyPushPathsFilter),
// so re-dispatching unconditionally here is safe: a bad filter would have
// been caught earlier.
//
// Actions-side analogue of MustRunPostCreatePush, which retries the ref-store
// replica lag seen on the same fresh-repo first-push window.
func (g *GitHub) RunWatchPushWorkflow(workflow string, intervalSecs int) error {
	return g.watchWithReDispatch(workflow, nil, intervalSecs, true)
}

// watchWithReDispatch is the appear → watch → recover loop shared by both watch
// entrypoints. Two GitHub-side failures are recoverable here, and both end in
// the same move — re-fire via workflow_dispatch, bounded to maxReDispatches:
//
//   - The run never appears. On a fresh repo's first push GitHub can fail to
//     build the run graph, emitting a synthetic startup_failure or dropping the
//     trigger silently (hasRecentStartupFailure tells the two apart, for the
//     message only). A dispatched run can go missing the same way.
//   - The run appears but GitHub stamps it startup_failure — the run object
//     exists, the workflow never started, and `gh run watch --exit-status`
//     exits 1. Without this branch that surfaces as "<stage> workflow failed",
//     sending the operator to hunt a bug in a scaffolded app whose workflow
//     never ran. Observed 2026-08-26 on runs 32983779814 and 32983833982; the
//     latter was stamped startup_failure at 15:04:47 and then had its job run
//     and succeed at 15:07:20, so the run-level conclusion is not a verdict on
//     the workflow.
//
// Recovery stays fail-loud per the repo's probe convention: once the
// re-dispatch budget is spent this returns an error, never a silent pass. Only
// a definitive startup_failure triggers the second branch — if the conclusion
// can't be read, the original watch error stands rather than being retried into
// an indeterminate loop.
//
// fields is replayed on every re-dispatch, so it must match what the caller
// originally dispatched with; push-triggered workflows have no inputs and pass
// nil. The on.push.paths filter is validated statically before push
// (VerifyPushPathsFilter), so re-dispatching a push workflow is safe.
func (g *GitHub) watchWithReDispatch(workflow string, fields map[string]string, intervalSecs int, pushTriggered bool) error {
	for dispatched := 0; ; dispatched++ {
		runID, found := g.waitForRunToAppear(workflow)

		if found {
			err := g.watchRunID(runID, intervalSecs)
			if err == nil || !g.isStartupFailure(runID) {
				return err
			}
			if dispatched >= maxReDispatches {
				return fmt.Errorf("GitHub stamped every run of %s in %s startup_failure across %d re-dispatch attempts; the workflow never started: %w",
					workflow, g.Repo, maxReDispatches, err)
			}
			log.Warnf("GitHub stamped run %s (%s) startup_failure — the workflow never started; re-dispatching via workflow_dispatch (attempt %d/%d)",
				runID, workflow, dispatched+1, maxReDispatches)
		} else {
			if dispatched >= maxReDispatches {
				return fmt.Errorf("no workflow runs found for %s (workflow: %s) after %d re-dispatch attempts", g.Repo, workflow, maxReDispatches)
			}
			g.warnRunMissing(workflow, pushTriggered, dispatched)
		}

		g.WorkflowRun(workflow, fields)
		// Give GitHub a moment to register the dispatched run before the next
		// appear-poll, mirroring verifyWorkflow's post-dispatch settle.
		sleepFn(5 * time.Second)
	}
}

// warnRunMissing explains, in the message, why a run that should exist doesn't
// — the operator's next move differs depending on whether GitHub left a
// startup_failure behind or dropped the trigger without a trace.
func (g *GitHub) warnRunMissing(workflow string, pushTriggered bool, dispatched int) {
	switch {
	case g.hasRecentStartupFailure():
		log.Warnf("GitHub emitted a startup_failure and dropped the trigger for %s — re-dispatching via workflow_dispatch (attempt %d/%d)", workflow, dispatched+1, maxReDispatches)
	case pushTriggered:
		log.Warnf("Push-triggered run did not appear for %s (workflow: %s) — re-dispatching via workflow_dispatch (attempt %d/%d); on.push.paths filter was validated before push", workflow, g.Repo, dispatched+1, maxReDispatches)
	default:
		log.Warnf("Dispatched run did not appear for %s (workflow: %s) — re-dispatching via workflow_dispatch (attempt %d/%d)", workflow, g.Repo, dispatched+1, maxReDispatches)
	}
}

// isStartupFailure reports whether GitHub stamped this specific run
// startup_failure. Deliberately narrower than hasRecentStartupFailure, which
// answers "is there any recent phantom run in this repo" and is only usable
// when the run we wanted never appeared at all.
//
// An unreadable conclusion returns false, which is the fail-loud choice here:
// the caller then surfaces the real watch error instead of re-dispatching on a
// guess.
func (g *GitHub) isStartupFailure(runID string) bool {
	cmd := fmt.Sprintf("gh run view %s --repo %s --json conclusion --jq .conclusion", runID, g.Repo)
	out, err := RunCaptureWithRetry(cmd, "")
	return err == nil && strings.TrimSpace(out) == "startup_failure"
}

// pollRunUntilComplete polls gh run view until the run is no longer in_progress/queued.
// Waits for rate limit reset between polls. Returns nil if the run succeeded, error otherwise.
// Bounded by pollMaxDuration so a stuck run / permanently malformed output cannot loop forever.
// Uses Run (combined output) so rate-limit classification in Run triggers the wait-and-retry path.
// Runs on the nowFn/sleepFn clock seams so the 60-minute bound is reachable in
// a test without waiting 60 real minutes.
func (g *GitHub) pollRunUntilComplete(runID string) error {
	runURL := g.runURL(runID)
	started := nowFn()
	deadline := boundedDeadline(started.Add(pollMaxDuration))
	budget := deadline.Sub(started).Round(time.Second)
	viewCmd := fmt.Sprintf("gh run view %s --repo %s --json status,conclusion --jq '[.status,.conclusion] | join(\",\")'", runID, g.Repo)

	sp := spinner.Start(fmt.Sprintf("Polling workflow run %s (every 60s)", runID))
	defer sp.Stop()

	// Beat inline on the clock seams rather than from a ticker goroutine: this
	// phase is a loop, so the seams make the heartbeat both deterministic in
	// tests and exact in production.
	lastBeat := started

	for {
		if nowFn().After(deadline) {
			return fmt.Errorf("polling run %s timed out after %s", runID, budget)
		}

		if nowFn().Sub(lastBeat) >= watchHeartbeatInterval {
			lastBeat = nowFn()
			sp.Update(fmt.Sprintf("%s elapsed", stillWaitingFn("polling", "poll deadline", runURL, started, budget)))
		}

		CheckRateLimit()

		statusOut, err := RunWithRetry(viewCmd, true, "")
		if err != nil {
			var rle *RateLimitExceeded
			if errors.As(err, &rle) {
				sp.Update("rate limit hit, retrying in 60s")
				sleepFn(60 * time.Second)
				continue
			}
			return fmt.Errorf("failed to poll run %s: %w", runID, err)
		}

		parts := strings.SplitN(strings.TrimSpace(statusOut), ",", 2)
		if len(parts) < 2 {
			log.Warnf("Unexpected run view output for %s: %q — retrying in 30s", runID, statusOut)
			sleepFn(30 * time.Second)
			continue
		}
		status, conclusion := parts[0], parts[1]

		if status == "completed" {
			switch conclusion {
			case "success":
				return nil
			case "":
				return fmt.Errorf("run %s completed with empty conclusion field", runID)
			default:
				return fmt.Errorf("run %s completed with conclusion: %s", runID, conclusion)
			}
		}

		sp.Update(fmt.Sprintf("status: %s", status))
		sleepFn(60 * time.Second)
	}
}

// Delete is best-effort cleanup; teardown happens after the main work has
// either succeeded or already failed, so we log failures but don't abort.
func (g *GitHub) Delete() {
	out, err := RunWithRetry(fmt.Sprintf("gh repo delete %s --yes", g.Repo), true, "")
	if err != nil {
		log.Warnf("Delete of %s failed (best-effort, continuing): %v\n%s", g.Repo, err, out)
	}
}

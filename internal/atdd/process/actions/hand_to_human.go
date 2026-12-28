package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/prstep"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// One retry per gate, then a person (optivem/gh-optivem#289): a fix loop
// retries once; when the retry fails too, hand-to-human labels the run's
// ticket `human`, comments the gate, the failure and what a person must
// decide, parks the unfinished work on a branch (after the safety checks:
// when they fail, it halts as before) and ends the call cleanly
// (statemachine.HandedToHumanError, exit 0). The next call moves on: in
// characterize, pick-next-use-case skips a use case whose ticket is labelled
// `human`.
//
// Reusable by any flow: the node goes between a loop's on-max-visits and its
// halt, and the flow names its ticket in State CtxKeyHumanTicket
// (characterize: the use case ticket, set by open-use-case-ticket). With no
// ticket in State the action does nothing and the flow goes on to the halt,
// as before (bugs and tasks, and characterize before a use case is picked).
// A story names its own ticket (story-stage, optivem/gh-optivem#322).
//
// Params: gate (the gate that failed its retry) and decision (what a person
// must decide), both required.

// ActionHandToHuman is the action name.
const ActionHandToHuman = "hand-to-human"

// CtxKeyHumanTicket names the issue (number or URL) a gate that failed its
// retry hands to a person.
const CtxKeyHumanTicket = "human-ticket"

// HumanHandoff labels and comments the ticket handed to a person.
type HumanHandoff interface {
	LabelIssue(issue, label string) error
	CommentIssue(issue, body string) error
}

func (a actions) humanHandoff() HumanHandoff {
	if a.deps.Handoff != nil {
		return a.deps.Handoff
	}
	return ghHandoff{gh: a.deps.Gh}
}

// handoffFailureKeys are the State keys that hold a failure's evidence, most
// specific first: a test run's output (also the checks' findings), then a
// command's stderr, then a story's red trunk runs (optivem/gh-optivem#322).
var handoffFailureKeys = []string{"verify_failure_output", "command-stderr-tail", CtxKeyTrunkCIFailure, "failure-kind"}

const handoffFailureMaxLines = 60

func (a actions) handToHuman(ctx *statemachine.Context) statemachine.Outcome {
	fail := func(err error) statemachine.Outcome {
		return statemachine.Outcome{Err: fmt.Errorf("%s: %w", ActionHandToHuman, err)}
	}
	gate := strings.TrimSpace(ctx.Params["gate"])
	decision := strings.TrimSpace(ctx.Params["decision"])
	if gate == "" || decision == "" {
		return fail(fmt.Errorf("the gate and decision params are required"))
	}
	ticket := strings.TrimSpace(ctx.GetString(CtxKeyHumanTicket))
	if ticket == "" {
		fmt.Fprintf(a.deps.Out.Phase, "%s failed its retry; no ticket to hand it to, so the run halts.\n", gate)
		return statemachine.Outcome{}
	}
	failure := "(none recorded; see the run log)"
	for _, k := range handoffFailureKeys {
		if v := strings.TrimSpace(ctx.GetString(k)); v != "" {
			failure = maskFailure(v)
			break
		}
	}
	branch, err := a.parkWork(ctx, gate)
	var unsafe errHandoffUnsafe
	if errors.As(err, &unsafe) {
		// The safety checks failed: halt as before, nothing parked or
		// handed off (the flow goes on to the loop's halt).
		fmt.Fprintf(a.deps.Out.Phase, "%s failed its retry, and the safety checks failed too (%s); not handed off, the run halts.\n", gate, unsafe.why)
		return statemachine.Outcome{}
	}
	if err != nil {
		return fail(err)
	}
	host := a.humanHandoff()
	if err := host.LabelIssue(ticket, statemachine.HumanLabel); err != nil {
		return fail(fmt.Errorf("label %s %q: %w", ticket, statemachine.HumanLabel, err))
	}
	if err := host.CommentIssue(ticket, handoffComment(gate, failure, decision, branch)); err != nil {
		return fail(fmt.Errorf("comment on %s: %w", ticket, err))
	}
	fmt.Fprintf(a.deps.Out.Phase, "%s failed its retry; %s is labelled %s with what to decide. This call ends; the next one moves on.\n", gate, ticket, statemachine.HumanLabel)
	return statemachine.Outcome{Err: &statemachine.HandedToHumanError{Ticket: ticket, Gate: gate, Branch: branch}}
}

func handoffComment(gate, failure, decision, branch string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** failed, and its one retry failed too, so the run handed this ticket to a person (label `%s`) and moved on.\n\n", gate, statemachine.HumanLabel)
	b.WriteString("**The failure:**\n\n```\n" + strings.ReplaceAll(failure, "```", "'''") + "\n```\n\n")
	b.WriteString("**To decide:** " + decision + "\n\n")
	if branch != "" {
		fmt.Fprintf(&b, "The unfinished work is on branch `%s`.\n\n", branch)
	}
	fmt.Fprintf(&b, "Remove the `%s` label to have the run try again.\n", statemachine.HumanLabel)
	return b.String()
}

// handoffWriteLayers are the test-side paths a characterize fix may write
// (the characterization fixer's write scope, without the shared common
// code): the only paths the hand-off parks.
var handoffWriteLayers = []string{
	"at-test", "ct-test", "dsl-port", "dsl-core", "system-driver-port", "system-driver-adapter",
	"external-system-driver-port", "external-system-driver-adapter", "external-system-stub",
	"external-system-simulator",
}

// errHandoffUnsafe means the safety checks failed: the run halts as before,
// nothing is parked, pushed or handed off.
type errHandoffUnsafe struct{ why string }

func (e errHandoffUnsafe) Error() string { return e.why }

// parkWork leaves the working tree on the branch the run started from, so the
// next call starts from it, and keeps the unfinished work where a person
// finds it. First the safety checks (the system code unchanged since the
// start commit, no assertion removed): when either fails, errHandoffUnsafe
// (halt, nothing pushed). Then the uncommitted changes inside the test-side
// write scope (handoffWriteLayers) are committed on a new parking branch
// (never an earlier one: a suffix keeps each hand-off) and pushed, with a
// deletion of the use case's criteria that is not committed; with none,
// a review branch ahead of its base is pushed as it is. It returns the branch
// holding the work ("" when there is none).
func (a actions) parkWork(ctx *statemachine.Context, gate string) (string, error) {
	if err := a.handoffSafe(ctx); err != nil {
		return "", err
	}
	repo := a.reviewStep().Repo
	current, err := repo.CurrentBranch()
	if err != nil {
		return "", err
	}
	base := current
	if strings.HasPrefix(current, prstep.BranchPrefix) {
		if base = strings.TrimSpace(ctx.GetString(CtxKeyReviewBase)); base == "" {
			if base, err = repo.DefaultBranch(); err != nil {
				return "", err
			}
		}
	}
	paths, err := a.parkablePaths(ctx)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		if base == current {
			return "", nil
		}
		ahead, err := repo.LocalBranchAhead(current, base)
		if err != nil {
			return "", err
		}
		if !ahead {
			if err := repo.CheckoutBranch(base); err != nil {
				return "", fmt.Errorf("switch back to %s: %w", base, err)
			}
			return "", nil
		}
		if err := repo.PushBranch(current, base); err != nil {
			return "", fmt.Errorf("push the unfinished work on %s: %w", current, err)
		}
		return current, nil
	}
	item := strings.TrimSpace(ctx.GetString(CtxKeyUseCaseID))
	if item == "" {
		item = "ticket"
	}
	branch, err := a.freeParkingBranch(repo, prstep.BranchName(ctx.GetString("ticket-id"), "human@"+item))
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("WIP %s: %s failed its retry, handed to a person", item, gate)
	steps := [][]string{
		{"switch", "-q", "-c", branch},
		append([]string{"add", "--"}, paths...),
		{"commit", "-q", "--no-verify", "-m", msg},
		{"push", "-q", "-u", "origin", branch},
		{"switch", "-q", base},
	}
	for _, args := range steps {
		if out, err := a.gitIn(a.deps.RepoPath, args...); err != nil {
			return "", fmt.Errorf("park the unfinished work on %s: git %s: %w (%s)", branch, args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return branch, nil
}

// handoffSafe runs the characterize safety checks before anything is parked.
// A story (optivem/gh-optivem#322) changes the system code by design, so the
// checks are skipped for a story.
func (a actions) handoffSafe(ctx *statemachine.Context) error {
	if ctx.GetString("ticket-kind") == "story" {
		return nil
	}
	if o := a.checkSystemUnchanged(ctx); o.Err != nil {
		return errHandoffUnsafe{why: o.Err.Error()}
	}
	if ok, _ := ctx.Get(CtxKeySystemUnchanged).(bool); !ok {
		return errHandoffUnsafe{why: "the system code changed since the start commit (" + ctx.GetString(CtxKeySystemChangedFiles) + ")"}
	}
	if o := a.checkNoAssertionRemoved(ctx); o.Err != nil {
		return errHandoffUnsafe{why: o.Err.Error()}
	}
	if ok, _ := ctx.Get(CtxKeyNoAssertionRemoved).(bool); !ok {
		return errHandoffUnsafe{why: "assertion lines were removed from the tests"}
	}
	return nil
}

// deletedCriteriaFile is the use case's narrative when characterize deleted its
// criteria (delete-use-case-criteria) and no commit holds that yet, else "".
func (a actions) deletedCriteriaFile(id string) (string, error) {
	if id == "" || a.deps.Config == nil {
		return "", nil
	}
	final, now, err := a.finalNarrative(id)
	if err != nil {
		return "", err
	}
	old, there, err := a.textAt("HEAD", final.File)
	if err != nil || !there {
		return "", err
	}
	if deleted, err := isCriteriaDeletion(final.File, old, now); err != nil || !deleted {
		return "", err
	}
	return final.File, nil
}

// parkablePaths lists the changed and untracked files inside
// handoffWriteLayers (repo-relative), and the use case's narrative when its
// criteria are deleted but not committed; every other change is left alone. A
// story (optivem/gh-optivem#322) writes the test and the system side, so
// every changed file is its unfinished work.
func (a actions) parkablePaths(ctx *statemachine.Context) ([]string, error) {
	story := ctx.GetString("ticket-kind") == "story"
	var roots []string
	if a.deps.Config != nil && !story {
		for _, layer := range handoffWriteLayers {
			ps, err := ResolveLayerPaths([]string{layer}, a.deps.Config)
			if err != nil {
				continue
			}
			for _, p := range ps {
				if filepath.IsAbs(p) {
					rel, err := filepath.Rel(a.deps.RepoPath, p)
					if err != nil || strings.HasPrefix(rel, "..") {
						continue
					}
					p = rel
				}
				if p = strings.Trim(filepath.ToSlash(filepath.Clean(p)), "/"); p != "" && p != "." {
					roots = append(roots, p)
				}
			}
		}
	}
	if !story {
		narrative, err := a.deletedCriteriaFile(ctx.GetString(CtxKeyUseCaseID))
		if err != nil {
			return nil, err
		}
		if narrative != "" {
			roots = append(roots, narrative)
		}
	}
	status, err := a.gitIn(a.deps.RepoPath, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range porcelainPaths(string(status)) {
		if story {
			out = append(out, f)
			continue
		}
		for _, r := range roots {
			if f == r || strings.HasPrefix(f, r+"/") {
				out = append(out, f)
				break
			}
		}
	}
	return out, nil
}

// freeParkingBranch returns name, or name-2, name-3, ... when an earlier
// hand-off already holds it (locally or on origin).
func (a actions) freeParkingBranch(repo prstep.Repo, name string) (string, error) {
	for i := 1; i <= 50; i++ {
		b := name
		if i > 1 {
			b = fmt.Sprintf("%s-%d", name, i)
		}
		remote, err := repo.RemoteBranchExists(b)
		if err != nil {
			return "", err
		}
		if _, lerr := a.gitIn(a.deps.RepoPath, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); !remote && lerr != nil {
			return b, nil
		}
	}
	return "", fmt.Errorf("no free parking branch for %s", name)
}

// Secrets never go into a ticket comment: common token shapes, any PEM
// block (also one whose BEGIN line is cut off: base64 lines up to an END
// line), NAME=value pairs and JSON "name": value pairs whose name says
// token/key/secret/password, Authorization header values, bearer tokens,
// and the values of such environment variables. The whole text is masked
// before the tail is taken, so a cut never splits a secret from the shape
// that marks it.
var (
	secretShapes = regexp.MustCompile(`(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|xox[abprs]-[A-Za-z0-9-]{10,}|sk-[A-Za-z0-9_-]{20,})`)
	pemBlock     = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----[\s\S]*?(-----END [A-Z0-9 ]+-----|\z)`)
	pemDangling  = regexp.MustCompile(`(?m)(?:^[ \t]*[A-Za-z0-9+/=]{16,}[ \t]*\r?\n)*^[ \t]*[A-Za-z0-9+/=]*-----END [A-Z0-9 ]+-----`)
	secretJSON   = regexp.MustCompile(`(?i)("[A-Za-z0-9_.-]*(?:token|key|secret|password|passwd)[A-Za-z0-9_.-]*"\s*:\s*)("(?:[^"\\]|\\.)*"|[^\s,}\]]+)`)
	secretPairs  = regexp.MustCompile(`(?i)\b([A-Z0-9_.-]*(token|key|secret|password|passwd)[A-Z0-9_.-]*)(\s*[=:]\s*)("[^"]*"|'[^']*'|\S+)`)
	authHeader   = regexp.MustCompile(`(?i)(\bauthorization["']?\s*[:=]\s*["']?(?:bearer|basic|token|digest)\s+)[^\s"',]+`)
	bearerToken  = regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	secretEnv    = regexp.MustCompile(`(?i)(token|key|secret|password)`)
)

const handoffFailureMaxBytes = 4000

// maskFailure masks secrets in a failure text, then truncates it to its tail
// for a ticket comment.
func maskFailure(s string) string {
	for _, kv := range os.Environ() {
		name, val, ok := strings.Cut(kv, "=")
		if ok && len(val) >= 6 && secretEnv.MatchString(name) {
			s = strings.ReplaceAll(s, val, "***")
		}
	}
	s = pemBlock.ReplaceAllString(s, "***")
	s = pemDangling.ReplaceAllString(s, "***")
	s = secretShapes.ReplaceAllString(s, "***")
	s = authHeader.ReplaceAllString(s, "${1}***")
	s = bearerToken.ReplaceAllString(s, "${1}***")
	s = secretJSON.ReplaceAllString(s, `${1}"***"`)
	s = secretPairs.ReplaceAllString(s, "$1$3***")
	s = lastNLines(s, handoffFailureMaxLines)
	if len(s) > handoffFailureMaxBytes {
		s = "..." + s[len(s)-handoffFailureMaxBytes:]
	}
	return s
}

// ghHandoff is the real HumanHandoff: the gh CLI against the current
// repository. The label must exist for `gh issue edit --add-label`.
type ghHandoff struct {
	gh GhRunner
}

func (g ghHandoff) LabelIssue(issue, label string) error {
	if err := ensureGhLabel(g.gh, label, "D93F0B", "Needs a person to decide"); err != nil {
		return err
	}
	_, err := g.gh.Run(context.Background(), "issue", "edit", issue, "--add-label", label)
	return err
}

func (g ghHandoff) CommentIssue(issue, body string) error {
	_, err := g.gh.Run(context.Background(), "issue", "comment", issue, "--body", body)
	return err
}

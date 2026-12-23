// Package tracker is the seam between the ATDD pipeline driver and the
// concrete issue-tracker backend (GitHub issues today, markdown files
// for the local/offline path, Jira tomorrow).
//
// The Tracker interface is the union of every tracker-shaped operation
// the runtime issues — resolving a ticket by ID/URL, moving it through
// status columns, inspecting its body for classification and section
// content, writing a body section back, and filing a ticket that blocks
// another. Each backend implements the same ten methods; the runtime never
// branches on backend type.
//
// Construction goes through the sibling factory package
// (internal/atdd/runtime/tracker/factory): factory.Open dispatches on
// projectconfig.Project.Provider ("github" | "markdown"), validates
// the configured URL against the adapter's expected shape, and
// returns the adapter. The factory lives in a sibling package because
// the github and markdown adapters both import this one for the
// Issue / Tracker types — declaring Open here would re-import the
// adapters and create a build cycle.
//
// Tests can construct adapters directly via the per-package New
// constructors with an injected runner; this package exposes only the
// interface and shared types, so it has no runtime behavior to mock.
package tracker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The canonical ticket statuses of the story flow (optivem/gh-optivem#456,
// #468): one set, whatever tracker sits behind it. A queue status is a ticket
// waiting for the next worker; between two queues, whoever works on the
// ticket holds it in an In Progress, In Review or In Stage status, so nobody
// else takes it. Done means in production. Each adapter maps them onto its own
// mechanics: GitHub a native status plus one `status:` label
// (internal/atdd/runtime/tracker/github), markdown one folder per status
// (internal/atdd/runtime/tracker/markdown).
const (
	StatusBacklog                      = "Backlog"
	StatusSelectionInReview            = "Selection In Review"
	StatusSelected                     = "Selected"
	StatusBusinessNeedsInPreparation   = "Business Needs In Preparation"
	StatusBusinessNeedsPrepared        = "Business Needs Prepared"
	StatusBusinessNeedsInDiscovery     = "Business Needs In Discovery"
	StatusBusinessNeedsDiscovered      = "Business Needs Discovered"
	StatusAcceptanceCriteriaInProgress = "Acceptance Criteria In Progress"
	StatusAcceptanceCriteriaDrafted    = "Acceptance Criteria Drafted"
	StatusAcceptanceCriteriaInReview   = "Acceptance Criteria In Review"
	StatusAcceptanceCriteriaApproved   = "Acceptance Criteria Approved"
	StatusAcceptanceTestsInProgress    = "Acceptance Tests In Progress"
	StatusAcceptanceTestsDrafted       = "Acceptance Tests Drafted"
	StatusAcceptanceTestsInReview      = "Acceptance Tests In Review"
	StatusAcceptanceTestsBlocked       = "Acceptance Tests Blocked"
	StatusAcceptanceTestsFixInProgress = "Acceptance Tests Fix In Progress"
	StatusAcceptanceTestsApproved      = "Acceptance Tests Approved"
	StatusDesignDrafted                = "Design Drafted"
	StatusDesignInReview               = "Design In Review"
	StatusDesignApproved               = "Design Approved"
	StatusCodeInProgress               = "Code In Progress"
	StatusCodeBlocked                  = "Code Blocked"
	StatusCodeFixInProgress            = "Code Fix In Progress"
	StatusDevelopmentDone              = "Development Done"
	StatusInAcceptanceStage            = "In Acceptance Stage"
	StatusAcceptanceStagePassed        = "Acceptance Stage Passed"
	StatusInQAStage                    = "In QA Stage"
	StatusQAStagePassed                = "QA Stage Passed"
	StatusInProductionStage            = "In Production Stage"
	StatusDone                         = "Done"
)

// The names the story workflow (process-flow.yaml) still uses, each the new
// status of the same meaning. They go when that workflow is removed.
const (
	StatusReady           = StatusAcceptanceCriteriaApproved
	StatusTestsInProgress = StatusAcceptanceTestsInProgress
	StatusTestsInReview   = StatusAcceptanceTestsInReview
	StatusTestsApproved   = StatusAcceptanceTestsApproved
	StatusInAcceptance    = StatusInAcceptanceStage
)

// Statuses lists every canonical status, in flow order.
var Statuses = []string{
	StatusBacklog, StatusSelectionInReview, StatusSelected,
	StatusBusinessNeedsInPreparation, StatusBusinessNeedsPrepared,
	StatusBusinessNeedsInDiscovery, StatusBusinessNeedsDiscovered,
	StatusAcceptanceCriteriaInProgress, StatusAcceptanceCriteriaDrafted,
	StatusAcceptanceCriteriaInReview, StatusAcceptanceCriteriaApproved,
	StatusAcceptanceTestsInProgress, StatusAcceptanceTestsDrafted,
	StatusAcceptanceTestsInReview, StatusAcceptanceTestsBlocked,
	StatusAcceptanceTestsFixInProgress, StatusAcceptanceTestsApproved,
	StatusDesignDrafted, StatusDesignInReview, StatusDesignApproved,
	StatusCodeInProgress, StatusCodeBlocked, StatusCodeFixInProgress,
	StatusDevelopmentDone, StatusInAcceptanceStage, StatusAcceptanceStagePassed,
	StatusInQAStage, StatusQAStagePassed, StatusInProductionStage, StatusDone,
}

// StatusRename is one status of an older board and the canonical status it
// becomes.
type StatusRename struct{ Old, New string }

// RenamedStatuses maps the statuses of a board made before the story flow
// (optivem/gh-optivem#468) to the new ones. Code In Progress, Development
// Done, Backlog and Done keep their names. Acceptance Criteria Prepared became
// Business Needs Prepared later, when the business needs discovery came before
// the criteria (optivem/gh-optivem#587). `gh optivem migrate statuses`
// moves an existing board's tickets with it.
var RenamedStatuses = []StatusRename{
	{"In Refinement", StatusAcceptanceCriteriaInProgress},
	{"Ready", StatusAcceptanceCriteriaApproved},
	{"Tests In Progress", StatusAcceptanceTestsInProgress},
	{"Tests In Review", StatusAcceptanceTestsInReview},
	{"Tests Approved", StatusAcceptanceTestsApproved},
	{"In Acceptance", StatusInAcceptanceStage},
	{legacyAcceptanceCriteriaPrepared, StatusBusinessNeedsPrepared},
}

const legacyAcceptanceCriteriaPrepared = "Acceptance Criteria Prepared"

// aliases are the old names Canonical still accepts, each the status it
// became. Only a pure rename belongs here: the other RenamedStatuses are names
// of an older flow and stay unknown.
var aliases = map[string]string{
	legacyAcceptanceCriteriaPrepared: StatusBusinessNeedsPrepared,
}

// Slug is the lowercase, hyphenated form of a status name ("Tests In Review"
// is "tests-in-review"): a markdown board's folder, the GitHub label after
// `status:`.
func Slug(status string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(status))), "-")
}

// ErrUnknownStatus is returned (wrapped) for a status name that is not one of
// Statuses nor an alias of one, the retired names (Todo, In progress, In review
// (tests), In review (code)) and the older flow's names (Ready, Tests In
// Review, ...) included.
var ErrUnknownStatus = errors.New("unknown status")

// Canonical returns the canonical status named by status, matched
// case-insensitively and ignoring surrounding space; an alias (Acceptance
// Criteria Prepared) gives the status it became. Anything else, the
// retired names included, is ErrUnknownStatus with an error naming every
// canonical status.
func Canonical(status string) (string, error) {
	s := strings.TrimSpace(status)
	for _, c := range Statuses {
		if strings.EqualFold(s, c) {
			return c, nil
		}
	}
	for old, c := range aliases {
		if strings.EqualFold(s, old) {
			return c, nil
		}
	}
	return "", fmt.Errorf("%w %q (want one of %s)", ErrUnknownStatus, status, strings.Join(quoted(Statuses), ", "))
}

func quoted(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strconv.Quote(s)
	}
	return out
}

// Issue is the backend-agnostic representation of a tracker item. Every
// adapter populates ID and Title; URL is populated when the backend
// addresses items by URL (GitHub, Jira) and is empty for the markdown
// adapter (file paths are reachable via FindIssue but not as URLs).
//
// Handle is the opaque per-backend payload that the runtime carries
// between calls without inspecting. The github adapter encodes the
// issue's "owner/repo#N" into Handle so SetStatus can address the issue
// over REST; the markdown adapter encodes the absolute file path. The runtime threads Handle through Context as a single
// `issue-handle` string.
//
// Repo is intentionally NOT a field. The two flows that historically
// needed an owner/name pair (gh issue view --repo …) are subsumed by
// Tracker.Classify and Tracker.ReadBody — the adapter knows where
// the issue lives because it produced the Issue.
type Issue struct {
	ID     string
	Title  string
	URL    string
	Handle string
}

// NewIssue is an issue for CreateIssue to file.
type NewIssue struct {
	Title string
	// Body is the issue's description, markdown.
	Body string
	// Kind is the ticket kind ("Task", "Bug", ...): GitHub's native issue
	// type, the markdown file's frontmatter `type:`.
	Kind string
	// Subtype is the ticket's subtype ("legacy-coverage"), "" for none: a
	// `subtype:<value>` label on GitHub, frontmatter `subtype:` in markdown.
	Subtype string
	// Key, when set, makes CreateIssue idempotent: an open issue of the same
	// Subtype whose title or body names Key as a whole id (see MentionRE) is
	// returned instead of filing a new one.
	Key string
}

// ErrClaimLost is returned (wrapped) by Tracker.Claim when the ticket does not
// stand at the status the claim expected, before the move or on the re-read
// after it (optivem/gh-optivem#390): another run may have claimed it.
var ErrClaimLost = errors.New("claim lost")

// ClaimLostError is the error of a lost claim: ticket stands at found, the
// claim expected want. Its text names all three, e.g. "US-142 is Acceptance
// Tests In Progress, expected Acceptance Criteria Approved: another run may
// have claimed it".
func ClaimLostError(ticket, found, want string) error {
	return fmt.Errorf("%w: %s is %s, expected %s: another run may have claimed it", ErrClaimLost, ticket, found, want)
}

// MentionRE matches id (e.g. the use case UC-012) as a whole id in text:
// UC-012 and its criteria UC-012.3, never UC-0123 or XUC-012.
func MentionRE(id string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9])` + regexp.QuoteMeta(id) + `($|[^0-9])`)
}

// Tracker is the ten-method interface every backend implements. The
// methods divide into three groups:
//
//   - Workflow:   FindIssue, SetStatus, Claim, Verify
//   - Inspection: Classify, Subtypes, ReadBody
//   - Update:     WriteBody, CreateIssue, LinkBlocker
//
// Adapters are constructed via Open (or directly via package
// constructors in tests). All methods accept a context.Context and
// return errors so cancellation and per-call timeouts work uniformly.
type Tracker interface {
	// FindIssue resolves an issue by its backend-native ID OR by its
	// URL form. Both shapes are accepted; the adapter chooses the
	// parse path. Returns an error wrapping the input when no item
	// matches.
	FindIssue(ctx context.Context, idOrURL string) (Issue, error)

	// SetStatus moves the item identified by handle to the named
	// status. Status names are the canonical Statuses
	// (StatusBacklog ... StatusDone, see Canonical); adapters map them to
	// backend-native mechanics (GitHub's native issue status plus one
	// `status:` label, one directory per status for markdown).
	SetStatus(ctx context.Context, handle, status string) error

	// Claim moves the item identified by handle from status from to status
	// to, only if it stands at from (optivem/gh-optivem#390): an agent run
	// claims a ticket by moving it, the status is the lock. A ticket at any
	// other status is not moved and the call fails with ClaimLostError
	// (ErrClaimLost) naming the ticket, from and the status found. The
	// github adapter reads the `status:` label, sets status and label, then
	// reads the issue again and fails if it is not at to (GitHub has no
	// atomic compare-and-set, so the re-read narrows the race, a lost race
	// fails loudly); the markdown adapter `git mv`s the file out of the
	// from folder, failing when it is no longer there. Moves that are not
	// claims use SetStatus.
	Claim(ctx context.Context, handle, from, to string) error

	// Verify checks that the configured project / board exists and
	// is reachable. For github, this is a REST read of the tracked
	// repository. For markdown, it stats the configured directory. Used
	// by preflight to surface "you declared a board that doesn't
	// exist or auth can't see it" up-front.
	Verify(ctx context.Context) error

	// Classify returns the issue's ticket kind (e.g. "feature",
	// "bug", "tech debt") and a confidence flag. The github adapter
	// reads the issue's native issue type; the
	// markdown adapter reads YAML frontmatter `type:` with a filename
	// heuristic fallback.
	Classify(ctx context.Context, i Issue) (kind string, confident bool, err error)

	// Subtypes returns every subtype value declared on the issue, in
	// declaration order. Used by the intake flow's subtype gate, which
	// treats count==1 as "unambiguous", 0 as "operator must declare",
	// and 2+ as "operator must reconcile". The github adapter reads
	// `subtype:<value>` labels and strips the prefix; the markdown
	// adapter reads a `subtype:` field from the file's YAML
	// frontmatter (single-element slice or empty).
	Subtypes(ctx context.Context, i Issue) ([]string, error)

	// ReadBody returns the issue's raw body markdown verbatim — no
	// splitting, no discarding. It is the source intake.Parse needs to
	// extract the canonical sections and enforce the closed-section
	// whitelist + stray-content rule (a pre-split section map would have
	// already dropped unknown headings and out-of-section text). The
	// PARSE_TICKET service task reads the body here and hands it to
	// intake.Parse.
	ReadBody(ctx context.Context, i Issue) (string, error)

	// WriteBody replaces the issue's body (its description, on GitHub and
	// Jira) with body, verbatim. Callers read the body with ReadBody,
	// change one section and write the whole body back, so every other
	// section is preserved. The github adapter runs `gh issue edit
	// --body-file`; the markdown adapter rewrites the file.
	WriteBody(ctx context.Context, i Issue, body string) error

	// CreateIssue files n next to the issue whose handle is near (its
	// repository on GitHub, the board in markdown) and returns it with
	// created=true. With n.Key set, an open issue of the same subtype that
	// names the key is returned instead, with created=false, so a re-run
	// files nothing new.
	CreateIssue(ctx context.Context, near string, n NewIssue) (i Issue, created bool, err error)

	// LinkBlocker records the issue whose handle is blocker as blocking the
	// issue whose handle is blocked: GitHub's issue dependency (blocked by),
	// a frontmatter `blocked-by:` entry in markdown. A link already there is
	// left alone.
	LinkBlocker(ctx context.Context, blocked, blocker string) error
}

// LabelReader is the optional capability of a backend whose issues carry
// labels (the github adapter). Labels returns every label name on the issue.
// parse-ticket reads it for the `tidy-acceptance-tests` opt-in
// (optivem/gh-optivem#345); a backend without labels (markdown) never opts in.
type LabelReader interface {
	Labels(ctx context.Context, i Issue) ([]string, error)
}

// RegressionLabel is the label of a regression Bug: a failing acceptance test
// that belongs to no story (optivem/gh-optivem#394). `tickets acceptance fail`
// files it; while one is open no new story work starts (#395).
const RegressionLabel = "regression"

// RegressionLister is the optional capability of a backend that can tell which
// issues are open regression bugs (the github adapter, by label). A backend
// without it (markdown: no labels, and regression bugs are filed on GitHub
// only) cannot guard against a regression.
type RegressionLister interface {
	OpenRegressions(ctx context.Context) ([]Issue, error)
}

// OpenRegressions lists the open regression bugs of tr. A tracker that cannot
// list them, or a failed read, is an error: never read as "none open"
// (optivem/gh-optivem#395).
func OpenRegressions(ctx context.Context, tr any) ([]Issue, error) {
	rl, ok := tr.(RegressionLister)
	if !ok {
		return nil, fmt.Errorf("this tracker cannot list open regression bugs (label %q), so new story work cannot be checked against them: use the github tracker", RegressionLabel)
	}
	issues, err := rl.OpenRegressions(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the open regression bugs: %w", err)
	}
	return issues, nil
}

// RegressionBlockedError is the refusal of new story work while regressions are
// open: it names them.
func RegressionBlockedError(open []Issue) error {
	var refs []string
	for _, i := range open {
		refs = append(refs, "#"+i.ID+" "+i.Title)
	}
	return fmt.Errorf("a regression bug is open, so no new story work starts until it is fixed: %s", strings.Join(refs, "; "))
}

// BlocksNewWork reports whether claiming the ticket handle, from the status
// from, is refused while regressions are open: a claim from Backlog, Selected or Ready
// starts new work, except for a regression bug itself. Tests Approved -> Code
// In Progress (a story already approved) and sent-back stories are not new work.
func BlocksNewWork(from, handle string, open []Issue) bool {
	if from != StatusBacklog && from != StatusSelected && from != StatusReady {
		return false
	}
	for _, i := range open {
		if i.Handle == handle {
			return false
		}
	}
	return len(open) > 0
}

// StatusLister is the optional capability of a backend that lists its open
// tickets by status (optivem/gh-optivem#320): `implement` with no issue reads
// the ready queue (StatusReady) and counts the stories waiting for review
// (StatusTestsInReview, StatusDevelopmentDone). ListByStatus returns the tickets
// whose status is status, in queue order (oldest first).
type StatusLister interface {
	ListByStatus(ctx context.Context, status string) ([]Issue, error)
}

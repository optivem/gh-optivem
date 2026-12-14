package driver

import (
	"fmt"
	"io"
	"strings"

	"github.com/optivem/gh-optivem/internal/atdd/process/actions"
	"github.com/optivem/gh-optivem/internal/engine/statemachine"
)

// resumableUnits are the callee processes that end in a commit of their own,
// so a later run can prove them done from the branch history. Contract-test and
// stub-fidelity writers and the external-system adapters have no commit of
// their own and always re-run as part of their external-system unit.
var resumableUnits = map[string]bool{
	"write-and-verify-acceptance-test-code":       true,
	"implement-and-verify-dsl":                    true,
	"implement-and-verify-system":                 true,
	"implement-and-verify-system-driver-adapters": true,
	"refactor-and-verify-tests":                   true,
	// characterize's use case diagram (optivem/gh-optivem#305): its review
	// PR commit carries the unit trailers, so once the PR is merged a later
	// call skips the unit and the diagram is not written again.
	"write-and-review-legacy-use-case-diagram": true,
	// A characterize use case's spec PR and tests PR (optivem/gh-optivem#296).
	// The spec's PR commit carries the unit trailers; the tests are committed
	// layer by layer on their review branch, so the merged PR alone proves
	// that unit done (the engine's review check).
	"write-and-review-legacy-use-case-spec":  true,
	"characterize-and-review-use-case-tests": true,
	// A characterize use case's acceptance test layer (optivem/gh-optivem#309),
	// committed on the tests' review branch: a resumed call skips it.
	"characterize-acceptance-tests": true,
}

// resumeExcludeParams keeps the unrolled external-system calls out of the
// skippable set: the external-system unit always re-runs whole.
var resumeExcludeParams = []string{"external-system-name"}

// resumeUnitKeyState scopes characterize's layer units to the current use
// case: the same sub-flow runs once per use case, so its marker must
// name the use case (ticket flows never set use-case-id; their unit ids are
// unchanged). A use case characterized again after its merged tests were
// reverted adds its redo suffix (optivem/gh-optivem#352), so its units get
// new ids and a new review branch; empty on a first pass.
//
// The use case diagram's gap round (optivem/gh-optivem#383): a rerun with
// system changes since the last #characterize commit writes the diagram
// again under its own unit id, so a merged earlier diagram does not skip it;
// pick-next-use-case clears it before any use case unit.
var resumeUnitKeyState = []string{actions.CtxKeyUseCaseID, actions.CtxKeyUseCaseRedo, actions.CtxKeyCoverageGapRound}

// resumeExtraStateKeys are derived state keys (not declared agent outputs)
// that later steps read and a skipped unit must therefore restore.
//
// The characterize keys keep the start commits the safety gate diffs against,
// the stand-in paths, the assertion-check cursor, the current use case and
// the criteria to delete at the end across a resume (plan
// 20261110-1130).
var resumeExtraStateKeys = []string{
	"external-driver-port-changed-paths",
	actions.CtxKeyAcceptanceReports,
	actions.CtxKeySystemStartCommits,
	actions.CtxKeyStandInPaths,
	actions.CtxKeyAssertionCheckedCommit,
	actions.CtxKeySystemTestStartCommit,
	actions.CtxKeyUseCaseID,
	actions.CtxKeyMergedCriteria,
}

// newResumeConfig builds the engine's resume configuration for a full-pipeline
// walk over the repository at repoPath.
func newResumeConfig(repoPath string, log io.Writer) *statemachine.ResumeConfig {
	return &statemachine.ResumeConfig{
		Units:             resumableUnits,
		ExcludeWhenParams: resumeExcludeParams,
		UnitKeyState:      resumeUnitKeyState,
		ExtraStateKeys:    resumeExtraStateKeys,
		Probe:             gitResumeProbe{repoPath: repoPath},
		Log:               log,
	}
}

// isCharacterizeReviewUnit reports the unit ids of characterize whose work
// goes to a review PR (the engine PR step, optivem/gh-optivem#299): the use
// case diagram (optivem/gh-optivem#305) and each use case's spec and tests
// (optivem/gh-optivem#296, unit ids end in the use case id).
func isCharacterizeReviewUnit(unit string) bool {
	return unit == "characterize@USE_CASE_DIAGRAM" ||
		strings.HasPrefix(unit, "characterize@USE_CASE_DIAGRAM@") ||
		strings.HasPrefix(unit, actions.CharacterizeSpecUnitPrefix) ||
		strings.HasPrefix(unit, actions.CharacterizeTestsUnitPrefix)
}

// enableCharacterizeReview wires the engine's review probe for a
// characterize run, limited to the units that open a review PR, so the other
// units cost no GitHub lookup. Ticket flows keep no review probe. A use
// case's PR closed unmerged hands that use case's ticket to a person
// (optivem/gh-optivem#312); the diagram's PR, with no ticket, is labelled
// itself.
func enableCharacterizeReview(cfg *statemachine.ResumeConfig, probe statemachine.ReviewProbe) {
	cfg.Review = reviewUnitsProbe{inner: probe, isReviewUnit: isCharacterizeReviewUnit}
	cfg.ReviewIssueKey = actions.CtxKeyUseCaseIssue
}

// reviewUnitsProbe consults inner only for the units isReviewUnit names;
// every other unit has no review PR.
type reviewUnitsProbe struct {
	inner        statemachine.ReviewProbe
	isReviewUnit func(unit string) bool
}

func (p reviewUnitsProbe) UnitReview(ticket, unit string) (statemachine.Review, error) {
	if !p.isReviewUnit(unit) {
		return statemachine.Review{Status: statemachine.ReviewNone}, nil
	}
	return p.inner.UnitReview(ticket, unit)
}

func (p reviewUnitsProbe) Merged(ticket string, r statemachine.Review) error {
	return p.inner.Merged(ticket, r)
}

func (p reviewUnitsProbe) ClosedUnmerged(ticket string, r statemachine.Review) error {
	return p.inner.ClosedUnmerged(ticket, r)
}

// gitResumeProbe proves unit completion from the current branch's history.
type gitResumeProbe struct {
	repoPath string
}

const (
	logFieldSep  = "\x1f"
	logRecordSep = "\x1e"
)

func (p gitResumeProbe) FindUnitCommit(ticket, unit string) (statemachine.UnitCommit, bool, error) {
	if _, err := gitRunFn(p.repoPath, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		// No HEAD commit yet: nothing can be marked done.
		return statemachine.UnitCommit{}, false, nil
	}
	out, err := gitRunFn(p.repoPath, "log", "HEAD", "--fixed-strings",
		"--grep="+statemachine.TrailerTicket+": "+ticket,
		"--format=%H"+logFieldSep+"%B"+logRecordSep)
	if err != nil {
		return statemachine.UnitCommit{}, false, fmt.Errorf("read branch history: %w", err)
	}
	return matchUnitCommit(string(out), ticket, unit)
}

// matchUnitCommit picks the newest record (git log order) whose trailers name
// exactly this ticket and unit.
func matchUnitCommit(logOut, ticket, unit string) (statemachine.UnitCommit, bool, error) {
	for _, rec := range strings.Split(logOut, logRecordSep) {
		sha, body, ok := strings.Cut(strings.TrimLeft(rec, "\r\n"), logFieldSep)
		if !ok {
			continue
		}
		if !hasTrailer(body, statemachine.TrailerTicket, ticket) || !hasTrailer(body, statemachine.TrailerUnit, unit) {
			continue
		}
		states := statemachine.ParseTrailerLines(body, statemachine.TrailerState)
		if len(states) != 1 {
			return statemachine.UnitCommit{}, false, fmt.Errorf("commit %s marks unit %q but carries %d %s trailers (want 1)", sha, unit, len(states), statemachine.TrailerState)
		}
		return statemachine.UnitCommit{SHA: sha, State: states[0]}, true, nil
	}
	return statemachine.UnitCommit{}, false, nil
}

func hasTrailer(body, key, want string) bool {
	for _, v := range statemachine.ParseTrailerLines(body, key) {
		if strings.TrimSpace(v) == want {
			return true
		}
	}
	return false
}

func (p gitResumeProbe) WorkingTreeClean() (bool, error) {
	out, err := gitRunFn(p.repoPath, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("read working tree status: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || isPromptTempFile(line) {
			continue
		}
		return false, nil
	}
	return true, nil
}

// isPromptTempFile reports whether a `git status --porcelain` line is an
// untracked prompt temp file (.atdd-prompt-*.tmp.md) left behind by an agent
// dispatch that was killed mid-run. It is harness scratch, not unfinished work.
func isPromptTempFile(line string) bool {
	path, ok := strings.CutPrefix(line, "?? ")
	if !ok {
		return false
	}
	return strings.HasPrefix(path, ".atdd-prompt-") && strings.HasSuffix(path, ".tmp.md")
}

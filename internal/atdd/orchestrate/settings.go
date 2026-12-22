// Package orchestrate is the autonomous session of the story flow
// (optivem/gh-optivem#456, #469), `gh optivem orchestrate`: a program, not an
// agent, takes the next ticket from a queue, holds it in its In Progress
// status, launches a fresh agent for the step, checks the result and sets the
// next status. Every agent is a Setting of the one Loop: the queue it takes
// from, the statuses it moves the ticket through, the paths it may change, the
// checks that decide success, the success action and the retries.
//
// Only the checks declare success; the agent can only report failure. Agents
// never commit and never set a status: the loop does both, after the checks.
// Hooks only block an agent's forbidden reads and edits while it works.
package orchestrate

import "github.com/optivem/gh-optivem/internal/atdd/runtime/tracker"

// The agents of the autonomous session. There is none for the acceptance
// criteria yet (#456 step 6), so nothing takes a story from Selected or sets
// Acceptance Criteria Prepared. The refine-ticket process (process-flow.yaml,
// optivem/gh-optivem#569) does the step in one go, though no command enters it
// yet: it holds the story in Acceptance Criteria In Progress while an agent
// prepares, the Three Amigos discover, the agent writes up what they settled
// and they approve, then sets Acceptance Criteria Approved, the queue the
// acceptance tests writer below takes from.
const (
	AcceptanceTestsWriter = "acceptance-tests-writer"
	CodeWriter            = "code-writer"
)

// DesignReview is the human session's design review (optivem/gh-optivem#557):
// no agent of this session, but its commit names the ticket as theirs do.
const DesignReview = "design-review"

// The path lists an agent may change. Stories and bugs use only the tests and
// the system lists (each a union of paths, for a mono repo, several repos or a
// split front end and back end); the code writer also updates the use case and
// the business rules.
const (
	PathsTests    = "tests"
	PathsSystem   = "system"
	PathsUseCases = "use-cases"
)

// The checks. CheckChangedFiles runs first for every agent, built into the
// loop: the agent changed only the paths of its step.
const (
	CheckChangedFiles              = "changed-files"
	CheckTestsCompile              = "tests-compile"
	CheckTestsFailForRightReason   = "tests-fail-for-right-reason"
	CheckTestsCheckOutcome         = "tests-check-outcome"
	CheckEveryCriterionHasFailing  = "every-criterion-has-a-failing-test"
	CheckStoryTestsPass            = "story-tests-pass"
	CheckApprovedTestsUnchanged    = "approved-tests-unchanged"
	CheckInnerLoop                 = "component-tests-and-mutation"
	CheckExternalSystemsConfigured = "external-systems-configured"
	// CheckChannelsConfigured: each of the ticket's tests ran in a
	// configured channel (#456 Control 25, channel half).
	CheckChannelsConfigured = "channels-configured"
)

// The actions: Prepare runs once after the claim, before the first agent;
// SuccessAction runs after the checks passed; FailureAction runs before the
// ticket moves to its failure status (or back to its queue when the run
// stops), so the next ticket starts from a clean checkout.
const (
	ActionEnableTests = "enable-tests"
	// ActionReopenDraft enables the tests of a draft the check before the
	// review sent back, and gives the writer the failure
	// (optivem/gh-optivem#586).
	ActionReopenDraft      = "reopen-draft"
	ActionDisableTests     = "disable-tests"
	ActionCommit           = "commit"
	ActionPush             = "push"
	ActionCommitStageGreen = "commit-stage-green"
	ActionPark             = "park"
	ActionRecordTests      = "record-tests"
	// ActionTidyUp runs the repo's own tidy-up signal over the changed
	// system files; when it fires, a refactorer tidies them and the story's
	// tests must still pass (#456 Control 34).
	ActionTidyUp = "tidy-up"
	// ActionResume is run first on a ticket a crashed run left in its In
	// Progress status (#456 Control 46, restart): it finds the steps that
	// run finished and committed, restores their results into the job and
	// names the last one in ValueResumedAfter. Nothing found: the ticket is
	// worked from the start.
	ActionResume = "resume"
	// ActionExternalContracts is the external systems' contract cycle the
	// story workflow runs, for a ticket that declares External System
	// Contract Criteria (#456 Control 26): per declared system, contract
	// tests against the real system, then the stub, then the stub's own
	// behaviour, each made to pass by the workflow's own agents. A ticket
	// that declares none skips it.
	ActionExternalContracts = "external-system-contracts"
)

// ValueResumedAfter is the last success action a crashed run finished, set
// by ActionResume: the loop runs only the success actions after it.
const ValueResumedAfter = "resumed-after"

// DefaultRetries is the number of fix attempts after the first one
// (#456, Decisions: one by default, as a setting).
const DefaultRetries = 1

// Setting is one agent of the loop: one row per agent of #456's "Autonomous
// session" table.
type Setting struct {
	// Agent is the agent's name (AcceptanceTestsWriter, CodeWriter).
	Agent string
	// Instructions is the agent's instructions (its prompt asset).
	Instructions string
	// TakesFrom is the queue the agent takes its tickets from.
	TakesFrom string
	// TakesFromFirst is a second queue of the agent, closer to Done, read
	// before TakesFrom. A ticket taken from it has it as its TakesFrom.
	TakesFromFirst string
	// InProgress holds the ticket while the agent works, so nobody else takes it.
	InProgress string
	// Success and Failure are the statuses the ticket moves to.
	Success, Failure string
	// MayChange names the path lists (PathsTests, ...) the agent may change.
	MayChange []string
	// Prepare are the actions run once after the claim.
	Prepare []string
	// Before are steps of their own run before the agent, on each attempt
	// until they passed once (the external systems' contract cycle, #456
	// Control 26). A failed one is the attempt's failure, as a failed check
	// is: it takes the retries, then the failure status.
	Before []string
	// Checks are run in order after each agent run; the first that fails
	// decides the attempt's failure.
	Checks []string
	// SuccessAction are run in order once the checks passed.
	SuccessAction []string
	// FailureAction are run before the ticket leaves its In Progress status
	// without success.
	FailureAction []string
	// Resume is the action that restores a ticket a crashed run left in
	// InProgress ("" : such a ticket is worked from the start).
	Resume string
	// Retries is the number of fix attempts after the first.
	Retries int
	// WIPStatuses are the statuses whose tickets count against the WIP limit:
	// no ticket is taken for this agent while as many as the limit wait there.
	WIPStatuses []string
}

// Settings is the table of the autonomous session's agents, closest to Done
// first: finishing approved work lowers the work in progress before new test
// work starts.
func Settings() []Setting {
	return []Setting{
		{
			Agent:        CodeWriter,
			Instructions: "system-implementer",
			// A story whose design was approved waits in Design Approved; one
			// that changes no boundary comes straight from its tests.
			TakesFromFirst: tracker.StatusDesignApproved,
			TakesFrom:      tracker.StatusAcceptanceTestsApproved,
			InProgress:     tracker.StatusCodeInProgress,
			Success:        tracker.StatusDevelopmentDone,
			Failure:        tracker.StatusCodeBlocked,
			MayChange:      []string{PathsSystem, PathsUseCases},
			Prepare:        []string{ActionEnableTests},
			Checks:         []string{CheckStoryTestsPass, CheckInnerLoop, CheckApprovedTestsUnchanged},
			SuccessAction:  []string{ActionTidyUp, ActionCommit, ActionPush, ActionCommitStageGreen},
			FailureAction:  []string{ActionPark},
			Resume:         ActionResume,
			Retries:        DefaultRetries,
		},
		{
			Agent:         AcceptanceTestsWriter,
			Instructions:  "story-test-writer",
			TakesFrom:     tracker.StatusAcceptanceCriteriaApproved,
			InProgress:    tracker.StatusAcceptanceTestsInProgress,
			Success:       tracker.StatusAcceptanceTestsDrafted,
			Failure:       tracker.StatusAcceptanceTestsBlocked,
			MayChange:     []string{PathsTests},
			Prepare:       []string{ActionReopenDraft},
			Before:        []string{ActionExternalContracts},
			Checks:        []string{CheckExternalSystemsConfigured, CheckTestsCompile, CheckTestsFailForRightReason, CheckChannelsConfigured, CheckTestsCheckOutcome, CheckEveryCriterionHasFailing},
			SuccessAction: []string{ActionDisableTests, ActionCommit, ActionPush, ActionRecordTests},
			FailureAction: []string{ActionPark},
			Resume:        ActionResume,
			Retries:       DefaultRetries,
			WIPStatuses:   []string{tracker.StatusAcceptanceTestsDrafted, tracker.StatusAcceptanceTestsInReview},
		},
	}
}

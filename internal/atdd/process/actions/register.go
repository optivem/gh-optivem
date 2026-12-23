package actions

// RegisterAll wires every YAML action name to its implementation.
func RegisterAll(r *Registry, deps Deps) {
	deps = deps.withDefaults()
	a := actions{deps: deps}
	// Phase-scope enforcement Layer 2 (per plan 20260518-1144 item 5,
	// retargeted at process-flow.yaml node scope per plan 20260526-1536):
	// runs after the agent commits, diffs the working tree against the
	// writing-agent MID's allowed paths joined from
	// process-flow.yaml's inline node `write:` list + gh-optivem.yaml
	// paths:, and writes phase-scope-clean + phase-scope-violating-paths
	// to context. The downstream phase-scope-clean gate consumes the
	// boolean.
	r.Register("check-phase-scope", a.checkPhaseScope)
	// The PR step (optivem/gh-optivem#299): commit the unit's work on a
	// short-lived branch, open a PR and wait for its merge. See pr_step.go.
	r.Register(ActionOpenReviewPR, a.openReviewPR)
	// workflow Phase D — LOW execute-command primitive. Reads ctx.Params["command"]
	// (the templated bash line, post-ExpandParams), appends --suite= and
	// --test= flags only when ctx.Params["suite"] / ctx.Params["test-names"]
	// are non-empty, shells out, and writes ctx.State["command-succeeded"].
	// For the `gh optivem system-test run` family it also stamps
	// ctx.State["test-outcome"] (pass|fail) so the verify-tests-pass /
	// verify-tests-fail branches can route without a second shell-out.
	r.Register("run-command", a.runCommand)
	// workflow Phase D — LOW execute-agent primitive's post-RUN_AGENT
	// validation step. Reads the per-dispatch JSONL outputs file (path
	// stashed at ctx.State["output-file-path"]; agent appends via `gh
	// optivem output write KEY=VAL`) and looks up the writing-agent
	// MID's declared OutputSpec list + write scope via Engine.Outputs /
	// Engine.Scope(task-name) (with originating-task-name fallback for
	// fix dispatches). Writes ctx.State["outputs-and-scopes-valid"] +
	// ctx.State["failure-kind"] (missing-output|scope-diff).
	r.Register("validate-outputs-and-scopes", a.validateOutputsAndScopes)
	// workflow Phase D — LOW execute-agent primitive's pre-RUN_AGENT
	// baseline-capture step (per plan 20260526-1430). Snapshots the
	// dirty working tree into ctx.State[CtxKeyPreAgentFingerprint] so
	// the post-RUN_AGENT validate-outputs-and-scopes can diff against a
	// per-phase baseline instead of HEAD, eliminating cross-phase
	// false positives when several phases run back-to-back without an
	// intermediate commit. Action is wired into process-flow.yaml's
	// execute-agent subprocess (Item 4 in the same plan); the
	// dormant standalone action is registered here regardless so tests
	// and re-wirings find it.
	r.Register("snapshot-working-tree", a.snapshotWorkingTree)
	// Multi-external-system contract cycle (plan 20260615-0755). The
	// IMPLEMENT_AND_VERIFY_EXTERNAL_DRIVER_ADAPTERS anchor is statically
	// unrolled into one guarded clone per registered external system; these two
	// deterministic actions (no agent) drive that:
	//
	//   - validate-external-systems-registered runs ONCE before the clones and
	//     hard-errors if any external system touched by the port change is not
	//     registered (the no-silent-skip guarantee, plan 20260613-1835's #65
	//     fix, now seeing the whole changed-set against the whole registry).
	//   - resolve-external-system runs at the START of each clone: it reads the
	//     baked external-system-name to self-guard the clone (stamps
	//     external-system-touched for GATE_EXTERNAL_SYSTEM_TOUCHED) and copies
	//     the baked real-kind into gate-readable state for
	//     GATE_CONTRACT_REAL_RED_KIND. Replaces the retired
	//     identify-external-system action.
	r.Register("validate-external-systems-registered", a.validateExternalSystemsRegistered)
	r.Register("resolve-external-system", a.resolveExternalSystem)
	// Redesign-external entry guard (plan 20260622-1739 Step 4c). The
	// redesign-external-system-structure cycle runs no AT/CT cascade, so the only
	// source for which external system(s) the reshape targets is the ticket's
	// ESCC; this runs ONCE before the unrolled per-system clones and hard-errors
	// when the ticket declares no ESCC (else every clone's touched-guard is false
	// and the cycle silently no-ops). See external.go.
	r.Register("validate-redesign-external-requires-escc", a.validateRedesignExternalRequiresESCC)
	// Channel-aware system unroll (plan 20260619-1139). The per-channel system
	// (UnrollSystemChannels) and system-driver-adapter (UnrollSystemDriverAdapterChannels)
	// clones are guarded INSIDE the cycle, mirroring the external-system pattern
	// above:
	//
	//   - validate-channels-registered runs ONCE in shared-contract, after the RED
	//     acceptance verify wrote its per-channel reports, and hard-errors if any
	//     ticket acceptance test ran in NONE of the configured channels (the
	//     no-silent-skip guarantee — a test for an unconfigured channel must fail
	//     loud, never vanish).
	//   - resolve-channel runs at the START of each clone: it reads the baked
	//     `channel` and stamps channel-touched (for GATE_CHANNEL_TOUCHED) by
	//     reading the RED acceptance run's on-disk acceptance-<ch> report — no live
	//     run, no cache (decision #6).
	r.Register("validate-channels-registered", a.validateChannelsRegistered)
	r.Register("resolve-channel", a.resolveChannel)
	// Inner-loop mode of the dispatch's component, stamped for GATE_INNER_LOOP.
	r.Register("resolve-inner-loop", a.resolveInnerLoop)
	// Plain start or --restart after a system change, stamped for
	// GATE_SYSTEM_RESTART: --restart only for a migration or stub-mapping change.
	r.Register("resolve-system-start", a.resolveSystemStart)
	// After a fix pass in verify-tests-pass: none | start | restart, stamped
	// for GATE_FIX_SYSTEM_START so the re-run tests the fixed system.
	r.Register("resolve-fix-system-start", a.resolveFixSystemStart)
	// MARK_* state-transition service tasks (per plan
	// 20260526-1220-fix-mark-ticket-state-transition-routing.md). Each
	// dispatches Tracker.SetStatus against the ticketing-system column the
	// canonical state maps to. Tracker.SetStatus is stringly-typed for
	// now; a typed state enum is separate future work.
	r.Register("move-to-in-refinement", a.moveToInRefinement)
	r.Register("move-to-in-progress", a.moveToInProgress)
	r.Register("move-to-in-acceptance", a.moveToInAcceptance)
	// Story statuses (optivem/gh-optivem#346): In review (tests|code) as a
	// story PR opens.
	// ...and, once the code PR is merged, Done or Todo from trunk CI.
	// PARSE_TICKET service task. Reads the raw body via Tracker.ReadBody and
	// runs intake.Parse, which enforces the closed-section contract (only the
	// canonical headings, no stray content) plus the shape rules (AC XOR
	// Checklist, Checklist-is-a-list, AC/ESCC Gherkin), then stashes each
	// section body into ctx.State for downstream prompt substitution. Per-kind
	// required-section enforcement happens at dispatch time via the load-bearing
	// placeholder check in clauderun.go.
	r.Register("parse-ticket", a.parseTicket)
	// Story-merge step on the story branch of implement-ticket. The check
	// decides whether the story must be merged into the use cases at all (a
	// story whose scenarios already name existing UC-NNN.M criteria needs no
	// merge and no approval); verify-story-merge is the consistency check after
	// the merge agent. See story_merge.go.
	r.Register("check-story-merge-needed", a.checkStoryMergeNeeded)
	r.Register("verify-story-merge", a.verifyStoryMerge)
	// LINK_STORY_CRITERIA writes merged-criteria into the ticket's Use Case
	// Criteria section (plan 20261109-1256).
	r.Register("link-story-criteria", a.linkStoryCriteria)
	// verify-tests-pass no-progress guard (plan 20260615-1845 Step 4). Runs
	// on the branch's fail branch before re-dispatching the fixer; stamps
	// fix-loop-progressing from a per-pass failure fingerprint so
	// GATE_FIX_PROGRESSING halts a fixer that keeps editing without changing
	// the failure. See fix_progress.go.
	r.Register("check-fix-progress", a.checkFixProgress)
	// Guard B — scope-exception categorizer (plan 20260620-2348, generalized to
	// a 3-way enum by plan 20260708-1038). Runs on the execute-agent
	// scope-exception==true branch, before GATE_SCOPE_EXCEPTION_NEEDS_ESCC.
	// Resolves the contract/stub and at-test Family B path families and stamps
	// scope-exception-kind to escc-undeclared | contradictory-tests | other,
	// routing to the matching loud halt (ESCC_UNDECLARED_HALT /
	// CONTRADICTORY_TESTS_HALT) instead of the generic STOP_SCOPE_VIOLATION.
	// See scope_exception.go.
	r.Register("categorize-scope-exception", a.categorizeScopeException)
	// Waiting story tests (optivem/gh-optivem#391). Disables the story's new
	// acceptance tests with the language's own annotation, the story's ID as
	// the reason, once the test side is verified red, and enables them again
	// before the system side runs. See disable_story_tests.go.
	r.Register("disable-story-tests", a.disableStoryTests)
	r.Register("enable-story-tests", a.enableStoryTests)
	// Weak-assertion check on new acceptance tests once they pass
	// (optivem/gh-optivem#287). See testcheck_weak.go.
	r.Register(ActionCheckWeakAssertions, a.checkWeakAssertions)
	// The flipped-value liveness check, after the weak-assertion check
	// (optivem/gh-optivem#310). See testcheck_live.go.
	r.Register(ActionCheckTestsLive, a.checkTestsLive)
	// Story flow over two PRs (optivem/gh-optivem#318): where the story
	// stands (tests / code / done), from its PRs. See pr_step.go.
	r.Register(ActionStoryStage, a.storyStage)
	r.Register(ActionPushStoryTests, a.pushStoryTests)
	// The code side on trunk (optivem/gh-optivem#393).
	r.Register(ActionPushStoryCode, a.pushStoryCode)
	r.Register(ActionWaitCommitStage, a.waitCommitStage)
	r.Register(ActionMoveToDevelopmentDone, a.moveToDevelopmentDone)
	// The story's trunk CI fix (optivem/gh-optivem#322): the reproduced
	// failure and the merged change as the fixer's reason. See pr_step.go.
	// Acceptance-criteria policy at Green (plan 20261109-1258). Deletes the
	// story's merged-criteria from the use cases once its acceptance tests are
	// green; the tagged tests are the spec from then on. See ac_policy.go.
	r.Register("apply-ac-policy", a.applyAcPolicy)
	// Story refactor step (optivem/gh-optivem#347): stamps refactor-signal
	// from the findings the repo's own tooling reports on the story's changed
	// system files. No agent, no menu. See refactor_signal.go.
	r.Register(ActionCheckRefactorSignal, a.checkRefactorSignal)
	// Red reviewer loop in execute-agent (plan 20261109-1257). request-review-
	// revision hands blocking findings to the writer's re-dispatch;
	// summarize-review renders the findings for APPROVE_POST_REVIEWED. Both
	// clear the reviewer's verdict keys so no stale verdict leaks into the
	// next pass or phase. See review.go.
	r.Register("request-review-revision", a.requestReviewRevision)
	r.Register("summarize-review", a.summarizeReview)
	// prepare-business-needs (optivem/gh-optivem#569, #587): the preparer's copy
	// of the ticket and its findings, put on the ticket. See refinement_file.go.
	r.Register("write-refinement-file", a.writeRefinementFile)
	r.Register("record-preparation", a.recordPreparation)
	// discover-business-needs (optivem/gh-optivem#587): the session's working
	// file, the check that nothing is open, and the example map. See
	// discovery.go.
	r.Register("load-preparation", a.loadPreparation)
	r.Register("check-discovery", a.checkDiscovery)
	r.Register("keep-unfinished-discovery", a.keepUnfinishedDiscovery)
	r.Register("record-example-map", a.recordExampleMap)
	// write-acceptance-criteria (optivem/gh-optivem#587): the writer's working
	// file, the check of its draft against the example map, and the draft's
	// comment. See criteria_draft.go.
	r.Register("load-example-map", a.loadExampleMap)
	r.Register("check-acceptance-criteria-draft", a.checkDraft)
	r.Register("record-acceptance-criteria-draft", a.recordDraft)
	// review-acceptance-criteria (optivem/gh-optivem#587): a person approves the
	// draft or asks for changes. See criteria_review.go.
	r.Register("load-acceptance-criteria-draft", a.loadDraft)
	r.Register("write-approved-criteria", a.writeApprovedCriteria)
	r.Register("ask-for-criteria-changes", a.askForChanges)
	for step, m := range heldMoves {
		r.Register(step, a.moveHeld(step, m.from, m.to))
	}
	// refine-ticket's use case proposal (optivem/gh-optivem#297): the person
	// confirms or corrects the preparer's use case and close ready stories.
	r.Register("confirm-use-case-and-related", a.confirmUseCaseAndRelated)
	// refine-ticket's coverage check (optivem/gh-optivem#298): a story whose
	// use case has no acceptance tests is blocked on a cover-legacy task.
	r.Register("check-use-case-coverage", a.checkUseCaseCoverage)
	// Code & Architecture Review (plan 20261109-1259): reset the previous
	// review's outputs, render the plan for APPROVE_PLAN, and capture the
	// issues the human still finds. See code_review.go.
	r.Register("reset-code-review", a.resetCodeReview)
	r.Register("summarize-refactoring-plan", a.summarizeRefactoringPlan)
	r.Register("record-human-review-issues", a.recordHumanReviewIssues)
	// Narrowed refactor verify runs (plan 20261111-1023): the refactor cycles'
	// first node stamps refactor-test-use-cases (the review plan's use cases,
	// else the story's) for their verify call's test-use-cases, which
	// run-command renders as --use-case. See test_use_cases.go.
	r.Register("resolve-test-use-cases", a.resolveTestUseCases)
	// Characterize (legacy baseline) safety gate (plan 20261110-1130, 2a/2c).
	// record-start-commits resolves the system and stand-in paths (hard error
	// on microservices / overlap) and pins a start commit per system repo,
	// kept across resumes; check-system-unchanged and check-no-assertion-
	// removed stamp system-unchanged / no-assertion-removed for the error-end
	// branches of verify-system-unchanged. See characterize_safety.go.
	r.Register("record-start-commits", a.recordStartCommits)
	r.Register("check-system-unchanged", a.checkSystemUnchanged)
	r.Register("check-no-assertion-removed", a.checkNoAssertionRemoved)
	// Structural-cycle behaviour guard (optivem/gh-optivem#344):
	// record-behaviour-base pins the system-test HEAD at the cycle's start
	// (kept across resumes); check-behaviour-unchanged stamps
	// behaviour-unchanged for GATE_BEHAVIOUR_UNCHANGED, whose false arm halts
	// naming the changed acceptance-test / DSL-port files. See behaviour_check.go.
	r.Register("record-behaviour-base", a.recordBehaviourBase)
	r.Register("check-behaviour-unchanged", a.checkBehaviourUnchanged)
	// restamp-current-use-case re-derives the current use case's State
	// (ESCC keys, criteria, tagged test-names, port-changed flags from its
	// layer commits) before each test layer. See use_case_loop.go and
	// use_case_state.go.
	r.Register("restamp-current-use-case", a.restampUseCase)
	// delete-use-case-criteria deletes the current use case's criteria once
	// its tests are green and un-gated (apply-ac-policy's deletion, scoped to
	// one use case). See ac_policy.go.
	r.Register("delete-use-case-criteria", a.deleteUseCaseCriteria)
	// Characterize: one use case per call (optivem/gh-optivem#306),
	// pick-next-use-case picks the highest-priority uncovered one in code
	// (use_case_pick.go); next-unspecced-dependency picks a use case the
	// current one depends on that has no spec yet, so its spec PR specs it
	// too (optivem/gh-optivem#307, order_use_cases.go).
	// read-coverage-baseline reads what is already covered (use case
	// diagram, specs, tagged tests) into one coverage model before
	// characterize proposes anything, moving a manual diagram into
	// ${use-cases-path} first (optivem/gh-optivem#382, cover_legacy_baseline.go).
	r.Register(ActionReadCoverageBaseline, a.readCoverageBaseline)
	// find-coverage-gap decides what the diagram writer scans for new use
	// cases: the diff since the last #characterize commit, or the whole
	// system when there is none (optivem/gh-optivem#383, cover_legacy_gap.go).
	r.Register(ActionFindCoverageGap, a.findCoverageGap)
	// check-baseline-tests runs the covered use cases' tagged tests; a red
	// one labels the use case's ticket human with the regression vs
	// intended-change choice (optivem/gh-optivem#385,
	// characterize_baseline_red.go).
	r.Register(ActionCheckBaselineTests, a.checkBaselineTests)
	// check-existing-coverage-unchanged: the diagram and spec writers add
	// only the gap's use cases; existing diagram entries, specs and tests stay
	// byte for byte (optivem/gh-optivem#384, cover_legacy_unchanged.go).
	r.Register(ActionCheckExistingCoverageUnchanged, a.checkExistingCoverageUnchanged)
	r.Register("pick-next-use-case", a.pickNextUseCase)
	r.Register("next-unspecced-dependency", a.nextUnspeccedDependency)
	// check-use-case-specced skips the spec unit of a use case an earlier
	// spec PR already specced as a dependency (optivem/gh-optivem#340).
	r.Register("check-use-case-specced", a.checkUseCaseSpecced)
	// optivem/gh-optivem#296: a use case's tests are committed on their
	// review branch, and behaviour the spec agent flagged as looking wrong
	// goes to a person as a `human` ticket. See characterize_review.go.
	r.Register("start-review-branch", a.startReviewBranch)
	r.Register("file-suspicious-behaviour", a.fileSuspiciousBehaviour)
	// characterize's ticket per use case (optivem/gh-optivem#312).
	r.Register("open-use-case-ticket", a.openUseCaseTicket)
	// One retry per gate, then the ticket goes to a person
	// (optivem/gh-optivem#289).
	r.Register(ActionHandToHuman, a.handToHuman)
	// Characterization fixer tail (plan 20261110-1130, 2d): stamps
	// stand-ins-changed when the fixer's own edits touched a stub/simulator
	// path, so the next test run does not hit a stale stand-in container.
	// snapshot-stand-ins takes the MID's own baseline first, which a nested
	// fix dispatch's re-snapshot cannot overwrite.
	r.Register("snapshot-stand-ins", a.snapshotStandIns)
	r.Register("check-stand-ins-changed", a.checkStandInsChanged)
	// Spec gate at the verify steps (optivem/gh-optivem#176): on the acceptance
	// suite with a non-empty merged-criteria, the story's criteria must be In
	// progress/Failing at verify-tests-fail and Verified at verify-tests-pass; a
	// no-op otherwise. See story_criteria.go.
	r.Register("check-story-criteria-not-passing", a.checkStoryCriteriaNotPassing)
	r.Register("check-story-criteria-verified", a.checkStoryCriteriaVerified)
	// The channelled GREEN check, run once after the last channel (the verify
	// clones skip acceptance-<ch>); see checkStoryCriteriaVerifiedAll.
	r.Register("check-story-criteria-verified-all", a.checkStoryCriteriaVerifiedAll)
}

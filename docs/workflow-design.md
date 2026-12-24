# Workflow design

Design rationale behind the five-level process model encoded in
[`internal/atdd/process/process-flow.yaml`](../internal/atdd/process/process-flow.yaml)
and rendered into [process-diagram.md](process-diagram.md). The YAML is the single
source of truth for *what* the process does; this document records the *why* behind
its shape, so the decisions survive even though the original design plan does not.

## Why a deterministic workflow

ATDD can be controlled in three ways:

1. **A deterministic workflow plus an agent per step** (what the engine does): code decides the next step and checks each gate; a fresh agent does the creative work inside a step (write the acceptance test, DSL, drivers, implementation).
2. **Agents/skills only**: one agent follows a prompt that describes the cycle.
3. **A BPMN-style process engine** (Camunda-style): the same as 1, but the control flow runs in a process engine from XML. It still needs agents for the creative steps.

Options 1 and 3 have the same accuracy and token cost; 3 only adds a runtime and XML to maintain. A business-readable diagram and long-running workflows with human tasks do not matter for a developer CLI. So the real choice is deterministic (1) versus agent (2) control:

- **Accuracy: deterministic is better.** Steps can't be skipped: the gates (the test ran and failed for the right reason; the green step didn't touch the acceptance test) are checked in code, not left to the model, and models drift on long tasks (implementation before the test, a weakened test, red claimed without running). Each agent gets one narrow task with a small context, and accuracy drops as context and instructions grow. Agent control's one advantage is that it adapts to surprises (a test failing for an unrelated reason), where the workflow has to halt and ask. That is rare in a fixed cycle like ATDD.
- **Token cost: deterministic is cheaper.** Orchestration (running tests, parsing results, checking diffs, choosing the next step) costs no tokens. An agent-only run reads every output, reasons about every transition, and sends the whole growing conversation again each turn. The deterministic side's cost is fresh agents re-reading code, and a precise per-step brief (files, test) keeps that small.

**Conclusion:** a deterministic workflow with an agent doing each creative step. The diagrams of the flow are for documentation and teaching only; nothing runs a process-modelling engine. The name is "workflow" rather than "state machine" because the flow nests sub-flows that call and return.

## Five levels

The process model is structured as five nested levels. Each level is built by
*calling* the level below (the sub-flow runs and returns) — never by inheritance.

| Level | Holds | Examples |
|-------|-------|----------|
| **TOP** | Operator entry points. | `refine-ticket`, `implement-ticket`, `refactor` |
| **CYCLE** | Per-ticket sub-processes — one classification maps to exactly one cycle. | `change-system-behavior`, `cover-system-behavior`, `redesign-system-structure`, `redesign-external-system-structure`, `refactor-system-structure`, `refactor-test-structure`, `onboard-external-system`, `refine-backlog` |
| **HIGH** | Orchestrations that compose MID tasks with compile/verify discipline. | `write-and-verify-acceptance-tests`, `implement-and-verify-system`, `refactor-and-verify-tests` |
| **MID** | Concrete tasks; each calls a LOW primitive. | `write-acceptance-tests`, `implement-dsl`, `run-tests`, `compile`, `commit` |
| **LOW** | The four reusable primitives. | `execute-agent`, `execute-command`, `approve`, `fix` |

`implement-ticket` is the spine: mark ticket IN PROGRESS → a classification branch
that maps ticket type/subtype 1:1 to a CYCLE → call that CYCLE → mark IN ACCEPTANCE.
A story is the exception: its status follows its two PRs inside `change-system-behavior`
(see [Story statuses](#story-statuses)), so it never reaches MARK_IN_ACCEPTANCE.

## LOW primitives

Four primitives, each with its own contract:

- **`execute-agent`** — runs an agent for a task. The prompt file is derived from the
  task name (`<task-name>.md`), not configured. Has PRE and POST `approve` gates
  (agent output needs human review). On a failed output/scope check it calls `fix`
  unless `fix-on-failure: false`.
- **`execute-command`** — runs a CLI command. PRE `approve` only — command success is
  machine-checkable, so no POST review gate (deliberately asymmetric with `execute-agent`).
- **`approve`** — a pure human gate. YES returns to the caller (`END`); NO returns
  `END ERROR`. It is exit-only; the *caller* owns any retry/NO-branch behaviour, which
  keeps `approve` reusable from inside `execute-agent` and `fix`.
- **`fix`** — bounded remediation. A thin wrapper that calls `execute-agent` with
  `fix-on-failure: false`, so it makes a single attempt and cannot recurse. PRE
  `approve` only (it performs destructive edits); it does **not** re-validate its own
  output — the caller re-runs validation after `fix` returns (no duplicated contract).

## Doctrine decisions

- **Full replacement.** The five-level structure fully superseded the previous
  21-diagram workflow. Every prior concern was either absorbed into a level or dropped with
  a recorded reason — nothing survived by accident.
- **Legacy cycles collapse.** There is no first-class "legacy" path. Writing tests for
  existing behaviour is `cover-system-behavior`, which pins the expected test result to
  *success*; the change path pins it to *failure*. The expected-result is a parameter,
  not a structural fork, and there is no separate "run legacy tests" operation —
  `run-tests` runs whatever is in the suite. (Legacy test *artifacts* are
  indistinguishable from change-cycle artifacts: no folder, annotation, or filename
  suffix.)
- **"Write" tests, "Implement" code.** Canonical TDD vocabulary, applied uniformly
  across HIGH, MID, and CYCLE names.
- **kebab-case everywhere.** Every process-model identifier — YAML keys, doc headings,
  prompt filenames, in-prose references, anchor slugs, Go struct tags — is kebab-case.
  One rule, no per-layer split.
- **No `agent-name:` field.** The runtime derives the prompt path from the task name
  (`prompt_path(task) = task + ".md"`) and errors at startup if the file is missing.
  Convention over configuration; no double-data, no layer-coding in YAML field names.
- **Contracts live in the YAML.** Each task's `scopes:` and `outputs:` live once in
  `process-flow.yaml`. Both consumers read them from there: the agent invocation (prompt
  context + permitted file scope) and the post-execute verify step (required outputs
  present? scope diff clean?). Single source of truth, no drift.
- **`fix` routing by convention.** The failure payload carries a `kind`; the fix prompt
  is derived as `fix-<kind>.md` (e.g. `fix-missing-output`, `fix-scope-diff`,
  `fix-command-failed`, `fix-unexpected-passing-tests`, `fix-unexpected-failing-tests`).
  No routing table, no caller-supplied task name.
- **Fixers never widen scope.** A `fix-*` agent inherits the failing task's scope
  unchanged; no ATDD runtime agent may ever edit `process-flow.yaml`. When a scope is
  genuinely too narrow, the fixer emits the scope-exception envelope — a one-off
  exception a human approves for that run, never a permanent `scopes:` widening. A
  fixer for a task with no declared scope reads anywhere, writes only the paths the
  failing task already changed, and routes anything else through the same envelope.

## Ticket type → cycle mapping

The `implement-ticket` branch is purely mechanical — it reads ticket type plus an
optional `task` subtype and looks up one cycle. Unknown subtypes hard-exit (the operator
must re-classify or refine). Multi-cycle work is split into separate tickets during
refinement, never dispatched as one.

| Ticket type / subtype | Cycle |
|---|---|
| `story`, `bug` | `change-system-behavior` |
| `task/cover-legacy` | `cover-system-behavior` |
| `task/redesign-system` | `redesign-system-structure` |
| `task/redesign-external-system` | `redesign-external-system-structure` |
| `task/refactor-system` | `refactor-system-structure` |
| `task/refactor-tests` | `refactor-test-structure` |
| `task/onboard-external-system` | `onboard-external-system` |

## Three refactor surfaces

Refactoring is reachable at three ceremony levels, all calling the same refactor CYCLEs:

1. **Ticket-driven** — `task/refactor-system` (etc.) through the `implement-ticket` branch.
2. **Story refactor step** — the red-green-**refactor** triad: `change-system-behavior`'s
   step 3 runs `refactor-system-structure` (system code only) when a *static signal*
   fires on the story's changed system files, and skips it otherwise. No menu, no prompt
   (optivem/gh-optivem#347).
3. **Ad-hoc** — a `refactor` TOP process for refactoring without ticket overhead: the
   operator picks a cycle from a menu.

The static signal is code, not an agent: `check-refactor-signal` runs the repo's own
tooling, `refactor-signal.command` in `gh-optivem.yaml` (a linter, a duplication or
complexity check), over the files under the system paths that the story branch changed
since it left the default branch. Each non-empty line the command prints is one finding;
more findings than `refactor-signal.max-findings` (default 0) fire the signal. The
findings become the refactorer's checklist. Without a command, or with no changed system
file, nothing fires. The run log says which signal fired, or why none did:

```yaml
refactor-signal:
  command: "npx eslint --format unix {files}"   # {files}: the changed system files
  max-findings: 0
```

The refactor runs on the story's code before it is pushed to trunk, so the acceptance
tests check the refactor too. A story never refactors test
structure, redesigns a contract or runs the code and architecture review: those are their
own tickets (`task/refactor-tests`, `task/redesign-system`,
`task/redesign-external-system`) or the ad-hoc menu.

Only `change-system-behavior` gets the refactor step — the other cycles have no
GREEN moment that triggers a follow-on refactor.

## Structural cycles keep behaviour

Behaviour is what the acceptance tests and the DSL interface (`dsl-port`) describe,
and a structural change keeps both (optivem/gh-optivem#344). Every structural cycle
(`refactor-system-structure`, `refactor-test-structure`, `redesign-system-structure`,
`redesign-external-system-structure`) starts with `record-behaviour-base`, which pins
the system-test repo HEAD (kept on resume), and ends with `check-behaviour-unchanged`:
any file under the `at-test` or `dsl-port` paths that differs from that commit, or is
new and untracked, halts the run and names the files. The check runs after the
cycle's last verify, which has no suite or test-name filter (every suite on every
channel; the touched use cases may narrow it). `redesign-system-structure` also keeps
the system driver ports: its agents read `system-driver-port` but never write it.

The one opt-in (optivem/gh-optivem#345): a `task/test-refactor` ticket labelled
`tidy-acceptance-tests` may rename or tidy the acceptance tests and the DSL interface.
`parse-ticket` stamps `tidy-acceptance-tests: true` for such a ticket, and only
`implement-ticket`'s call of `refactor-test-structure` honours it (`tidy-opt-in`), so
the refactor menu (ad hoc, and the opportunistic refactor in `change-system-behavior`)
keeps both locked. An opted-in run dispatches `tidy-tests` (the test-refactorer with
`at-test` and `dsl-port` in its write scope) on `refactor/<issue>-tests` and ends with
`open-review-pr`: a PR that a person reviews.

## Redesign-external reshapes both sides of the contract

A `redesign-external-system-structure` ticket reshapes an external response
*contract* (e.g. restructuring ERP's `GetProductResponse`) without changing
behaviour. The contract is one interface seen from three sides — the consumer
driver-adapter, the simulated producer, and the stub — so reshaping only the
consumer leaves the simulated producer emitting the old shape and the
real-contract test goes red. The cycle therefore reshapes **both** sides, per
registered external system:

1. **ESCC is the selection source, required up front.** The redesign path runs no
   acceptance/contract cascade, so the file-change proxy (`external-driver-port-changed-paths`)
   that the change cascade populates is empty here. The only signal for *which*
   external system the reshape targets is the ticket's `## External System
   Contract Criteria` (the same `escc-systems` the contract room keys on). A
   `validate-redesign-external-requires-escc` guard hard-errors when ESCC is
   absent — without it every per-system clone's touched-guard is false and the
   cycle would silently no-op.
2. **Per-system unroll, reusing the CT cycle's machinery.** The per-system body is
   a single anchor node that calls the sub-flow that `UnrollExternalSystems` clones once per
   registered system at load time — the *second* anchor that transform rewrites,
   alongside the shared-contract contract cycle — baking `external-system-name` +
   `real-kind` into each clone exactly as the contract cycle does. Each clone runs
   the same `resolve-external-system` + `external-system-touched` self-guard, so a
   system this ticket did not touch skips.
3. **Consumer reshape, then probe-driven producer reconcile.** A touched clone
   reshapes the consumer adapter, then reuses the extracted
   `reconcile-external-contract-producer` leg verbatim: it probes contract-real and
   only acts on a red. `real-kind: simulator` (we own the mock-server) reshapes the
   simulator; `real-kind: test-instance` (a vendor sandbox we cannot restructure)
   halts on an upstream contract gap. A behaviour-preserving reshape that the
   in-process stub already honours passes the probe at zero cost. The redesign path
   writes no contract tests, so the reused leg's test-name selector is pinned empty
   — its probes run the whole contract suite for the touched system.
4. **Full regression last.** After the unrolled clones, the cycle re-greens the
   whole system via `implement-and-verify-system` (`action: update-system`), because
   either side of the boundary can shift the system's port surface.

## Legacy baseline (`characterize`)

`characterize` is a TOP process for a one-off baseline of a legacy system: it writes
acceptance tests (and the external layer: contract tests, external drivers, stubs,
simulators) that pin what the system does today, use case by use case, with no ticket
and no system code change. `cover-system-behavior` stays the per-ticket cycle for later
gaps. Entry point: `gh optivem characterize`.

1. **Started once, stopped once.** `record-start-commits` records each system repo's
   start commit and the protected system paths, then the system starts; it is stopped
   only at the very end. Inner `START_SYSTEM` nodes are no-op probes.
2. **Phase 0, diagrams.** `legacy-use-case-diagram-writer` writes the use case diagram,
   the dependency diagram (`${use-cases-path}/dependencies.md`: a `flowchart LR` whose
   `UC-A --> UC-B` edges mean B needs data A creates) and proposes the most important
   use case. The human approves it or gives feedback.
3. **Pilot, gated.** `order-pilot-use-cases`: the proposed use case plus its transitive
   dependencies, in dependency order. Every step of every pilot use case is approved.
4. **Scaling, ungated.** `order-scaling-use-cases`: every use case not done yet, same
   steps, no approvals. Order is topological (ties by lower UC number); a cycle, an
   edge to an undeclared id or a missing diagram is a hard error.
5. **Per use case** (`characterize-use-case`): narrative (`legacy-use-case-narrative-writer`)
   → `reorder-use-cases` (a newly found dependency that is not done yet goes first and
   the current use case is deferred behind it) → criteria with ESCC
   (`legacy-use-case-criteria-writer`) → `characterize-test-layers` (external → AT →
   DSL → driver adapter, the existing wrappers, each run against the running system)
   → `delete-use-case-criteria`. Every step commits
   (`USE CASE NARRATIVE (<id>)`, `USE CASE CRITERIA (<id>)`, layer commits,
   `CRITERIA DELETION (<id>)`). The characterization tests pass against the
   unchanged system, so none is disabled. The diagrams and narratives
   stay as requirements documentation; the tagged tests become the spec.
6. **Safety gate after every commit, and once at the end.** `verify-system-unchanged`
   runs `check-system-unchanged` (diff plus untracked files under the system paths
   since the start commit) and `check-no-assertion-removed` (test paths, contract tests
   included). Either failure is an error end: a hard halt, no fix agent, no scope
   exception. Stub and simulator paths are not protected: they are test doubles the
   baseline may write.
7. **Tests adapt to the system, never the reverse.** In `characterize` mode,
   `verify-tests-pass` / `verify-tests-fail` route failures to
   `characterization-test-fixer`, whose write scope covers tests, DSL, drivers, stubs
   and simulators but not system code. When the fixer (or the external producer
   refresh) changed a stand-in, only the stand-ins are restarted:
   `gh optivem system start --restart --external-only`.
8. **Feedback on approve.** Approve sites whose "rejected" edge loops back to a step set
   `ask-for-changes: "true"`: a "no" asks "What should change?" and stores the answer as
   State `feedback`, which the dispatcher renders into `${feedback-section}` of the redone
   agent's prompt (empty when unset; a "yes" clears it). Approvals nested inside a redo
   do not ask, so they leave the feedback alone.
9. **Resume.** Re-running the command continues: done use cases are re-derived from the
   files (a tagged acceptance test exists and the use case holds no criteria), and the
   resume unit id of a layer is keyed per use case (`<parent>@<node>@UC-002`), so one
   use case's completed layer does not skip another's.

## Spec-driven stages: executor, reviewer, approver

The 2026-11 redesign (from the "Spec-Driven Development for QA" talk, the 2026-11-06
articles and the 2026-10-30 Circle Q&A) gives every stage the same three roles: an
**executor** agent does the work, a **reviewer** agent checks it adversarially against
the spec without changing anything, and a **human approver** decides. Humans review what
agents cannot judge; every issue a human catches becomes a rule the reviewer applies next
time. Current state per stage:

| Stage | Today (in `process-flow.yaml`) | Still target |
|---|---|---|
| Align | `refine-ticket` runs one process per step (optivem/gh-optivem#587), each taking the story from a queue status. `prepare-business-needs`: the autonomous `acceptance-criteria-preparer` writes what the product does today, what the story changes, conflicts with existing rules and its open questions, never acceptance criteria. gh optivem puts them on the ticket as one comment (a conflict or question of an earlier preparation goes on in it until the preparer reports it settled, and an earlier comment that differs stays on the ticket headed "(replaced)", since a person may have edited it), and sets Business Needs Prepared. A story with no open question goes to the Three Amigos' discovery like any other: AI never drafts criteria they have not discussed. `discover-business-needs`: the Three Amigos (product owner, developer, QA engineer) and AI discover the business needs in the `/discover-business-needs` session, with Example Mapping (rules, examples, questions). It ends only with no open question and no conflict left and an example for each rule: otherwise gh optivem refuses, names what is open and opens the session again (5 sessions at most), and a question that just disappears is put back. Rules, answers or an example map a person edits on the ticket are never overwritten: the session goes on with them, and a map a later discovery replaces stays on the ticket as a replaced one. So does any of these comments that holds text a person wrote outside its parts: gh optivem says so and writes a new one. gh optivem then writes the example map (rules, examples, answered questions) on the ticket as one marked comment and sets Business Needs Discovered, and the Three Amigos move on. A discovery they leave unfinished, e.g. for a question only the customer can answer, keeps what is settled and what is open on the ticket and goes back to Business Needs Prepared. `write-acceptance-criteria`: the autonomous `acceptance-criteria-writer` takes a story from Business Needs Discovered and turns its example map, and nothing else, into UI prototype and Gherkin acceptance criteria; a story with no example map stops with an error before it is taken. gh optivem checks the draft against the map (exactly its rules, a scenario for each, valid Gherkin, a prototype when the story has a UI), gives the writer one more round when it does not match, then puts the draft on the ticket as one marked comment, with the gaps the writer found as open questions, and sets Acceptance Criteria Drafted. The ticket's own criteria stay as they are until a person approves the draft. `review-acceptance-criteria`: a person goes through the draft in the `/review-acceptance-criteria` session, where AI explains and revises it. After the session gh optivem asks for the approval, which AI and `--auto` never give. Yes writes the criteria to the ticket (criteria it had before stay on it as a comment) and sets Acceptance Criteria Approved; it is refused, and the session opens again, while a question is open, the criteria are not valid Gherkin, or somebody changed the ticket meanwhile. No keeps the revised draft on the ticket and asks what should change; with no answer, or after 5 sessions, the story goes back to Acceptance Criteria Drafted. | A command that starts the flow (optivem/gh-optivem#456). |
| Merge into use cases | `use-case-merger` writes narrative + `BR-n` business rules + Gherkin criteria tagged `@UC-NNN.M @narrative-Xy`; `VERIFY_STORY_MERGE` checks tags and rule references; `LINK_STORY_CRITERIA` writes the touched ids into the ticket's "Use Case Criteria" section. | — |
| Red | A story's whole test side (acceptance tests, DSL, the system driver ports and adapters of every touched channel) is written by one agent dispatch (`write-story-tests`, optivem/gh-optivem#283) with one combined scope that lists no system code path, then verified red once; its contract, stub and simulator work is a separate step only when the story declares External System Contract Criteria. The per-layer writers stay for `cover-system-behavior`, the `--target` slices and the contract path. Once the test side is verified red, `disable-story-tests` disables each new test with the language's own annotation, whose reason is the story's ID and nothing else (optivem/gh-optivem#391): Java `@Disabled("#142")`, C# `[Fact(Skip = "#142")]` / `[Theory(Skip = "#142")]`, TypeScript (Playwright) `test.skip(true, '#142');` as the first line of the test body. It replaces the pending list of #288 (`system-test/pending-tests.txt`): disabling is built into every language and every reader knows it, and the list's only extra (a listed test that passes too early fails the build) is already covered by the local right-red verify. No date goes into the code: a story left waiting is flagged from how long its ticket has waited in Tests In Review or Tests Approved (one place holds the state: the ticket). One function per language (package `disabledtests`) finds a story's disabled tests and their annotation lines by the exact reason string, so a test disabled for another story is never touched; the code side and the side check use it, never agent judgement. No AI reviewer checks the test side (optivem/gh-optivem#284): the checks in code (right red, weak assertions, scope) and the person's test review on the ticket do that job. The disabled, verified-red test side then goes to trunk, not to a PR (optivem/gh-optivem#392): its commits (the tests and their DSL and driver changes, each message naming the story) are rebased onto trunk (only the run's own unpushed commits; a conflict aborts the rebase and stops the run) and pushed, the story's test names are recorded in one machine-readable comment on the ticket (`### Story tests` and a fenced block, one name per line, edited in place on each push, never a second one; `tracker.ParseStoryTests` reads it), the ticket goes to Tests In Review and the run ends "waiting for test review". Each new criterion must fail for the right reason (optivem/gh-optivem#286): after the test side, `check-story-criteria-not-passing` reads each failing test linked to a story criterion from the JUnit results the gh-optivem config points at. A criterion with no failing test, or a failing test whose report shows a stub (`TODO: DSL` / `TODO: System Driver`), a not-implemented exception, a compile or link error, a crash, an unreachable system, a 5xx answer or an empty report, fails the step naming the criterion, the test and the reason; an assertion failure or a response showing the behaviour is missing (404, an unknown UI element) is the right red. The failure takes the test-side retry (one retry, then `human`). This is the acceptance-level stand-in for mutation testing. `execute-agent` keeps an optional `reviewer` hook that no call site uses. Channels run API before UI. | — |
| Green | Before the system side runs, `enable-story-tests` removes exactly the story's disable annotations (found by the reason string; committed with the system side), so its tests run and from then on a failure of theirs fails the build. A story's code goes to trunk with no human review before Done (optivem/gh-optivem#393, #387 points 7 and 10): the run claims Tests Approved → Code In Progress, writes the code on the current branch (brought up to trunk, which holds the approved tests) until the story's own tests pass locally (only the story's tests run, no affected-test analysis and no local full suite: the acceptance stage on trunk is the safety net), and `push-story-code` pushes its commits (each naming the story) to trunk, rebased as the tests are. Before the push a test side check refuses it when a test-side file (the paths the side check reads from `gh-optivem.yaml`) changes in any way other than losing exactly the story's disable annotation lines (found by `disabledtests` by the reason string), naming the file and line; nothing is pushed. `wait-commit-stage` then waits for the commit stage run of the pushed commit, by SHA (`stories.commit-stage-workflow`, default `commit-stage`, which also matches `backend-commit-stage` and the like): green sets Development Done; red keeps the story Code In Progress, the fixer gets the failed runs and their failed logs, the fix is committed and pushed again, and once the story's one retry is spent the ticket is labelled `human`. No commit stage run within `stories.commit-stage-timeout` (default `10m`), or runs that cannot be read, fail the run naming the workflow and the SHA, never a guess. Once the last channel is green, for a story, `APPLY_AC_POLICY` deletes its `merged-criteria` from the use cases (deterministic, no agent; a criterion missing from the use cases fails the run) and `COMMIT_AC_POLICY` commits the deletion: the tagged tests are the spec, and `gh optivem spec generate` renders them back as Gherkin for POs; `spec check` keeps gating them as delivered criteria (from their tests). Spec fingerprints are retired. | — |
| Story flow | A story's one human gate is its test review (optivem/gh-optivem#317, #318, #392, #393): its code gets no review before Done. `story-stage` reads where the test side stands from the ticket's status: Ready, the test side is written on the current branch and, once verified red and disabled, pushed to trunk (see Red; the ticket goes to Tests In Review and the run ends "waiting for test review", no prompt); Tests In Review, the run ends waiting. The person approves the tests by setting Tests Approved: nothing else is read, no comment, no merge, no commit. To send them back, the person comments and sets the status back to Tests In Progress; the next run takes sent-back stories before Ready ones (`gh optivem implement` with no issue), picks one up with a `Picked up by <run>` comment and reads the comments again (the first pick-up after the last push wins, a later one stops its run: the same race tolerance as the claim), fixes the tests with the comments since the last push as `feedback`, pushes and sets Tests In Review again. Sent back with no comment since the last push, the run stops and asks for the reason, the ticket left as it is. From Tests Approved on, the run brings trunk (which holds the tests) in, writes the system side on it and pushes it to trunk once every touched channel is green; the commit stage of the pushed commit decides Development Done (see Green; optivem/gh-optivem#393). There is no code PR and no CI fix PR: a red commit stage is fixed and pushed again in the same run. Code In Progress at the start of a run means another run holds the code side, so the run stops; Development Done and later have nothing left for a run. A gate that fails its one retry labels the ticket `human`, as does a commit stage still red after the story's one fix (see [Story statuses](#story-statuses)). Bugs keep the single-branch flow. Repos scaffolded by `gh optivem init` get a `push-side` workflow on each push to trunk (optivem/gh-optivem#292, #397), the CI layer of scope enforcement after the edit hook and `check-phase-scope`: `gh optivem push check-side` reads the push's story from its commit messages (the `#N` whose disable annotation is in the test side's history) and fails a test-side push that changes files outside the test side (use cases aside) and a code-side push that changes a test-side file other than by deleting its story's disable annotation lines, reading the test-side paths from the repo's `gh-optivem.yaml`. A push naming no story is not checked; one naming several stories fails. In the acceptance stage, `tickets acceptance fail` sends back only the stories whose recorded tests (each with its class or file, optivem/gh-optivem#401) failed; a re-run of the same workflow run (same run URL, any attempt) changes nothing twice: a story that already has this run's `Acceptance failed` comment is not moved or commented again, the send-back count counts distinct run URLs, and a regression Bug already open for the run is not filed again (optivem/gh-optivem#400). | — |
| Refactor & review | The `refactor` menu offers `review-code-and-architecture`: reviewer proposes a plan, human approves, refactorers execute it with the full suite, human lists issues, `guidelines-updater` records rules under `${guidelines-path}` and fixes other occurrences (3 rounds max). | UX/UI review ([plan](../plans/20261109-1302-ux-ui-review.md)); running only the touched use case's tests after refactor ([discussion](../plans/20261109-1250-refactor-touched-use-case-tests.md)). |
| Code review after the fact | Code gets no review before Done (optivem/gh-optivem#387, design point 11), so `gh optivem code-review check` (optivem/gh-optivem#396) reviews later, on a batch, and nothing waits for it. When enough has changed since the `last-code-review` tag (`code-review.stories` Done, default 5; `code-review.lines` changed, default 500; or `code-review.days`, default 14), or there is no tag yet, and no review ticket is open, the `code-reviewer` agent writes an AI first pass with a test-gaming check (tests weakened or deleted, assertions removed, tests still disabled, test-only branches in production code, hard-coded expected values) and one ticket labelled `code-review` opens with the commit range and head. The person handles it; findings become refactor or bug tickets. When it is closed, the next check moves the tag to the head it recorded. A failed read or a failed first pass fails the check, never a count of zero. It runs a Claude agent, so it runs only on the user's PC, never in CI (optivem/gh-optivem#403): `/optivem:implement` runs it at the end of each run that shipped a commit, in each repo it worked in (optivem/claude-skills#820); no pipeline calls it (optivem/shop#510). | — |
| Legacy | `cover-system-behavior` pins the expected result to success (per ticket). `characterize` baselines a whole legacy system in one run (see [Legacy baseline](#legacy-baseline-characterize)). | — |

### Story statuses

**The statuses (optivem/gh-optivem#456, #468).** The tracker knows the statuses of
the story flow, on GitHub and markdown alike. A queue status is a ticket waiting for
the next worker; between two queues, whoever works on the ticket holds it in an In
Progress, In Review or In Stage status, so nobody else takes it. Only `gh optivem`
sets a status, after its checks. A human review has no failure status, and there is
no Acceptance Criteria Blocked.

| Kind | Statuses |
|---|---|
| Queues | Backlog, Selected, Business Needs Prepared, Business Needs Discovered, Acceptance Criteria Drafted, Acceptance Criteria Approved, Acceptance Tests Drafted, Acceptance Tests Blocked, Acceptance Tests Approved, Design Drafted, Design Approved, Code Blocked, Development Done, Acceptance Stage Passed, QA Stage Passed, Done (in production) |
| Held | Selection In Review, Business Needs In Preparation, Business Needs In Discovery, Acceptance Criteria In Progress, Acceptance Criteria In Review, Acceptance Tests In Progress, Acceptance Tests In Review, Acceptance Tests Fix In Progress, Design In Review, Code In Progress, Code Fix In Progress, In Acceptance Stage, In QA Stage, In Production Stage |

The three Design statuses are optional (optivem/gh-optivem#557): only a story that
changes a boundary goes through them, between Acceptance Tests Approved and Code In
Progress. The `## Design Note` section of its ticket is the flag and holds the note; an
`Approved:` line in it records the approval, so no path reviews a design twice. One
helper (`tracker.RouteToDesign`) moves a flagged story to Design Drafted; the Developer
Session, `orchestrate` and `implement` all call it, so none can start its code first.
The Developer Session has an agent draft the note's empty parts before the review opens
(optivem/gh-optivem#563); a person approves it, never AI.
See the CLI reference, Design review.

Six statuses of the earlier flow were renamed: Ready is Acceptance Criteria Approved,
In Refinement is Acceptance Criteria In Progress, Tests In Progress / Tests In Review /
Tests Approved are Acceptance Tests In Progress / In Review / Approved, and In
Acceptance is In Acceptance Stage. Backlog, Code In Progress, Development Done and Done
keep their names. The story workflow below (process-flow.yaml) still uses the old
names, each meaning its new status, until it is removed after the trial.
Before the acceptance tests a story goes through, in this order: Selected, Business Needs
In Preparation, Business Needs Prepared, Business Needs In Discovery, Business Needs
Discovered, Acceptance Criteria In Progress, Acceptance Criteria Drafted, Acceptance
Criteria In Review, Acceptance Criteria Approved (optivem/gh-optivem#587).

| Step | Who | Takes from | Holds | Leaves on the ticket | Hands on at |
|---|---|---|---|---|---|
| `prepare-business-needs` | AI, autonomous | Selected | Business Needs In Preparation | open questions, conflicts | Business Needs Prepared |
| `discover-business-needs` | Three Amigos + AI | Business Needs Prepared | Business Needs In Discovery | example map | Business Needs Discovered |
| `write-acceptance-criteria` | AI, autonomous | Business Needs Discovered | Acceptance Criteria In Progress | draft: UI prototype, criteria | Acceptance Criteria Drafted |
| `review-acceptance-criteria` | a person + AI | Acceptance Criteria Drafted | Acceptance Criteria In Review | approved criteria, in the ticket's body | Acceptance Criteria Approved |

Acceptance Criteria Prepared became Business Needs Prepared; its old name still works
where a status is named. No command enters the `refine-ticket` process yet.
`gh optivem migrate statuses` moves an existing board's tickets to the new names
(GitHub: the `status:` label and native status of each open issue; markdown: the
status folders); a GitHub ticket still at an old label fails a claim with a pointer to
the command.

A story's status says who holds it and which side it is on (optivem/gh-optivem#346,
#389): Tests / Code In Progress, an agent; Tests In Review, a person. It moves in one
`Tracker.SetStatus` (or `Tracker.Claim`) call; there is no story PR and no `tests` /
`code` label (optivem/gh-optivem#397):

| When | Status |
|---|---|
| A run claims the test side or, once the tests are approved, the code side (`claim-story`) | Tests In Progress / Code In Progress |
| The tests are pushed to trunk (`push-story-tests`, optivem/gh-optivem#392) | Acceptance Tests Drafted (In Review once the Developer Session checked the draft, optivem/gh-optivem#586) |
| The person approves the tests / sends them back with a comment | Tests Approved / Tests In Progress (set by the person) |
| The code is pushed to trunk and the commit stage run of the pushed commit is green (`push-story-code`, `wait-commit-stage`, optivem/gh-optivem#393) | Development Done |
| The commit stage is red | stays Code In Progress; the run fixes, commits and pushes again; still red after the story's one retry: the label `human` |

Development Done is never set without a green commit stage of the story's pushed commit.

**Claiming a story (optivem/gh-optivem#390).** An agent run claims a ticket by moving it:
the status is the lock. `Tracker.Claim(handle, from, to)` moves the ticket only if it
stands at `from`, else the step fails with the ticket, the status expected and the one
found ("US-142 is Acceptance Tests In Progress, expected Acceptance Criteria Approved: another run may have claimed it"),
before any agent work and with the ticket unchanged. Claims are made where the side is
known: prepare-business-needs' `MARK_IN_REFINEMENT` (Selected → Business Needs In Preparation); implement-ticket's
`MARK_IN_PROGRESS` for a bug or task (Ready → Tests In Progress; a story is left alone
there, its side is not known yet); after `story-stage`, the
tests side Ready → Tests In Progress and the code side Tests Approved →
Code In Progress (both `claim-story`). A story whose tests were sent back sits in
Tests In Progress, which no claim move starts from, so it is picked up by a
`Picked up by <run>` comment, checked on a re-read (optivem/gh-optivem#392). A pick-up
older than `stories.pick-up-stale-after` (default `2h`) with no push after it counts as
released, since a run that crashed leaves it behind (optivem/gh-optivem#398); a run that
finds a live pick-up stops with claim-lost, naming the comment and how to release it
(delete it, or run again once it is stale). The commit
stage fix (optivem/gh-optivem#393) needs no claim: the run already holds the
story. Every other move keeps `SetStatus`. GitHub reads the `status:` label, checks it,
sets status and label, then reads the issue again and fails if it is not at `to`:
GitHub has no atomic compare-and-set, so the re-read narrows the race and a lost race
fails loudly. Markdown `git mv`s the file out of the `from` folder; a file no longer
there fails the claim. Refinement now moves the ticket on GitHub too (#290's
"refinement must not move the ticket" is reversed).

### The autonomous session

**`gh optivem orchestrate` (optivem/gh-optivem#456, #469).** The story flow's
replacement for the story part of this workflow, beside it until the trial: a small
program plus hooks, not hooks alone. The program (`internal/atdd/orchestrate`) runs one
loop: look up the next ticket (again each turn), claim it into its In Progress status,
launch a fresh agent, run the checks, do the success action, set the next status. The
agents are settings of that loop, a table in code (`orchestrate.Settings`): the queue
each takes from, its In Progress, success and failure statuses, the path lists it may
change, its checks, its success action and its retries. The acceptance tests writer
takes Acceptance Criteria Approved to Acceptance Tests Drafted (or Blocked); the code
writer takes Acceptance Tests Approved to Development Done (or Code Blocked). The
checks are this workflow's own rules, called directly: the right-red classification,
the weak-assertion check, the criteria spec gate, the push side check and the commit
stage wait. Only the checks declare success; the agent can only report failure. After
the retries (one by default) the ticket goes to its Blocked status with the failure on
it; a fix that changed nothing about the failure stops early, and a broken test
environment stops the run. A P0 is taken first, and no ticket is claimed while the
pipeline is red. Hooks only block an agent's forbidden reads and edits. The code step
also keeps this workflow's channel order (API before UI), its inner loop (component
tests and mutation where turned on), its restart-on-migration-or-stub rule and its
tidy-up on the repo's own signal. A crashed run's ticket is resumed from its pick-up
comments and its pushed commit; tickets run in parallel (`--parallel`) in the batch's
per-story checkouts, one use case at a time; agents run only their step's commands,
without personal settings, and the tests writer's checkout is sparse (no system
code). A Blocked ticket's unfinished work is pushed to `blocked/<number>`.

### The human session

**`gh optivem session developer` (optivem/gh-optivem#456, #470).** The Developer
Session, the human side of the story flow: one loop (`internal/atdd/humansession`)
whose reviews are a table in code (`humansession.Reviews`), the blocked code fix, the
design review, the acceptance tests review and the blocked tests fix, in that order, a P0 first. It holds
the ticket in its In Review (or Fix In Progress) status, opens one interactive Claude
session with the review skill (a gh-optivem prompt asset under
`runtime/agents/session`), and asks the approval itself when the person exits, so AI
is never in between: the session's denied tools leave the skill no way to set a
status. Approve runs the autonomous session's own checks and actions by name (the
tests' checks, or the code's checks, commit, push and commit stage); not finished
returns the ticket to its queue with the person's comment and parks the unfinished
work on `blocked/<number>`. A ticket a session left held is offered first to the
person its pick-up names. The prompter and the Claude launcher are interfaces, so the
loop is tested with fakes.

### One retry per gate, then a person

A story's gates (the test-side verify, the system-side verify and the agent output
and scope check) each get one retry with the reason (the failing output goes to
the fixer), then the ticket is labelled `human` with a comment naming the gate,
the failure and what to decide (optivem/gh-optivem#322, decision 6 of #301).
`story-stage` sets the story's `fix-retries: 1` (the fix loops' `max-visits-state`)
and `human-ticket`; the shared `hand-to-human` call (#289) sits before each loop's
halt, parks the unfinished work on a branch and ends the story's run cleanly
(`handed-to-human`, exit 0), so the caller moves to another story. Bugs and tasks
name no ticket and keep their caps of 2, then halt as before. The reviewer's
revision cap (2, then the human approves) is unchanged.

The markdown tracker keeps each status as a directory (the three design ones are
created by the first story that needs them): one directory per
canonical status, named lowercase with hyphens (`backlog/`, `selection-in-review/`,
`selected/`, `acceptance-criteria-in-progress/`, ..., `in-production-stage/`,
`done/`). Directories of the retired and renamed names (`todo/`, `in-progress/`,
`in-review-tests/`, `in-review-code/`, `in-refinement/`, `ready/`,
`tests-in-progress/`, `tests-in-review/`, `tests-approved/`, `in-acceptance/`) are
moved once, with a message, when the tracker starts or `gh optivem migrate statuses`
runs.

Other ticket kinds are unchanged: gh-optivem ends at IN ACCEPTANCE; manual QA (quick functional,
exploratory and usability testing) happens outside it, and a human sets DONE.

## Open explorations

Deferred during design; not yet settled:

- **`spike` ticket type** — no branch mapping today; a `spike` would hard-exit. Open
  question whether it maps to a research cycle or sits outside `implement-ticket`.
- **Cover subtype split** — whether `task/cover-legacy` should split into
  `-acceptance` / `-contract` to make the test-layer explicit, vs. `cover-system-behavior`
  handling both internally.
- **`fix-*` inventory** — the closed set of failure kinds and their `fix-<kind>.md`
  prompts need enumerating; the convention assumes the prompt exists.

**No new story work while a regression bug is open (optivem/gh-optivem#395).** Before a claim
from Backlog or Ready (a named ticket or the batch picker) the run lists the open issues
labelled `regression` and, if there is one, refuses naming them, changing nothing; the batch
picker skips the Ready stories with that reason and keeps going. Still allowed: the regression
bug itself, sent-back stories (Tests In Progress) and Tests Approved → Code In Progress
(finishing an approved story is not new work). A failed read stops the run, never "none open".
A markdown board reports none, definitively: regression bugs are filed only by `tickets
acceptance fail`, which works on GitHub issues alone, so a markdown board never holds one. A
tracker that can't answer at all fails the claim loudly.

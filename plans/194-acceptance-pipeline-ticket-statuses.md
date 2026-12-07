# 2026-12-07 13:30:00 UTC — Move tickets through In Acceptance, In QA and Done from the acceptance pipeline

**Issue:** optivem/gh-optivem#194

## TL;DR

**Why:** In a repo that uses gh-optivem (ATDD), gh-optivem owns a ticket's status once its commits are pushed (decided in optivem/claude-skills#294); the optivem plugin's `/optivem:implement` stops at the push and its acceptance-result workflow is removed, so nothing moves tickets on today.
**End result:** The acceptance stage calls a gh-optivem command that moves the tickets referenced by the run's commits to In Acceptance at start, then to In QA (when configured) or Done and closed on pass, or back to ready with a run-link comment on fail, writing the status where the repo keeps it (board Status column, else `status: <role>` labels), with status names from the repo's `.claude/optivem.json` `statuses`.

## Outcomes

- A `gh optivem` command (e.g. `gh optivem tickets acceptance start|pass|fail --run-url <url> --since <sha>`) exists, is tested, and is documented in `docs/cli-reference.md`.
- Ticket refs are read from the commit messages between the previous acceptance run's commit and the current one (`owner/repo#N`; a bare `#N` means the repo itself).
- Status names come from `.claude/optivem.json` `statuses` (`ready`, `inAcceptance`, `inQa`, `done`); a missing `inQa` means pass goes straight to Done and closes the issue.
- The board is used when the repo has an open linked project (reuse `internal/atdd/runtime/tracker/github` `SetStatus`), otherwise `status: <role>` labels.
- shop's `_acceptance-stage.yml` calls the command at start and in a final pass/fail job (an optivem/shop follow-up issue if it isn't done here).

## ▶ Next executable step (resume here)

Step 3: add the cobra command `gh optivem tickets acceptance <start|pass|fail>` (use `ticketstatus.LoadStatuses`, `ParseRefs`, and `ticketstatus.NewRouter(nil, statuses).Set(ctx, ref, role)`; close + comment still to do there). Done when `bash scripts/test.sh . ./internal/devworkflow/...` passes. Unblocks Step 4 (shop wiring).

## Steps

- [ ] Step 3: Cobra command `gh optivem tickets acceptance <start|pass|fail>` with `--since <sha>` (default: the previous successful acceptance run's head SHA, else HEAD only), `--run-url`. start → inAcceptance; pass → inQa if set, else done + close with a comment naming the run; fail → ready + comment `Acceptance failed: <run-url>`. Command tests in the root package. Help text + `docs/cli-reference.md` entry. Done when `bash scripts/test.sh . ./internal/devworkflow/...` passes.
- [ ] Step 4: Wire shop: `_acceptance-stage.yml` calls `gh optivem tickets acceptance start` before the tests and `pass`/`fail` in a final `if: always()` job. This is optivem/shop's work: file an optivem/shop issue blocked by optivem/gh-optivem#194 (or do it in the shop clone with its own commit if its gate is quick). Done when the shop issue exists or the shop commit is pushed.

## Non-goals

- No change to the optivem plugin (its acceptance-result workflow removal is optivem/claude-skills' work).
- No version bump in the steps (once per run).

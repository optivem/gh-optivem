# Gate before Acceptance Tests In Review: run the switched-on system tests on the draft

Status: accepted (2026-12-22), optivem/gh-optivem#586

- **Boundaries**: the orchestrator's move from Acceptance Tests Drafted to Acceptance Tests In Review gets a check first. It runs the repo's switched-on system tests locally when the repo's settings allow the local stack, otherwise it waits for the pipeline's acceptance run on the draft's commit. Green: the move happens. Red: back to the writer with the failing tests named. Indeterminate: stops with an error, never counted as green.
- **Dependencies**: reuses the existing local-stack setting and gh optivem's existing pipeline-run reader; nothing new.
- **Test strategy**: unit tests on the orchestrator with the test run and the pipeline reader stubbed: green moves on, red goes back, unreadable fails.

## Details settled while building it (2026-12-22)

Decided by the lead of the implement run, for what the note leaves open:

- **Setting**: `localStackGate` in `.claude/optivem.json`. `run`: locally. `ci` or not set: the pipeline. An unreadable file is an error.
- **Place**: before the Developer Session takes the ticket into Acceptance Tests In Review. A ticket already in review is not checked again.
- **Pipeline**: every matching acceptance stage workflow must have run. The stage is hourly and may skip a commit, so a green run on a later trunk commit that holds the draft counts too. A red one there is an error naming the run and the tests, since another commit may have caused it; only a red run on the draft commit sends the ticket back. No run, only skipped runs, or unreadable results are errors. The wait is bounded, and no workflow is ever started.
- **Red**: back to Acceptance Criteria Approved. The writer gets the failing tests as its failure, with the story's tests enabled again.

Chosen in the code:

- `gh optivem implement` set Acceptance Tests In Review itself, past the check. It now sets Acceptance Tests Drafted, so its drafts are checked too.
- A local run checks out the draft commit, so a later commit is never blamed on the draft.
- The JUnit results of a run decide, not its conclusion: a run that skipped its tests also ends in success.
- The draft commit is the newest `Acceptance tests for #N` commit on trunk, or the commit in the Story tests comment when that is newer (`implement` words its commits differently).

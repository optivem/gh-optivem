# Acceptance Stage Monitoring Process

The acceptance stage workflow is `gh-acceptance-stage.yml`. It always runs at `verify-level: release`.

## Release tracks

The first job, **Pick Gate**, diffs the last `vX.Y.Z` release tag against HEAD and picks a track (path rules: `internal/releasetrack`):

- **Fast:** only ATDD paths changed (`internal/atdd/`, the `implement` / `characterize` commands, `testdata/`, `docs/`, `plans/`, `reports/`, `.claude/`, root `*.md`). Smoke and acceptance matrices are skipped, and no RC is cut: the release goes out once the commit stage, which includes the `testdata/` fixture checks, passed on the push of this commit (see "The fast track" in `CONTRIBUTING.md`). It starts by hand only. The release keeps the previous release's template pin (the `shop-*` inputs and outputs of the workflow name it), so `init` output does not change.
- **Full:** a scaffolding path, a shared-core path (`config`, `kernel`, `spec`, `engine`, `build`, `.github/`, `go.mod`, `main.go`, ...) or any path no rule names changed. It also runs when there is no previous release tag, `force-full`, an explicit `shop-tag`, `debug-shop-head` or `debug-skip-tests` is set. Smoke and acceptance run `gh optivem init` in one combo (multitier, monorepo, typescript) against the latest (or given) optivem/greeter `meta-v*` release, which moves the template pin.
- **None:** nothing but `VERSION` changed since the last release. All later jobs skip. Use `force-full` to release anyway.

**Nightly batch** (`schedule:`, 02:00 UTC): runs the full track only if there is a new optivem/greeter `meta-v*` release since the pinned one or a scaffolding/shared change since the last release. Otherwise it exits as `none`. A failed nightly creates no RC, so the template pin stays where it was. When the full track moves the template pin, the run asks you to refresh fixture A (`testdata/shop/`, a shop-shaped project, see `testdata/README.md`). This is still manual: the run prints a warning.

## Process

1. **Check for an existing run** before triggering a new one.
   - If the `--fresh` flag was passed, skip directly to step 1b (trigger a new run).
   - Otherwise (default), check for an existing run:
     ```bash
     gh run list --workflow gh-acceptance-stage.yml --repo optivem/gh-optivem --limit 1
     ```
     - If a run is **in_progress** or **queued**, go to step 3 (monitor it). Do NOT sleep first.
     - If a run **completed with failure**, go to step 5 (investigate it). Do NOT sleep or trigger a new run first.
     - If no recent run exists, or the latest run completed with **success** or **cancelled**, go to step 1b.

   **1b. Trigger a new run:**
   ```bash
   gh workflow run gh-acceptance-stage.yml --repo optivem/gh-optivem
   ```
   Then go to step 2. After triggering, clear the `--fresh` flag so that subsequent cycles (after fixes) use the default existing-run behavior.

2. **Wait for the triggered run to appear.** This step only applies after triggering a new run in step 1. Sleep 5 minutes, then fetch the latest run to get its ID.

3. **Monitor** the run. First check the status immediately (no sleep), then sleep 5 minutes between subsequent checks:
   ```bash
   gh run list --workflow gh-acceptance-stage.yml --repo optivem/gh-optivem --limit 1
   ```
   - If already **completed**, go to step 4 or 5 immediately.
   - If still **in_progress** or **queued**, sleep 5 minutes and check again. Repeat until "completed".
   - **Stuck queue timeout**: If the **run-level** status (from `gh run list`) stays in **queued** for more than 1 hour, cancel it:
     ```bash
     gh run cancel <run-id> --repo optivem/gh-optivem
     ```
     Wait 30 seconds for the cancellation to take effect, then go back to step 1. Step 1 will see the cancelled run and trigger a fresh one.
   - **Do NOT cancel runs that are `in_progress`**. Individual jobs can sit in `queued` while waiting for a runner — this is normal. Only the run-level status matters for the stuck-queue check. Never cancel based on individual job queue times.
   - **Important**: Never trigger a new run without first checking step 1. Always go through step 1 to avoid duplicate runs.

4. **If the run succeeded**, report success and stop.

5. **If the run failed:**
   - Get the failed job logs:
     ```bash
     gh run view <run-id> --repo optivem/gh-optivem --log-failed
     ```
   - If the failure involves a scaffolded test repo, clone it locally for investigation (one git operation, no API calls):
     ```bash
     git clone https://github.com/<owner>/<repo>.git /tmp/<repo>
     ```
   - Investigate the root cause using local files only (the clone, gh-optivem, and greeter repos).
   - **All fixes must be applied and verified in the clone first — never commit to greeter or gh-optivem until the clone fully passes. No exceptions, even if the fix seems obvious or trivially correct. "Obvious" fixes can still break in unexpected ways — the clone verification step exists to catch that.** Apply fixes directly in the cloned scaffolded repo:
     1. Run the specific failing suite first (e.g. `gh optivem test run --suite acceptance-parallel-ui`) to quickly confirm the fix. Pass `--system path/to/systems.yaml` if the runner can't find it from CWD.
     2. Then run the full system test suite (`gh optivem test run` with no `--suite` filter) to catch any additional failures.
     3. If more failures appear, fix them in the clone and re-run the full suite again.
   - Repeat until the full suite passes in the clone with no failures.
   - **Only after the clone fully passes locally**, push the fix to the cloned repo and verify in CI:
     1. Commit and push the fix to the cloned scaffolded repo on GitHub.
     2. Wait for the clone's **commit stage** to pass (check every 1 minute).
     3. Trigger and wait for the clone's **acceptance stage** to pass (check every 5 minutes).
   - **Only after the clone's CI fully passes**, apply the same fixes to the source:
     - If the fix belongs in **gh-optivem** (scaffolding logic), apply it there.
     - If the fix belongs in the **greeter repo**, stop and ask the user for approval before modifying it.
   - Commit the source fix:
     ```bash
     gh optivem commit --repo <repo-name> --yes --paths "<space-separated files changed>" "<message>"
     ```
   - Wait for the **greeter repo's commit stage** to pass (check every 1 minute).
   - Trigger the **greeter repo's affected acceptance stage** (the one matching the architecture/lang that failed) and wait for it to pass (check every 5 minutes).
   - Delete the clone when done.
   - If the fix was only in the **greeter repo** (no gh-optivem code changes), re-run the failed jobs:
     ```bash
     gh run rerun <run-id> --failed --repo optivem/gh-optivem
     ```
   - If the fix included **gh-optivem code changes**, a re-run will use the old code snapshot. Trigger a fresh run instead:
     ```bash
     gh workflow run gh-acceptance-stage.yml --repo optivem/gh-optivem
     ```
   - Go back to step 3 (monitor the re-run).

6. **Repeat** until the acceptance stage passes.

## Stop Conditions

Stop the loop and report to the user if:
- A test fails due to an external issue not under your control (subscription limits, third-party service outage, rate limiting).
- You cannot determine the root cause after thorough investigation.
- The same fix fails twice in CI after passing locally.

## Guidelines

- Always sleep at least 5 minutes between CI status checks to avoid GitHub API rate limiting.
- Only run the single failing test, never the full test suite.
- When investigating failures, check both the gh-optivem scaffolding code and the greeter repo template files.
- Only make changes to the gh-optivem repo. Do NOT modify the greeter repo. If you believe a greeter repo change is needed, stop and ask the user for approval first.
- Never use `git pull --rebase`. Always plain `git pull`.
- Never delete scaffolded test repos unless explicitly asked.

## Rate Limiting Rules

The GitHub API quota is 5000 requests/hour and is shared across all agents and the user. Exceeding it blocks everyone.

- **Investigation must use local files only.** Read the gh-optivem and greeter repos from the local filesystem. For scaffolded test repos, clone them locally (`git clone`) instead of using `gh api repos/.../contents/...`. Never fetch file contents via the GitHub API.
- **Only use `gh` for CI operations**: triggering workflows, checking run status, and fetching failed logs (`--log-failed`). These are the only `gh` calls allowed.
- **Never browse historical runs.** Only look at the current/latest run. Do not use `--limit 50` or inspect old runs to find patterns.
- **Maximum 20 `gh` calls per monitoring cycle** (trigger + poll + fetch logs). If you exceed this, stop and report to the user.
- **If you hit a rate limit error**, stop immediately and report to the user with the reset time. Do not retry.

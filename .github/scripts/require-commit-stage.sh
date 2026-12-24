#!/usr/bin/env bash
# require-commit-stage.sh <commit-sha>
#
# Exits 0 only when the push run of gh-commit-stage passed on exactly this commit. The fast release track uses that run
# as its gate instead of running the commit stage again (optivem/gh-optivem#608).
#
#   running or queued                     waits, up to COMMIT_STAGE_WAIT_SECONDS (default 1800)
#   no run                                waits COMMIT_STAGE_APPEAR_SECONDS (default 90) for a fresh push to show up, then fails
#   failed, cancelled, any other result   fails
#   a result that can't be read           fails: it is never taken as passed
#
# Needs GH_TOKEN (actions: read) and GITHUB_REPOSITORY. A re-run of the push run counts: the run holds its latest result.
set -euo pipefail

sha="${1:-}"
if ! [[ "$sha" =~ ^[0-9a-f]{40}$ ]]; then
  echo "::error::require-commit-stage.sh needs a full commit SHA, got '$sha'."
  exit 2
fi
: "${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}"

# shellcheck source=./gh-retry.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/gh-retry.sh"

workflow=gh-commit-stage.yml
wait_seconds="${COMMIT_STAGE_WAIT_SECONDS:-1800}"
appear_seconds="${COMMIT_STAGE_APPEAR_SECONDS:-90}"
poll_seconds="${COMMIT_STAGE_POLL_SECONDS:-15}"
full_track="or start gh-acceptance-stage with force-full, which runs the commit stage itself"

# Newest push run of the commit as "status|conclusion|url", "none" when there is none. An answer of another shape is an error.
# shellcheck disable=SC2016  # $sha is a jq variable
newest='
  if (.workflow_runs | type) != "array" then error("no workflow_runs list in the answer") else . end
  | [.workflow_runs[] | select(.head_sha == $sha and .event == "push")]
  | if length == 0 then "none"
    else max_by(.run_number) | "\(.status)|\(.conclusion // "")|\(.html_url)" end'

while true; do
  if ! answer=$(gh_retry api "repos/$GITHUB_REPOSITORY/actions/workflows/$workflow/runs?event=push&head_sha=$sha"); then
    echo "::error::Could not read the gh-commit-stage runs of $sha (gh api failed, see above), so nothing is released. Check the token's 'actions: read' permission and GitHub's status, then start the release again."
    exit 1
  fi
  if ! run=$(jq -er --arg sha "$sha" "$newest" <<< "$answer"); then
    echo "::error::Could not read the result of gh-commit-stage for $sha: unexpected answer from the GitHub API, so nothing is released. Start the release again."
    exit 1
  fi
  run="${run%$'\r'}"

  if [ "$run" = "none" ]; then
    if (( SECONDS >= appear_seconds )); then
      echo "::error::gh-commit-stage never ran on a push of $sha, so nothing is released. It runs for the last commit of a push to main, and not for the automatic VERSION bump: push a commit, $full_track."
      exit 1
    fi
    echo "No gh-commit-stage push run for $sha yet."
  else
    IFS='|' read -r status conclusion url <<< "$run"
    case "$status" in
      completed)
        if [ "$conclusion" = "success" ]; then
          echo "gh-commit-stage passed on $sha: $url"
          [ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "Commit stage: already [passed on push]($url), not run again." >> "$GITHUB_STEP_SUMMARY"
          exit 0
        fi
        echo "::error::gh-commit-stage did not pass on $sha (result: ${conclusion:-none given}), so nothing is released. Fix it or re-run it, then start the release again: $url"
        exit 1
        ;;
      queued | in_progress | requested | waiting | pending)
        if (( SECONDS >= wait_seconds )); then
          echo "::error::gh-commit-stage is still '$status' on $sha after $wait_seconds seconds, so nothing is released. Start the release again once it passed: $url"
          exit 1
        fi
        echo "gh-commit-stage is $status on $sha, waiting: $url"
        ;;
      *)
        echo "::error::gh-commit-stage has an unknown status '$status' on $sha, so nothing is released: $url"
        exit 1
        ;;
    esac
  fi
  sleep "$poll_seconds"
done

#!/usr/bin/env bash
# Tests the retry condition and the billing restore watch of terraform/kill-switch.sh. Run: bash terraform/kill-switch.test.sh   (exit 0 = all passed)
set -euo pipefail
cd "$(dirname "$0")"
# shellcheck source=terraform/kill-switch.sh
source ./kill-switch.sh

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
FAILED=0
check() {  # check <name> <expected: retry|no-retry> <file>
  local got=no-retry
  _is_propagation_403 "$3" && got=retry
  if [[ "$2" == "$got" ]]; then echo "  ✅ $1"; else echo "  ❌ $1: expected $2, got $got"; FAILED=1; fi
}

echo "_is_propagation_403 (terraform/kill-switch.sh)"

cat > "$WORK/propagation" <<'T'
google_cloudfunctions2_function.billing_kill_switch: Creating...
╷
│ Error: Error creating function: googleapi: Error 403: Caller does not have required permission to use project shop-1. Propagation of the new permission may take a few minutes.
│
│   with google_cloudfunctions2_function.billing_kill_switch,
│   on billing-kill-switch.tf line 139, in resource "google_cloudfunctions2_function" "billing_kill_switch":
╵
T
check "propagation 403 on the function is retried" retry "$WORK/propagation"

cat > "$WORK/other403" <<'T'
google_cloudfunctions2_function.billing_kill_switch: Creating...
╷
│ Error: Error creating bucket: googleapi: Error 403: The billing account for the owning project is disabled
│
│   with google_storage_bucket.functions_source,
╵
T
check "unrelated 403 during the kill-switch create is not retried" no-retry "$WORK/other403"

cat > "$WORK/other" <<'T'
google_cloudfunctions2_function.billing_kill_switch: Creating...
╷
│ Error: Error creating function: googleapi: Error 400: Invalid runtime
│
│   with google_cloudfunctions2_function.billing_kill_switch,
╵
T
check "another error on the function is not retried" no-retry "$WORK/other"

echo "apply_retrying_propagation_403: re-plan check"
# terraform is stubbed: the first apply fails with the propagation 403, the re-plan holds an update (or only creates)
terraform() {
  case "$1" in
    show) if [[ "$(basename "$2")" == "first" ]]; then echo '{"resource_changes":[{"address":"google_project.this","change":{"actions":["create"],"after":{"project_id":"shop-1"}}}]}'; else cat "$WORK/replan.json"; fi ;;
    apply) echo x >> "$WORK/applies"; if (( $(wc -l < "$WORK/applies") == 1 )); then cat "$WORK/propagation"; return 1; fi; echo applied ;;
    plan) ;;
  esac
}
sleep() { :; }
run_case() {  # run_case <name> <expected: applied|refused> <replan json>
  echo "$3" > "$WORK/replan.json"; : > "$WORK/applies"
  local out rc=0
  out=$(apply_retrying_propagation_403 "$WORK/first" 2>&1) || rc=$?
  local got=refused; (( $(wc -l < "$WORK/applies") == 2 && rc == 0 )) && got=applied
  if [[ "$2" == "$got" ]]; then echo "  ✅ $1"; else echo "  ❌ $1: expected $2, got $got (rc=$rc)"; FAILED=1; fi
  [[ "$2" == refused && "$out" != *"google_secret_manager_secret.x"* ]] && { echo "  ❌ $1: the change is not listed"; FAILED=1; }
  return 0
}
run_case "a create-only re-plan is applied" applied '{"resource_changes":[{"address":"a.b","change":{"actions":["create"]}}]}'
run_case "a re-plan with an update is not applied" refused '{"resource_changes":[{"address":"google_secret_manager_secret.x","change":{"actions":["update"]}}]}'
run_case "a re-plan with a delete is not applied" refused '{"resource_changes":[{"address":"google_secret_manager_secret.x","change":{"actions":["delete","create"]}}]}'

echo "_link_until_it_holds: waits for a notice with the new limit"
# gcloud is stubbed. $WORK/reads holds one word per log read (the last one repeats): none, old (a late notice with
# the old limit, which unlinks billing), new (a notice with the new limit), over (cost over the new limit), fail.
gcloud() {
  case "$*" in
    "billing projects link "*) echo x >> "$WORK/links"; rm -f "$WORK/unlinked" ;;
    "billing projects describe "*) if [[ -f "$WORK/unlinked" ]]; then echo False; else echo True; fi ;;
    "secrets list "*) ;;
    "logging read "*)
      echo x >> "$WORK/logreads"
      local word
      word=$(awk -v n="$(wc -l < "$WORK/logreads")" '{ print (n > NF ? $NF : $n) }' "$WORK/reads")
      case "$word" in
        none) echo "No action: cost 5.36 is within the budget 5.0." ;;
        old) : > "$WORK/unlinked"; echo "Billing disabled for projects/shop-1: cost 5.36 is over the budget 5.0." ;;
        new) echo "No action: cost 5.36 is within the budget 10.0." ;;
        over) echo "Billing disabled for projects/shop-1: cost 12 is over the budget 10.0." ;;
        fail) echo "ERROR: (gcloud.logging.read) PERMISSION_DENIED" >&2; return 1 ;;
      esac ;;
  esac
}
# link_case <name> <reads> <expected rc> <expected links> <text the output must hold>
link_case() {
  echo "$2" > "$WORK/reads"; : > "$WORK/links"; : > "$WORK/logreads"; rm -f "$WORK/unlinked"
  local out rc=0 links
  out=$(_link_until_it_holds shop-1 ACCOUNT STATE 10 qa 2>&1) || rc=$?
  links=$(( $(wc -l < "$WORK/links") ))
  if [[ "$rc" == "$3" && "$links" == "$4" && "$out" == *"$5"* ]]; then echo "  ✅ $1"
  else echo "  ❌ $1: expected rc=$3 links=$4 and '$5', got rc=$rc links=$links"; echo "$out" | tail -8; FAILED=1; fi
}
sleep() { SECONDS=$((SECONDS + $1)); }
link_case "a notice with the new limit confirms it" "none none new" 0 1 "new limit 10 is confirmed"
link_case "a late old-limit notice links again, then the new limit confirms" "none none none none none none none none none none none old none new" 0 2 "linking it again"
link_case "no notice with the new limit within 30 minutes fails" "none" 1 1 \
  "Billing is linked on shop-1, but the new limit 10 is not confirmed yet"
link_case "the time limit names the command to run again" "none" 1 1 "BILLING_KILL_SWITCH_AMOUNT=10 gh optivem cloud setup --env qa"
link_case "a failed log read is reported" "fail new" 0 1 "Could not read the kill-switch log: ERROR: (gcloud.logging.read) PERMISSION_DENIED"
link_case "a log that stays unreadable fails" "fail" 1 1 "3 times in a row"
link_case "a cost over the new limit fails" "over" 1 1 "over the new limit 10"

echo "restore_billing_if_killed: a restore that was not confirmed is finished by the next run"
# gh is stubbed: $WORK/marker holds the KILL_SWITCH_UNCONFIRMED variable (no file: not set)
gh() {
  case "$*" in
    "variable get GCP_PROJECT_ID "*) echo shop-1 ;;
    "variable get SYSTEM_NAME "*) echo shop ;;
    "variable get KILL_SWITCH_UNCONFIRMED "*) if [[ -f "$WORK/marker" ]]; then cat "$WORK/marker"; else echo "variable KILL_SWITCH_UNCONFIRMED was not found" >&2; return 1; fi ;;
    "variable set KILL_SWITCH_UNCONFIRMED "*) echo "${@: -1}" > "$WORK/marker" ;;
    "variable delete KILL_SWITCH_UNCONFIRMED "*) rm -f "$WORK/marker" ;;
    *) echo "unexpected gh $*" >&2; return 1 ;;
  esac
}
eval "$(declare -f gcloud | sed '1s/^gcloud/_gcloud_watch/')"
gcloud() {
  case "$*" in
    "billing budgets list "*) printf 'budget-1\tshop kill-switch\n' ;;
    "billing budgets describe "*units*) cat "$WORK/budget" ;;
    "billing budgets describe "*) echo EUR ;;
    "billing budgets update "*) echo 10 > "$WORK/budget" ;;
    *) _gcloud_watch "$@" ;;
  esac
}
# restore_case <name> <reads> <expected rc> <marker afterwards: set|unset> <text the output must hold>
restore_case() {
  echo "$2" > "$WORK/reads"; : > "$WORK/links"; : > "$WORK/logreads"
  local out rc=0 marker=unset
  out=$(REPO=o/r; restore_billing_if_killed ACCOUNT STATE 10 true 2>&1) || rc=$?
  [[ -f "$WORK/marker" ]] && marker=set
  if [[ "$rc" == "$3" && "$marker" == "$4" && "$out" == *"$5"* ]]; then echo "  ✅ $1"
  else echo "  ❌ $1: expected rc=$3 marker $4 and '$5', got rc=$rc marker $marker"; echo "$out" | tail -8; FAILED=1; fi
}
echo 5 > "$WORK/budget"; : > "$WORK/unlinked"; rm -f "$WORK/marker"
restore_case "a restore that times out is remembered" "none" 1 set "new limit 10 is not confirmed yet"
restore_case "a second run waits again and fails with the same message" "none" 1 set "new limit 10 is not confirmed yet"
restore_case "a second run succeeds once the notice with the new limit arrives" "none new" 0 unset "new limit 10 is confirmed"
restore_case "a run after a confirmed restore returns at once" "none" 0 unset "Billing linked on shop-1"
echo shop-old > "$WORK/marker"
restore_case "an unconfirmed restore of an older project is ignored" "none" 0 set "Billing linked on shop-1"

exit "$FAILED"

#!/usr/bin/env bash
set -euo pipefail

# Wrap body in `{ ... } && exit` so bash parses the whole script up-front and
# never re-reads from disk mid-run (same reason as atdd-rehearsal.sh — a long
# implement walk can outlive an edit to this file).
{

# Runs atdd-rehearsal.sh over a list of tickets unattended, one after another.
# Each ticket gets its own fresh worktree (built + cleaned + implemented +
# torn down) before the next starts — there is no parallelism, by design: the
# rehearsal rebuilds the binary and cleans local docker state each time, so
# overlapping runs would race on both.
#
# Usage:
#   bash atdd-rehearsal-loop.sh [--config <yaml>] [--keep <policy>] \
#                               [--continue-on-failure] [ticket ...]
#
#   ticket:    one or more issue numbers / URLs forwarded to atdd-rehearsal.sh.
#              If none are given, the built-in DEFAULT_TICKETS corpus runs.
#   --config:  gh-optivem.yaml variant to exercise (forwarded as-is to every
#              rehearsal). Default: DEFAULT_CONFIG below.
#   --keep:    worktree+branch retention policy: never | on-failure | always.
#              Overrides the KEEP_WORKTREES env var, which in turn overrides
#              the built-in default (always). See KEEP_WORKTREES in LOOP CONFIG.
#   --continue-on-failure:
#              Keep running the remaining tickets even after one fails, and
#              report all PASS/FAIL results in the final summary. By DEFAULT the
#              loop STOPS at the first ticket whose rehearsal exits non-zero.
#              Overrides the CONTINUE_ON_FAILURE env var.
#
# Examples:
#   # Full built-in corpus (61 65 68 69 70 71 72 76 78 79 80 81), default config:
#   bash atdd-rehearsal-loop.sh
#
#   # A single ticket:
#   bash atdd-rehearsal-loop.sh 68
#
#   # A few specific tickets, in the given order:
#   bash atdd-rehearsal-loop.sh 68 69 76
#
#   # Override the config for whichever tickets you pass:
#   bash atdd-rehearsal-loop.sh --config gh-optivem-monolith-typescript.yaml 65
#
#   # Override the config for the full default corpus:
#   bash atdd-rehearsal-loop.sh --config gh-optivem-multitier-java.yaml
#
#   # Keep the worktree of a failed run for inspection (delete passing ones):
#   bash atdd-rehearsal-loop.sh --keep on-failure
#
#   # Keep every worktree, pass or fail:
#   bash atdd-rehearsal-loop.sh --keep always 68 69
#
#   # Run the whole corpus even if some tickets fail (default is stop-on-first):
#   bash atdd-rehearsal-loop.sh --continue-on-failure
#
#   # Same policies via env var (the flag overrides this if both are set):
#   KEEP_WORKTREES=always bash atdd-rehearsal-loop.sh 68 69
#   CONTINUE_ON_FAILURE=1 bash atdd-rehearsal-loop.sh
#
# Autonomous by contract:
#   - Every rehearsal is invoked with --auto --headless (fully unattended).
#   - REHEARSAL_CLEANUP is set per the KEEP_WORKTREES policy (see LOOP CONFIG)
#     so each rehearsal handles its worktree on exit WITHOUT prompting. The
#     per-run .log file is ALWAYS kept (atdd-rehearsal.sh writes it as a sibling
#     of the worktree), so even a deleted run leaves a postmortem record under
#     <academy>/worktrees/.
#   - stdin is redirected from /dev/null per run so no stray read can block.
#
# Failure policy: by DEFAULT the loop STOPS at the first ticket whose rehearsal
# exits non-zero, prints the summary so far, and exits with that ticket's exit
# code. Pass --continue-on-failure (or set CONTINUE_ON_FAILURE=1) to run every
# ticket regardless, reporting all PASS/FAIL results at the end and exiting
# non-zero if any failed. Either way, the summary tells you what passed; re-run
# with just a failing ticket (and drop --headless / REHEARSAL_CLEANUP to
# inspect) to debug it.

# === LOOP CONFIG === (edit these for your setup)
DEFAULT_CONFIG="gh-optivem-monolith-java.yaml"
# KEEP_WORKTREES — what to do with each rehearsal worktree+branch after its run.
# The per-run .log file is ALWAYS kept regardless; this only controls the
# worktree (and its branch):
#   never       delete every worktree, pass or fail.
#   on-failure  keep only a FAILED run's worktree (for inspection); delete the
#               worktrees of runs that passed. In the default stop-on-failure
#               mode this leaves exactly the one broken worktree behind; with
#               --continue-on-failure it leaves every failed run's worktree.
#   always      keep every worktree+branch, pass or fail.                        [default]
# Override precedence (highest first): --keep flag > KEEP_WORKTREES env var >
# this built-in default. Without editing the file, e.g.:
#   bash atdd-rehearsal-loop.sh --keep on-failure
#   KEEP_WORKTREES=on-failure bash atdd-rehearsal-loop.sh
KEEP_WORKTREES="${KEEP_WORKTREES:-always}"
# CONTINUE_ON_FAILURE — when truthy, run every ticket even after one fails
# instead of stopping at the first failing rehearsal. Default: empty (stop at
# the first failure). Override precedence (highest first): --continue-on-failure
# flag > CONTINUE_ON_FAILURE env var > this built-in default.
CONTINUE_ON_FAILURE="${CONTINUE_ON_FAILURE:-}"
# The CONTRIBUTING.md rehearsal corpus, in document order. Only the leading
# issue number is data — the loop forwards it to atdd-rehearsal.sh as-is; the
# trailing comment (title · clickable issue URL · what the story exercises) is
# documentation carried over from CONTRIBUTING.md so this list is self-describing.
DEFAULT_TICKETS=(
  # --- structural change (UI redesign) ---
  61  # Redesigning New Order UI                  https://github.com/optivem/shop/issues/61
      #   Structural change — reworks the New Order UI layout.

  # --- behavioral change (user stories) ---
  65  # View product list                         https://github.com/optivem/shop/issues/65
      #   Read-only flow.
  68  # Apply automatic quantity discount on cart lines   https://github.com/optivem/shop/issues/68
      #   Write flow with a calculation rule. Discount fields already exist on
      #   ViewOrderResponse, so no system driver-port change.
  69  # Reject order with line quantity of 100     https://github.com/optivem/shop/issues/69
      #   Write flow with a validation rule. No external system.
  70  # Return a delivered order                   https://github.com/optivem/shop/issues/70
      #   Write flow extending the DSL + driver surface. No external system.
  71  # Gift-wrap an order                         https://github.com/optivem/shop/issues/71
      #   Write flow adding a new field to the existing DSL. No external system.
  72  # Charge shipping based on product weight from ERP  https://github.com/optivem/shop/issues/72
      #   THE FULL-workflow STORY — the only one that trips all three change-detection
      #   gates (at-dsl-port-changed, at-external-driver-port-changed,
      #   at-system-driver-port-changed) and walks the entire flow end-to-end.
      #   ERP is real-kind: simulator, so it also takes the longest external
      #   branch (verify-fail real → author real sim → verify-pass real →
      #   stub red→green).

  # --- bug fix (reproduce then fix) ---
  76  # Order cancellation blackout on Dec 31 ends at 22:30 instead of 23:00  https://github.com/optivem/shop/issues/76
      #   The only bug-fix rehearsal: a failing acceptance test reproduces an
      #   EXISTING defect (blackout blocks only 22:00–22:30 vs the documented
      #   22:00–23:00), then a pure behavioral fix (extend window to 23:00)
      #   turns it green. No DSL or driver-port change.

  # --- structural refactor (no behavior change) ---
  78  # Extract order pricing math into an OrderPricing component  https://github.com/optivem/shop/issues/78
      #   task / system-refactor → refactor-system-structure. Extracts cart-line
      #   discount + shipping-fee math into an internal OrderPricing component;
      #   full regression stays GREEN, no AT-red phase, no DSL/driver/port change.
  79  # Extract a shared cart/order builder in the acceptance DSL  https://github.com/optivem/shop/issues/79
      #   task / test-refactor → refactor-test-structure → refactor-and-verify-tests.
      #   Test-only change: extracts repeated cart/order setup into a shared DSL
      #   builder; no production change, tests stay GREEN.

  # --- legacy coverage (passing ATs for existing behavior) ---
  80  # Coupon validity-window enforcement during PlaceOrder  https://github.com/optivem/shop/issues/80
      #   task / legacy-coverage → cover-system-behavior (verify-mode:
      #   green-when-complete). Writes a PASSING AT for expired-coupon rejection
      #   (validTo in past → "Coupon code <X> has expired"), an existing-but-
      #   uncovered rule in CouponService.getDiscount — green from the first
      #   verify, no system-implementation phase. Distinct from #76's red bug path.

  # --- external-system redesign ---
  81  # Reshape ERP GetProductResponse structure (no behavior change)  https://github.com/optivem/shop/issues/81
      #   task / external-system-redesign → redesign-external-system-structure →
      #   update-external-system-driver-adapters. Structurally reshapes the ERP
      #   GetProductResponse boundary with full-regression GREEN; the external-
      #   side sibling of #61's system-side redesign.
)
# === END LOOP CONFIG ===

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REHEARSAL="$SCRIPT_DIR/atdd-rehearsal.sh"

if [[ -t 1 ]]; then
  C_BOLD=$'\033[1m'; C_RESET=$'\033[0m'
else
  C_BOLD=""; C_RESET=""
fi
log() { echo "${C_BOLD}[loop]${C_RESET} $*"; }

CONFIG="$DEFAULT_CONFIG"
TICKETS=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      sed -n '9,76p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    -c|--config)
      [[ $# -ge 2 ]] || { echo "ERROR: $1 requires a value" >&2; exit 2; }
      CONFIG="$2"; shift 2 ;;
    --config=*)
      CONFIG="${1#--config=}"; shift ;;
    # --keep overrides the KEEP_WORKTREES env default; validated below alongside
    # the env-sourced value, so a bad --keep value is caught by the same case.
    --keep)
      [[ $# -ge 2 ]] || { echo "ERROR: $1 requires a value" >&2; exit 2; }
      KEEP_WORKTREES="$2"; shift 2 ;;
    --keep=*)
      KEEP_WORKTREES="${1#--keep=}"; shift ;;
    --continue-on-failure)
      CONTINUE_ON_FAILURE=1; shift ;;
    --)
      shift; while [[ $# -gt 0 ]]; do TICKETS+=("$1"); shift; done ;;
    -*)
      echo "ERROR: unknown flag: $1" >&2; exit 2 ;;
    *)
      TICKETS+=("$1"); shift ;;
  esac
done

if [[ ${#TICKETS[@]} -eq 0 ]]; then
  TICKETS=("${DEFAULT_TICKETS[@]}")
fi

if [[ ! -x "$REHEARSAL" && ! -f "$REHEARSAL" ]]; then
  echo "ERROR: rehearsal script not found at $REHEARSAL" >&2
  exit 2
fi

# Map the human-facing KEEP_WORKTREES policy to the REHEARSAL_CLEANUP value
# atdd-rehearsal.sh understands (yes = delete, no = keep, on-success = delete
# only when the run passed).
case "$KEEP_WORKTREES" in
  never)      CLEANUP_MODE="yes" ;;
  on-failure) CLEANUP_MODE="on-success" ;;
  always)     CLEANUP_MODE="no" ;;
  *)
    echo "ERROR: keep policy must be never|on-failure|always (got: $KEEP_WORKTREES) — set via --keep or KEEP_WORKTREES" >&2
    exit 2 ;;
esac

if [[ -n "$CONTINUE_ON_FAILURE" ]]; then
  FAILURE_POLICY="continue-on-failure"
else
  FAILURE_POLICY="stop-on-failure"
fi

log "Tickets: ${TICKETS[*]}"
log "Config:  $CONFIG"
log "Mode:    --auto --headless, $FAILURE_POLICY, logs kept; worktrees: keep=$KEEP_WORKTREES"
echo ""

# Exit code atdd-rehearsal.sh yields when its `implement` run paused at a
# category:human approval gate (no operator TTY) instead of completing — a
# pause, not a crash. Kept in sync with WRAPPER_EXIT_PENDING_HUMAN in
# atdd-rehearsal.sh (which in turn mirrors ExitCodePendingHuman in
# internal/atdd/runtime/driver/driver.go). A pause did not complete, so it is
# treated as not-successful here: a distinct PENDING row, a non-zero loop exit,
# and the same stop-by-default control flow as a failure — but labelled as an
# awaiting-human pause, never as a crash.
WRAPPER_EXIT_PENDING_HUMAN=32

# Each iteration appends "<ticket> <PASS|PENDING|FAIL>"; printed as a table at
# the end.
RESULTS=()
# Exit code carried out of the loop: 0 if every ticket passed, else the exit
# code of the last ticket that failed or paused without completing.
LOOP_RC=0
print_summary() {
  echo ""
  log "${C_BOLD}Summary${C_RESET}"
  for r in "${RESULTS[@]}"; do
    log "  $r"
  done
}

for ticket in "${TICKETS[@]}"; do
  log "${C_BOLD}=== Rehearsing #${ticket} ===${C_RESET}"
  # Cleanup policy per KEEP_WORKTREES; never prompt, never read stdin.
  # Capture the child rc explicitly (|| rc=$? keeps set -e from aborting and
  # preserves the exact code) so a pause (WRAPPER_EXIT_PENDING_HUMAN) is
  # distinguishable from a crash (any other non-zero).
  rc=0
  REHEARSAL_CLEANUP="$CLEANUP_MODE" bash "$REHEARSAL" "$ticket" \
        --config "$CONFIG" --auto --headless </dev/null || rc=$?
  if [[ $rc -eq 0 ]]; then
    RESULTS+=("#${ticket}  PASS")
    log "#${ticket} PASS"
  elif [[ $rc -eq $WRAPPER_EXIT_PENDING_HUMAN ]]; then
    # Paused at a human-approval gate: did not complete, so counted as
    # not-successful (non-zero LOOP_RC, stop-by-default) — but labelled as a
    # pause awaiting an operator, never as a crash.
    LOOP_RC=$rc
    RESULTS+=("#${ticket}  PENDING (exit $rc — did not complete, awaiting operator)")
    if [[ -z "$CONTINUE_ON_FAILURE" ]]; then
      log "#${ticket} PAUSED (exit $rc) — reached a human-approval gate, did not complete; stopping (default; pass --continue-on-failure to keep going)."
      print_summary
      exit "$rc"
    fi
    log "#${ticket} PAUSED (exit $rc) — reached a human-approval gate, did not complete; continuing to next ticket per --continue-on-failure."
  else
    LOOP_RC=$rc
    RESULTS+=("#${ticket}  FAIL (exit $rc)")
    if [[ -z "$CONTINUE_ON_FAILURE" ]]; then
      log "#${ticket} FAILED (exit $rc) — stopping (default; pass --continue-on-failure to keep going)."
      print_summary
      exit "$rc"
    fi
    log "#${ticket} FAILED (exit $rc) — continuing to next ticket per --continue-on-failure."
  fi
done

print_summary
if [[ $LOOP_RC -eq 0 ]]; then
  log "All ${#TICKETS[@]} ticket(s) passed."
else
  # Reached only under --continue-on-failure (otherwise the loop exits early on
  # the first non-zero ticket). LOOP_RC is the last non-zero child rc, which may
  # be a crash or a pause — phrase the close to cover both honestly.
  log "Some ticket(s) did not complete — failed or paused awaiting a human; see FAIL / PENDING rows above. Exiting $LOOP_RC."
fi
exit "$LOOP_RC"

} && exit

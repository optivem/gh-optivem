#!/usr/bin/env bash
set -euo pipefail

# Delete EVERYTHING the current accounts can see, not just this repo's system:
#   - every ACTIVE GCP project visible to the gcloud account (including the Terraform state project)
#   - every Neon project in every Neon organization (and the personal account)
# Dry run by default; with --execute it lists everything and asks for a typed confirmation before deleting.
# GCP projects go to DELETE_REQUESTED: billing stops at once, and they can be restored for 30 days
# (gcloud projects undelete <id>). Neon project deletion is immediate.
# Usage: gh optivem cloud teardown-all             dry run (default): list what would be deleted, delete nothing
#        gh optivem cloud teardown-all --execute   list, then delete after the typed confirmation

EXECUTE=false
[[ "${1:-}" == "--execute" ]] && EXECUTE=true

echo "========================================="
echo " Teardown EVERYTHING (all GCP + all Neon)"
echo "========================================="
echo ""

for cmd in gcloud jq; do
  command -v "$cmd" &> /dev/null || { echo "❌ $cmd not found."; exit 1; }
done

# shellcheck source=terraform/prompt.sh
source "$(dirname "$0")/terraform/prompt.sh"
# shellcheck source=terraform/timing.sh
source "$(dirname "$0")/terraform/timing.sh"
# shellcheck source=terraform/neon.sh
source "$(dirname "$0")/terraform/neon.sh"
step_start "Checking the Neon and Google Cloud accounts"
neon_check_auth || exit 1

gcloud_account=$(gcloud auth list --filter=status:ACTIVE --format="value(account)")
[[ -n "$gcloud_account" ]] || { echo "❌ Run: gcloud auth login --no-launch-browser"; exit 1; }
echo "  ✅ Google Cloud authenticated as: $gcloud_account"
echo ""

# GCP projects
step_start "Listing the GCP and Neon projects"
if ! GCP_PROJECTS=$(gcloud projects list --filter="lifecycleState:ACTIVE" --format="value(projectId)" < /dev/null 2> /dev/null); then
  echo "❌ Could not list the GCP projects. Nothing was deleted. Check: gcloud auth list, and gcloud projects list."
  exit 1
fi
GCP_PROJECTS=$(sort <<< "$GCP_PROJECTS")

# Neon projects: every organization, or the personal account when there are none (with orgs, an org-less
# 'projects list' prompts for one instead of printing JSON; stdin is closed so neonctl never waits)
NEON_PROJECTS="[]"
if ! orgs=$(neon_cli orgs list -o json < /dev/null 2> /dev/null); then
  echo "❌ Could not list the Neon organizations. Nothing was deleted. Check: npx -y neonctl@${NEONCTL_VERSION} orgs list"
  exit 1
fi
org_ids=$(neon_items organizations <<< "${orgs:-[]}" | jq -r '.[].id')
for org in ${org_ids:-""}; do
  args=()
  [[ -n "$org" ]] && args=(--org-id "$org")
  if ! found=$(neon_cli projects list ${args[@]+"${args[@]}"} -o json < /dev/null 2> /dev/null); then
    echo "❌ Could not list the Neon projects${org:+ of organization $org}. Nothing was deleted. Check: npx -y neonctl@${NEONCTL_VERSION} projects list${org:+ --org-id $org}"
    exit 1
  fi
  NEON_PROJECTS=$(jq -c -s 'add | unique_by(.id)' <<< "$NEON_PROJECTS $(neon_items projects <<< "$found")")
done

$EXECUTE || echo "DRY RUN — nothing will be deleted (pass --execute to delete)"
$EXECUTE || echo ""
echo "GCP projects to delete:"
if [[ -n "$GCP_PROJECTS" ]]; then
  gcloud projects list --filter="lifecycleState:ACTIVE" --format="table[no-heading](projectId,name)" | sed 's/^/     /'
else
  echo "     (none)"
fi
echo ""
echo "Neon projects to delete:"
if [[ "$(jq length <<< "$NEON_PROJECTS")" -gt 0 ]]; then
  jq -r '.[] | "     \(.id)  \(.name)"' <<< "$NEON_PROJECTS"
else
  echo "     (none)"
fi
echo ""

if [[ -z "$GCP_PROJECTS" && "$(jq length <<< "$NEON_PROJECTS")" -eq 0 ]]; then
  echo "Nothing to delete."
  exit 0
fi

if ! $EXECUTE; then
  echo "DRY RUN complete — nothing was deleted. To delete all of the above: gh optivem cloud teardown-all --execute"
  exit 0
fi

echo "⚠️  This permanently deletes ALL of the above, including projects unrelated to this repo"
echo "    and the shared Terraform state project. Neon data cannot be recovered."
step_start "Waiting for the confirmation"
ask "  Type 'delete everything' to confirm: " CONFIRM || CONFIRM=""
if [[ "$CONFIRM" != "delete everything" ]]; then
  echo "  Aborted."
  exit 0
fi
echo ""

FAILED=()

step_start "Deleting Neon projects"
echo "Deleting Neon projects..."
for id in $(jq -r '.[].id' <<< "$NEON_PROJECTS"); do
  if neon_cli projects delete "$id" < /dev/null > /dev/null; then
    echo "  ✅ Neon project $id deleted"
  else
    echo "  ❌ Neon project $id failed"
    FAILED+=("neon:$id")
  fi
done
echo ""

step_start "Deleting GCP projects"
echo "Deleting GCP projects..."
for id in $GCP_PROJECTS; do
  if gcloud projects delete "$id" --quiet 2> /dev/null; then
    echo "  ✅ GCP project $id deleted (restorable for 30 days)"
  else
    echo "  ❌ GCP project $id failed (liens? check: gcloud alpha resource-manager liens list --project=$id)"
    FAILED+=("gcp:$id")
  fi
done
echo ""

echo "========================================="
if [[ ${#FAILED[@]} -eq 0 ]]; then
  echo " Teardown Complete!"
else
  echo " Teardown finished with ${#FAILED[@]} failure(s): ${FAILED[*]}"
fi
echo "========================================="
echo ""
echo "  Not touched: GitHub repo variables/secrets"
echo "  (run gh optivem cloud teardown first if you want those cleaned up for this repo)."
[[ ${#FAILED[@]} -eq 0 ]]

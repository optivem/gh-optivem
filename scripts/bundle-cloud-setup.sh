#!/usr/bin/env bash
set -euo pipefail

# Copies shop's GCP setup files, named in
# internal/scaffolding/cloudsetup/files.txt, into
# internal/scaffolding/cloudsetup/bundle/, which the gh-optivem binary embeds.
# The release build (.goreleaser.yml before hook) runs it with the shop SHA it
# bakes in, so a release bundles exactly that shop version's files.
#
# Usage:
#   bash scripts/bundle-cloud-setup.sh --ref <shop commit SHA or tag>
#   bash scripts/bundle-cloud-setup.sh --from <shop checkout dir>
# Options:
#   --out <dir>   bundle directory (default: internal/scaffolding/cloudsetup/bundle)
#
# Local Terraform state and working files (.terraform*, tfplan, *.tfstate*,
# terraform.tfvars, .build) are never bundled. A listed file missing from shop
# fails the build.

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LIST="$REPO_ROOT/internal/scaffolding/cloudsetup/files.txt"
OUT="$REPO_ROOT/internal/scaffolding/cloudsetup/bundle"
REF=""
FROM=""

die() { echo "bundle-cloud-setup: $*" >&2; exit 1; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --ref)  REF="${2:-}"; shift 2 ;;
    --from) FROM="${2:-}"; shift 2 ;;
    --out)  OUT="${2:-}"; shift 2 ;;
    *) die "unknown argument: $1" ;;
  esac
done

[[ -n "$REF" || -n "$FROM" ]] || die "pass --ref <shop SHA or tag> or --from <shop checkout dir>"
[[ -z "$REF" || -z "$FROM" ]] || die "pass only one of --ref and --from"

if [[ -n "$REF" ]]; then
  TMP="$(mktemp -d)"
  trap 'rm -rf "$TMP"' EXIT
  curl -fsSL "https://codeload.github.com/optivem/shop/tar.gz/$REF" | tar -xz -C "$TMP" \
    || die "could not download optivem/shop at $REF"
  FROM="$(find "$TMP" -mindepth 1 -maxdepth 1 -type d | head -n 1)"
fi
[[ -d "$FROM" ]] || die "shop checkout not found: $FROM"

# Clear an earlier bundle, keeping the committed README.
mkdir -p "$OUT"
find "$OUT" -mindepth 1 -maxdepth 1 ! -name README.md -exec rm -rf {} +

local_state=(--exclude='.terraform*' --exclude=tfplan --exclude='*.tfstate*'
             --exclude=terraform.tfvars --exclude=.build)

while read -r path _; do
  [[ -z "$path" || "$path" == \#* ]] && continue
  path="${path%/}"
  [[ -e "$FROM/$path" ]] || die "listed file missing from shop: $path"
  tar -C "$FROM" "${local_state[@]}" -cf - "$path" | tar -C "$OUT" -xf -
  echo "bundled $path"
done < <(tr -d '\r' < "$LIST")

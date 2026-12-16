#!/usr/bin/env bash
set -euo pipefail

# Builds gh-optivem from this working copy and ensures `gh optivem`
# resolves to it. Run it any time you edit CLI-side source (cmd wiring,
# atdd commands, etc.) — without rebuilding, `gh optivem …` keeps running
# the previously built binary and silently masks your changes (cobra
# falls through to help text for subcommands the old binary doesn't
# know about, and `>` redirects then clobber any file with that help).
#
# Idempotent: safe to re-run. The first install command handles the
# common case (extension already path-linked here). The fallback covers
# the "extension is installed from a different source" case (e.g. you
# previously ran `gh extension install optivem/gh-optivem`).
#
# Usage:
#   bash scripts/install.sh

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"

if [[ -t 1 ]]; then
  C_CYAN=$'\033[36m'; C_RED=$'\033[31m'; C_RESET=$'\033[0m'
else
  C_CYAN=''; C_RED=''; C_RESET=''
fi
log() { echo "${C_CYAN}[install]${C_RESET} $*"; }
die() { echo "${C_RED}[install] ERROR:${C_RESET} $*" >&2; exit 1; }

# Without this, `set -e` aborts silently when a step fails — e.g. `gh extension
# install` failing on an unauthenticated machine leaves the user staring at
# gh's "please run gh auth login" hint with no indication the script bailed.
trap 'rc=$?; die "aborted at line $LINENO (exit $rc). See output above."' ERR

command -v go >/dev/null 2>&1 || die "go not found on PATH."
command -v gh >/dev/null 2>&1 || die "gh CLI not found on PATH."
gh auth status >/dev/null 2>&1 || die "gh is not authenticated. Run 'gh auth login' (or set GH_TOKEN) and re-run."

SHA=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
if ! git diff --quiet 2>/dev/null || ! git diff --cached --quiet 2>/dev/null; then
  SHA="${SHA}-dirty"
fi
DEV_VERSION="dev-${SHA}"

# Bundle shop's GCP setup files (internal/scaffolding/cloudsetup/files.txt) from
# the latest meta-v* release of optivem/shop, so `gh optivem cloud setup|teardown|domains`
# works from this build. A failure only warns: the rest of the CLI works without them.
SHOP_TAG=$(gh release list -R optivem/shop --limit 100 --json tagName -q '.[].tagName' 2>/dev/null | grep '^meta-v' | head -n 1 || true)
if [[ -n "$SHOP_TAG" ]]; then
  log "bundle cloud setup files from optivem/shop ${SHOP_TAG}"
  bash scripts/bundle-cloud-setup.sh --ref "$SHOP_TAG" >/dev/null \
    || echo "${C_RED}[install] WARNING:${C_RESET} cloud setup files not bundled; gh optivem cloud will not run" >&2
else
  echo "${C_RED}[install] WARNING:${C_RESET} no meta-v* release of optivem/shop found; gh optivem cloud will not run" >&2
fi
# No .exe suffix, even on Windows: `gh` runs <repo>/gh-optivem on every OS (via sh on Windows).
log "go build -o gh-optivem . (version=${DEV_VERSION})"
go build -ldflags "-X github.com/optivem/gh-optivem/internal/kernel/version.Version=${DEV_VERSION}" -o gh-optivem .

log "gh extension install (remove first if already installed)"
if ! rm_err=$(gh extension remove optivem 2>&1); then
  case "$rm_err" in
    *"not installed"*|*"no such extension"*|*"not found"*) : ;;  # expected — nothing to remove
    *) echo "${C_RED}[install] WARNING:${C_RESET} gh extension remove failed (continuing to install): $rm_err" >&2 ;;
  esac
fi
gh extension install --force .

log "verifying"
gh optivem --version

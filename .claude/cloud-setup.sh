#!/usr/bin/env bash
# This repo's own cloud session setup, drafted by /optivem:setup from its build files (optivem/claude-skills#712).
# The cloud environment's setup script runs it from the repo root through the plugin's scripts/cloud-setup.sh;
# edit and review it like code. The environment's network settings must allow: dl.google.com go.dev proxy.golang.org.
set -euo pipefail

# go, the repo pins 1.25.0 (go.mod)
command -v go >/dev/null 2>&1 || { curl -fsSL https://go.dev/dl/go1.25.0.linux-amd64.tar.gz | tar -xz -C /usr/local && ln -sf /usr/local/go/bin/go /usr/local/bin/go && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt; }

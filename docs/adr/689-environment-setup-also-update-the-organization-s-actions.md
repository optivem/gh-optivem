# environment setup: also update the organization's Actions secrets when renewing tokens

Status: accepted (2026-12-28), optivem/gh-optivem#689

- **Boundaries**: `environment setup --org <org>` does only the token step, for `GHCR_TOKEN` and `VERIFY_TOKEN`. A new file in `internal/config` holds the organization step; the existing token check is reused. Without `--org` nothing changes.
- **Order**: check the permission to manage the organization's secrets, ask for each token (hidden input), check them all with GitHub, then save. One bad token: nothing is saved. `GHCR_TOKEN` is also saved on this computer, `VERIFY_TOKEN` is not.
- **Visibility**: an existing secret keeps its repository visibility (its selected repositories included); a new one is visible to all repos of the organization.
- **Dependencies**: the `gh` tool already in use writes the secret, with the value passed on standard input. No new library.
- **Test strategy**: unit tests with GitHub, the prompt and the secret writer faked: missing permission, rejected token, kept visibility, no value in output or arguments.

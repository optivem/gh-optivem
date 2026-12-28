# Setup

One-time, before you can create your first project. See the [README](../README.md) for the actual day-to-day workflow — creating a project and running the ATDD loop on it.

- [Prerequisites](#prerequisites)
- [Install](#install)
- [Local environment setup](#local-environment-setup)
- [Environment variables](#environment-variables)
- [Claude Code setup](#claude-code-setup)

## Prerequisites

- **[GitHub CLI](https://cli.github.com/)** — the one thing needed before the extension exists.

  ```bash
  winget install --id GitHub.cli -e --source winget   # Windows
  ```

  Then, from a **fresh** shell:

  ```bash
  gh --version
  gh auth status
  ```

  `gh auth status` tells you which of the next two you need. It prints a `Token scopes:` line — `workflow` has to appear in it.

  Not logged in yet:

  ```bash
  gh auth login -s workflow
  ```

  Logged in, but missing scopes:

  ```bash
  gh auth refresh -s workflow
  ```

## Install

Install `gh-optivem`:

```bash
gh extension install optivem/gh-optivem
gh optivem --version
```

`--version` also says whether the installed version is the latest release.

See [the full reference](cli-reference.md#install) for upgrade/uninstall and the `actionlint` PATH note.

## Local environment setup

One command installs everything installable and fixes your `PATH`:

```bash
gh optivem environment setup --lang java,dotnet,typescript
```

Name only the languages you scaffold with — each one installs a multi-gigabyte toolchain. Omit `--lang` to install just the language-agnostic tools.

It installs, when missing: Git Bash, Go, actionlint, [Claude Code](https://claude.com/claude-code) and the `--lang` toolchains (a Java JDK, the .NET SDK, Node.js), in the versions the project template needs. To see which versions those are, and whether you have them, run `gh optivem environment verify --lang java,dotnet,typescript`. Where an upstream installer declines to edit `PATH` — Claude Code's `%USERPROFILE%\.local\bin`, Go's `$(go env GOPATH)/bin` — setup adds the directory to your user `PATH` itself and prints exactly what it changed.

Another major version of Java on `PATH` does not mean the required JDK is missing. Then, and when there is no `java` at all, `verify` and `setup` look for an installed JDK of the required version: in `~/.jdks` (where IntelliJ puts them), and on Windows in the JDK vendor folders under Program Files (and a per-user Eclipse Adoptium), on macOS in the JavaVirtualMachines folders, on Linux in `/usr/lib/jvm`, `/usr/lib64/jvm` and `/usr/java`. When one is found, `verify` still fails (`init` would run with the wrong Java) and `setup` installs no second copy; both print the lines that use it (`export JAVA_HOME=...`, `export PATH="$JAVA_HOME/bin:$PATH"`) and leave your default Java as it is. A folder that cannot be read is named.

Automated on Windows, via `winget`. On macOS and Linux it installs nothing and prints each missing tool's install pointer. Open a fresh shell afterwards so every program sees the new `PATH`.

It then runs `verify` and lists what is left, which is only what a human can do:

- **Docker** — install and start [Docker Desktop](https://docs.docker.com/get-started/get-docker/). Setup never installs it: it needs a licence acceptance, WSL2 and a reboot.
- **Claude Code sign-in** — you need an active Claude subscription; the free Claude.ai plan does not include Claude Code. Start it once, which opens a browser, and type `/exit` when you are back:

  ```bash
  claude
  ```

  Setup cannot tell whether you have already signed in — `claude` has no non-interactive sign-in check — so it lists this every time.
- **GitHub sign-in**, if the Prerequisites step above is not done.
- **Credentials** — see [Environment variables](#environment-variables). Setup asks for the three GitHub tokens itself (see [GitHub tokens](#github-tokens)).

Re-check at any time, without changing anything:

```bash
gh optivem environment verify
gh optivem environment verify --lang java,dotnet,typescript
```

`setup` writes to your machine; `verify` only reads.

## GitHub tokens

`GHCR_TOKEN`, `WORKFLOW_TOKEN` and `REPO_TOKEN` are classic GitHub tokens. `verify` asks GitHub about each one:

| State | What `verify` shows |
|---|---|
| Valid | until when (or that it has no expiry date); passes |
| Expiring within 14 days | the expiry and to regenerate the token, as a warning; still passes |
| Not set | not found on this computer, with a new-token link; fails |
| Expired or revoked (GitHub says 401) | to regenerate the token; the token list may still show it as valid, and then this computer holds an old value to replace; fails |
| Missing a needed scope | to tick that scope on the existing token first; fails |

To regenerate: <https://github.com/settings/tokens>, click the token's name, **Regenerate token**. It keeps its name and scopes, but the old value stops working everywhere (other computers, GitHub Actions secrets). The new-token link opens GitHub's new classic token form with the right scopes ticked; it is for a token that is not set, or no longer in the list.

On Windows both commands check the value saved in your user environment, not the terminal's older copy (they say so when the two differ), and fail with the reason when it cannot be read. A token that is not saved there (a CI runner, a machine variable, the `.env` file) is checked from the terminal's copy, and they say that too. `gh optivem init` reads the three GitHub tokens the same way, so it uses the values these commands check.

For every token that is not valid (expiring included), `setup` prints the same state and advice and asks for the new value; the input is hidden, and pressing Enter skips it. For a rejected one it first asks for the token's current value (another computer, password manager), before advising to regenerate; when that value cannot be checked (network, GitHub or ghcr.io not answering), it reports that and gives no regenerate advice, since the value may be good. It also asks for a new `GHCR_TOKEN` when the stored one passes GitHub but ghcr.io refuses it in the token exchange; a network error or 5xx there is reported as a failed check, not as a bad token. The new token is checked with GitHub before it is stored: one that is rejected, lacks a scope or cannot be checked is not saved; one that is valid but expires within 14 days is saved with a warning. Then restart VS Code and your terminals.

Where it is stored:

- **Windows** — your user environment.
- **macOS and Linux** — an `export` line in your shell profile: `~/.zshrc` (zsh), `~/.bashrc` (bash on Linux), `~/.profile` (sh, dash, ksh). Bash on macOS gets the first of `~/.bash_profile`, `~/.bash_login` and `~/.profile` that exists, else a new `~/.bash_profile`. An existing line that only exports that token is replaced; a line that also sets something else is left, and the new export at the end wins. Since the file now holds a token, group and other access to it is removed, and `setup` says so.
- **Other shells** (fish, tcsh, nushell, pwsh) or an unset `SHELL` — `setup` asks for nothing: it prints the states and links, and how to set the variable by hand.

The hidden prompt needs a real terminal. In mintty (the Git Bash window) run `winpty gh optivem environment setup`.

### The organization's secrets

Pipelines read their own copy of a token. Where that copy is a GitHub Actions secret of an organization, renewing the token on this computer leaves the pipelines red. Update both at once:

```bash
gh optivem environment setup --org my-org
```

It does only the token step (no installs, no `verify`), for the two tokens pipelines read from the organization:

| Token | Scopes | Also saved on this computer |
|---|---|---|
| `GHCR_TOKEN` | `write:packages`, `read:packages`, `delete:packages` | yes |
| `VERIFY_TOKEN` | `repo`, `workflow`, `delete_repo` | no, only pipelines use it |

`VERIFY_TOKEN` is the token of the pipelines that test `gh optivem` itself: they create test repos (`repo`), push workflow files to them (`workflow`) and delete them afterwards (`delete_repo`). A [new-token link](https://github.com/settings/tokens/new?scopes=repo,workflow,delete_repo&description=VERIFY_TOKEN%20for%20gh%20optivem) with these scopes ticked is printed with the prompt. If your organization doesn't use it, press Enter to skip it.

1. It checks that you may manage the organization's secrets. If not, it stops before asking for a token: run `gh auth refresh -h github.com -s admin:org`, signed in as an owner of the organization.
2. It asks for each token once; the input is hidden, and Enter skips it.
3. It checks every pasted token with GitHub: valid, scopes, expiry. If one is not good, nothing is saved. A fine-grained token is refused too, because GitHub does not report its scopes: make a classic one. One that expires within 14 days is accepted with a warning.
4. It saves them. An existing secret keeps its repository visibility, its selected repositories included; a new one is visible to all repositories of the organization.

Then re-run the pipelines that failed. In a shell `setup` cannot save a token for (see above), `--org` stops before asking.

## Environment variables

Before you can create your project, set these credentials as environment variables on your machine, then restart your IDE / terminal:

- `DOCKERHUB_USERNAME` — your [Docker Hub](https://hub.docker.com) username.
- `DOCKERHUB_TOKEN` — a [Docker Hub Personal Access Token](https://app.docker.com/settings/personal-access-tokens) (read-only scope is enough).
- `SONAR_TOKEN` — a [SonarCloud token](https://sonarcloud.io/account/security).
- `GHCR_TOKEN` — a [GitHub PAT (classic)](https://github.com/settings/tokens/new?scopes=write:packages,read:packages,delete:packages&description=GHCR_TOKEN%20for%20gh%20optivem) with `write:packages` + `read:packages` + `delete:packages` (the scaffolded cleanup workflow deletes old package versions with it).
- `WORKFLOW_TOKEN` — a [GitHub PAT (classic)](https://github.com/settings/tokens/new?scopes=repo,workflow&description=WORKFLOW_TOKEN%20for%20gh%20optivem) with `repo` + `workflow` scopes.
- `REPO_TOKEN` — a [GitHub PAT (classic)](https://github.com/settings/tokens/new?scopes=repo&description=REPO_TOKEN%20for%20gh%20optivem) with `repo` scope.

To confirm what `gh optivem` sees (values masked):

```bash
gh optivem environment show
```

Then re-run `gh optivem environment verify`.

Put a rotation reminder for the three GitHub PATs in your calendar — `verify` warns when a classic PAT expires within 30 days, and adds a new-token link within 14 days.

See [the full reference](cli-reference.md#environment-variables) for the portable `.env` file, which lets you edit credentials without restarting your shell.

## Claude Code setup

Wire Claude Code up for the ATDD workflow:

```bash
claude plugin marketplace add optivem/claude-skills
claude plugin install optivem@claude-skills
```

The first command adds the `claude-skills` marketplace, the second installs the `optivem` Claude Code plugin from it. Then run `/optivem:setup` in Claude Code: it adds the permission rules and hooks the plugin needs to `~/.claude/settings.json`.

The old `gh optivem claude setup` command is gone. If you ran it before, see [the full reference](cli-reference.md#claude-code-setup) for what to remove from `~/.claude/`.

Once this passes, head back to the [README](../README.md) to create your project.

## Cloud setup (after `init`, optional)

Nothing above sets up Google Cloud. The scaffolded repo's cloud acceptance, QA and production stages deploy to Cloud Run and need a GCP billing account, a Neon account and one run of `gh optivem cloud setup` in the new repo. See [cloud-setup.md](cloud-setup.md).

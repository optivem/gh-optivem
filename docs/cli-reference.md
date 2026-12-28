# gh-optivem — full reference

A GitHub CLI extension that scaffolds a full delivery pipeline and then drives tickets through it with AI agents.

Two commands carry the workflow:

```bash
gh optivem init              # scaffold the project: repos, pipelines, SonarCloud
gh optivem implement 42      # walk ticket #42 through the ATDD pipeline, agent by agent
```

`init` is a one-time setup per project. `implement` is the day-to-day verb — it walks a workflow process-flow state machine for one ticket, dispatching a Claude agent at each node (write acceptance tests → implement → refactor → commit) and running the real build, system, and test commands in between. Everything else is a supporting verb.

`gh optivem <command> --help` is always authoritative; this document adds the rationale that doesn't fit in a flag description. For the short version, see the [README](../README.md).

- [Install](#install)
- [Claude Code setup](#claude-code-setup)
- [Environment variables](#environment-variables)
- [Scaffolding (`init`)](#scaffolding-init)
- [Cloud setup (`cloud`)](#cloud-setup-cloud)
- [Your own product (`kickoff`)](#your-own-product-kickoff)
- [One use case at a time (`use-case`)](#one-use-case-at-a-time-use-case)
- [Managing `gh-optivem.yaml`](#managing-gh-optivemyaml)
- [Project kind (`kind:`)](#project-kind-kind)
- [Implement a ticket](#implement-a-ticket)
- [Autonomous session (`orchestrate`)](#autonomous-session-orchestrate)
- [Developer Session (`session developer`)](#developer-session-session-developer)
- [Legacy baseline (`characterize`)](#legacy-baseline-characterize)
- [System verbs](#system-verbs)
- [Tests](#tests)
- [Auto-approve](#auto-approve)
- [Cross-repo operations](#cross-repo-operations)
- [Cleanup](#cleanup)
- [Inspecting a past run](#inspecting-a-past-run)
- [Docs site (`docs build`)](#docs-site-docs-build)
- [Diagrams](#diagrams)
- [Trunk-based development helpers](#trunk-based-development-helpers)
- [Methodology assets](#methodology-assets)

## Install

[GitHub CLI](https://cli.github.com/) is required, and you must be logged in:

```bash
gh --version        # install: winget install GitHub.cli / brew install gh / apt install gh
gh auth status      # log in with: gh auth login
```

Then:

```bash
gh extension install optivem/gh-optivem     # install
gh optivem --version                        # verify
gh extension upgrade optivem                # upgrade
gh extension remove optivem                 # uninstall
```

`gh optivem --version` prints the installed version and template on stdout, then on stderr one line on whether it is the latest release:

```text
latest:    yes
latest:    v1.17.0 (run: gh extension upgrade optivem)
latest:    could not check (<why>)
latest:    not checked (development build)
```

The lookup goes through `gh` and gives up after 2 seconds; the command exits 0 in all four cases.

`actionlint` must also be on `PATH` before you run `init` — the `Verify scaffolded workflows` step shells out to it. `go install` writes it to `$(go env GOPATH)/bin` (usually `~/go/bin`) without touching `PATH`, so add that directory yourself:

```bash
go install github.com/rhysd/actionlint/cmd/actionlint@v1
actionlint -version
```

## Claude Code setup

The Claude Code assets (skills, hooks, permission rules) ship as the `optivem` Claude Code plugin, not with `gh optivem`. Add the marketplace, install the plugin, then run `/optivem:setup` in Claude Code:

```bash
claude plugin marketplace add optivem/claude-skills
claude plugin install optivem@claude-skills
```

If an earlier `gh optivem claude setup` ran on your machine, remove what it added:

- the `Bash(*)` and `PowerShell(*)` allow rules in `~/.claude/settings.json` (they allow every shell command; `/optivem:setup` adds only the narrow rules it needs),
- the PowerShell sound hooks (`Stop`, `Notification`) in `~/.claude/settings.json` (the plugin has its own),
- `~/.claude/commands/update-plan.md`.

gh-optivem does not read or write `~/.claude/CLAUDE.md` (it is yours to manage). If your `~/.claude/CLAUDE.md` mentions `/commit`, `/create-issue`, `/fix-bug`, `/solve-issues` or `/issue-triager`, rename them to the `/optivem:` form by hand. Old copies of those commands in `~/.claude/commands/` (`commit`, `create-issue`, `fix-bug`, `solve-issues`, `issue-triager`, `check-actions`, `coordinate-plans`, `create-plan`, `execute-plan`, `explain-plan`, `fix-sonar-warnings`, `refine-plan`, `review-plan`, `sync`) duplicate the plugin skills; remove them by hand.

## Environment variables

Provide these credentials one of two ways:

- **OS environment variables** — set them on your machine the usual way. After setting them, restart your IDE / terminal for the changes to take effect (the env snapshot is taken when the process launches).
- **A portable `.env` file** (no restart needed) — copy [`.env.example`](../.env.example), fill in the values, and drop it at the user-level path `gh optivem` loads at startup:
  - Windows: `%AppData%\gh-optivem\.env`
  - macOS: `~/Library/Application Support/gh-optivem/.env`
  - Linux: `~/.config/gh-optivem/.env` (or `$XDG_CONFIG_HOME/gh-optivem/.env` when that variable is set)
  - Or keep it in a synced folder (Dropbox/OneDrive) and point at it with `GH_OPTIVEM_ENV_FILE=/abs/path/to/.env`.

  Edit the file any time — already-open shells pick up the new values on the next `gh optivem` run, with no terminal restart. A real exported environment variable always wins; the file only fills variables that are currently unset. Your filled-in copy is never committed (`.env` is gitignored; only the `.env.example` template is tracked).

The credentials, either way:

- `DOCKERHUB_USERNAME` — your [Docker Hub](https://hub.docker.com) username.
- `DOCKERHUB_TOKEN` — a [Docker Hub Personal Access Token](https://app.docker.com/settings/personal-access-tokens) (read-only scope is enough).
- `SONAR_TOKEN` — a [SonarCloud token](https://sonarcloud.io/account/security).
- `GHCR_TOKEN` — a [GitHub PAT (classic)](https://github.com/settings/tokens/new?scopes=write:packages,read:packages,delete:packages&description=GHCR_TOKEN%20for%20gh%20optivem) with `write:packages` + `read:packages` + `delete:packages` (the scaffolded cleanup workflow deletes old package versions with it).
- `WORKFLOW_TOKEN` — a [GitHub PAT (classic)](https://github.com/settings/tokens/new?scopes=repo,workflow&description=WORKFLOW_TOKEN%20for%20gh%20optivem) with `repo` + `workflow` scopes.
- `REPO_TOKEN` — a [GitHub PAT (classic)](https://github.com/settings/tokens/new?scopes=repo&description=REPO_TOKEN%20for%20gh%20optivem) with `repo` scope.

The three GitHub PATs (`GHCR_TOKEN`, `WORKFLOW_TOKEN`, `REPO_TOKEN`) back cron-scheduled pipelines (e.g. `acceptance-stage-docker-compose-legacy.yml`, which runs hourly) that keep running indefinitely once scaffolded — when one of these tokens expires, the schedule starts failing silently, with no scaffold-time signal. Put a reminder in your calendar to rotate them, and re-run `gh optivem environment verify` after each rotation; it warns when a classic PAT's expiration is within 30 days, escalating to an urgent "rotate it soon" message inside 14 days that says to regenerate the existing token. A passing line says until when each of the three is valid, and `gh optivem environment setup` asks for, checks and stores the regenerated or new one (see [GitHub tokens](setup.md#github-tokens)).

Pipelines that read these tokens from an organization's GitHub Actions secrets need that copy renewed too:

```bash
gh optivem environment setup --org my-org   # only GHCR_TOKEN and VERIFY_TOKEN, as the organization's secrets
```

It asks for each token once (hidden input; Enter skips), checks them all with GitHub, and saves them only when every one is good. A fine-grained token is refused, because GitHub does not report its scopes: use a classic one. `GHCR_TOKEN` is also saved on this computer; `VERIFY_TOKEN` (scopes `repo`, `workflow` and `delete_repo`) is not, because only pipelines use it. An existing secret keeps its repository visibility; a new one is visible to all repositories. Your `gh` login needs the `admin:org` scope, and `--org` can't be combined with `--lang`. See [The organization's secrets](setup.md#the-organizations-secrets).

These are read from your local environment at scaffold time and then propagated as variables and secrets onto the GitHub repos that `gh optivem init` creates, so the pipelines it generates can pull base images from Docker Hub under the authenticated rate limit (rather than the much lower anonymous one), publish and pull pipeline images to/from GHCR, send analysis to SonarCloud, and dispatch cross-repo workflows — all without you having to set each secret in the GitHub UI afterwards.

Tokens are read from env vars rather than passed as CLI flags so they don't end up in shell history or `ps` output, so a single set persists across `init`, `environment show`/`verify`, and re-runs, and so the local input contract matches how GitHub Actions exposes the same secrets to the generated pipelines.

To see the values `gh optivem` uses (token values masked):

```bash
gh optivem environment show
```

On Windows `environment show`, `environment verify`, `init` and the `implement` preflight all take the three GitHub tokens from the values saved in your user environment, and say so when the terminal has another copy. A saved value that cannot be read is reported with the reason. Without a saved value, and on other systems, they use the process environment.

To live-check each token is also accepted by its provider before scaffolding:

```bash
gh optivem environment verify                                # in a repo: also the toolchains its configs' languages need
gh optivem environment verify --lang typescript,dotnet,java  # check the toolchains of exactly these languages
```

Always checked: the gh CLI (installed and authenticated), `actionlint`, `bash`, `docker`, `claude`, `DOCKERHUB_USERNAME`, and the five tokens. `bash` and `docker` are unconditional rather than gated on the deploy target — every scaffold shells out through bash and runs its system on `docker compose`, whatever the project deploys to. `claude` is presence-only (the CLI exposes no non-interactive sign-in probe) and is the one check with an opt-out: set `GH_OPTIVEM_SKIP_CLAUDE_CHECK=1` on GitHub-hosted runners, which scaffold but never reach `implement`. The skip is logged, so a green verify never hides a silently dropped check.

The per-language toolchain checks (`npm` for typescript, `dotnet`, `java`) follow the languages of the repo's configs: the one `-c` (or `$GH_OPTIVEM_CONFIG`) names, else every `gh-optivem.yaml` and `gh-optivem-*.yaml` in the current directory (every tier's `lang`, and a component config's). `--lang` (comma-separated or repeated; values: `java`, `dotnet`, `typescript`) overrides them, so a CI preflight job can pin one matrix combo. Outside a repo with configs and without `--lang`, only the language-agnostic tools are checked. Each must have the major version the `toolchains:` block of `optivem/greeter`'s `template.yaml` names (read from GitHub at the ref `init` uses by default; a failed read, or a template without the block, fails the check). `init` itself only requires them to be installed. A missing toolchain, or one in another major version, fails the check with its install line for your OS: the `winget` command on Windows (the same package `environment setup` installs), `brew install` on macOS, and the download page.

## Scaffolding (`init`)

```bash
gh optivem init
```

See [how-it-works.md](how-it-works.md) for the phased step list `init` executes and how `--verify-level` selects the verification steps.

Project-stable values — prompted on first run and written to `gh-optivem.yaml` (or passed as flags for non-interactive runs):

- `--owner` — GitHub owner (user or org) for the scaffolded repo(s).
- `--repo` — repo name (or monorepo root name for multi-repo layouts).
- `--system-name` — human-readable system name (e.g. `"Page Turner"`).
- `--repo-strategy` — `monorepo` or `multirepo`.
- `--arch` — system architecture: one the template's `template.yaml` lists (greeter today: `monolith` or `multitier`). (A third architecture, `microservices`, is YAML-authored only — declare it directly in `gh-optivem.yaml` under `system.backend-services:`, not via this flag.)
- Implementation language — which flag applies depends on `--arch`:
  - `--monolith-lang` — system language when `--arch monolith`: one the manifest lists under `languages:` (greeter today: `dotnet`, `java`, or `typescript`).
  - `--backend-lang` — backend language when `--arch multitier`: one the manifest lists under `backend:` (greeter today: `dotnet`, `java`, or `typescript`).
  - `--frontend-lang` — frontend language when `--arch multitier`: the language of a frontend the manifest lists under `frontend:` (greeter's `react` is `typescript`).
- `--test-lang` — system-test language: one the manifest lists under `test-languages:` (greeter today: `dotnet`, `java`, or `typescript`). Independent of the system language(s).
- Supported values — the architectures and languages are read from the template's `template.yaml` at the pinned greeter ref (`--template-ref`), with one GitHub API call, by `init`, `config init` and the interactive prompt alike; gh-optivem keeps no list of its own. A manifest that cannot be read (unresolvable ref, GitHub API unreachable, file missing) or is malformed stops the command with an error naming `optivem/greeter@<ref>:template.yaml`.
- `--project-url` — repository URL whose issues are tracked (native issue statuses), `https://github.com/<owner>/<repo>`. When omitted, `init` writes the scaffolded repository's URL into `gh-optivem.yaml`. `init` creates no Projects board.
- `--license` — GitHub license key (not an SPDX id): `0bsd`, `agpl-3.0`, `apache-2.0`, `bsd-2-clause`, `bsd-3-clause`, `bsl-1.0`, `cc0-1.0`, `epl-2.0`, `gpl-2.0`, `gpl-3.0`, `lgpl-2.1`, `lgpl-3.0`, `mit` (default), `mit-0`, `mpl-2.0`, or `unlicense`. That is every key the GitHub licenses API offers, plus `mit-0` and `0bsd`. Drives the scaffolded `LICENSE` file, the README badge, and the `license` field of every scaffolded `package.json`. The texts are bundled with the extension, so generation needs no network access.
- `--copyright-holder` — name written into the `LICENSE` copyright notice (optional; defaults to `--owner`). Applies only to the licenses whose notice is inline (`mit`, `mit-0`, `bsd-2-clause`, `bsd-3-clause`, `0bsd`); every other license (Apache, the GNU family, MPL, EPL, BSL, CC0, the Unlicense) ships verbatim.
- `--branching-strategy` — how the team works: `trunk-based` (default), `scaled-trunk-based` or `feature-branching`; the interactive prompt asks for it. It is not written to `gh-optivem.yaml` but to `.claude/optivem.json` (`branchingStrategy`, the setting `commit` and `sync` read) in every scaffolded repo; a value already there is kept. A trunk-based project in a public repo also gets a GitHub ruleset that refuses the creation of every branch except the default one. A private repo gets none (GitHub's free plan has rulesets only for public repos), and `init` says so. A ruleset that cannot be created stops `init`.
- Tier paths — `--system-path`, `--system-test-path`, `--backend-path`, `--frontend-path`. Repo-relative paths to the corresponding tier. Pass these only to point the YAML at a non-flat existing repo; the flat scaffold layout `init` itself produces is the default.

Per-invocation flags — not written to `gh-optivem.yaml`; pass them on each `init` run:

- `--verify-level` — `none`, `local`, `commit`, `acceptance`, `qa`, or `release` (default `release`). Each level runs every step up to and including its named stage. The QA and production stages deploy to Google Cloud Run, so `qa` and `release` verify them only when the repo already has the GCP variables `setup-gcp.sh` sets (`GCP_PROJECT_ID`, `GCP_REGION`, `GCP_WORKLOAD_IDENTITY_PROVIDER`, `GCP_SERVICE_ACCOUNT`, `SYSTEM_NAME`). A fresh scaffold has none, so verification stops after the Docker acceptance gates and logs that QA/prod/cloud acceptance need cloud setup (see the scaffolded README's "Cloud setup" section).
- `--include-legacy` — include the legacy suites in runs (local tests, acceptance stage) and in the scaffolded output. Off by default: a new project gets the end architecture only, with no `gh-optivem.legacy.yaml`, no `system-test/tests.legacy.yaml` or legacy test sources, and no `acceptance-stage-docker-compose-legacy.yml` workflow or README badge. Pass it to start from legacy and transform it step by step, as in the course.
- `--no-legacy` — deprecated no-op (prints a warning): legacy is off by default. Combining it with `--include-legacy` is an error.
- `--no-local-tests` — skip the local-test verification step.
- `--no-local-sonar` — skip the local SonarCloud scan step.
- `--no-project` — no-op retained for backward compatibility; `init` no longer creates a Projects board.
- `--no-atdd` — no-op retained for backward compatibility; ATDD assets ship embedded in the binary (see [Methodology assets](#methodology-assets)), not installed per-repo.
- `--template-ref` — pin `optivem/greeter`, the template `init` copies and renames, to a specific ref (tag, SHA, or branch). Default: latest `meta-v*` release.
- `--workdir` — working directory for local clones (default: temp dir).
- `--keep-local` — keep the local scaffolded clone dir on success instead of deleting it.
- `--report-bug` — on failure, auto-create a GitHub issue in `optivem/gh-optivem` with scaffold config. Off by default.
- `--overwrite` — opt in to scaffolding into repositories that already exist. Existing repos and remote resources are reused (not recreated), NEW files are added, and clashing files are replaced. Without it, `init` fails if any target repo exists. `init` prints a preview (NEW / OVERWRITE / KEPT files; remote create / reuse / differs) and asks for confirmation, then pushes directly to the default branch (must be `main`). A re-run on an already-adopted repo is a no-op.
- `--dry-run` — with `--overwrite`: print the preview and exit 0 before anything is written. Requires every target repo to already exist. Add `--verbose` for full per-file diffs.
- `--yes` / `-y` — skip interactive confirmations (bug-report confirmation, the `--overwrite` preview prompt). Does not imply `--overwrite` and still prints the preview. Without `--yes`, a non-interactive `--overwrite` run fails. Expected for CI/unattended runs.
- `--log-file` — override path for the plain-text log mirror (default: `$TEMP/gh-optivem-<timestamp>.log`; always written).
- `--verbose` / `-v` — enable debug output (retry/wait chatter, diagnostics).
- `--quiet` / `-q` — suppress info-level output (warnings and errors still shown).
- `--json` — print the final summary as one JSON object on stdout instead of the summary table, and send everything else (banner, step output, success message) to stderr, so `gh optivem init ... --json | jq` works without `2>/dev/null`. Keys: `system`, `repository`, `actions`, `backend_repo`, `frontend_repo`, `system_repo` (the per-tier repo URLs, empty when the layout has none), `errors`, `duration_seconds`, `pipeline_bug_workflows` (the URL of each repo's `pipeline-bug.yml`). If `init` stops before the summary (`--dry-run`, a declined preview, a fatal error), stdout carries one object `{"error": "..."}` instead (plus `system` and `repository` when known), so `| jq` never gets empty input; `--dry-run` still exits 0. stderr keeps colour when it is a terminal. The keys are a contract and only change additively.

### A red pipeline files a Bug

`init` writes `.github/workflows/pipeline-bug.yml` in every scaffolded repo that has a pipeline, and creates the `P0` and `flaky` labels there. When one of the repo's workflows fails on the default branch or on a pushed tag, it files a P0 Bug in that repo; a repeat failure comments on it, and the first green run closes it (labelled `flaky` when no commit referenced it). In an organization's repo the Bug also gets the native issue type Bug; a personal account's repo has no issue types, so there it gets none. It watches the workflows by name, so add a new or renamed one to its `workflows:` list. The summary at the end of `init` names the file.

### Where `gh-optivem.yaml` lands

- **Default path** (no `--config`, no `$GH_OPTIVEM_CONFIG`): `gh optivem init` writes `gh-optivem.yaml` only inside the scaffolded repo on GitHub. Nothing is materialized in the current working directory.
- **Explicit path** (`--config /some/path.yaml` or `$GH_OPTIVEM_CONFIG=/some/path.yaml`): `init` writes/updates the YAML at the path you named, and the scaffolded repo still gets its own copy (rendered with the auto-created Project URL).
- **Pre-existing `<CWD>/gh-optivem.yaml`**: respected as operator-authored input. Loaded and used as-is; the scaffolded repo still gets its own rendered copy.

## Cloud setup (`cloud`)

`gh optivem cloud setup`, `cloud teardown` and `cloud domains` set up and remove a system's Google Cloud environment (Cloud Run, Neon, the repo's GCP variables) the cloud acceptance, QA and production stages deploy to. They run shop's `setup-gcp.sh`, `teardown-gcp.sh` and `setup-custom-domains.sh`, which gh-optivem bundles, so a scaffold carries no copy of them (`init` writes no cloud scripts and no `terraform/`).

```bash
gh optivem cloud setup                          # asks which system; add --yes to apply changing plans without asking
gh optivem cloud setup --system shop --yes      # for scripts: no question about the system
FLAVORS=multitier-java gh optivem cloud setup   # environment variables reach the script
gh optivem cloud setup --env qa                 # arguments after the command go to the script
ACC_DOMAIN=bookshop-acc.example.com gh optivem cloud domains
gh optivem cloud teardown
gh optivem cloud teardown-all                   # dry run: every GCP and Neon project of the account that --execute would delete
gh optivem cloud view-all                       # read-only: every GCP and Neon project of the account
```

Each run extracts the bundle to a fresh temp folder, runs the script with the system's repo (`view-all`, `teardown-all`: the current repo) as working directory and `CLOUD_REPO_ROOT` (so it reads that repo's `cloud.yaml` and local hooks), and deletes the folder; Terraform state is remote. With a `gh-optivem.yaml`, its architecture and language name the repo's Cloud Run services in the scripts' hints and in `domains`. A plain `go build` bundles nothing: install a release, or build with `scripts/install.sh`, which bundles the files from the latest `meta-v*` tag of optivem/shop. The step-by-step guide is [cloud-setup.md](cloud-setup.md).

**Selecting the system.** `cloud setup`, `cloud teardown` and `cloud domains` ask which system to work on every time, before anything is created or deleted, with nothing preselected: an empty answer stops the command. The list holds the workspace repos that have a `cloud.yaml` (the workspace file found through `$GH_OPTIVEM_WORKSPACE` or above the current folder); without a workspace, only the current repo. `--system <name>` (the repo's folder name) answers instead. With no terminal and no `--system` the command stops with an error, and `--yes` does not skip the choice. The chosen repo is used whatever the current folder is (its `cloud.yaml`, `gh-optivem.yaml`, local hooks, Terraform state and GitHub variables), and its name is shown before the run goes on. Variables that would override the choice stop the run (see [cloud-setup.md](cloud-setup.md)).

`gh optivem cloud settings` is the `cloud.yaml` reader the pipelines use (the repo's `cloud-settings` and `detect-keycloak` actions): it reads one environment's settings with the same reader, defaults and errors as `cloud setup`, and prints one `name=value` line per setting (`system`, `file-present`, `database-provider`, `database-region`, `auth-provider`, `auth-domain`, `has-keycloak`, `kill-switch-amount`, `gcp-region`, `memory`, `cpu`, `min-instances`). In a GitHub Actions step the same lines are appended to `$GITHUB_OUTPUT`, so they are the step's outputs. Without `cloud.yaml` every setting is its default; an invalid file exits non-zero with the reason.

```bash
gh optivem cloud settings --env qa                       # the qa section over defaults
gh optivem cloud settings --env acceptance --path app    # cloud.yaml in another checkout
```

## Your own product (`kickoff`)

`init` leaves a repo that runs green on the greeter sample. `gh optivem kickoff` is the next step for a user building their own product, or for the one of an existing system: description, system context, use case diagram and, when you want one, a full clickable prototype, all before any code. The use cases come before the screens: a use case is a goal, and a screen is only one way to reach it. It is one command that you run repeatedly; it reads what is already done and continues at the next phase, and each phase ends at a checkpoint where you review and approve. Once you approve the diagram it asks whether to make a full prototype; without one kickoff is complete. At the end it names the first use case to go on with: use cases and stories are written [one use case at a time](#one-use-case-at-a-time-use-case).

| Phase | What happens | Output |
|---|---|---|
| `description` | You answer four questions, on the page or in the terminal (see below). Or give it as one text with `--description` or `--description-file`, which also accepts a raw idea transcript (a voice note or a meeting), up to 20000 characters. | `docs/product.md` |
| `system-context` | An agent lists, from the description, who uses the product and which external systems it exchanges data with, with one line on each. Systems that people use by hand, or that the product only links to, are left out. It starts from the users in the description, and names each one it added or left out, with the reason. Kickoff draws the system context diagram (C4 level 1) from the two lists, in the same file: the product as one box with its name ("The system" when the description is one text), its users and the external systems, and nothing of its inside. | `system-context.md` in `use-cases-path` (default `docs/use-cases/system-context.md`) |
| `use-case-diagram` | An agent writes only the list of use cases, from the description and the system context, without mockups: for each its number and title, its area of the product such as Orders or Customers, the users who start it and the external systems it needs. Kickoff draws one use case diagram per area from that list and the system context, in the same file, with the external systems as secondary actors. The numbers `UC-NNN` go through the whole product. | `use-cases.md` in `use-cases-path` (default `docs/use-cases/use-cases.md`) |
| `prototype` (optional) | A full prototype has every screen, before any use case is worked out, for example to show a client the whole product early. Kickoff asks about it after you approve the use case diagram (see below). An agent builds a dynamic HTML prototype from the approved use cases (plain HTML, CSS and JavaScript, no server): forms save, lists and statuses update, and you can switch between the actors. `index.html` starts the product as each actor; `screens.html` lists every screen, including edge and empty states. Each screen exists once, and `use-cases.json` lists the approved use cases per kind of user with their routes through the screens (see below). You give feedback in plain language until you approve. With `--mockups <dir>` the agent builds on your mockups instead of inventing its own layout (see below). The parts that repeat across screens (menu, header, footer, the "Prototype only" bar) and repeated behaviour are written once, in `prototype.js`, so a comment on them is one small edit for all screens; the agent does the same with your own files when it builds on them or changes them. All screens use one shared style in `style.css`, and the agent compares them and fixes inconsistencies before each review. It is a throwaway prototype to agree on the screens, not the start of the product; the real UI is built later by the ATDD agents in the scaffolded frontend tech. | `docs/prototype/` |

**The questions of the description:**

| Question | Required | |
|---|---|---|
| Product name | yes | Filled in with `system-name` from `gh-optivem.yaml`. Another name is saved only in `docs/product.md`; `system-name` stays. |
| What is it, and what problem does it solve? | yes | |
| Who uses it, and what do they want to achieve? | at least one user | Each kind of user has a name and an informal goal. It asks for goals, not for use cases. |
| What is out of scope? | no | |

- The answers are saved as readable text in `docs/product.md`: the name as the title, a heading per question, and a line such as `- **Customer**: finds a book` per user. "Change the description" on the page shows them in the same fields.
- A required answer that is missing is named, and the description can't be approved without it.
- `--description` and `--description-file` take free text and skip the questions. The page shows such a text as one text, also a `docs/product.md` you wrote or edited yourself with something that belongs to no question.

**New product or existing system?** Kickoff asks this before anything else, until you answer it once, also when `docs/product.md` is there already. It keeps the answer as `existing-system` in `gh-optivem-progress.yaml`. Every step, check and approval is the same for both. For an existing system, only the first drafts come from somewhere else: the code of each `system` tier in `gh-optivem.yaml`. In a multi-repo project that is read in the clones beside this one, `../<repo-name>`, and never changed. When a folder is missing, kickoff stops before an agent runs and names the folder and the fix.

- `--existing-system` answers the question from the start, and `--existing-system=false` says that it is a new product. Either one also changes an earlier answer; drafts that are there already stay as they are. Without a terminal and without the option, kickoff takes it as a new product, says so and remembers that. When there are use cases already, it stops instead and asks for one of the two options.
- **Description**: an agent drafts the product name, what it is and its users from the code. Kickoff then asks you what the code can't tell: why it exists (required) and what is out of scope (optional). On the page you can correct the draft in the same form. `docs/product.md` is written only after your answers; until then the draft is in `.gh-optivem/kickoff/description-draft.md`, also after a stop. Without a terminal, kickoff stops there: add both answers to that file and give it with `--description-file`. A description you give with `--description` or `--description-file` is used as it is, and no agent drafts one.
- **System context, use cases and narratives**: the same agents as for a new product read the code too, and describe what the system does today. `gh optivem use-case` drafts the short and the final narrative from the code. The final one ends with `## Suspicious behaviour` (what looks wrong in the code, and why) and `## External System Contract Criteria` (what the external systems it calls answer), each only when there is something for it. When a use case changes no screen, which is the usual case for a system that is there already, its mockup is skipped.
- **Use cases that are there already**, in `use-cases.md` or as a narrative `UC-NNN-<slug>.md`, are noted with your answer, under `existing-use-cases` in the progress file. The page marks them as "Existing" in the list and on the left, and the terminal names them. A `use-cases.md` written by hand is completed by the agent once, in the format of kickoff.
  - A use case is read from a table row, a heading, a list item, a line of its own or a diagram, also in bold or as a link, when it starts with its number: `UC-003 Place Order`. When the file names a number without a title that can be read, or with two titles, kickoff stops before an agent runs and names them. It never keeps only some of them.
  - Priorities are read from a `Priority` column and the section `## Use case priorities`, dependencies from a `Depends on` (`Dependencies`, `Needs`) column and the section `## Use case dependencies`. The agent writes them in those two sections, which stay below the diagrams. Kickoff names each priority or dependency line it can't read.
  - They keep their number, title, priority and dependencies. A run of the agent that changes or drops one is refused: kickoff names the use case and what changed, puts the file back as it was, and keeps what the agent wrote in `.gh-optivem/kickoff/use-cases-refused-*.md`. After a run that failed it always does that, because the file can be half of it. After a run that was cut off, the next start of kickoff puts the file back. A change by hand stops the approval in the same way. To change one on purpose, change it under `existing-use-cases` first.
  - A new use case gets a number after the last one that was there; a run that gives it a lower one is refused too.
  - Other sections and text of the file stay as they are, at its end. Columns that kickoff's list doesn't have, such as `Entry points`, are not kept: kickoff names them before the approval.

**The full prototype is your choice.** After you approve the use case diagram, kickoff asks "Make a full prototype of every screen?".

- **Yes**: the `prototype` phase starts, with its own approval.
- **No**: kickoff is complete. The choice is recorded in `gh-optivem-progress.yaml` and committed, `--status` shows `[-] prototype (left out)`, and the page leaves the step out. To add one later, run `gh optivem kickoff --redo prototype`, or choose "Add a full prototype" in the menu of the page.
- When you approve the diagram again after you left the prototype out, kickoff asks again, because the use cases can be others now.
- Without a terminal nothing is asked and none is made: use `--redo prototype` or `--mockups` to choose one.
- A stop at the question about your own mockups, before anything is made, takes the yes back.

Your own mockups: `gh optivem kickoff --description-file idea.txt --mockups ./mockups` copies the folder or `.zip` file (images: png, jpg, gif, webp, svg; or HTML) to `docs/prototype/` before the first phase, and chooses the full prototype. Without `--mockups`, kickoff asks about your own mockups when you choose a full prototype and there is none yet. The agents of the system context and the use cases don't read them. The `prototype` phase builds on your mockups (reproducing each screen, then adding the linked screens and the edge and empty states they lack). The copy is committed with the approval of the prototype, so later runs (feedback, `--redo`) use it without the flag. To use your mockups exactly as they are, answer so at the question or add `--mockups-as-is`: no agent changes them, and one only [looks for their use cases](#the-use-cases-of-your-own-mockups) before you approve them. Passing different `--mockups` when `docs/prototype/` already holds files is refused: edit that folder directly, or start from scratch (below). The folder or zip must hold at least one image or HTML file. A zip whose files all sit in one top folder is unpacked without that folder, and system files (`__MACOSX`, `.DS_Store`) are skipped. A zip that is damaged, password-protected, larger than 500 MB or 10000 files when unpacked, or that holds a path outside the folder is refused, as is a folder or zip that holds a link, and nothing is changed.

<a id="the-use-cases-of-your-own-mockups"></a>**The use cases of your own mockups**: when you use your mockups exactly as they are, an agent reads them at the start of the `prototype` phase, once the use case diagram is approved, and recognizes the use cases of each kind of user, with their screens. You don't have to ask for it. It works with HTML and with images, and takes the names of the users from the system context and the titles from the use case list.

- It writes only `docs/prototype/use-cases.json`. Your files stay byte for byte the same: kickoff compares every file in `docs/prototype/` before and after the agent. When the agent changed, added or removed any other file, kickoff refuses the list, names the file and puts your files back; what was in their place is kept in a `mockups-changed-` folder in `.gh-optivem/kickoff/`. If they can't be put back, or the search was cut off, the copy from before the agent stays in `.gh-optivem/kickoff/mockups-before/`, and the next `gh optivem kickoff` puts them back before it does anything else. When that copy itself is damaged, kickoff names the files and stops without changing anything.
- On the review page you follow the use cases as for a prototype the agent made. A click on a part that has an `id` in the HTML is marked in yellow; one on a part without an `id`, or on an image, is only named in words, and kickoff adds no ids to your files. A screen that does not exist is still reported.
- Screens that belong to no use case are listed under "In no use case" on the page, and named in the terminal.
- When the agent fails or recognizes no use case, kickoff says why. The plain list of screens stays, and you can approve the mockups without a list. The agent doesn't run again by itself. To try again, press **Try again** on the page or answer `r` at the question in the terminal; without a terminal, give the same `--mockups` with `--mockups-as-is` again. You can look again after a search that worked, too: when the new one fails, the earlier list stays.
- The list is approved and committed with the prototype, never with an earlier step.
- When your mockups already hold a `use-cases.json`, kickoff uses that one and runs no agent.

Starting the prototype again: `gh optivem kickoff --redo prototype --from-scratch` lists every file in `docs/prototype/`, your own included, marks the ones git can't restore, asks before it deletes them, and then asks about your own mockups, so you can switch between a generated prototype and your own mockups at any time. With `--mockups` (and `--mockups-as-is`) that question is already answered. A wrong folder or zip is reported before anything is deleted, and answering no changes nothing. If a listed file changes or a new one appears while you answer, nothing is deleted either: kickoff shows the new list and asks again. The description, the system context and the use case diagram stay approved; only the prototype needs your approval again. Use cases you already wrote are left as they are, and approved ones stay approved. Story tickets are not touched. Without a terminal nothing is asked, and the deletion needs `--yes`. `--redo prototype` alone improves the prototype you have.

A diagram an earlier version left at `docs/use-cases.md` is moved to `use-cases.md` in `use-cases-path` on the next `kickoff` run (with `git mv` when tracked); its approval is kept.

```bash
gh optivem kickoff --description "An online shop for a small bookstore: customers browse books and place orders, the owner manages prices and stock."
gh optivem kickoff --existing-system    # draft from the code of the system you have, and keep its use cases
gh optivem kickoff                      # resume at the next phase, on the review page in the browser; once every step is approved, look at them or change them
gh optivem kickoff --no-ui              # review and approve in the terminal
gh optivem kickoff --approve            # approve the phase waiting at its checkpoint (no terminal needed)
gh optivem kickoff --no-commit          # record approvals, but commit nothing in this run
gh optivem kickoff --feedback "show the stock on the book page"
gh optivem kickoff --redo use-case-diagram  # reopen an approval phase; later approvals are dropped
gh optivem kickoff --redo prototype        # reopen the full prototype, or add one that was left out
gh optivem kickoff --redo prototype --from-scratch   # delete the prototype and start again, or switch to your own
gh optivem kickoff --redo prototype --from-scratch --yes --mockups mine.zip --mockups-as-is   # the same without a terminal
gh optivem kickoff --status             # show progress from the local files
```

- **Progress is derived from the files**: the description, the system context, the diagram and the prototype exist. Only what you start from with the use cases that were there, the choice about the full prototype and the approvals (system context, use case diagram, prototype, and each use case of the [`use-case`](#one-use-case-at-a-time-use-case) command) are stored, in the committed `gh-optivem-progress.yaml` at the repo root, each approval with who approved, when, and a SHA-256 fingerprint of the approved content.
- **The progress ticket**: in a project with a GitHub tracker, one ticket shows the four steps and whether each is done, in progress, waiting for approval or not started, and whether the full prototype is left out. It is in the repo the stories go to.
  - It is created when the first step starts, updated at each step, approval and start-over, closed when kickoff is complete, and reopened when you go back to a step after that. A kickoff that was already done before this feature gets none.
  - Its number is kept as `progress-ticket` in `gh-optivem-progress.yaml` and committed with the next step you approve, so another computer goes on with the same ticket. If the number was never saved, kickoff finds the ticket by a hidden marker in its text before it creates one. When the ticket was deleted, kickoff creates one replacement and says so, except when every step is approved.
  - It only shows the progress. Editing, closing or deleting it changes nothing in kickoff, and the next update writes over an edit. A failed update is reported with the ticket and the cause; kickoff goes on and tries again at the next step.
  - It has no label, type or status, so it does not count as a story: not for `remove-sample`, `use-case stories` or the tickets that are ready to implement.
  - In a project without a GitHub tracker there is no such ticket, and one line in the terminal says so.
- **Each approved step is committed on its own**: the description, the system context, the use case diagram and the prototype. Kickoff lists the files before you answer (a folder with many files as one line with its count), and one answer approves and commits: only those files, whatever else is changed or staged, and never pushes. Output you have not approved is never committed. If git ignores a file of the step, a fresh clone would miss it, so nothing is approved or committed: kickoff names the file, and you change the ignore rule. Without a terminal, a description passed with a flag is committed as given; other uncommitted changes to `docs/product.md` stop the run until you approve them with `--approve`.
- **Answers at a checkpoint**: the question lists the choices. `y` or `yes` (any letter case) approves and commits, any text is feedback for the agent, and Enter stops until the next run. A bare `ok`, `okay`, `n` or `no`, or one of these or `yes` with only punctuation after it, is not understood: kickoff asks again and starts no agent. The description takes no feedback, because no agent writes it.
- **Feedback on the prototype continues the same Claude session**, also after you stopped kickoff and started it again, so a round is quicker: the agent already knows the screens, and gets only your feedback and the names of the prototype files changed since its last round. When `docs/product.md` changed since then, it is also told to read it again. The session's id is kept in `.gh-optivem/kickoff/` on this computer and is never committed. When the session can't be continued (another computer, or a session that was removed), kickoff says so and starts a new one with the full instructions and your feedback. Any other failure of the agent is shown as a failure. `--redo prototype` without feedback, and starting the prototype again, begin a new session.
- **`--no-commit`** records the approvals of that run but commits nothing, and names the files left to commit after each approval. It works on a terminal, with `--approve` and without a terminal. An approved description is then recorded in `gh-optivem-progress.yaml` too, so it is not asked about again until you change it. A later run without `--no-commit` lists the approved files still waiting together with the new ones, and commits them with the next approval; when no approval is left, it names them for you to commit.
- **Page or terminal**: on a terminal, `gh optivem kickoff` opens the review page in your browser. `--no-ui` asks the same questions in the terminal. Without a terminal, and with `--approve`, `--status` or `--feedback`, no page opens.
  - **When the browser can't open**, or has not loaded the page within 10 seconds (e.g. in a remote session), kickoff says why and goes on in the terminal at the same step.
  - **`--ui`** opens the page also with `--feedback` or without a terminal, and when no browser opens it prints the address and waits for you to open it. It can't be combined with `--no-ui`, `--approve` or `--status`.
- **The review page** is a local page with the same checkpoints. The questions about the full prototype, your own mockups and the deletion of `--from-scratch` are asked there too, and the terminal asks nothing. If the files change after the page showed them, it shows the new version before it accepts an approval. At the diagram it also names the use cases that are already written. When kickoff is complete it shows the command for the first use case, and stays open until you choose "Close kickoff" in the menu. The page lives as long as the command: closing the page doesn't stop it (open the printed address again), and after Ctrl+C the next `gh optivem kickoff` continues at the same step.
- **The layout of the page** is the same at every step. At the top are the steps (the full prototype only when you chose it) and the menu "Stop or start again". On the left is what there is to look at, in the middle the content with "Approve" above it, on the right the chat with the agent, and at the bottom a status bar with the project, the git branch and the agent's status. In a normal desktop window only these panels scroll, never the whole page. Drag the edge of the chat, or use the arrow keys on it, to make the chat wider. Everything also works with the keyboard, and an update by the agent leaves the text you are typing alone. The browser tab's title starts with "(!)" when it is your turn.
  - **At the description** you change the answers in their fields in the middle, or the text when it is one text. There is no chat, because no agent works on it.
  - **At the system context** the diagram comes first, then the users and the external systems, all below each other, because you approve them together. The menu on the left goes to each of the three. A click on a part of the diagram or an entry of a list adds it to your message.
  - **At the prototype** the list on the left names the pages by their `<title>`, or by file name for images and pages without a title. It is grouped by kind of user, read from the comments the prototype agent writes at the top of a page (`<!-- actor: Customer -->`). A page that names several is listed under the first, and pages that name none, such as `index.html` and `screens.html`, are in the first group, "General". "Open in its own tab" shows the prototype without the page around it.
  - **At the use case diagram** the list on the left names the areas with their use cases, and under "Lists" all use cases with their users and external systems, the users (primary actors) and the external systems (secondary actors) of the system context, each with its use cases. One area or list is shown at a time. A click on a use case shows the diagram of its area, with the use case marked and attached to your message. A message with nothing attached is about the area you see, or at "All use cases" about the whole diagram.
  - **Following a use case**: when the prototype comes with a list of use cases, the left lists each kind of user with their use cases, and the switch "Use cases / Screens" shows the pages instead. Choosing a use case opens its first screen, switches to "Try it" and shows its screens above the prototype. The next thing to click is marked in yellow in the prototype and named in words above it. A form can refuse a click, so the last click of a screen counts when the next screen opens. At the end the page asks whether anything is missing. You can leave the route at any time: click elsewhere, choose another use case or press "Leave the use case"; a click on one of its screens goes back to it. "+ Add a use case" under a kind of user starts a message to the agent, which you finish and send.
- **The use cases of the prototype** are in `docs/prototype/use-cases.json`, which the prototype agent writes and keeps up to date: per kind of user (`actors`) the use cases, and per use case its `route`, the screens and the `clicks` on each (the `id` of the element and its label). The titles are those of the approved use case list. The file is approved and committed with the prototype. Kickoff checks every route. A screen or an element that is missing, or a screen with nothing to click that leads on, is named on the page and in the terminal, and the agent is told in its next round. When the agent leaves no such file, or one that can't be read, its run fails with that reason. Until the list is there again the prototype can't be approved: `--approve` is refused, and the next `gh optivem kickoff` runs the agent to write it. An element that a page's script makes is not found: the route then names the element in the HTML that holds it. For your own mockups used exactly as they are, see [below](#the-use-cases-of-your-own-mockups).
- **How far each use case is on the page**: in a project with a GitHub tracker, the list of use cases at the prototype and at the diagram shows the state of each, with "N of M use cases done" above it, counted over the use cases of the diagram. The state comes from the story tickets (the issues with the label `kickoff` that name a criterion of the use case):
  - **No stories yet**: it has no story ticket. While no use case has one, the page shows no states and no count; both appear with the first story ticket. That the tickets can't be read, or that a state is unclear, is always shown.
  - **Stories**: its stories are written, and none is started: each is open, at most at the status Acceptance Criteria Approved.
  - **Building**: a story is started or done, but not all are, or its file still has a criterion that no story covers.
  - **Done**: every story is closed. A story closed as "not planned" or as a duplicate does not count. When you follow a done use case through the prototype, the page says that the prototype was the plan and the real product may look different by now.
  - **The version** stands before the state when the use case has one (see [Versions of a use case](#versions-of-a-use-case)), for example "V1 done" or "V2 building". The state is then about the last version. A version whose epic is closed is done, also when the use case has a new criterion since. A use case with a V2 stays in the count of done use cases when an earlier version was built; one closed as "not planned" does not count.
  - The prototype's use cases have no number, so they are found in the diagram by their title. One whose title is not in the diagram, or is there or in the prototype more than once, shows no state. A use case whose stories have an unclear status shows none either, and the page says why.
  - The tickets are read when the page is loaded, when a step is opened and when the diagram gets its first use cases, at most once a minute. When they can't be read, the page shows the reason and no state, and tries again the next time.
- **Opening a finished kickoff**: once every step is approved, `gh optivem kickoff` opens the page with all steps to look at. No agent runs and no file changes until you ask for a change there. In the terminal it only says that kickoff is done and what comes next.
- **Opening and changing an earlier step on the page**: click a step at the top to open it, at every point, also while an agent works. The button beside "Approved" goes back.
  - **At the system context, the diagram or the prototype** send a message in the chat, **at the description** edit the text and press "Change the description". The page first says which steps have to be approved again, and changes nothing before you confirm. Then the step and every later one are reopened. A change waits until the agent is done and an open question is answered. When the files of an earlier step changed on disk after you approved it, the page names that step and sends nothing: that step needs your approval first.
  - **After a changed description, system context or use case diagram** the later steps come back as they are and need your approval again: no agent runs by itself, so ask for a change where they no longer fit.
  - Use cases you already wrote and their approvals stay as they are.
- **"Redo everything" on the page** goes back to the description. It is in the menu "Stop or start again" at the system context, the diagram, the prototype and when every step is approved. It lists what it deletes (the system context, every file in `docs/prototype/`, the use case diagram, and your messages to the agent), marks the files git can't restore, and asks. "No" or "Go back, change nothing" changes nothing, and when the files change while you answer, it shows the new list and asks again. The description stays, to be edited and approved again; the use cases already written and their approvals are not touched, and the new diagram takes their numbers. `gh-optivem-progress.yaml` records that the description is open, so a later run goes on there.
- **"Approve" on the page** opens a popup with the files the approval commits, and approves only after you confirm there. Nothing is pushed. With `--no-commit` it says that nothing is committed. You can't approve while the agent works, while a message was not worked on, or while text you did not send is in the chat's box.
- **"Ignore them and approve" on the page** is beside "Approve" when the agent did not work on some of your messages, e.g. because it failed. The same place lists those messages, and a click on one scrolls the chat to it. The button asks with the same popup, then approves without them: the agent never gets them. Until the step is approved, e.g. when the commit fails, they stay in the chat, marked as ignored, and can still be sent again. A message you stopped does not count, and one the agent is working on can't be ignored.
- **The history of a step on the page**: click the step you are at, or the one you opened, at the top of the page to see what happened there in this run, with the times: when its agent started and finished, your messages, approvals, commits (also those of "Commit and stop"), errors, and at the prototype what "Start the prototype again" deleted. Click it again, or press Esc, also in the prototype, to close it. For a step approved in an earlier run it shows who approved it and when, as the progress file records it (a committed description is approved by its commit, which the file does not record). What belongs to no step, such as approved files that are still not committed when everything is done, is shown on the page itself.
- **The chat on the page** works like Claude in an editor, at the system context, the prototype and the use case diagram. Enter or the round arrow sends the message straight to the agent, and Shift+Enter starts a new line.
  - **Speaking a message**: click into the message box and start your computer's own dictation, which types what you say into the box. A tip under the box says how: Win+H on Windows, the dictation key on a Mac, and on any other system no key. The page has no microphone button, records nothing and never asks for the microphone. Your computer's dictation, not kickoff, decides where the audio goes: it may be sent to the maker of the system.
  - **What a message is about**: click a part of the prototype or of the diagram (a use case, an actor, a table row or a list item) to attach it, and Ctrl+click to attach more. The parts are shown above the text and can be removed there. Without a part, the message is about the whole page. With the keyboard, go through a prototype's parts with the arrow keys and attach one with Enter; the parts of the diagram are reached with Tab.
  - **"Try it" and "Point at it"** above a prototype, or Ctrl+I, switch what a click in it does: use the prototype as a real user would, or point at a part. On an image, a click points at a place.
  - **While the agent works** you can look around and send more messages. The agent reads them between two steps of its work. The page says "The agent has it" only when the run started with the message, or when Claude reported that it read it; until then the message is "Waiting for the agent" and can be taken back, which puts its text back in the box. What still waits when the run ends goes into the next run, all together, which starts by itself.
  - **The agent's steps**: the agent names the steps of its work when it begins. The chat shows them, which are done ("Step 2 of 4", with a bar) and the time spent. When it names none, the chat shows that it works and the time spent. There is no remaining time, because nobody can predict it. After the run the chat still shows how long it took, and for a stopped or failed run also at which step it stopped.
  - **Stopping**: Esc, or the round button while the box is empty, stops the agent. What it changed so far stays. The messages it had read are marked as stopped: send one again, take it back, or leave it, because a stopped message does not keep you from approving. The messages that still waited go to the agent next, in the order they were sent, in a run that starts by itself. When none waits, the agent stays stopped until you send something.
  - **"Stop and send"**, beside the round arrow while the agent works, stops what the agent is doing and gives it your new message first, before the ones that wait.
  - **When it is done** the prototype is loaded again on the same page and at the same scroll position. If that page is gone, the first page opens and the review page says so. Each message shows the agent's short reply, or why there is none. In the prototype a small sign marks where the last message and the unfinished ones point.
  - **When it fails**, e.g. at a usage limit, the chat shows the agent's own message and "Try again", which runs it again with the same messages. Sending another message does the same, with that message added.
  - **Where the messages are kept**: in `gh-optivem-chat.json` in the root of the repo, with the replies, so they survive a reload of the page and a restart of the command. kickoff commits this file only with "Commit and stop". Approving a step removes the messages about it, and the file, in the commit of the approval, when none are left; messages about the other step stay. Starting the prototype again removes the file. It is the only copy: if something else changes it while the page is open, such as `git pull`, the page shows the new content before it accepts anything. A file kickoff can't read stops the command with its name. If an agent changes it, the run fails, your messages are put back, and what the agent wrote is moved to `.gh-optivem/kickoff/chat-aside.json`. The agent writes its replies to `.gh-optivem/kickoff/replies.json`, the only file outside its own output it may write; git ignores that folder.
- **"Start the prototype again" on the page** does what `--redo prototype --from-scratch` does, without leaving the page. It is in the menu "Stop or start again" at the prototype and when every step is approved, so it also works after the prototype was approved and committed. When the prototype was left out, the menu has "Add a full prototype" in its place. It lists the files it will delete, with your messages to the agent, marks the ones git can't restore, and asks. Then it asks whether you have mockups of your own, and whether to use them as they are. "No" to the deletion, or "Go back, change nothing" at any question, returns to the step you were at with nothing changed. The deletion is part of the commit of the next approval. While an agent works it is not offered.
- **Your own mockups on the page** are picked with "Browse", as one `.zip` file with the limits above. A folder has to be zipped first, or given with `--mockups`. The file goes only to the kickoff command on your computer, which keeps a copy in `.gh-optivem/kickoff/` until it is unpacked or refused. A refused file is shown with the reason, nothing is deleted, and you can pick another one.
- **"Commit and stop" on the page** saves unfinished work in git. It is in the menu "Stop or start again", at the system context, the prototype and the use case diagram, except with `--no-commit`. It lists the files first, commits them with a message such as `Kickoff: prototype in progress`, records no approval and ends the command. Other changed or staged files stay out. It doesn't push: run `git push` to continue on another computer. The next `gh optivem kickoff`, also in a fresh clone, opens at the same step and runs no agent.
  - **Messages**: the messages and replies are committed too, and text you typed but did not send is saved as a message first. In a public repo anyone can read them, and they stay in the git history after the approval removed the file.
  - **The Claude session** of the prototype is never committed: the first feedback on another computer starts a new one, and says so.
  - With nothing to commit it stops and says so. If the commit fails, the page shows why and stays at the step.
- **Who can reach the page**: only this computer (127.0.0.1, a random free port), and only with the key in the printed address, which is new for every run. The prototype is served on a separate port, so its scripts can't press the page's buttons, and nothing outside `docs/prototype/` is served there except a small script for pointing at a part, which is added to each page as it is served; the files never change. The page accepts only a place from a prototype (page, element, position and scroll position), shown as plain text, that the part marked as the next click was clicked, and that Esc or Ctrl+I was pressed. Esc there closes an open history, or stops the agent when you are in the prototype yourself. The page never accepts a message or an answer from a prototype. What you enter in the prototype is kept per run, because the port changes. `--ui` can't be combined with `--approve` or `--status`.
- **Edit after approval means re-approval**: if approved content no longer matches its fingerprint, that phase and every later one needs approving again. `--redo` uses the same invalidation. Single use cases keep their approval as long as their own file is unchanged. Only the approval phases can be redone; edit `docs/product.md` directly to change the description.
- **Approvals are human-tier**: `--auto` never approves a phase for you. `--approve` is your explicit approval for a non-interactive run.
- **A project an earlier version left part-way** goes on where it was. An approval over all use cases from that time is recorded for each of them, so approved use cases stay approved, and existing story tickets are not touched. Story drafts of that time that did not become tickets yet stay in `.gh-optivem/kickoff/stories/`, unused.
- **`--autopilot` is gone**: the flag is still accepted, but it builds nothing and stops with a message that names `gh optivem use-case`. `--redo use-cases` and `--redo stories` stop with such a message too.
- **Users and external systems** are recorded only in the lists of `system-context.md`; the prototype, the use case diagram, the use cases and the stories take their names from there.
  - Change the lists, not the diagram: kickoff draws it again after every change of the lists. A change made in the diagram itself is replaced, and kickoff says so. Lists it can't use (a name that is there twice, a missing heading) are named and stop the approval.
  - The same goes for the list of use cases and the diagrams below it in `use-cases.md`. A use case without an area or a user, or a number that is there twice, is named and stops the approval.
  - Before you approve the use case diagram or the prototype, kickoff compares its names with the lists; letter case makes no difference. One that is missing in the lists is named with the place it is used, and stops the approval. Add it with `gh optivem kickoff --redo system-context --feedback "..."` or, on the page, with "Change the system context", or have it changed where it is used. One that is listed and not used is named and stops nothing. Your own mockups used exactly as they are can't be compared when they name nobody, and kickoff says so.
  - A changed system context reopens the later steps, also when you edited the file yourself. They come back as they are. An edit made while you review a later step stops the approval of that step and is not committed with it: stop, run `gh optivem kickoff` again and approve the system context first, or undo the edit.
  - Nothing is written to `gh-optivem.yaml` and no driver or simulator is scaffolded here; ATDD sets each one up when a story first needs it.
- **Languages**: screen labels follow the language of your description; use case structure, criteria and tests are English.
- **The greeting sample stays**, and becomes UC-000 when your first use case is written: it is tiny and shows the test architecture. Once your first story is green, remove it with `gh optivem kickoff remove-sample` (below) whenever you no longer need it as a reference; it is never removed for you. Until then `kickoff --status` and the end of each `implement` run print a one-line reminder of the command (neither deletes anything).
- The phases are also reachable as hidden `gh optivem kickoff phase <name>` subcommands for tests and debugging.

`gh optivem kickoff remove-sample` removes the greeting sample: the `UC-000-greet-user/` use case folder and its rows in the use cases `README.md`, greeter's system code for the greeting, and its tests in every language. What belongs to the sample comes from greeter itself, at the ref `init` copied, which `init` records as `template-ref` in `gh-optivem.yaml` (a project scaffolded before that uses the ref this gh-optivem pins, and says so, since after an upgrade it may not match the scaffold): its `sample-manifest.yaml` lists the sample's whole files and folders, which are mapped to the layout `init` produced (keyed on the sample's own name, as the UC-000 renumbering is, so your own use cases are never touched), and every sample-only region of a shared file is marked with `optivem-sample:begin` / `optivem-sample:end` comment lines, which are stripped. A broken marker pair stops it before anything is deleted.

- It refuses until at least one of the stories you created with `gh optivem use-case` (or an earlier kickoff) is green: Done on the board (closed on GitHub). No test is run for that.
- In a multirepo project it works in every sibling clone listed under `repos:` in `gh-optivem.yaml` (`gh optivem config migrate` fills the list): the sample's system code and its `db/migrations` copy are deleted in the system, backend or frontend clone, matched by folder name to that tier's repo, and marked regions are stripped in every clone. A listed clone that is not there, or a sample path in a repo no listed clone holds, stops it before anything is deleted anywhere, naming the clone or the paths.
- After deleting it runs, in each repo, the commit stage (`gh optivem compile`; skipped in a sibling clone without its own `gh-optivem.yaml`) and greps, case-insensitively, for leftover references to the sample (`greet`, `UC-000`; greeter's `scripts/dry-run-sample-removal.allow` lists the ones that may stay). A red commit stage or a leftover reference is expected when your first story already changed shared code: it reports the failing files and the leftover lines, naming their repo, and exits non-zero, with no rollback. Fix them, then commit.

```bash
gh optivem kickoff remove-sample        # remove the greeting sample once your first story is green
```

The path is `init` → describe → system context → use case diagram → full prototype (optional) → use case by use case, its stories; the README summarises it in [Build your own product](../README.md#build-your-own-product-kickoff).

## One use case at a time (`use-case`)

After the use case diagram is approved in [`kickoff`](#your-own-product-kickoff), these commands write one use case, and then its stories, just before you build it.

```bash
gh optivem use-case UC-003                # all steps in order; the use case on the review page in the browser
gh optivem use-case UC-003 --no-ui        # review the use case in the terminal
gh optivem use-case narrative UC-003      # the three approvals of the use case, without its stories
gh optivem use-case narrative UC-003 --feedback "a member can also cancel"   # change the step that waits for you, or the approved use case
gh optivem use-case narrative UC-003 --approve   # approve the step that waits (no terminal needed)
gh optivem use-case stories UC-003        # write its stories and create the tickets
gh optivem use-case stories UC-003 --next-version   # V1 is done: create its new stories in V2
```

`use-case narrative UC-NNN`:

You approve a use case three times. The agent of a step starts once the step before it is approved, and each approval is a commit of its own:

1. **Short narrative**: the goal, the main steps and what can go wrong, on one page at most, with no screens, buttons or acceptance criteria. It is `short-narratives/UC-NNN-<slug>.md` in the use cases folder (`use-cases-path`).
2. **Mockup**: the screens of this use case only, added to the prototype in `docs/prototype/` that all use cases share. It is made there also when you left out the full prototype in kickoff.
3. **Final narrative**: `UC-NNN-<slug>.md` in the use cases folder. The agent writes it from the approved short narrative and the approved mockup, with the `UC-NNN.M` acceptance criteria. Stories are made only from an approved final narrative.

- **No screen change, no mockup**: when the use case changes no screen, for example because a timer starts it, the agent puts `screens: unchanged` in the front matter of the short narrative. The command says so before you approve, and goes from there to the final narrative. If it does change a screen, say so in your feedback.
- **A mockup changes only its own screens**: a run in which the agent changes or deletes a screen of another use case is refused. The command names the file and the use case it belongs to, and puts the whole prototype back as it was before the run; what the run made is kept in a folder under `.gh-optivem/kickoff/`. Files that all screens share (`index.html`, `screens.html`, `prototype.js`, `style.css`, `use-cases.json`) can change. A screen belongs to the use case whose mockup made it, or else to the first one in `use-cases.json` whose route it is on. That order counts only when a use case gets its first mockup; a route added or moved later gives it no screen of another one. The others can go through the screen, but not change it. A screen that a mockup deletes or renames among its own is deleted in the commit of its approval. A run that was cut off, for example with Ctrl+C, is checked at the start of the next `use-case` or `kickoff`: changed screens of other use cases are put back, and what it made for its own use case stays.
- **Mockups and the full prototype**: approving a mockup never approves or commits the screens of another mockup that waits for your approval. An approved full prototype stays approved, and `kickoff` does not ask about it again because of mockups. A screen you change by hand still needs its approval there.
- A narrative run in which the agent changes another file fails and names the file.
- **On the review page**: on a terminal the command opens the same page in your browser as [`kickoff`](#your-own-product-kickoff), with the steps "Short narrative", "Mockup" and "Final narrative"; a skipped mockup is not in the list. A narrative shows its sections below each other, and the list on the left goes to each of them. The final one highlights each sentence that is not in the short narrative. The mockup opens at the first screen of the use case, in the shared prototype.
  - **Comment**: click a part or just write, and send the message to the agent. The page shows the new version and the agent's reply. On the mockup you can point at a place on a screen, as in the full prototype. Stopping the agent and sending a message while it works are the same as in kickoff.
  - **Approve**: the button names the step, such as "Approve the mockup", lists the files and commits them. It removes the messages about this step.
  - **Reopen**: once all steps are approved, open one again and send a change. That step and the ones after it then need your approval again. A later step is made again only when what it was made from changed. A use case that was approved earlier opens in the same way, without an agent.
  - **Go on**: the page stays open until you choose "Go on to its stories" (`use-case UC-NNN`, whose stories follow in the terminal) or "Close" (`use-case narrative UC-NNN`). "Stop for now" in the menu ends the command without an approval.
- **In the terminal**: `--no-ui` prints the narrative, or names the first screen of the mockup to open in a browser, and asks the same question as a kickoff checkpoint: `y` approves and commits, any text is feedback, Enter stops. When the browser can't open, or has not loaded the page within 10 seconds, the command says why and does the same. Without a terminal, and with `--approve` or `--feedback`, no page opens.
- `--ui` opens the page also with `--feedback` or without a terminal, and when no browser opens it prints the address and waits. It can't be combined with `--no-ui` or `--approve`.
- The approvals are recorded for that use case alone in `gh-optivem-progress.yaml`: the final narrative under `use-cases`, the two steps before it under `use-case-drafts`. Each is committed with its files. As in kickoff, the files are listed before you answer, nothing is pushed, and a use case you have not approved is never committed. `--no-commit` only records the approval.
- What exists is not made again: it is shown for approval, or reported as approved. `--feedback` changes the step that waits for your approval, or the final narrative when all are approved. A use case without a short narrative, such as one you wrote yourself, only needs its final approval.
- `--approve` approves one step that was there before the run, never what is made in the same run. The agent of the next step then runs, and the command stops at its approval.
- A use case that is not approved and was written from an earlier prototype is named as such before the question. `--approve` refuses it: change it with `--feedback`, or approve it on the page or in a terminal.
- It refuses while the use case diagram is not approved, and a use case that is not in the diagram of any area.
- Before the first use case is written, the greeting sample is renumbered from UC-001 to UC-000 (its `UC-001-greet-user/` folder becomes `UC-000-greet-user/`, with the ids inside it, its rows in the use cases `README.md` and the `UC-001.M` tags of its Java, .NET and TypeScript tests), so your use cases start at UC-001. A shop sample `UC-001-place-order.md` is deleted, but only when it still has the text it was shipped with, so your own use case of that name is kept.

`use-case stories UC-NNN`:

- It writes the stories of that use case only, one per slice (the main scenario, each extension), prints them, and asks before it creates the tickets. They are created in the `system-test` repo (the repo `implement` works in) with the label `kickoff`, type Story and the native issue status Ready (no Projects v2 board). On a markdown board they are files in the `ready/` column, named `story-kickoff-uc-nnn-NNN-<slug>.md`.
- Each story names the `UC-NNN.M` criteria it covers with a `@UC-NNN.M` tag on its scenarios, so `implement` skips the story-merge approval for it (see [Stories and the merge step](#stories-and-the-merge-step)).
- Together the stories cover every criterion in the use case. Those are the ones not built yet, because building a story deletes its criteria (see [Stories and the merge step](#stories-and-the-merge-step)). Drafts that miss a criterion or name another use case are refused, with the list of problems.
- It refuses a use case that is not written, not approved, or changed since its approval, and one that still has open stories, which it lists. Each refusal names the command to run next.
- A use case approved in a kickoff of an earlier version, which had one approval over all use cases, needs no new approval: it is recorded for each of them, so changing or building one leaves the others approved.
- The drafts are in `.gh-optivem/kickoff/stories/UC-NNN/`, and you can edit them before you confirm. Drafts from before the latest approval of the use case, or that the agent did not finish, are moved to a `stories-old-<time>-UC-NNN` folder beside it, and written again.
- If creating the tickets fails half-way, the same command creates the rest, and sets the status of a ticket that was created without one.

### Versions of a use case

A use case lasts as long as the product, so it is no ticket itself. In a project with a GitHub tracker each version of it (V1, V2, ...) is an epic with the version's stories as its sub-issues, so GitHub shows how many are done. A markdown board has no versions.

- **The epic** is created with the first story of the version, in the same repo, titled like `UC-001 Place Order: V1`. It holds the number, the title and a link to the use case file on the default branch, which stays the source; the link works once you pushed the file. It has the labels `epic` and `use-case-version`, not `kickoff`, so it does not count as a story. A hidden line in its text says which version it is: change the title as you like, but keep that line.
- **New stories go to the open version.** When the last version is closed, `use-case stories` creates nothing until you ask for the next one with `--next-version` (also an option of `gh optivem use-case UC-NNN`). The option is refused while a version is open.
- **The epic closes with its last story**: `gh optivem tickets acceptance pass` closes both. When you closed the last story yourself, the next `gh optivem kickoff` or `gh optivem use-case` closes the epic (`kickoff --status` changes nothing). While a run that was cut short left stories to create, the epic stays open, and the command says so. A version whose stories were all closed as "not planned" or as duplicates stays open, because nothing was built.
- **When something fails** the command names the reason, and the stories already created stay. Without an epic no story is created. Run the same command again: it finds the epic, makes no second one, and adds the links that are missing, also those of open stories from an earlier run. When the epics can't be read, nothing is created. An epic that could not be closed is only a warning, tried again the next time.

Going back in kickoff (`--redo`, or starting the prototype again) leaves the use cases and their approvals as they are; kickoff names the files, so you can check that they still fit the new diagram.

## Managing `gh-optivem.yaml`

`gh optivem config` reads or writes `gh-optivem.yaml` outside of a full `init` run — useful for retrofitting a hand-rolled repo, validating a hand-edited file, or migrating an older config to the current schema.

```bash
gh optivem config init       # write a fresh gh-optivem.yaml from CLI flags (or interactive prompt on a TTY)
gh optivem config validate   # parse the YAML and validate it against the schema
gh optivem config preflight  # validate + check every declared repo and tier path exists on disk
gh optivem config migrate    # upgrade the file to the current schema-version (idempotent)
gh optivem config check-external-system email   # check that the external system "email" is registered
```

A repo of many variants keeps one `gh-optivem-<variant>.yaml` per variant. `config validate --all-configs` and `config migrate --all-configs` run over every `gh-optivem-*.yaml` in the current directory (legacy variants included), print one summary and exit non-zero when any config fails. Kickoff's `gh-optivem-progress.yaml` is no config and is left out. Without the flag they work on the one config `-c` (or `$GH_OPTIVEM_CONFIG`, or `./gh-optivem.yaml`) names; `--all-configs` with `-c` is refused.

`config migrate` merges a latest/legacy pair (`gh-optivem-<x>.yaml` and `gh-optivem-<x>-legacy.yaml`, differing only in `system-test.config`) into the latest file as `system-test.suites` (`latest`, `legacy`) and removes the legacy file; run the legacy suite with `--suite legacy`. A pair that differs anywhere else (for example a legacy suite with its own `dsl-core` path) is kept apart on purpose: both files stay, each is migrated as a config of its own, and the output names the differing keys, so `--all-configs` exits 0 on a repo that keeps such pairs.

`config check-external-system <name>` runs the check a story runs as `validate-external-systems-registered`, without a story: `<name>` (any case) is a key under `external-systems:` and `system-test.paths.external-system-driver-port` is configured. It exits non-zero and names every missing piece. `--all-configs` checks every `gh-optivem-*.yaml` in the current directory, except `kind: component` configs, which hold no external systems.

### Add an external system (`external-system add`)

```bash
gh optivem external-system add email --real-url https://sandbox.email-provider.example/v1
gh optivem external-system add crm --real-url https://jsonplaceholder.typicode.com --no-api-key
```

Run in the repo root, it applies steps 2 and 4 of [onboard-external-system.md](onboard-external-system.md) at once: the `external-systems:` entry (`real-kind: test-instance`) in `gh-optivem.yaml` and every `gh-optivem-*.yaml`, the stub's health mapping, `<NAME>_API_URL` and `<NAME>_API_KEY` in every stub and real compose file next to each `systems.yaml`, and the stub's health probe in `systems.yaml`. `kind: component` configs are left out.

| Flag | Meaning |
| --- | --- |
| `--real-url <url>` | The provider's sandbox URL, written to the real compose files. Required. |
| `--no-api-key` | The provider needs no key: leave out `<NAME>_API_KEY`. |

- It copies the shape of the external systems already registered, so the repo needs at least one, and all of them must share one stub.
- It only inserts lines: comments, layout and line endings stay. Each config is validated before anything is written.
- All or nothing: a file it can't edit is named, and no file is changed.
- Running it again adds nothing twice. A `<NAME>_API_URL` already set to another value is an error, never overwritten.

### Schema version (`schema-version:`)

`gh-optivem.yaml` starts with `schema-version: 1`, the schema the file was written for. `init` and `config init` write the current version. A file without the key is version 0.

`gh optivem implement` (the ATDD runtime) runs only on the current version. A missing or older version stops it with an error that tells you to run `gh optivem config migrate`. A newer version stops it with an error that tells you to upgrade gh-optivem. The other commands (`init`, `compile`, the `system` and `system-test` verbs, `config validate`) still accept an older file.

`config migrate` runs one step per version, in order. The v0 → v1 step fills the values it can work out from the file itself: `kind: system`, `project.provider` (from `project.url`), `repos:` (multi-repo only), and `system.db-migration-path` (only when `system/db/migrations` exists). It then writes `schema-version: 1` as the first key. Running it on a current file changes nothing. It refuses a file whose version is newer than the binary.

`config init` accepts the same YAML-affecting flags as `gh optivem init` (`--owner`, `--repo`, `--system-name`, `--arch`, `--repo-strategy`, `--monolith-lang` / `--backend-lang` / `--frontend-lang`, `--test-lang`, `--project-url`, `--license`, `--branching-strategy`, plus the `--system-path` / `--system-test-path` / `--backend-path` / `--frontend-path` tier-path overrides). On a TTY with no required flags set, it drops into the same interactive prompt the `init` command uses. The branching strategy goes to `.claude/optivem.json` next to the YAML, where a later `init` with that YAML finds it. Extra flags: `--force` (overwrite an existing file) and `--dir <dir>` (target directory; ignored when `--config` is set).

`config preflight` accepts `--workspace <dir>` to point at a non-default workspace root (default: parent directory of CWD), and `--all-configs` to run over every `gh-optivem-*.yaml` in the current directory (one summary, non-zero exit when any fails). `config validate` and `config migrate` take no flags beyond the root-level `--config`.

```bash
gh optivem config init --owner acme --repo page-turner \
    --repo-strategy monorepo --arch monolith --monolith-lang java \
    --test-lang java --project-url https://github.com/acme/page-turner
gh optivem -c ./gh-optivem.myrepo.yaml config validate
gh optivem config preflight --workspace /abs/path/to/workspace
gh optivem config preflight --all-configs
```

## Project kind (`kind:`)

`kind:` is the top-level discriminator in `gh-optivem.yaml`. It answers one question — *what is this project?* — and takes one of two values:

- `system` — a whole system under test: architecture, tiers, system tests, channels. Every verb applies.
- `component` — one unit of code that belongs to someone else's system. No system to boot, no system tests to drive.

**Absent means `system`.** Every config authored before the field existed describes a system, so the default keeps them working with no edit.

### Why the field exists

Before `kind:`, `system.architecture` was silently doing two jobs: naming the system's shape *and* acting as the "is this a whole SUT?" flag. Setting it triggered a cascade of newly-required fields — `system-test.{path,repo,lang}`, the canonical `system-test.paths.*` keys, `system.db-migration-path`, a driver-adapter path per channel, `sonar.organization`, a per-tier `sonar-project` — none of which a component-only project has. Leaving it unset made `gh optivem system compile` hard-fail. A component-only project was unexpressible in either direction.

`kind:` splits the two jobs apart: `kind:` says what the project is, `system.architecture` says only what shape the system is. One field, one job.

### What each kind may declare

`kind: system` carries `system:`, `system-test:`, `channels:`, and `external-systems:`, and **rejects** a `component:` block — a system's units of code are its tiers (`system.backend`, `system.frontend`, `system.backend-services`), and a second parallel way to declare one would be a drift source.

`kind: component` carries exactly one `component:` block — `name`, `path`, `repo`, `lang`, **all four required**, no defaults and no inference — and **rejects** `system:`, `system-test:`, `channels:`, and `external-systems:`. The rejection message names `kind: system` as where those blocks belong, so an operator who put one in the wrong config is told which kind owns it. Rejecting rather than ignoring is deliberate: a silently-ignored `system:` block would leave the operator believing the tool knows about a system it will never boot.

Both directions are enforced by `projectconfig.Validate` (Rule 0a), so `gh optivem config validate` is the authoritative check.

### Worked examples

A system project (the default, and what every pre-`kind:` config already means) — abridged to the blocks `kind:` selects on; a complete multitier config also carries `channels:`, `sonar:`, `system.db-migration-path`, and the canonical `system-test.paths.*` keys:

```yaml
schema-version: 1
kind: system
project:
  provider: github
  url: https://github.com/optivem/shop
repo-strategy: mono-repo
system:
  architecture: multitier
  backend:
    path: system/multitier/backend-clean-java
    repo: optivem/shop
    lang: java
  frontend:
    path: system/multitier/frontend-react
    repo: optivem/shop
    lang: typescript
system-test:
  path: system-test/java
  repo: optivem/shop
  lang: java
```

A component project — four fields and the tracker identity, nothing else:

```yaml
schema-version: 1
kind: component
project:
  provider: github
component:
  name: backend-clean-java
  path: system/multitier/backend-clean-java
  repo: optivem/shop
  lang: java
```

### Command behaviour by kind

| Command | `kind: system` | `kind: component` |
|---|---|---|
| `compile` | Every tier: system → component-test → system-test | The one component plus its component-test tier; no system-test phase |
| `component-test compile` / `setup` / `run` | Every discovered component (backend, frontend, services, or the monolith) | The single declared component |
| `system build` / `start` / `status` / `stop` / `clean` / `compile` | Available | **Refused** — no compose stack, no system tier |
| `system-test run` / `setup` / `compile` | Available | **Refused** — no system under test to drive, no system-test tier |
| `test` (the aggregate) | Full pyramid: component tests → system start → system tests → system stop | Component-test suites only, then stops — that is the whole pyramid this kind has |
| `init` | Scaffolds the project | **Refused, permanently** — see below |
| `implement` | Walks the process flow for a ticket | **Refused** — see [the process position](#where-this-sits-in-the-process) |
| `config init` / `validate` / `preflight` / `migrate`, `doctor`, `commit`, `sync`, `actions`, `branch`, `pr` | Same | Same — these verbs are kind-agnostic |

Every refusal comes from one shared guard, so the wording is identical at every site: the verb, the config path that declared `kind: component`, the one-clause reason specific to that verb, and the inner-loop verbs that *do* apply:

```
gh optivem system start: /path/to/gh-optivem.yaml declares kind: component, so this command does not apply — there is no compose stack to bring up.
A component project runs its inner loop with `gh optivem compile`, `gh optivem component-test compile`, and `gh optivem component-test run`.
```

Refusing beats degrading. `gh optivem system start` against a project with no compose file would otherwise fail deep inside the runner with "no systems.yaml", which reads as a misconfiguration rather than as "this verb does not apply to this project."

`init` is refused permanently, not pending a feature: it scaffolds a whole system under test from the template, which is a `kind: system` operation by definition. Use `gh optivem config init --kind component` to author a component config instead.

### Authoring a component config

```bash
gh optivem config init --kind component \
    --component-name backend-clean-java \
    --component-path system/multitier/backend-clean-java \
    --component-repo optivem/shop \
    --component-lang java
```

`--kind` takes `system` (default) or `component`; a typo is rejected at the flag layer, before any prompt session or file write. With `--kind component`, the four `--component-*` flags are the whole input set and the system flags (`--owner`, `--arch`, `--repo-strategy`, the `*-lang` and `*-path` flags) are ignored — they describe a system this project does not have.

On a TTY with none of the four component flags set, `config init --kind component` drops into an interactive prompt, mirroring how the system arm does. It asks four questions, not nine: name, path, repo, language. Both surfaces build and validate through the same code, so a value accepted by one is accepted by the other.

### Migrating an existing config

```bash
gh optivem config migrate
```

`migrate` (as part of its v0 → v1 step) writes an explicit `kind: system` into a config that has none, directly below `schema-version:`. Absent already read as `system`, so this is a legibility change rather than a behaviour change — the default stops being implicit, and a reader can see what kind of project the file describes without knowing that absence was a choice. A config that already carries `kind:` (either value) keeps it, and a file already at the current schema-version is reported as `already up to date`. Existing comments and key ordering survive the rewrite.

### Checking a project's kind

`gh optivem doctor` reports the active project's kind together with what it implies, so an operator who ran doctor *because* a verb refused can connect the two:

```
  Project kind: component (one component, no system under test — the system and system-test verbs, `init`, and `implement` do not apply)
```

With no readable `gh-optivem.yaml` in scope the line is simply omitted — `doctor` is usable outside a consumer repo.

### Where this sits in the process

ATDD's outer loop *is* the system loop. A team that cannot see the system cannot write acceptance tests against it, so `kind: component` is not a smaller `kind: system` — it describes a different development process.

- The **inner loop** — unit → component → integration tests — is fully available and unchanged. `compile`, `component-test compile`, `component-test setup`, and `component-test run` behave exactly as they do on a system project.
- The **outer loop is replaced by a contract**. Consumer-driven contract testing is precisely the "I cannot see the system, but I know what I owe it" mechanism.

`kind: component` therefore means *inner loop plus contract boundary, no SUT*.

Designing a contract-driven outer loop as an actual process flow is future work and deliberately out of scope. Today `implement` simply refuses `kind: component`, because refusing is honest where running a half-applicable flow is not.

## Implement a ticket

Once a scaffolded project carries a valid `gh-optivem.yaml` and the sibling repos are cloned next to it, `implement` walks the configured process-flow state machine for one ticket:

```bash
gh optivem implement 42                                        # walk the pipeline for a specific issue
gh optivem implement --issue 42                                # ...or the flag form (supply at most one)
gh optivem implement --issue https://github.com/myorg/myrepo/issues/42
gh optivem --auto implement                                    # no issue: advance several ready stories
```

A story that uses an external system the repo does not know yet stops at `validate-external-systems-registered` (`... not registered in gh-optivem.yaml external-systems: ... onboard them`). Onboard it first with [onboard-external-system.md](onboard-external-system.md): the `external-systems:` entry, the driver, the stub in Docker Compose, and its URL and secret in the cloud stages.

**Screens are built from the approved prototype.** When `docs/prototype/` exists (see [`kickoff`](#your-own-product-kickoff)), the draft of the acceptance criteria bases the wireframe of a new screen on its prototype and names the file, and the agent that builds the `ui` channel may read the folder, never write to it:

- The story decides what a screen does, the prototype only how it looks. A new screen without a prototype follows the style of the others; a screen that already exists keeps its look.
- The prototype's code is not copied: the first story with a new screen builds its colours, fonts, spacing and the components it needs as shared parts in the system's own UI technology, and later stories reuse them. To change the look later, change the shared parts.

The `api` channel, and a repo without `docs/prototype/`, are not affected.

### Several stories in one run

With no issue, `implement` reads the ready queue (status Todo, oldest first) and advances each story to its next review or end state:

- **Parallel by use case.** Stories that change different use cases (the `@UC-NNN` tag on their scenarios, set at refinement) run in parallel; stories that change the same use case run one after the other, in queue order. A story with no use case tag runs on its own. The run output says which stories run in parallel, which wait for another and why.
- **Review limit.** No new story starts while the stories whose tests wait for review (Acceptance Tests Drafted or In Review), plus the stories still running, are at or above `stories.review-limit` per reviewer (default `3`) times `stories.reviewers` (default `1`). Development Done is not counted: a story's code gets no review before Done. A story kept back by the limit is reported as not started, with the count and the limit.
- **Own branch and state.** Each story runs as a headless child `gh optivem implement <N>` in its own git worktree next to the checkout (`<repo>-story-<N>`), so it has its own branch, working tree, compose project and host ports ([One stack per checkout](#one-stack-per-checkout)). A new worktree starts from the latest commit of the default branch (fetched first); one that exists must be a worktree of the repo, and a clean detached one is moved to the default branch's latest commit. The worktree is kept, so the story's next run resumes there, and the worktrees of stories that are Done are removed at the start of a run. A story on the same use case as the one before it does not start while that story's PR is open (it is reported as not started); it starts from the default branch once the PR is merged. With the `markdown` tracker, every story run is pointed at the main checkout's board directory (`GH_OPTIVEM_BOARD_DIR`), so its status moves land there and not in the worktree's copy of the board. Its log is `.gh-optivem/implement-story.log` in the worktree. One story's failure does not stop the others.
- **One run per story.** A run claims its story by moving it (optivem/gh-optivem#390): `refine` from Selected, `implement` from Ready (tests side, bugs and tasks) or Tests Approved (code side). A ticket that already left that status stops the run before any agent work, naming the status found ("another run may have claimed it"), and is not changed.

```yaml
stories:
  review-limit: 3   # stories whose tests wait for review, per reviewer (default 3)
  reviewers: 1      # people reviewing story tests (default 1)
  commit-stage-workflow: commit-stage  # the workflow a story's code push waits for, by the pushed SHA (default commit-stage; also matches backend-commit-stage and the like)
  commit-stage-timeout: 10m            # how long to wait for that run to start; none by then fails the run (default 10m)
  pick-up-stale-after: 2h              # a sent-back story's "Picked up by" comment this old, with no push after it, counts as released (a crashed run's); the next run takes the story (default 2h)
```

`--auto`, `--confirm`, `--workspace`, `--reference`, `--keep-runs` and `--keep-run-history` pass on to each story run; `--target`, `--channel` and `--manual-agents` need an issue. With `--headless` the last stdout line is one JSON object: `result` (`failed` when a story failed, `needs-approval` when one waits on a person or a review or the review limit kept one from starting, otherwise `done`; exit codes as below), `review_limit`, and `stories` (per story `issue`, `use_case`, `result` — the story run's result, `not-started` or `interrupted` — `reason` and `error`). Ctrl-C cancels every running story run: each is reported `interrupted`, the stories not yet started report why, and the run's `result` is `failed`. A story's log is appended to, never truncated: each run starts a `=== story <N>: run started ... ===` section. Only the repository whose checkout runs the command gets a worktree per story: in a multi-repo project the other clones of the workspace are shared by the stories running at once.

### Team handoff (`--target` / `--channel`)

With no `--target`, `implement` walks the whole pipeline start to end — the fullstack-developer default. A ticket can instead be produced in contiguous slices that different teams own, handed off via commit:

| `--target` | Slice | `--channel` |
|---|---|---|
| `test` | The shared, channel-agnostic contract (acceptance tests + DSL + driver ports + external system) the whole team mobs. Ends RED by design. | rejected |
| `driver-adapter` | One channel's test-side System Driver adapter. | required |
| `system` | One channel's system (the first channel also builds the channel-agnostic common layer). | required |

```bash
gh optivem implement 42 --target test                          # whole team: shared RED contract
gh optivem implement 42 --target driver-adapter --channel api  # API team: its driver adapter
gh optivem implement 42 --target system --channel api          # API team: its system (channel green)
```

`--channel` is validated against the project's `channels:` list. There is no resume status file — a slice reads how far the ticket got from the committed tree, so it refuses to start until its upstream slice is committed.

### Flags

| Flag | Effect |
|---|---|
| `--target <slice>` | Scope the run to one pipeline slice: `test`, `driver-adapter`, or `system`. Default: walk the whole pipeline. |
| `--channel <ch>` | Channel for a channel-split `--target`. Required for `driver-adapter` / `system`, rejected for `test`. |
| `--headless` | Run the claude subprocess headless (`claude -p ... --output-format stream-json --verbose --allowedTools <list>`); a structured JSON envelope is captured for the exit banner, which also shows the step's auth source: the raw `apiKeySource` value from Claude Code's init event (`auth: <value>`), with `(bills the API)` added when it is `ANTHROPIC_API_KEY`. The child gets a least-privilege permission allowlist (`Read, Glob, Grep, Edit, Write, Bash(gh optivem *)` by default; an agent's `tools:` frontmatter replaces it). Path scope is still enforced afterwards by `validate-outputs-and-scopes`. |
| `--manual-agents` | v1 fallback: pause at each user-task node and let the operator launch the agent manually. |
| `--show-prompt` | Dump each agent's full rendered prompt before dispatch. Default: summary banner only. |
| `--reference <dir>` | A checkout of a reference implementation (normally `optivem/shop`) that the test-writing agents (acceptance tests, DSL, system and external-system drivers) read for patterns, read-only. Shared by `implement` and `characterize`. Default: none. |
| `--verbose` / `-v` | Stream the full firehose to the terminal (subprocess output, agent body, prompt-prep banners). |
| `--log-file <path>` | Mirror everything stdout/stderr emit during the run to this file. |
| `--log-level <lvl>` | Narrow the `--log-file` capture to `phase` (workflow trace + prompts) instead of `detail`. Pairs with `--log-file`. |
| `--keep-runs <n>` | Max prompt-log run dirs to keep under `.gh-optivem/runs/` (`0` = never prune; default `10`). |
| `--workspace <path>` | Override the default workspace root (parent directory of CWD). Each clone dir must be named after the repo-name component of its slug. |
| `--autonomous` | **[Deprecated]** alias for `--auto --headless`; will be removed in a future release. |

### Output levels

`implement` separates terminal output from `--log-file` content via two levels:

- **Phase** — `[phase] start / end …` boundary banners, workflow trace lines (`[trace …] > NODE_ID …`), approval / STOP prompts, errors, `[agent] enter / exit / FAIL …` lines. The headline channel the operator needs to follow the run.
- **Detail** — subprocess byte streams (gradle, docker, gh CLI, agent body), `[agent] prep` summary, the `$ <command>` echo, internal banners. The firehose used for forensic dig.

Each sink subscribes to a maximum level. Defaults: terminal = Phase (clean), `--log-file` = Detail (firehose). Independently configurable via `--verbose` (terminal up to Detail) and `--log-level=phase|detail` (log file).

### Unattended runs

By default every confirmation prompts. `--auto` (a root-level flag, so it goes *before* `implement`) auto-approves everything below the `--confirm` threshold tier:

```bash
gh optivem --auto implement 42 --headless                # typical unattended invocation
gh optivem --auto --confirm=system-commit implement 42   # ...but still confirm every commit
```

The default floor is `human`, so workflow STOP nodes and fix-agent dispatch always prompt. See [Auto-approve](#auto-approve) for the full tier ladder.

### Plugin and engine: who does what, and the headless result

The ATDD work is shared between the optivem Claude Code plugin and this engine (`gh optivem implement`):

| | Does |
| --- | --- |
| **Plugin** | The fuzzy work around the cycle: triage, refining a ticket, splitting it, explaining a failure, and deciding what to do when the engine stops (e.g. parking a ticket with a question). |
| **Engine** | The fixed ATDD cycle for one Feature or Bug ticket: acceptance test, red, green, refactor, commit. Each step is a fresh `claude -p` with only that task's prompt and file scope; outputs and scope are checked in code, so a step cannot be skipped and the green step cannot edit the acceptance test. |

To hand one ticket to the engine with no human at the terminal:

```bash
gh optivem --auto implement 42 --headless
```

`--auto` approves every gate below the `--confirm` floor (default `human`); `--headless` runs each step as `claude -p` and, at a gate that still needs a human, ends the run instead of waiting on stdin.

### Headless result

One contract, shared by `implement --headless` and `characterize --headless`: a caller with no human at the terminal (the plugin) reads every verb the same way. The run ends with **one JSON object on the last line of stdout** (earlier stdout lines are progress output; stderr carries the banner and errors), and the **exit code** tells the outcome:

| Exit code | `result` | Meaning |
| --- | --- | --- |
| `0` | `done` | Every step passed. |
| `0` | `handed-to-human` | A gate failed its one retry (characterize, optivem/gh-optivem#289): the ticket was labelled `human` with a comment saying what to decide, and the run ended cleanly. `ticket`, `gate` and `branch` (the parked unfinished work, when there is any) name it; the next run moves on. |
| `1` | `failed` | A step failed, or setup failed (preflight, config). `failed_step` (and `failed_channel`) name the step when one can be named; `error` is always set. |
| `2` | `needs-approval` | An approval gate needs a human. `gate` names it and `question` is what it asks. The run stopped at a clean point, discarding uncommitted edits, and resumes from the last committed phase when re-run with an operator present. The plugin parks the ticket with that question. |

```json
{"result":"done","issue":42,"commits":[{"sha":"a1b2c3d","subject":"..."}],"steps":[{"step":"acceptance-test-writer","model":"opus","auth":"none","input_tokens":1200,"cache_read_input_tokens":50000,"cache_creation_input_tokens":3000,"output_tokens":800,"cost_usd":0.41}],"tokens":{"input_tokens":1200,"cache_read_input_tokens":50000,"cache_creation_input_tokens":3000,"output_tokens":800,"cost_usd":0.41}}
```

Fields: `result`, `issue`, `failed_step`, `failed_channel`, `gate`, `question`, `ticket`, `branch`, `error` (each only when it applies); `commits` (the commits the run made, oldest first, short SHA and subject); `steps` (one entry per agent step in execution order, with its `channel` and `attempt`/`attempt_max` when it has them, `model`, `auth` = the `apiKeySource`, and the token buckets of the exit banner and `run summary`: `input_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `output_tokens`, plus `cost_usd`, the notional API price, not what a subscription pays); `tokens` (the same buckets summed over the run). The shape is additive: new fields may appear, existing ones keep their meaning. The same exit codes are listed in `gh optivem implement --help` and `gh optivem characterize --help`.

Per verb:

| Verb | Trigger | `issue` | `failed_step` | `gate` and `question` | `commits`, `steps`, `tokens` |
| --- | --- | --- | --- | --- | --- |
| `implement --headless` | the flag | the ticket number | the failing step | the approval gate that needs a human | the run's commits and agent steps |
| `characterize --headless` | the flag | absent (no ticket) | the failing step | the approval gate that needs a human (a use case's tests are approved by merging their pull request, not here) | the run's commits and agent steps |

Project-stable overrides (`process_flow:, `task_prompts:`, `node_extras:`, `node_replacements:`) live in `gh-optivem.yaml` and are read at startup.

## Autonomous session (`orchestrate`)

`gh optivem orchestrate` is the autonomous session of the story flow (optivem/gh-optivem#456, #469), beside `implement`. A program, not an agent, takes the next ticket, holds it in its In Progress status, launches a fresh agent for the step, checks the result and sets the next status. It looks the next ticket up again each turn, until no ticket waits.

```bash
gh optivem orchestrate                    # work every waiting story and bug
gh optivem orchestrate --max-tickets 1    # one ticket, then stop
gh optivem orchestrate --retries 2 --json # two fixes per ticket, the result as JSON
```

Each agent is a setting of the one loop:

| Setting | Acceptance tests writer | Code writer |
|---|---|---|
| Takes from | Acceptance Criteria Approved | Design Approved, then Acceptance Tests Approved (a story whose [design needs an approval](#design-review) moves to Design Drafted instead) |
| In progress | Acceptance Tests In Progress | Code In Progress |
| Success | Acceptance Tests Drafted | Development Done |
| Failure | Acceptance Tests Blocked | Code Blocked |
| May change | the test paths | the system paths, the use cases and business rules |
| Before the agent | a ticket with External System Contract Criteria: per declared external system, the workflow's contract cycle (the contract tests and the stub's own tests written, the DSL and the external driver adapters implemented; the contract tests must pass against the real system (a simulator is implemented when they fail; a vendor's test instance that fails them blocks the ticket), then against the stub (the stub implemented when they fail), then the stub's own tests against the stub); a failure is the step's failure, so it takes the retries; once it passed, a retry of the agent does not run it again | none |
| Checks | every external system the ticket declares (`External System: <name>`) is registered in `external-systems:`; the tests compile, fail for the right reason, each run in a configured channel (`channels:`, read from the reports of that run), check an outcome; every criterion the ticket names (UC-NNN.M) has a failing test | the story's tests (enabled first) pass, channel by channel, API before UI; the component tests and the mutation gate pass where the repo turns its inner loop on (`inner-loop.mode: test-after`); the approved tests are unchanged |
| Success action | disable the tests with the ticket number, commit, push, write their names on the ticket (its one Story tests comment, updated when a review renamed or added a test) | tidy-up when the repo's own signal (`refactor-signal.command`) fires on the changed system files (a refactorer, then the story's tests, the component tests and the mutation gate again), commit (with the enabled tests), push, the commit stage of that commit is green |
| Retries | `--retries`, default 1 | `--retries`, default 1 |

- Only the checks declare success; the agent can only report failure (`gh optivem output write failure=<reason>`). Agents never commit and never set a status. Every agent is first checked for changes outside its paths; the path hook blocks forbidden reads and edits while it works (the acceptance tests writer cannot read the system's code). An agent may run only the commands its step needs (`gh optivem system-test compile`, `system-test run`, `system start`, `output write`: never git, a status or the cloud; the acceptance tests writer neither runs its tests nor starts the system, as its checkout cannot build it), and no Claude settings file applies to it, neither yours nor the repo's (`--setting-sources ""`), so no setting widens that list. No agent may write in the git folder (its hooks, its config). The acceptance tests writer works in a checkout without the system's implementation code: a sparse checkout while it runs, put back before the checks (a crashed run's is put back by the next run; a checkout that is sparse already is left as it is).
- A failed attempt gets a fix with the failure; a fix that changed nothing about the failure stops early. Then the ticket goes to its failure status with the failure as a comment, and the unfinished work in the ticket's paths is pushed to the branch `blocked/<ticket number>` (a file outside them goes to a local git stash) (never trunk; `blocked/<number>-<time>` when that branch holds other work), named in the comment, so the fix can check it out from any machine. When no push works, it stays in a local git stash, and the comment says so. Work pushed to trunk is never set back to its queue: a run that stops after the push leaves the ticket in its In Progress status. A broken test environment (the system does not start, a browser cannot launch) stops the run, never sent to a fixer: the ticket goes back to its queue.
- It starts with the same preflight as `implement` (config, folders, repos, board, SonarCloud, tools): every problem in one message, before any ticket is taken.
- Restart: each claim writes a `Picked up by <run>` comment. A ticket in Acceptance Tests In Progress or Code In Progress with no pick-up younger than `stories.pick-up-stale-after` was left by a run that crashed or stopped, and is resumed first (a new pick-up marked `(resumed)`; the oldest live one wins). A run refreshes its pick-up (`(still working)`) every third of that limit while it works a ticket, so a ticket worked longer than the limit is never taken for an orphan. A run that stalled longer than the limit and finds, at its next refresh, that another run resumed the ticket stops working it: its work is parked and the ticket is left to that run. The claim a restart resumes is the newest pick-up that is neither a resume nor a refresh, so work pushed before several crashes in a row is still found. When its commit (`Acceptance tests for #N` / `Code for #N`) is on trunk, the agent, the checks and the steps up to the push are skipped and their results restored (the pushed commit, the test names): only the steps after the push run (the tests' names on the ticket, the commit stage). Otherwise the ticket is worked from the start.
- A P0 ticket (label `P0`) is taken first; otherwise the code writer first (closest to Done), oldest first. No ticket is claimed while the pipeline is red: a regression bug is open, or the newest commit stage run on trunk failed.
- The acceptance tests writer takes no ticket while `stories.review-limit` x `stories.reviewers` tickets wait in Acceptance Tests Drafted or In Review (`--wip-limit` overrides it).
- Stories and bugs only: a task is skipped (it still runs through `implement`), an unknown ticket type is refused.
- The system is started before each test run and recreated (`system start --restart`) only when a migration or a stub changed.
- With `--parallel`, the checkouts of the tickets that are Done are removed when the run starts, and an existing one is brought up to trunk before its ticket; the queues read each ticket's use case; a ticket that stops the run (a broken environment) lets the running ones end, and no new ticket starts. The WIP limit counts the tests being written too.
- The checkout must be clean. The session commits and pushes to trunk; each agent's prompt and outputs are kept under the system temp folder (`gh-optivem/orchestrate/<time>`).

| Flag | Default | Meaning |
|---|---|---|
| `--max-tickets` | 0 | End the run after this many tickets (0: until no ticket waits) |
| `--retries` | 1 | Fix attempts after a failed first attempt, for every agent |
| `--wip-limit` | review limit | Tickets waiting for review before the acceptance tests writer takes another |
| `--parallel` | 1 | Most tickets worked at once, each in its own checkout (a worktree per repo next to the main one, as `implement`'s batch), containers and ports; tickets on one use case run one after the other, and one ticket's failure never stops the others |
| `--json` | off | Print the result (each ticket's outcome, attempts, time, tokens and cost, the contract cycle's and the tidy-up's agents included) as JSON |
| `--trunk` | origin/HEAD | Branch to work on and push to instead of the clone's `origin/HEAD`, e.g. a `rehearsal/**` branch for a trial; the checkout must be on it, it must exist on origin (else the run stops before claiming), and it needs `--parallel 1` |
| `--workspace` | parent of CWD | Workspace root with one clone per repo |

## Developer Session (`session developer`)

`gh optivem session developer` is the Developer Session of the story flow (optivem/gh-optivem#456, #470), the human session beside the autonomous one: one per role, as in the AI SDLC article (the Three Amigos Session comes later). It hands you the ticket closest to Done, one at a time, opens one interactive Claude session per ticket with the review skill for its status, and sets the status itself after asking you: AI never sets a status.

```bash
gh optivem session developer                  # work the waiting tickets, one at a time
gh optivem session developer --max-tickets 1  # one ticket, then stop
```

| Review | Takes from | Held in | Review skill | Approved |
|---|---|---|---|---|
| blocked code fix | Code Blocked | Code Fix In Progress | `/fix-blocked-code` | Development Done |
| design review | Design Drafted | Design In Review | `/review-design` | Design Approved |
| acceptance tests review | Acceptance Tests Drafted | Acceptance Tests In Review | `/review-acceptance-tests` | Acceptance Tests Approved |
| blocked tests fix | Acceptance Tests Blocked | Acceptance Tests Fix In Progress | `/fix-blocked-acceptance-tests` | Acceptance Tests Drafted |

- Order: a ticket your last session left in its held status first (the window closed before the approval question; its `Picked up by <you> in the Developer Session` comment names you; no time-out), then a P0, then the reviews in the table's order, oldest first. A ticket you leave not finished, or that someone else took first, is not offered again in the same session.
- Per ticket: the held status and your pick-up are set, then an interactive `claude` opens with the review skill (gh-optivem's own prompt, with the ticket, its tests, the paths you may change and, for a Blocked ticket, its `blocked/<number>` branch). The skill cannot set a status: Claude may use only the file tools, the step's test and system commands (`gh optivem system-test compile|run`, `system start`), read-only git, `git fetch origin blocked/*`, `git checkout FETCH_HEAD -- <file>` and `gh issue view`; anything else is refused without asking (`--permission-mode dontAsk`). The status and tracker commands, `git commit` and `git push` are denied on top. No MCP server loads (`--strict-mcp-config`), no Claude settings file loads, neither yours nor the repo's `.claude/settings.json`, so none can widen the allowlist (`--setting-sources ""`), and `GH_TOKEN`, `GITHUB_TOKEN` and the enterprise tokens are removed from its environment.
- When you exit Claude it asks: approve, or not finished (or reopen Claude). Approve checks that only the review's paths changed, then runs the autonomous session's checks: for the tests, they compile, fail for the right reason, check an outcome and stay disabled with the ticket number (they are enabled for the checks and put back); for the code, the story's tests pass (component tests and mutation where turned on) and the approved tests are unchanged. Then any change is committed and pushed to trunk (the code's commit stage must be green) and the next status is set. A failed check keeps the ticket held and asks again.
- Not finished asks for a comment, pushes the unfinished work to `blocked/<number>`, writes both on the ticket and returns it to the queue it came from. Your answer never sends a ticket back to an agent.
- **Check before Acceptance Tests In Review** (optivem/gh-optivem#586): the switched-on system tests must pass on the draft before the ticket is taken into review. A ticket already in review is not checked again. `localStackGate` in `.claude/optivem.json` says where they run:
  - `run`: here. The draft commit is checked out, the system started and every suite of `tests.yaml` run; the checkout is put back afterwards.
  - `ci`, or not set: in the pipeline. Every required `<variant>-acceptance-stage-docker-compose` workflow (or `<variant>-acceptance-stage` for a variant without one) must have a green run on the draft commit, or on a later trunk commit that holds it. The runs' `junit-results*` artifacts decide, not their conclusion, so a run that skipped its tests proves nothing. It waits up to 3 hours, reading every 2 minutes, and never starts a workflow. A disabled required workflow is an error.
  - Which workflows are required: when the draft changed only the project's own test folders, those whose name has the system test language as a part (`java`: `monolith-java-...`, `multitier-java-...`), as the pipeline skips the other variants then. When it changed a file elsewhere, or no name has the language, all of them. The ones left out are named in the output.
  - Red on the draft commit: the ticket goes back to Acceptance Criteria Approved with the failing tests in a comment, in the pipeline without those that already failed in the newest earlier run (one that held a draft of this ticket that was sent back does not count); the acceptance tests writer gets them as its failure, with the story's tests enabled again.
  - Anything else (no run in time, results that cannot be read, red only on a later commit or in tests that failed before the draft, a broken environment) stops the session with an error, and the ticket stays in Acceptance Tests Drafted.
- The design review works on the design note alone, see [Design review](#design-review).
- Who you are: `--as`, else your `gh` login, else your git `user.name`. The checkout must be clean before a new ticket.

| Flag | Default | Meaning |
|---|---|---|
| `--max-tickets` | 0 | End the session after this many tickets (0: until no ticket waits or you stop) |
| `--as` | gh login | Who works the session, written in each pick-up |
| `--json` | off | Print the result (each ticket's review, outcome and status) as JSON |
| `--ai-reviewer` | off | An AI reviewer stands in for you (optivem/gh-optivem#571): it runs each review skill, in a version worded for an AI that decides and fixes things itself, headless (`claude -p`, the same tools as your session) and ends with `VERDICT: approve` or `VERDICT: not finished: <what is left>`; gh optivem then runs the same checks and status moves as for your answer. A check that fails after its approve sends the review back to it once with the failure, then the ticket is not finished. A reply with no verdict is asked once, in the same conversation, for the verdict alone; still none stops the session and leaves the ticket held, never approved. Its pick-ups and verdicts are written on the ticket as `<you> (AI reviewer)`, and each prompt and reply is kept in the session's log folder. For rehearsals (with `--trunk rehearsal/...`), or a real run where you choose to skip the human review |
| `--trunk` | origin/HEAD | Branch the approve step pushes to and checks the commit stage on, instead of the clone's `origin/HEAD`, e.g. a `rehearsal/**` branch; the checkout must be on it and it must exist on origin |
| `--workspace` | parent of CWD | Workspace root with one clone per repo |

### Design review

A story that changes a boundary has its design approved before any code is written (optivem/gh-optivem#557). A boundary change is a new module or package, a new external dependency, a changed public contract (API, action input, CLI flag) or a changed architecture rule. Every other story goes from Acceptance Tests Approved straight to Code In Progress.

- **Flag**: the acceptance criteria preparer lists the boundaries the story changes, and the business needs discovery asks you `Review its design before the code is written? [Y/n]`. Yes writes a `## Design Note` section on the ticket, which is the flag; no leaves the ticket without it. Until its design is approved, you can still add or remove that section by hand.
- **Flow**: Acceptance Tests Approved → Design Drafted → Design In Review → Design Approved → Code In Progress. `gh optivem` moves the story to Design Drafted when you approve its tests in the Developer Session, or when `orchestrate` or `implement` would have started its code.
- **Design note**: three sections, Boundaries, Dependencies and Test strategy. It starts with the flagged boundaries. When you take the story in the Developer Session, an agent drafts the empty parts before the review opens (optivem/gh-optivem#563): it reads the ticket, the approved tests and the code, changes nothing itself, and its draft goes on the ticket, unapproved. Text already in the note is kept, also what you write on the ticket while the agent works. The agent reads only files in the checkout and has 5 minutes. You then review and change the draft with Claude in the file `docs/adr/<ticket>-<title>.md`; only you approve it. When the drafter fails, the session says so and the review opens with the parts still empty.
- **Approve** checks that the three sections are filled in and that no other file changed, writes the note to the ticket, commits and pushes the file as an ADR, marks the note `Approved:` and sets Design Approved. When the push fails, the design is not approved: approve again to retry, in the same session or a later one. An approved design is reviewed again only when a later preparation finds a boundary change and you answer yes.
- **Not finished** writes the note back to the ticket, removes the file from your checkout and returns the ticket to Design Drafted.

## Legacy baseline (`characterize`)

`gh optivem characterize` writes a baseline of acceptance tests for an existing (legacy) system: tests that pin how the system behaves today, use case by use case, without changing the system code. It is a one-off run with no ticket; for a later gap in coverage, use a `task/cover-legacy` ticket with `implement`.

```bash
gh optivem characterize
gh optivem characterize --log-file characterize.log
gh optivem --auto characterize --headless       # auto-approve below the --confirm tier (see Auto-approve)
gh optivem -c ./myrepo-multitier.yaml characterize
gh optivem characterize --headless --approve      # approve the checkpoint the run is waiting at
```

It starts from the use cases you approved, and never writes the use case diagram or a narrative. So for each use case, by priority, approve its final narrative first:

```bash
gh optivem kickoff --existing-system   # the use cases with their priorities (see Your own product)
gh optivem use-case UC-001             # one use case, up to its final narrative
gh optivem characterize                # its tests
```

One use case per run:

1. **Check**: the run prints what is covered, from the use case diagram, the narratives and the tagged tests. Then it checks the approvals. An approval is the one [`kickoff`](#your-own-product-kickoff) and `use-case` record, so a file that changed since then is not approved.
2. **Pick**: the approved use case with the highest priority that has no tests yet. A use case it depends on (`## Use case dependencies`) goes first. One without a priority, or with one that is not a whole number from 1, goes after the others, by number, and the run names it. The system starts only after the pick.
3. **Tests**: external systems (only when the narrative has an `## External System Contract Criteria` section), acceptance tests, DSL and drivers, until the tests pass against the running system.
4. **Review**: the acceptance criteria are deleted from the narrative (the tagged tests are the spec; `gh optivem spec generate` renders them readable), and one pull request opens with the tests and that deletion. The run ends there. Merge it and run the command again for the next use case. Close it unmerged to hand the use case to a person; to have it done again, delete its branch too and run again.

**Refused**: a use case is refused when its final narrative is not written, not approved, changed since its approval, has no acceptance criterion, or has a section `## External System Contract Criteria` or `## Suspicious behaviour` that can't be read. So is one whose approved narrative is not committed yet. The message names the command to run first, e.g. "UC-002 is refused: its final narrative is not approved yet; run `gh optivem use-case UC-002` first." A use case that depends on a refused one is refused too. The run goes on with the next approved one; with only refused ones left it fails (exit 1), before the system starts. Without an approved use case diagram it fails with the `kickoff` command to run first. When every use case has tests, it says so and exits 0.

**Narrative changed after a run that did not finish**: the tests on a review branch come from the narrative that the branch started with. When the approved narrative is another one now, or the narrative was changed on the branch, the use case is refused, also when its review branch is checked out. The message names the branch. Close its pull request if it has one, delete the branch here and on origin, and run the command again: it starts the use case afresh. The run never deletes a branch itself. The criteria that the run deleted on the branch are no change.

Each use case has a ticket, "Characterize <UC>", linked from its pull request. Behaviour that the narrative lists under `## Suspicious behaviour` is pinned as it is, and each one gets a ticket labelled `human` ("keep it, or file a Bug?"). When the system does something else than a criterion says, the tests pin what the system does and the narrative stays; correct it with `gh optivem use-case narrative UC-001 --feedback "<what is wrong>"`. Every step commits, e.g. `#characterize Characterize legacy system - ACCEPTANCE TESTS (UC-001)`.

- **Safety gate**: after every commit, and once at the end, the run checks that no system code changed since it started (committed, uncommitted or new files under the system paths) and that no test assertion was removed. Either one halts the run; there is no fix agent for it. Failing tests are fixed by a characterization fixer that may edit tests, DSL, drivers, stubs and simulators, never system code.
- **External stand-ins**: stubs and simulators may change; when they do, the run restarts only them with `gh optivem system start --restart --external-only` (see [Start system](#start-system)).
- **Resume**: run the same command again on the same branch. A merged pull request is brought in and its use case is done, an open one keeps the run waiting, and a run stopped mid-way goes on on its review branch after the layers already committed there.
- **Answering a checkpoint**: `--approve` approves the checkpoint the run is waiting at without the terminal prompt; `--feedback "<text>"` answers it "no" and redoes the step with that feedback (only at a checkpoint that asks what should change). They work like `kickoff --approve` and `--feedback`, and are how a caller with no terminal (e.g. after a headless run ended with needs-approval) relays the answer: re-run with the flag and the run resumes at that checkpoint. Both answer the first human checkpoint the run reaches; each answer is used once, and the next checkpoint prompts again, or ends a headless run with needs-approval. With both, the feedback is used first and `--approve` answers the checkpoint after the redo. `--feedback` fails the run when the first checkpoint reached does not ask for changes (it is never turned into an approval), and when the run finishes without using it.
- **Flags**: the `implement` run flags (`--headless`, `--manual-agents`, `--workspace`, `--log-file`, `--log-level`, `--verbose`, `--keep-runs`, `--keep-run-history`, `--show-prompt`, `--reference`; see [Flags](#flags)). No `--target`, `--channel` or `--autonomous`; `--auto` is the root flag.
- **Headless result**: with `--headless` the run follows the [headless result](#headless-result) contract (final JSON line on stdout; exit 0 done, 1 failed, 2 needs-approval); `issue` is absent because there is no ticket.
- **Shop as pattern source**: shop is the reference agents read for patterns, a greeter only provides plumbing. Clone `optivem/shop` next to the legacy repo and run `gh optivem characterize --reference ../shop`; the agents are then told its absolute path and read it, never modify it. The folder must exist (a missing one fails the run before it starts). Without `--reference` the agents see no reference.
- `kind: system` projects only (monolith and multitier); refused on `kind: component`.

## System verbs

Every `system` verb below is `kind: system` only: on a `kind: component` project they are refused by name, since there is no system to build, boot, probe, or compile. See [Project kind (`kind:`)](#project-kind-kind).

### Compile system

Source-level compile of the system tier (`dotnet build` / `./gradlew compileJava` / `npx tsc --noEmit`), dispatched per-tier by the `lang:` field in `gh-optivem.yaml`.

```bash
gh optivem system compile                 # system tier only
gh optivem compile                        # shortcut: system + component-test + system-test tiers (halts on first failure)
```

`compile --all-configs` compiles every `gh-optivem-*.yaml` in the current directory, each in its own `gh optivem -c <config> compile`, continues past a failure, prints one summary and exits non-zero when any config failed. `*-legacy.yaml` variants are skipped: they compile the same code as their non-legacy sibling.

Before compiling, `compile --all-configs` checks coverage, so no project is silently left out: every project directory (a directory under `system/monolith/`, `system/multitier/`, `system-test/` or `external-systems/` holding a `build.gradle*`, `package.json`, `*.csproj`, `*.sln` or `*.slnx`) must be named by some config, legacy ones included, and every `system/...`, `system-test/...` or `external-systems/...` path a config names must exist. A project with no system under test registers through its own `kind: component` config. Any mismatch stops the run before it compiles anything.

`compile` is the source-level build — distinct from `system build` (`docker compose build` / container image build). The two must not be conflated.

### SonarCloud analysis (`sonar`)

Runs the SonarCloud analysis of one project of the config, locally or from a workflow in one line, so a repo needs no per-project `run-sonar.sh` and no local `sonar-scan` action. `--project` is the path of a tier in the config (`system.path`, a backend, frontend or backend-service path, or `system-test.path`); its `lang` picks the scanner and its `sonar-project` the key, with the config's `sonar.organization`. The token is `SONAR_TOKEN`.

```bash
gh optivem sonar -c gh-optivem-monolith-java.yaml --project system/monolith/java
gh optivem sonar --project system-test/typescript
```

| lang | scanner |
|---|---|
| java | `./gradlew build sonar` (system tests: `classes testClasses sonar`) |
| dotnet | `dotnet sonarscanner begin`, `dotnet build <the one .sln/.slnx>`, `dotnet sonarscanner end` |
| typescript | `npx sonarqube-scanner` (sources `src`; system tests `src,tests`) |

Extra scanner settings, such as issue ignore rules and exclusions, go in the tier's `sonar-properties` map in the config (property name to value), or as `--property name=value` flags (repeatable; a flag wins over the config). They are passed as `-D` arguments (Gradle, the npm scanner) or `/d:` arguments to `dotnet sonarscanner begin`. `sonar.sources` replaces the TypeScript default. The key, name, organization, host and token come from the config and `SONAR_TOKEN` and can't be set this way.

```yaml
system-test:
  path: system-test/dotnet
  lang: dotnet
  sonar-project: acme_shop-tests-dotnet
  sonar-properties:
    sonar.exclusions: "**/Legacy/**"
    sonar.issue.ignore.multicriteria: e1
    sonar.issue.ignore.multicriteria.e1.ruleKey: csharpsquid:S2699
    sonar.issue.ignore.multicriteria.e1.resourceKey: "Tests/**"
```

```bash
gh optivem sonar --project system-test/dotnet --property 'sonar.exclusions=**/Legacy/**'
```

A SonarCloud step is retried up to 4 times on a transient failure (5s, 15s, 45s apart). When every attempt ends on an HTTP 5xx, SonarCloud is down: the command warns (a GitHub Actions annotation and job summary in CI) and exits 0, with no analysis for that commit. Any other failure (auth, a missing project, a build or scanner error, a failed quality gate) exits non-zero at once; nothing is skipped silently. In CI it writes `skipped=true|false` to `$GITHUB_OUTPUT`.

### Build system

`docker compose build` for every entry in `systems.yaml`.

```bash
gh optivem system build
gh optivem system build --rebuild         # force full rebuild (no layer cache reuse)
```

### Start system

`docker compose up -d --build` + wait for health.

Plain `start` always rebuilds, so a stack never runs an image older than its source; Docker's layer cache keeps an unchanged rebuild to a few seconds. A stack that already responds is not torn down: Compose recreates only the services whose image changed. A stack that does not respond is torn down first (clearing stray containers). In CI the pipeline compose files pull the system under test via `image:` only, so `--build` touches only the services that declare `build:` (the simulators).

```bash
gh optivem system start
gh optivem system start --restart         # also force-recreate every non-persistent service (reloads stub mappings, re-runs migrations) even when no image changed; the database keeps running
gh optivem system start --restart --external-only   # recreate only the external-system stubs/simulators; the system under test keeps running
gh optivem system start --system stub     # start only the systems.yaml entries with this label (repeatable or comma-separated); other stacks are left as they are
gh optivem system start --suite acceptance   # start only the systems these suites run against (each suite's `system:` in tests.yaml); also with --restart
gh optivem system start --system real --ui-dev   # multitier hot-reload UI: the stack in Docker without the frontend, then the frontend dev server in the foreground (Ctrl-C stops it; the stack keeps running until system stop)
gh optivem system start --log-lines 200   # lines of compose logs to dump on health-probe failure (default 50)
gh optivem system start --up-timeout 10m  # per-attempt timeout for `docker compose up -d` (default 5m)
gh optivem system start --take-over        # start even though another checkout/systems config owns the running stack (the owner record is kept until system stop / clean; a record with nothing running is reclaimed silently; system-test run only warns)
gh optivem system stop --take-over         # stop/clean (also `system clean --take-over`) a stack another checkout/systems config owns; without it that is refused while the stack is running. The bare `gh optivem test` also records and checks the owner and takes --take-over
gh optivem system stop --reclaim-memory   # Windows/WSL2: after compose down run `wsl --shutdown` to free the VM memory (vmmem), only when no other container runs; no-op with a note on other OSes. Without the flag, stop on Windows prints a hint with the VM memory
```

`--external-only` (requires `--restart`) narrows the recreate to the external-system stand-ins: the compose services whose build context or bind-mount source lies under a `stub.path` / `simulator.path` of the `external-systems:` registry in `gh-optivem.yaml`. The system under test and the database are not rebuilt or recreated (`--no-deps`). It is an error when `--restart` is missing, when the registry declares no stand-in paths, or when no compose service matches them. `characterize` uses it after a stub or simulator changes.

`--system` and `--suite` limit a start to the systems a run needs; without them every entry in `systems.yaml` starts, as before. `--suite` reads each suite's optional `system:` field in `tests.yaml` (the label of the `systems.yaml` entry it runs against, e.g. `system: stub` on every acceptance suite); group aliases such as `acceptance` expand first, and when a selected suite has no `system:` the start falls back to every system with a note. The story flow binds the suite of the verify that follows each plain start, so an acceptance cycle starts only the stub stack. `system-test run` likewise health-probes only the systems its selected suites declare (every system when one has no `system:`), so a stub-only start passes an acceptance run.

Before `docker compose up`, `system start` checks every host port the stack publishes (`docker compose config`) against the host side of the published ports of every running container (one `docker ps` call). A port held by a container of another compose project (read from its `com.docker.compose.project` label), for example a second agent's stack on the same docker host, fails the start right away: `host port 8192 is held by container shop-b-backend-1 (compose project shop-b)`. Free ports and ports held by the stack's own project pass, and when docker cannot be queried the check is skipped (compose then reports the conflict itself).

`system start` builds every stack from the working copy (`docker compose up -d --build`), waits until it answers and ends with each component's URL and the stop command, so it replaces a hand-written "build and start locally" script: `gh optivem system start --system real` starts only the real stack, and `--restart` also recreates services whose image did not change.

`--ui-dev` (multitier only) is the hot-reload UI mode: it starts the stack without the frontend (the compose service and `systems.yaml` component named `frontend`), then runs `npm install` (only when `node_modules` is missing) and `npm run dev -- --strictPort` in `system.frontend.path` in the foreground. The dev server gets `BACKEND_API_URL`, and `VITE_KEYCLOAK_URL` when the system has a `keycloak` component, from the started system's component URLs (a linked checkout's port offset included), so its `/api` proxy and sign-in reach the stack in Docker. It needs exactly one system: with several in `systems.yaml`, pass `--system <label>`. Port 5173 is the stack's allowed origin, so the start fails before the Docker build when something already answers there. Ctrl-C stops the dev server; the stack keeps running until `system stop`. It is refused with `--external-only`.

### One stack per checkout

Two checkouts of one project (for example a story worktree each) run their stacks side by side. The main checkout keeps the compose project names and host ports of its compose files. A linked git worktree (`git worktree add`) gets its own, derived from the checkout's path, so they are the same on every run:

- compose project `<name>-<suffix>` (e.g. `my-shop-stub-1a2b3c4d`), so its containers, volumes, networks, [stack lock](#stack-lock) and owner record are its own;
- a host-port offset (between 10000 and 55000) added to every published port, to the `localhost:<port>` URLs in the services' environment (token issuer, CORS origins, Keycloak hostname) and to the `systems.yaml` probe URLs;
- the suffix on `container_name` and on the image name of every built service, so one checkout's build never replaces the image the other one runs.

The compose files are not changed: every command that drives the stack (`system build` / `start` / `status` / `stop` / `clean`, `system-test run`, `test`) writes a generated compose file per system (the resolved `docker compose config` with these changes) to `<state dir>/stacks/<project>/<label>.compose.json` and runs compose with it, printing one line per system (`Checkout <path>: system stub runs as compose project my-shop-stub-1a2b3c4d, host ports +23456`).

`system-test run` and `test` export each system's own URLs to the test suites as `<NAME>_URL_<LABEL>`: the origin of every component and external system URL, the name and label upper-cased with non-alphanumerics as `_` (e.g. `BACKEND_API_URL_STUB=http://localhost:31568`, `ERP_API_STUB_URL_STUB`), like `KEYCLOAK_URL_<LABEL>`. They are exported only for a checkout with an offset, and a value already set in the environment wins, so the main checkout and CI are unchanged. Two separate clones (not worktrees) are both main checkouts and still share one stack.

### Probe system status

Snapshot probe of every component + external-system URL in `systems.yaml`. Prints `OK` or `DOWN` per entry and exits non-zero if any are DOWN, so it can be used in shell pipelines.

```bash
gh optivem system status
gh optivem system status --timeout 5s    # per-URL probe timeout (default 2s)
```

No retries, no waiting — pair with `system start` for the lifecycle ("did it come up?").

### Stop and clean

```bash
gh optivem system stop     # docker compose down + container cleanup
gh optivem system clean    # docker compose down -v --rmi local
```

`clean` deletes volumes + locally-built images. Analog of `dotnet clean` / `./gradlew clean`: deletes build outputs without touching the dependency cache (registry-pulled images are kept). Chain it explicitly for a fresh start: `gh optivem system clean && gh optivem system-test run`.

### Stack lock

Several sessions or agents on one machine share one docker host, and two commands driving the same stack at once corrupt each other's state. `system-test run`, `system start`, `system stop` and `system clean` therefore take one lock per stack before they touch it:

- The lock is a file per compose project (`<state dir>/stacks/<project>.lock`, where the state dir is `$XDG_STATE_HOME/gh-optivem` or `~/.local/state/gh-optivem`, and `%LOCALAPPDATA%\gh-optivem` on Windows). Every checkout that drives the same compose project shares it; a linked worktree has a compose project of its own ([One stack per checkout](#one-stack-per-checkout)). It records the pid, start time and command, and is removed when the command exits, also on an error. On Ctrl+C or SIGTERM the signal is passed to the running child processes (docker compose, the test runner), no further work starts, and the lock is removed once they have ended; the command then exits with 130 (SIGINT) or 143 (SIGTERM). A second signal exits at once and leaves the lock to the stale-lock check.
- A second command while the lock is held exits non-zero naming the holder: `stack shop is in use by pid 4242 (gh optivem system-test run --suite acceptance) since 2026-12-05 10:00:00`.
- A lock whose process is no longer running is stale: it is replaced and one line says so (`Removed stale lock for stack shop: pid 4242 (...) is no longer running.`).
- `--wait` queues behind the holder instead of failing; waiters get the lock first come, first served.

```bash
gh optivem system-test run --wait    # queue behind another session's run instead of failing
gh optivem system stop --wait
```

`system-test setup` takes a lock of its own per tests directory (`<state dir>/setup/setup-<dir name>-<hash of the path>.lock`, nothing is written into the tests directory): a second setup in the same directory waits for the first, fails after 15 minutes naming the holder, and replaces a lock whose process is gone.

The lock serialises commands; it does not decide who owns a running stack between commands. Use one session per docker host and checkout for system tests.

## Tests

Tests are organised as two **levels**, each with its own noun and the same `run` / `setup` / `compile` verb set:

- **`component-test`** — the commit-stage suites declared in each component's `component-tests.yaml`. No compose, no system lifecycle, no health probe: each suite's command runs in the component directory. A test kit at `system-test.path` that has its own `component-tests.yaml` (for its unit or architecture tests) is a component too, named `system-test`; without that file it is skipped.
- **`system-test`** — the suites declared in `tests.yaml`, run against an already-running system.

The bare verb **`gh optivem test`** is the for-all aggregate: it walks every level cheapest-first, halting on the first failure.

On a `kind: component` project the `component-test` level works unchanged, the `system-test` verbs are refused, and `test` runs the component-test suites and stops. See [Project kind (`kind:`)](#project-kind-kind).

### Run everything (pyramid order)

```bash
gh optivem test                           # component-test suites → system start → system-test run → system stop
gh optivem test --assume-running          # CI: skip the start/stop, the caller owns the system lifecycle
gh optivem test --restart                 # start the system as `system start --restart` does
gh optivem test --suite legacy            # the legacy suite of system-test.suites: (latest by default)
gh optivem test --all-configs --restart   # every gh-optivem-*.yaml, legacy included: one start/stop each, one summary
```

`test --all-configs` runs `gh optivem -c <config> test` for every `gh-optivem-*.yaml` in the current directory, legacy variants included, so each config gets its own system start and stop. A config whose `system-test.suites:` map names more suites than `latest` also runs once per other suite (`-c <config> test --suite legacy`). `--restart`, `--wait`, `--take-over` and `--assume-running` are passed on to every config. It continues past a failure, prints one summary and exits non-zero when any config failed.

`test` manages the system lifecycle itself by default. CI already starts and stops the system explicitly around its acceptance stage, so it passes `--assume-running` to avoid double-managing it. While it drives the stack it holds the per-stack lock like `system start`; `--wait` queues behind another holder instead of failing.

### Component tests

```bash
gh optivem component-test run                                  # every suite × every component
gh optivem component-test run --suite unit                     # narrow to one suite id (repeatable, comma-separated, or a suiteGroups alias)
gh optivem component-test run --suite component --component backend   # narrow to one component (repeatable, comma-separated)
gh optivem component-test run --component system-test          # only the test kit's own suites (<system-test.path>/component-tests.yaml)
gh optivem component-test run --test T1,T2                     # narrow to given test names
gh optivem component-test run --sample                         # use each suite's sampleTest field as the test name
gh optivem component-test run --list                           # print each component's suite ids and exit
gh optivem component-test setup [--component backend]          # run each component's setupCommands
gh optivem component-test compile [--component backend]        # compile the component-test tier
```

`--suite` / `--component` narrow the run for local feedback only; CI gates on the full run. Pending suites print a notice and pass; suites that need Docker fail fast when no daemon is reachable. Each suite ends with `<suite>: passed N, failed M, skipped K` (also when it failed), read like `system-test run` from the report the suite wrote during this run: its `testCountPath` in `component-tests.yaml`, or its `testReportPath` when that is itself XML, TRX or JSON; otherwise `<suite>: counts unavailable (<reason>)`.

### System tests

```bash
gh optivem system-test setup     # run setupCommands from tests.yaml (npm ci, restore, compile test sources, ...)
gh optivem system-test compile   # source-level compile of the system-test tier only
```

> [!WARNING]
> The system must already be running (`gh optivem system start`). `system-test run` health-probes every entry in `systems.yaml` first; if any aren't up, it errors out with "start it first with `gh optivem system start`" rather than silently starting them.

```bash
gh optivem system-test run                       # every suite against the already-running system
gh optivem system-test run --suite smoke         # run only the suite with this id
gh optivem system-test run --suite acceptance-api --suite acceptance-ui   # multiple suites, repeatable
gh optivem system-test run --suite acceptance-api,acceptance-ui           # ...or comma-separated
gh optivem system-test run --suite acceptance    # group alias: expands to every acceptance-* suite
gh optivem system-test run --list                # print suite ids from tests.yaml and exit
gh optivem system-test run --test "MyTest"       # narrow to one test name (substituted into the suite's testFilter)
gh optivem system-test run --test T1 --test T2   # multiple names, repeatable
gh optivem system-test run --test T1,T2          # ...or comma-separated
gh optivem system-test run --sample              # use each suite's sampleTest field as the test name
gh optivem system-test run --suite acceptance --use-case UC-001,UC-003.2   # only tests tagged with these use cases
```

Each suite ends with one line `<suite>: passed N, failed M, skipped K`, also when it failed. The counts come only from the report the suite wrote during this run (its `testCountPath`, or its `testReportPath` when that is itself XML, TRX or JSON): TRX failed = failed + error + timeout + aborted and skipped = notExecuted; JUnit XML failed = failures + errors and skipped = skipped; Playwright JSON failed = unexpected, skipped = skipped, and a flaky test counts as passed and is shown as `(flaky F)`. A suite with neither or no report written this run prints `<suite>: counts unavailable (<reason>)`, never an earlier run's numbers. The closing table looks like this (`-` marks unavailable counts; the Total row sums the available ones, reads `Total (partial)` when some suites have no counts, and shows `-` when none has):

```
Suite Results:
-----------------------------------------------------------------------------------------------
  Suite                                         Status    Passed  Failed  Skipped  Duration
-----------------------------------------------------------------------------------------------
  latest - Smoke (stub)                         PASSED         3       0        0  00:04.120
  latest - Acceptance (API)                     FAILED        11       1        2  00:31.004
-----------------------------------------------------------------------------------------------
  Total                                         FAILED        14       1        2  00:35.124
-----------------------------------------------------------------------------------------------
```

A suite whose command invokes `playwright` needs the project-local binary (`node_modules/.bin/playwright`, `.cmd` on Windows) in the suite directory or a parent up to the repo root (npm workspaces hoist `node_modules`). The check runs after the suite's own `testInstallCommands`. When it is missing the suite fails with "local Playwright not installed in <dir>; run `gh optivem system-test setup`" and its command is not run, so `npx` never downloads a different Playwright version. The scaffold verify step makes the same check before it runs the suites.

What a `--test` token matches depends on the language:

| Language | `--test` token matches | Example |
|---|---|---|
| Java | the test method (`--tests '*.<test>'`); `Class.method` also works | `shouldPlaceOrder`, `PlaceOrderTest.shouldPlaceOrder` |
| .NET | a case-insensitive substring of the fully qualified test name (`DisplayName~<test>`), so `Class.Method` works | `ShouldPlaceOrder`, `PlaceOrderTest.ShouldPlaceOrder` |
| TypeScript | a Playwright `--grep` regular expression on the test title | `shouldPlaceOrder` |

`|` is alternation in every language: `--test "A|B"` is the same as `--test A,B`, and each name must execute in some selected suite, otherwise the run fails with `requested test(s) never executed`. A `|` inside `()`, `[]` or `{}` is part of a regular expression and is not split: `--test "place(Order|Cart)"` is one token, and it counts as executed when it matches an executed test name as a case-insensitive regex. Java and .NET names also count as executed when the token matches the class-qualified name in the report. A .NET filter expression such as `(FullyQualifiedName~A|FullyQualifiedName~B)` counts as executed when any of its operands matches, and a Java wildcard such as `Foo*` is matched as a glob, not a regex. `--suite` restricts the run to the selected suites; no other suite runs.

A filtered run (`--test`, `--sample`, `--use-case`) merges its results into the earlier ones instead of replacing them: before the run the JUnit XML files under the spec gate's results path (derived from the gh-optivem config's `system-test`) are read, and afterwards every earlier test case the run did not produce is put back (per test case, matched by class name and test name, the newer result wins). A result file the run deleted is restored only while its test classes still exist in the tests tree (a renamed or deleted class's file stays gone), earlier cases go back into the `<testsuite>` of the same name with its `tests`/`failures`/`errors`/`skipped` counters updated, and files of suites that did not run are left alone, so `spec status` after a full run and a `--test` rerun still shows every suite. An unfiltered run replaces results as before.

`--test` cannot be combined with multiple `--suite` values — a test name is substituted into one suite's `testFilter`, so applying it across suites is ambiguous. Narrow to a single `--suite`, or run the command once per suite.

`--use-case` narrows every selected suite to the tests tagged with the given use cases. A criterion ID (`UC-003.2`) is reduced to its use case, so all `UC-003.*` tests run; each use case must be declared in the project spec (the `specDir` of the gh-optivem config's `spec:` section), and an empty value runs the whole suite. The filter is built per `system-test.lang`: .NET injects `&(tag~UC-001.|...)` into the suite's `--filter '...'`; Java expands each use case to its criterion IDs (from the spec and the `@Tag("UC-NNN.M")` literals in the tests) and ANDs them into `-DincludeTags`; TypeScript greps Playwright native tags (`@UC-001.`), ANDed with an existing `--grep`. It cannot be combined with `--test` or `--sample`, needs at least one selected suite with a `testCountPath`, and fails if the selection executes zero tests.

Multi-test semantics depend on the suite's `testFilter` in `tests.yaml`. The runner combines multiple `--test` values per `testFilterJoin`: `"or"` (default) joins names with `|` and substitutes once — works for playwright/jest (`--grep 'T1|T2'`) where `|` is alternation at the value level; `"repeat"` substitutes the whole `testFilter` once per name and concatenates — required for gradle (`--tests T1 --tests T2`) where the flag itself must repeat; `"fragment-or"` (for `&`-prefixed injection fragments) substitutes per name, joins with `|`, wraps in `( ... )`, and injects as one expression — required for dotnet (`&(DisplayName~T1|DisplayName~T2)`) whose `--filter` parser ORs full property terms, not bare values. Practical ceiling on Windows is ~600 typical test names per invocation (the OS caps each command line at 32K characters).

## Auto-approve

`gh optivem` prompts on every confirmation by default. To run unattended, opt into auto-approve policy with `--auto`:

```bash
gh optivem --auto implement 42                           # truly autonomous: prompt only on human-tier sites
gh optivem --auto --confirm=system-commit implement 42   # narrower: still prompt on both commit tiers (and human)
gh optivem --auto --confirm=system-agent implement 42    # narrower still: prompt from production-agent dispatch upward
```

`--auto` is a root-level persistent flag. `--confirm` takes a **single tier**, which becomes the *threshold floor*: sites at or above the floor still prompt, sites strictly below it auto-yes. The tiers, ordered low-to-high by stakes:

| Tier | Covers |
|---|---|
| `command` | execute-command workflow nodes (compile / build / start / test run). Cheap, no AI cost, no global state mutation. |
| `system-agent` | execute-agent for production code (`implement-*`, `update-*`, `refactor-system`). AI cost; produces reviewable diffs. |
| `test-agent` | execute-agent for tests (`write-*-tests`, `refactor-tests`) and for the business needs preparation (`find-open-questions`) and the acceptance criteria draft (`draft-acceptance-criteria`). Tests-as-contract — ranked above `system-agent` because broken tests mask regressions. |
| `system-commit` | commit node after a production-agent phase. Persistent git write. |
| `test-commit` | commit node after a test-agent phase. Persistent git write of the test contract. |
| `human` | fix-`*` agents, the business needs discovery and acceptance criteria review sessions, workflow STOP nodes, release. Top tier — always prompts, cannot be auto-yes'd at any reachable floor. |

Default `--confirm` when `--auto` is set and `--confirm` is omitted: `human` — i.e. truly autonomous, everything below the human tier auto-yeses. Pass a lower tier to keep prompting on it and everything above it.

A story run (a Feature ticket) never prompts below the `human` tier, with or without `--auto`: its test review (Tests In Review on the ticket) is the human gate, so the per-step approvals before and after each agent and command are skipped. The `human` tier (fix agents, refinement, workflow STOP nodes) still prompts, and every other ticket kind keeps its per-step prompts.

> [!WARNING]
> `--confirm` is a single tier, not a list: a comma-separated value (`--confirm=system-commit,human`) is rejected. An explicit empty `--confirm=` resolves the floor to the lowest tier, which makes *every* site prompt — the opposite of autonomous.

Environment variables:

- `GH_OPTIVEM_AUTO=true` — same as `--auto`.
- `GH_OPTIVEM_CONFIRM=<tier>` — same as `--confirm=<tier>`.

Flag overrides env; both override default. A one-line banner is emitted to stderr at command start showing the resolved policy and where each part came from:

```
Auto: true (auto-source: flag, confirm-source: default → floor=human)
```

The per-command `--yes` flag on `commit` skips the per-repo confirmation directly, independent of `--auto`. The two do *not* compose: the cross-repo `commit` prompt is registered at the `human` tier, so `gh optivem --auto commit "msg"` still asks per repo — `--yes` is the only way to skip it. Because `--yes` removes the human review of the staged file list, it refuses a blanket `git add -A` unless you opt in with `--all` (or scope the stage with `--paths`) — and refuses untracked files unless you add `--include-untracked`. This keeps unrelated working-tree changes (e.g. parallel-agent WIP) from being swept into a scripted commit.

## Cross-repo operations

`commit`, `sync`, `actions status`, `lint-history` and `stale-branches` act on the **current repo only** by default, even when a `*.code-workspace` file is reachable; the "Mode: single repo" banner says so. Pass `--workspace` to opt into every repo:

- `--workspace` (no value) — widen to every folder of the workspace file, found via the `$GH_OPTIVEM_WORKSPACE` env var (which only locates the file; it never widens the scope by itself) or a walk-up from the current directory. With no workspace file found, it fails with an error saying how to fix it.
- `--workspace <dir>` — widen to the workspace file in that directory.
- `--repo <name|path>` (`commit`, `sync`; repeatable) — pick one repo of the workspace, by name or by the path of a workspace clone; it implies `--workspace`. `commit` also takes the path of a git clone (its top folder) that no workspace file names, from any folder, with no workspace needed (`./name` for one in the current folder: a bare name is only looked up in the workspace); `sync` does not. A value that matches nothing fails with an error listing the workspace repos, before any repo is touched. `--paths` still requires `--repo`.

`rate-limit` is a single API call with no scope.

`tickets acceptance start|pass|fail` acts on the current repo only. Only the acceptance stage runs the full suite, so it decides Done, in batches (optivem/gh-optivem#394). The run's range is the tickets referenced (`owner/repo#N`, bare `#N` = this repo) by the commits in `--since..HEAD` (default: since the previous successful run of `--workflow`, default `$GITHUB_WORKFLOW`; else HEAD only), plus every open story of the current repo still `In Acceptance`: a story is `Done` only when a whole run passes, so one left `In Acceptance` by a failed run is in the next run's range even when its commits are older than `--since`. A story (a ticket with a `status:` label) moves by its status: `start` sets each `Development Done` story to `In Acceptance` (a story in any other status, e.g. one whose tests' commit is in the range while they are in review, is skipped); `pass` sets each `In Acceptance` story to `Done`, comments "Acceptance passed: <run-url>" and closes it; `fail --results <dir>` reads the run's JUnit XML reports (every `*.xml` under `<dir>`, recursively; an `.xml` file whose root is not `<testsuites>`/`<testsuite>`, e.g. `failsafe-summary.xml`, is skipped) and matches each failing test (a `<testcase>` with a `<failure>` or `<error>`) against the test names each `In Acceptance` story recorded in its `Story tests` comment. A story whose test failed goes back to `Code In Progress` with a comment "Acceptance failed: <run-url>" naming its failing tests; sent back a second time (counted from its "Acceptance failed" comments, one per distinct run URL) it also gets the `human` label. A re-run of the same workflow run (same run URL, any attempt) changes nothing twice: a story that already has this run's `Acceptance failed` comment is not moved or commented again, and a regression Bug already open for the run is not filed again (optivem/gh-optivem#400). Every other story stays `In Acceptance`. Failing tests on no ticket's list file one Bug per run, "Regression: <tests>", labelled `regression` and `P0`, in `Ready`, naming the run, each test with the story whose `Story tests` comment records it (or that none does), and every user story that entered the run, read from the stories' status, never from commits (optivem/gh-optivem#559); a missing label is created. The Bug is filed before any story moves. When the run's stories or the recorded tests can't be read, the command stops with an error naming the run: it files no Bug and moves nothing. Each recorded test carries its class (Java/C#: `Fully.Qualified.Class#method`; Playwright: `file#title`), so a failing test matches on class and name and a same-named test in another class never sends back the wrong story (optivem/gh-optivem#401); an old comment's bare name is still read, and a bare name that matches failing tests in more than one class stops the command with an error naming them, before any story moves. A testcase name matches a recorded name when it equals it, or equals it once its parameters (`place(String)[2]`, `Ns.Cls.Place(sku: "A")`), its class prefix (`Ns.Cls.Place`, the .NET JUnit logger) or its Playwright describe prefix (`Describe › title`) are dropped; a recorded title with a space also matches a name ending in a space and that title (older Playwright). A ticket with no story status: `start` sets an open one to `In Acceptance` (a closed one is skipped), `pass` sets it to `Done`, comments and closes it. `fail` judges it by the tests in its own `Story tests` comment (optivem/gh-optivem#535): only when one of them failed in the run is it reopened, set to `Ready` and commented "Acceptance failed: <run-url>" naming them; a ticket whose tests passed, that has none, or that an earlier successful run verified is left alone, with a line saying why. A failing test that no ticket in the run owns is a regression and files the Bug above. `fail` with no `--results`, results that cannot be read or parsed, or reports with no failing test stops with an error naming the directory, before any ticket is read or moved: it never guesses. The status is one of the tracker's statuses with its GitHub mapping (the native issue status plus one `status:` label); no settings are read. A ref whose issue does not exist is a warning and is skipped; auth failures, 5xx and any other unexpected answer, a failed listing or comment read included, fail the run. `--run-url` defaults to the GitHub Actions run URL and is required for `pass` and `fail`.

`tickets list|status|move|epics` read and move tickets by hand (optivem/gh-optivem#546), on GitHub's native issue status, over REST only, so they also work where GraphQL is blocked. They act on the current repo (from the `origin` remote; `--repo owner/repo` overrides it). `tickets list <status>` takes `backlog`, `ready` (= `Todo`), `inProgress`, `inReview`, `done` or a native name, or `intake` (`Backlog` plus issues with no status); it orders by priority label (none counts as `P2`), then oldest, with the in-flight epic's sub-issues first among the places epics' sub-issues take, and leaves out `run` tickets. `tickets move <issue> <status>` sets the native status and adds no `status:` label; it refuses a story (a ticket with a `status:` label), and a move to `In progress` also moves open parents in `Backlog`, `Todo` or no status. `tickets status <issue>` prints the status, `tickets epics [<owner/repo>...]` the open epics with their progress. `list` and `epics` take `--json` (one object per line; `--help` names the fields), and `--ignore-label <label>` (repeatable, any case) to leave out the issues with that label before the in-flight epic is picked and the epic counts are made. A sub-issue labelled `pending-verification` (any case) only waits for its reporter, so it does not make its epic in flight and `epics` does not count it as in progress or in review. A repository that cannot be read is an error, never an empty list.

`tickets link|unlink <issue>` add or remove one native link, `--blocked-by <issue>` or `--parent <issue>`, also across repositories (optivem/gh-optivem#547); a link that exists, or removing one that does not, changes nothing and exits 0, and an issue that has another parent is refused. `tickets links <issue>...` prints each issue's blockers, parent and sub-issues with their open or closed state (`--json`: one object per issue). Issues are `owner/repo#N`, `#N`, `N` or a URL; a repository that is not attached to a cloud session exits 5.

`code-review check` acts on the current repo only: the non-blocking code review after the fact (optivem/gh-optivem#396). Code gets no review before Done, so the review happens later, on a batch, and nothing waits for it. The check reads the `last-code-review` tag (on `origin`) and counts, since the tagged commit: the stories Done (closed issues of type Story with status Done, closed since the commit's date), the changed lines (added plus deleted, `git diff --numstat`) and the days. When any count reaches its threshold, or there is no tag yet, and no review ticket is open, it runs the AI first pass (the read-only `code-reviewer` agent, headless) and opens one issue labelled `code-review` naming the commit range and head. The first pass includes a test-gaming check: tests weakened or deleted, assertions removed, tests still disabled, test-only branches in production code, hard-coded expected values. The person handles the ticket and turns findings into refactor or bug tickets; when the latest review ticket is closed, the next `check` moves the tag to the head the ticket recorded and pushes it. While a review ticket is open, `check` does nothing. A failed git or GitHub read, or a failed AI first pass, fails the command: a count is never read as zero and no ticket is filed without its first pass. The clone needs the history back to the tag (a shallow clone fails the count). **Who runs it, and where** (optivem/gh-optivem#403): the check runs a Claude agent, and Claude runs only on the user's own PC, never in CI, so no CI workflow calls it (the acceptance stage does not, optivem/shop#510). `/optivem:implement` runs it on the PC at the end of each run that shipped at least one commit, in each repo the run worked in, and reports the outcome in its hand-back (optivem/claude-skills#820); it can also be run by hand from the repo's clone. The thresholds (any one is enough) come from `gh-optivem.yaml`:

```yaml
code-review:
  stories: 5   # stories Done since the tag (default 5)
  lines: 500   # changed lines since the tag (default 500)
  days: 14     # days since the tagged commit (default 14)
```

`sync` integrates each repo the way its `branchingStrategy` setting says (`.claude/optivem.json` in the repo, then `~/.claude/optivem.json`, default `trunk-based`):

| `branchingStrategy` | On a work branch | On the default branch |
|---|---|---|
| `trunk-based` | pull `--rebase`, then push; a branch with no upstream is pushed with its upstream set (`rehearsal/*` never is) | the same |
| `scaled-trunk-based` | rebase on the default branch, then push; `--force-with-lease` when that rewrote pushed commits, refused when some are by someone else | pull only; local commits are refused |
| `feature-branching` | merge the remote branch and the default branch in, then push | pull only; local commits are refused |

The default branch is never force-pushed. A repo with uncommitted changes to tracked files, with no `origin`, or whose pushes another run holds is skipped with a line saying so. In a pull `--rebase`, a conflict where both sides only added lines at the same place keeps both, the remote's lines first, and names the file; any other conflict is aborted, leaves the repo as it was and names the files. `sync` exits 0 (skipped repos included), 1 when a repo failed, 6 on a conflict, 7 when a repo was refused; with several repos 6 wins over 7, and 7 over 1.

While it pulls and pushes, `sync` holds the clone's lock (`optivem.lock/pid` in the common git dir), shared with the optivem plugin's scripts: a second sync waits for the first, and a lock whose process is gone, or still held after `OPTIVEM_LOCK_STALE` seconds (default 120), is taken over. A clone owned by another implement run (`optivem-owner` in the git dir) prints a note and still syncs.

`commit` commits first, then integrates with the same code as `sync`: the same strategies, added-lines rule and exit codes, all under the clone's lock. A clone with no `origin` or a `rehearsal/*` branch is committed locally only. On a detached HEAD, and during a stopped rebase, nothing is committed (exit 7): the commit would be on no branch. `--allow-detached` commits on a detached HEAD anyway, locally only, for a caller that pushes `HEAD` itself (the ATDD process passes it: its per-story worktrees are detached at trunk); a stopped rebase is still refused. A `--paths` entry under which nothing changed is named and nothing is committed (exit 7), on a clean tree too. With `scaled-trunk-based` or `feature-branching`, a commit on the default branch is refused (exit 7), naming the work branch to create. An existing `.git/index.lock` fails the repo with the fix in the message and is never removed. With `--paths`, uncommitted changes outside the paths ride through the pull in an autostash, and what was staged outside them is left out of the commit; a mode change staged with `git update-index --chmod` is committed when only the listed paths are staged. A declined or failed `--paths` commit takes back only what it staged itself: what was staged before, or by another process meanwhile, stays staged. `--paths-from <file|->` reads one path per line, names with spaces included, with no limit on the list's length. A Claude-made commit with a generic message (`Sync changes`, `Update`, `WIP`) that touches product code is refused; the clone's `productCodePaths` setting (`.claude/optivem.json`) names that code, by default `src/**`, `system/**` and `system-test/**`.

The pull never goes through FETCH_HEAD, so a concurrent fetch (e.g. an IDE auto-fetch) cannot make it fail with "Cannot rebase onto multiple branches". When a pull or push fails, `commit` checks the remote ref: a commit that is already on the remote branch counts as pushed, not as "NOT pushed"; `sync` prints the same note when its own pull or push fails.

`actions status` reads a clone's owner/repo from its `origin` remote (in a fork, the fork), makes only REST calls, and takes `--repo <owner/repo>` outside a workspace too. It judges each active workflow by its last completed run, pull request runs left out: on the default branch, or on any ref when the workflow runs on tag pushes. Reusable workflows (a file name starting with `_`, or only called by others) are left out. A `failure`, `timed_out`, `startup_failure` or `action_required` run is red, and is shown with the open issues that track it: issues of the owner's repos that cite its run id, else the repo's `Pipeline red: ...` issues named after it; `untracked` when there is none, `tracking unknown` when that could not be searched. A run waiting for an environment approval is shown with the environment and the hours it has waited. A repo that cannot be read is an error line and makes the command exit 1; red pipelines alone don't. `--json` prints one object, `{"repos": [{repo, errors, workflows}]}`, each workflow with `file`, `name`, `enabled`, `state` (`pass`, `fail`, `waiting`, `none`), `conclusion`, `url`, `at`, `waiting` and, when red, `tracking` or `trackingError`.

```bash
gh optivem commit "Update settings"                                     # stage, commit, pull, push the current repo
gh optivem --workspace commit "Update settings"                         # same, for every dirty repo of the workspace
gh optivem commit --repo myrepo "Fix bug"                               # only operate on the named repo (looked up in the workspace)
gh optivem commit --repo ../some/clone "Fix bug"                         # any git clone by path, also one no workspace file names
gh optivem commit --repo myrepo --paths "system/monolith/java" "fix"    # stage only the listed paths (requires --repo) — surgical, no sweep
gh optivem commit --repo myrepo --paths "a b" "fix"                     # same as --paths a,b and --paths a --paths b: spaces, commas and repeats all add paths (a comma inside a file name is written \,)
gh optivem commit --repo myrepo --paths "old new" "rename"              # --paths stages adds, edits and deletes under the paths (git add -A); an already staged git mv / git rm is accepted
gh optivem commit --yes --all "Sync .claude"                            # skip the y/N confirmation; --all opts in to the blanket git add -A sweep
gh optivem commit --yes "Sync .claude"                                  # ERROR: --yes refuses a blanket stage without --all (use --paths or --all)
gh optivem commit --repo myrepo --paths-from files.txt "fix"            # the same from a file, or - for stdin: one path per line, spaces allowed
gh optivem commit --repo myrepo --paths "a.go b.go" --no-push "fix"     # commit locally only: no pull, no push (review the commit before pushing)
gh optivem commit --repo myrepo --paths "src" --files-only "fix"        # ERROR: --files-only refuses a directory in --paths (list the files instead)
gh optivem commit --yes --all --allow-detached "fix"                    # commit on a detached HEAD, locally only
gh optivem sync                                                         # pull + push every repo in scope (no commit)
gh optivem sync --repo shop --repo gh-optivem                           # only these repos (looked up in the workspace)
gh optivem actions status                                               # red, waiting and passing pipelines of every repo in scope
gh optivem actions status --repo shop                                   # only that repo (<name> or <owner/repo>; implies --workspace)
gh optivem --workspace actions status --json                            # the same for the whole workspace, as JSON
gh optivem rate-limit                                                   # current GitHub API rate limits and reset times
gh optivem tickets acceptance pass --run-url <url> --since <sha>           # move the run's tickets to Done and close them
gh optivem tickets acceptance fail --run-url <url> --results <dir>         # send back only the tickets whose JUnit tests failed
gh optivem tickets list ready --json                                    # the queue, in work order
gh optivem tickets move owner/repo#12 inProgress                        # set a ticket's status by hand
gh optivem tickets link owner/repo#12 --blocked-by owner/other#3       # add a blocked-by link (--parent for a sub-issue)
gh optivem tickets links owner/repo#12                                 # its blockers, parent and sub-issues
gh optivem tickets epics                                                # open epics with their progress
gh optivem code-review check                                            # on your PC, never in CI: open a review ticket with an AI first pass when enough changed since last-code-review
```

Each run prints a `Mode:` banner showing the resolved scope — `Mode: workspace (5 repos from page-turner.code-workspace)`, `Mode: project (3 repos from gh-optivem.yaml)`, or `Mode: single repo (shop)`.

`commit --yes` refuses to stage untracked (`??`) files unless `--include-untracked` is also passed — the stray-file foot-gun is opt-in for scripted callers.

`commit --no-push` commits locally only: no pull and no push, so the commit can be reviewed before it is pushed (a clean repo is not synced either). `commit --files-only` refuses a `--paths` entry that is a directory, since a directory would sweep in another session's edits under it; list the files instead. It has no effect without `--paths`.

`workspace add <owner/repo|name>` clones a repo into the workspace root and appends it to the `.code-workspace` folders; `workspace remove <name>` takes it out and keeps the clone. When one of the root's git folders (the home repo) holds a `scope.json`, both also update its `repos` list: add appends the name, remove deletes it, and a repo already listed (or absent, on remove) is left as is. Without a `scope.json` only the workspace file changes.

## Dashboard page (`dashboard`)

`gh optivem dashboard` writes the Optivem Flow page: one static HTML file of what needs doing across the repos. A table of checks (setup, watchers, red pipelines, blocked, stale, untriaged and deferred tickets, what to refine and build) gives each a color, a status line and the command that fixes it; the ticket counts follow. It shows the current state only and needs no Claude. A ticket labelled `pending-verification` (fixed, waiting for its reporter to confirm) is left out of the checks and counts and listed in its own row, **Waiting for the reporter**, with its assignee and the days since the label was set.

```bash
gh optivem dashboard -o site/index.html                                 # the repos of scope.json, else the current repo
gh optivem dashboard --repo shop --repo hub -o out/index.html --json    # only these repos; also save the data to out/index.html.json
gh optivem --workspace dashboard -o out/index.html                      # every repo of the workspace
gh optivem dashboard --from out/index.html.json -o out/index.html       # render saved data again, with no GitHub call
```

- **Scope:** `--repo` (a clone's path, or the name or `owner/name` of a clone in the workspace root) wins over `--workspace`; without either, `scope.json` (`{"repos": ["shop", "hub"]}`) of the current repo, else of the one clone beside it that has it, else the current repo alone. A listed repo that is not cloned is shown as a read error.
- **Files:** next to the page, `calls.log` lists every GitHub call and `checks.json` holds each check's color (`s`) and status line (`one`). `--json` also saves the data to `<page>.json`, which `--from` reads. Files the optivem plugin's `dashboard.sh --json` saved work too; ages are counted from the time in the file unless `--now` is given.
- **Pipelines** are judged by the same rules as `actions status`.
- **Notifications:** with `$OPTIVEM_NTFY_URL` set (an ntfy topic URL, never printed), each check that is red now and was not red in the previous build sends one notification. The previous states come from `--previous <file|url>`, else from `<dashboard.siteUrl>/checks.json`; with none to compare, nothing is sent and stderr says why. `--from` never notifies.
- **Settings** (`.claude/optivem.json` of the current repo over `~/.claude/optivem.json`, defaults in brackets): `dashboard.readyLow` (10), `dashboard.staleHours` (2), `dashboard.roundsDays` (7), `dashboard.timezone` (UTC, an IANA name), `dashboard.siteUrl`, `runStaleHours` (2), `stuckFlagHours` (4), `triage.staleInProgressHours` (1), `parkedLabel` (`deferred`), `homeRepo` (the repo of the run tickets) and `workspaceRoot` (the parent folder of the current repo); of each repo, `sonar.enabled` and `ignoreLabels`.
- **Exit codes:** 0 the page was written and every read was whole; 1 the page was not written; 2 bad arguments; 3 the page was written, but some reads or notifications failed (stderr names them).

## Cleanup

`gh optivem cleanup <verb>` bulk-deletes remote artifacts. Each subcommand pre-flights `gh api rate_limit` before every destructive call and sleeps `--delay-seconds` (default 10) after each delete to stay under GitHub's 80-mutating-calls/minute secondary limit. Always pass `--dry-run` first to preview.

```bash
gh optivem cleanup releases myorg/myrepo --dry-run
gh optivem cleanup releases myorg/myrepo myorg/other-repo
gh optivem cleanup packages myorg/myrepo --before-date 2026-01-01
gh optivem cleanup repos valentinajemuovic --prefix course-tester- --dry-run
gh optivem cleanup sonar-projects myorg --prefix myorg_course-tester- --dry-run
```

`cleanup releases` and `cleanup packages` take one or more positional `owner/repo` slugs; `cleanup repos` and `cleanup sonar-projects` take a single positional `<owner>` (or `<organization>`) followed by either `--prefix <prefix>`, explicit names/keys, or both. `cleanup sonar-projects` requires `$SONAR_TOKEN` (the same token the scaffolder reads).

## Inspecting a past run

`gh optivem run summary` replays the per-agent summary table from a run's on-disk sidecar (`.gh-optivem/runs/<ts>/summary.jsonl`), written one line per dispatch as the run progresses — so a binary crash mid-run still leaves every row that completed before the bust.

```bash
gh optivem run summary                     # most-recently-modified run under <cwd>/.gh-optivem/runs/
gh optivem run summary 20260528-150000     # a specific run-timestamp directory
gh optivem run summary --markdown          # the human run digest (summary.md) instead of the table
```

Columns: agent, channel, model, effort, elapsed, then the tokens per step from the stream-json envelope (`input`, `cache-rd` = cache read, `cache-wr` = cache write, `out`) and `api-cost`, then `auth` (the step's recorded `apiKeySource`, `—` when none was recorded), with a totals row. `api-cost` is `total_cost_usd`: the notional Anthropic API price of the step, not what a Claude subscription pays. Token columns are headless-only. A step-execution table follows when `steps.jsonl` is present.

`gh optivem run view` writes a run's HTML page to `.gh-optivem/runs/<ts>/run-view.html` and opens it in the browser: every process of `process-flow.yaml` the run entered, drawn with the nodes it reached marked done, failed or running now, then the run's totals (elapsed, API cost, tokens, dispatches) and its step and dispatch timelines. While the run goes on (no `summary.md` yet) the command rebuilds the page every `--interval` (default 5s) and the page reloads itself on the same beat, until the run ends. When the browser can't open, it prints why with the path of the page, and goes on. A run that writes nothing to its run directory for `--stale-after` (default 30m, at least `--interval`) is taken as gone quiet (a killed or crashed run writes no `summary.md`): the command writes the page once more with "no activity since <time>: the run may have stopped", without self-reload, prints the same line and exits 0. The page works offline, diagrams included. It reads the `started_at` and `path` (the `process/NODE` frames a step ran under) fields of `steps.jsonl` and `started_at` of `summary.jsonl`; older runs without them show the timelines with no diagram.

```bash
gh optivem run view                        # the most-recently-modified run, rebuilt live until it ends
gh optivem run view 20260528-150000        # a specific run-timestamp directory
gh optivem run view --once --no-open       # write the page once, without opening the browser
```

The page also lists the use cases the run touched (every `UC-NNN`, or the use case of a `UC-NNN.M` criterion ID, that its `steps.jsonl` and its agents' declared outputs `*.outputs.jsonl` carry; the prompts are left out, as a prompt can list the whole use case model), each linked to its page of the docs site `gh optivem docs build` writes (`--site`, default `./site`, the default `--out` of `docs build`, relative to the current directory). When that site has not been built yet, the page says so.

## Docs site (`docs build`)

`gh optivem docs build` writes a static HTML site of the use case model to `--out` (default `./site`): an index page with the use case diagram (`use-cases.md` in the spec dir) and the list of use cases, and one page per use case with its narrative and its acceptance criteria. Under each criterion are the acceptance tests that carry its ID (`@UC-NNN.M`), each linked to its source file and shown as the Gherkin scenario `spec generate` writes for it. Each use case and criterion is colored by its coverage in the latest JUnit results (`--results`, repeatable globs, default from the config's system-test lang and path): passing, failing, or no test result. A build also removes from `--out` the use case pages an earlier build wrote for use cases that no longer exist, and names each; other files stay.

Each use case page also lists the `gh optivem implement` runs that touched it (from `.gh-optivem/runs/` next to the config, read as `run view` reads them), newest first with their status, each linked to the run's `run-view.html`; a run with no page yet names the `gh optivem run view <ts> --once` that writes it. Together with the run view's use case links, the two views link to each other.

The use cases come from the `specDir` of the config's `spec:` section (`-c/--config` or `GH_OPTIVEM_CONFIG`, default `./gh-optivem.yaml`); the tests from `--tests` (repeatable), or by default from `system-test.paths.at-test`. All or nothing: a use case with a front matter error, a test the grammar cannot parse, or a test tagged with a criterion of an unknown use case fails the build and nothing is written. Exit codes: 0 ok, 2 usage, configuration or parse error.

```bash
gh optivem docs build                                   # ./site/index.html
gh optivem docs build --out build/site --name "Hotel Booking"
```

## Diagrams

```bash
gh optivem process show                            # print the process-flow Mermaid markdown to stdout
gh optivem process show > docs/process-diagram.md  # regenerate the committed diagram
gh optivem process show --expanded > docs/process-diagram-expanded.md  # sub-flow calls inlined as subgraphs

gh optivem architecture show                                   # print the architecture Mermaid markdown to stdout
gh optivem architecture show > docs/architecture-diagram.md    # regenerate the committed diagram
```

To see which paths each agent phase is allowed to touch (`process-flow.yaml` × `gh-optivem.yaml`):

```bash
gh optivem process scope                              # every phase
gh optivem process scope write-acceptance-tests       # one phase
```

Without a `gh-optivem.yaml` in scope, layer names print bare; with one, they resolve to physical paths.

## Trunk-based development helpers

`gh optivem doctor`, `branch`, `pr`, and `hooks` encapsulate the trunk-based development rituals from [tbd.md](tbd.md) so the operator runs one command instead of three.

```bash
gh optivem doctor                              # verify the three global git config keys tbd.md mandates, then the repo contract
gh optivem doctor --fix                        # set any missing or wrong keys to the required values
gh optivem doctor --orphans                    # sweep for orphan claude subprocesses from crashed `implement` runs
gh optivem branch start feature/payments       # checkout main, pull --rebase, checkout -b <name> off latest origin/main
gh optivem branch refresh                      # fetch origin, rebase current branch onto origin/main, push --force-with-lease (refuses on main)
gh optivem pr merge                            # squash-merge a PR via `gh pr merge` (TBD-safe: never a merge commit)
gh optivem pr merge 123 --rebase               # rebase-merge instead
gh optivem pr merge --auto --squash --delete-branch
gh optivem push check-side --before <sha> --after <sha>   # on a push to trunk: fail a story's test-side push that changes system files, or its code-side push that changes test files beyond its disable annotations; paths from gh-optivem.yaml
gh optivem hooks install                       # install a pre-push hook that refuses non-fast-forward pushes to main
gh optivem hooks install --pre-commit          # install a pre-commit hook that compiles and lints the staged projects of every gh-optivem.yaml / gh-optivem-*.yaml
gh optivem lint-history                        # flag merge commits on main in every repo in scope (periodic audit)
gh optivem stale-branches --age 24h            # list local branches older than the threshold in every repo in scope
```

`pr merge` defaults to `--squash`; `--rebase` is opt-in and the two are mutually exclusive. The `--merge` mode is intentionally not exposed because merge commits on `main` break the linear-trunk invariant. Pass any other `gh pr merge` flags directly to the underlying CLI.

When `ANTHROPIC_API_KEY` is set, `doctor` and `implement` (before the first agent dispatch) warn: "steps will bill the Anthropic API, not your subscription; unset it to use your plan".

When a `gh-optivem.yaml` is in scope, `doctor` also checks the [repo contract](repo-contract.md): the config files, use cases and board the ATDD and runner commands read. Each missing item is printed as `missing X, add it like this: Y`, marked `✗` when required and `- optional:` when `implement` runs without it (for example `systems.yaml` and `tests.yaml`, which only the runner commands need, the use cases, the `In QA` Status option and the `subtype:*` labels). `doctor` exits 1 when a required item is missing or an item is `not checked`; a missing optional item is a warning and leaves the exit code at 0. Relative paths resolve against the working directory, as the commands that read them do. The board Status options and labels are read with `gh` (15-second timeout; labels with `-R` for each repo named in `gh-optivem.yaml`); when that fails the item is shown as `not checked` and counts as failing (an indeterminate check must not pass silently). `--fix` only sets git config keys and never changes the repo.

`doctor --orphans` runs the orphan-recovery sweep *instead of* the git-config check (invoke the command twice to run both). It lists the `claude` subprocesses tracked by per-dispatch PID markers under the user-level state dir and classifies each as stale (child already dead — silently cleaned), live (parent still running — left alone), or orphan (child alive, parent dead — prompts y/n to kill). Orphans are what a force-cancelled `implement` run leaves behind: Ctrl+C in the parent terminal, terminal closed, kernel kill, or a panic in a child.

## Version bumps (`version`)

Patch versions are bumped by the release workflow. To start a new minor or major version line, rewrite the `VERSION` file at the root of the current git repository:

```bash
gh optivem version bump --minor   # X.Y.Z -> X.Y+1.0, e.g. 1.6.110 -> 1.7.0
gh optivem version bump --major   # X.Y.Z -> X+1.0.0, e.g. 1.6.110 -> 2.0.0
gh optivem version set 1.7.0      # write the given X.Y.Z version
```

Exactly one of `--minor` or `--major` is required. A version that is not plain `X.Y.Z` (digits only, no `v` prefix, no suffix) is rejected and `VERSION` is left unchanged. The command only edits `VERSION`; commit and push it yourself (e.g. `gh optivem commit`). `gh optivem --version` still prints the version of gh-optivem itself.

## Spec-coverage gate (`spec`)

`gh optivem spec` derives the lifecycle state of each acceptance criterion (Planned, In progress, Verified, Failing, Waived) from use-case markdown plus JUnit XML, and gates on it. Concepts, ID format, tag syntax per stack, waivers, flags and the `spec:` section are defined in [spec-gate/convention.md](spec-gate/convention.md).

| Subcommand | Purpose |
|---|---|
| `spec validate` | Parse the use-case markdown only; fail on duplicate IDs, prefix mismatches, malformed front matter. No test results needed. |
| `spec status` | Same report as `check`, but a failing gate verdict is shown, not enforced (exit `0`). |
| `spec check` | Evaluate the gate for `--mode` and exit non-zero when it fails. A test ID `UC-NNN.M` absent from an existing use case `UC-NNN` is a **delivered** criterion (its text was deleted on green): gated and counted in coverage like the rest, listed under its use case with no text. Only IDs of a missing use case are reported as unknown. |
| `spec generate` | Render readable Gherkin per use case from the `UC-NNN.M`-tagged acceptance tests (`--tests <dir>`, default `system-test.paths.at-test` from the gh-optivem config; `--use-case UC-NNN`; `--out <file>`, default stdout). The criteria of built behaviour live only in the tests: `gh optivem implement` deletes a story's criteria from the use cases once its acceptance tests are green. |

Flags (`check` and `status`): `-c, --config <path>` (the global gh-optivem config flag; default `$GH_OPTIVEM_CONFIG`, else `./gh-optivem.yaml`), `--mode lenient|strict` (default `lenient`), `--threshold <0-100>` (strict only; overrides the `spec:` section, default 100), `--json` (versioned report, `schemaVersion: 1`), `--html <path>` (self-contained report for product owners), `--pr-comment` (print the sticky PR-comment markdown, marker `<!-- gh-optivem-spec -->`; never posted), `--flag <name>` (repeatable; feature flag considered on). `validate` and `generate` read the same config. When `GITHUB_STEP_SUMMARY` is set, `check` also appends a Markdown summary to it.

**Exit codes:** `0` pass, `1` gate failed, `2` usage or configuration error.

**Modes:** `lenient` blocks only validation errors and Failing criteria; `strict` also blocks any in-scope criterion that is not Verified (flag-off ones excepted) and coverage below the threshold. A scaffolded repo runs no permanent strict check per pipeline stage: the criteria are checked inside the story; see [tbd.md](tbd.md#spec-gating-inside-the-story).

```bash
gh optivem spec check --mode lenient
gh optivem spec check --mode strict --threshold 90 --json > spec-report.json
```

### Stories and the merge step

`gh optivem implement` runs a `merge-story-into-use-cases` step for stories (not bugs or tasks) before the acceptance tests. Use cases hold the criteria of behaviour not built yet (a story's criteria are deleted once its acceptance tests are green; `spec generate` renders built ones from the tests); the story is an increment; the merge is one-way (only the use cases are edited). If every scenario of the story names an existing criterion (a `@UC-001.4` tag, or the id in a comment line above the scenario, its title or steps), the merge is a no-op and needs no approval. Otherwise the `use-case-merger` agent proposes the narrative and `UC-NNN.M` changes, and the diff needs your approval (`test-agent` tier: `--auto` skips it, so review the use case change in its commit). The run fails on a contradiction with existing criteria, an unmapped scenario, or invalid merged use cases.

## Migrating WIP-gated tests (`migrate wip-tests`)

Older projects switch a test off with the `GH_OPTIVEM_RUN_WIP_TESTS` gate (a Java `@EnabledIfEnvironmentVariable` annotation, or a C# / TypeScript skip statement in the test body), which the test runner no longer skips. `gh optivem migrate wip-tests --issue '#N'` removes the gate from each such test and disables it with the language's own annotation, whose reason is `--issue` and nothing else (optivem/gh-optivem#391): Java `@Disabled("#N")`, C# `[Fact(Skip = "#N")]` / `[Theory(Skip = "#N")]`, TypeScript `test.skip(true, '#N');` as the first line of the test body. Flags: `--issue` (required, `#N` or `owner/repo#N`), `--tests <dir>` (repeatable; default `system-test.paths.at-test` from `gh-optivem.yaml`), `--dir <project root>` (default `.`). Running it again changes nothing; a project with no gated tests is reported and left alone. All or nothing: if a gate cannot be removed (e.g. it shares a C# attribute list with other attributes), nothing is written.

## The `spec:` section and `migrate spec`

The spec commands (`check`, `status`, `validate`, `generate`) read their settings from a `spec:` section of the gh-optivem config: `gh-optivem.yaml`, or in a repo of several configs (one per language, no `gh-optivem.yaml`) the config named with `-c <config>` or `GH_OPTIVEM_CONFIG`, like the other commands (e.g. `gh optivem spec check -c gh-optivem-monolith-java.yaml --mode strict`). `spec check` and `spec status` derive the JUnit results path from the same config's `system-test` `lang` and `path`, so each config's run reads its own results. Relative paths resolve against the config's directory. The section is optional; every key has a default:

```yaml
spec:
  specDir: docs/use-cases   # default docs/use-cases: the use-case markdown
  threshold: 90             # default 100: minimum coverage in strict mode
  exclude:                  # result files to ignore
    - "**/legacy/**"
  flags: [dark]             # feature flags considered on
  criteriaAtGreen: keep     # default delete: what implement does with a story's criteria once green
  waivers:                  # expiring exceptions, see spec-gate/convention.md
    - {id: UC-001.14, reason: ERP sandbox down, approver: jane.doe, until: 2026-12-31}
```

An unknown key, a `results` key, a threshold outside 0-100 or an invalid waiver is a configuration error (exit 2). `spec.yaml` and the per-language `spec-<lang>.yaml` files are no longer read, and the spec commands have no `--config <spec.yaml>` of their own. `gh optivem migrate spec` (flag: `--dir <repo root>`, default `.`) is the switch-over: it merges `spec.yaml` and any `spec-<lang>.yaml` files (a key `spec.yaml` sets wins; excludes, flags and waivers are combined; the highest threshold is kept; `results` is dropped), writes the result as a `spec:` section at the end of every `gh-optivem*.yaml` in `--dir` (each config keeps its own text and comments; with no per-language file `spec.yaml`'s comments move too) and deletes the spec files. Differing `specDir` or `criteriaAtGreen` values, a config that already has a `spec:` section, or no `gh-optivem*.yaml` in `--dir` are an error with nothing changed. Running it again changes nothing. Drop `--config spec.yaml` from any workflow that runs `gh optivem spec`.

## Migrating the side workflow (`migrate push-side`)

Repos scaffolded before 1.8.0 carry `.github/workflows/pr-side.yml`, which calls the removed `gh optivem pr check-side`, so their checks go red. `gh optivem migrate push-side` writes `.github/workflows/push-side.yml` (the workflow `gh optivem init` scaffolds now: `gh optivem push check-side` on each push to the default branch) when it is missing, and deletes `pr-side.yml` (optivem/gh-optivem#402). Flag: `--dir <repo root>` (default `.`; run it in each repo of a multi-repo project). Running it again changes nothing. A `push-side.yml` that differs from the template is a local edit and is never overwritten: while `pr-side.yml` is still there, the command stops and changes nothing. `gh optivem doctor` reports a repo still on `pr-side.yml` (exit 1) and points at this command. Commit the result.

## Migrating the ticket statuses (`migrate statuses`)

The story flow renamed seven ticket statuses (optivem/gh-optivem#468, #587): Ready is Acceptance Criteria Approved, In Refinement is Acceptance Criteria In Progress, Tests In Progress is Acceptance Tests In Progress, Tests In Review is Acceptance Tests In Review, Tests Approved is Acceptance Tests Approved, In Acceptance is In Acceptance Stage, and Acceptance Criteria Prepared is Business Needs Prepared (the old name still works in commands); Backlog, Code In Progress, Development Done and Done keep their names (the full list: [workflow design, Story statuses](workflow-design.md#story-statuses)). `gh optivem migrate statuses` moves every ticket of the project's board (`project` in `gh-optivem.yaml`, `-c` to name another config) that still stands at an old status to its new one: on GitHub, each open issue's `status:` label and native status (`status:ready` becomes `status:acceptance-criteria-approved`, the old label removed); on a markdown board, each old status folder's files (`ready/` into `acceptance-criteria-approved/`; the markdown tracker also does this itself the first time it opens the board). Each move is printed. Running it again changes nothing. A GitHub ticket still at an old label fails a claim and names this command. Commit a markdown board's change.

## Template repo check (`template check`)

`gh optivem template check` checks a template repo's `template.yaml` against its folders and exits 1 on any mismatch: `architectures.monolith.languages` against the folders under `system/monolith/`, `architectures.multitier.backend` and `frontend` against `system/multitier/backend-<lang>` and `frontend-<lang>` (other folders there are ignored), and `test-languages` against the folders under `system-test/`. A missing or empty list, or no matching folder, fails too. `--manifest` and `--root` name another manifest or repo root (default: `./template.yaml` and `.`).

## Methodology assets

`gh optivem` ships its ATDD methodology assets (the per-phase agent prompts and the shared preamble) embedded in the binary. They are fed to the `claude -p` subprocess via argv at dispatch time and are never written to disk in consumer repos — scaffolded projects hold zero ATDD assets locally, and updates propagate simply by upgrading the `gh-optivem` binary.

`gh optivem output write` is the corresponding return channel: dispatched agents call it to report structured `key=value` results back through the `GH_OPTIVEM_OUTPUT_FILE` / `GH_OPTIVEM_OUTPUT_KEYS` env contract. It's an internal plumbing command for agents, not an operator-facing verb — see `gh optivem output write --help` for the contract if you're authoring a new agent.

## Further reading

- [Process diagram](process-diagram.md) — committed Mermaid diagram of the implementation process flow `implement` walks (regenerate with `gh optivem process show`).
- [Workflow design](workflow-design.md) — why ATDD runs on a deterministic workflow, and the *why* behind the five-level process model (TOP / CYCLE / HIGH / MID / LOW): primitives, doctrine decisions, and the ticket-to-cycle mapping.
- [Architecture diagram](architecture-diagram.md) — committed Mermaid diagram of the ATDD layered architecture (regenerate with `gh optivem architecture show`).
- [How it works](how-it-works.md) — what `gh optivem init` actually does: startup, the phased scaffolding step list, and how `--verify-level` selects the verification steps.
- [Trunk Based Development (TBD)](tbd.md) — how to work with `main` in this repo and the repos it scaffolds.

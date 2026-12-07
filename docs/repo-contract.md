# Repo contract

gh-optivem's ATDD and runner commands work on any repo that meets this contract, whether it was created from a template, adopted or built by hand. Nothing here depends on the shop sample's folder layout: every path below is whatever your config files say.

`gh optivem doctor` checks the contract when a `gh-optivem.yaml` is in scope and reports each missing item as `missing X, add it like this: Y`: a **required** item with `✗`, an **optional** one with `- optional:`. `doctor` exits 1 when a required item is missing, or when an item prints as `not checked` (an indeterminate check must not pass silently); missing optional items are warnings and leave the exit code at 0.

**Required** means a command cannot run without it. **Optional** means `implement` runs without it, even if another command (named in the table) needs it.

Relative paths resolve against the working directory you run the commands from (your repo root), as the runner commands and `implement` resolve them, unless noted.

## Items

| Item | Required? | Read by | Checked by `doctor` |
| --- | --- | --- | --- |
| `gh-optivem.yaml` | Required | every ATDD and runner command (`internal/kernel/projectconfig/config.go`) | yes (parses and validates it) |
| `schema-version: 1` in `gh-optivem.yaml` | Required | `implement` (`internal/atdd/process/configcheck`) | yes; fix: `gh optivem config migrate` |
| `project.provider` (`github` or `markdown`) | Required | every command that loads `gh-optivem.yaml` | yes (the file does not load without it) |
| `kind` (`system` or `component`) | Optional, absent means `system` | `doctor`, the kind guards (`kind_guards.go`) | reported as the project kind |
| `system.architecture` and the keys it unlocks: `sonar.organization`, the per-tier `sonar-project` keys, `system-test.{path,repo,lang}` and the `system-test.paths.*` keys | Required for `implement` (its preflight stops with `missing system.architecture, add it like this: ...`); `implement` checks at its start the `system-test.paths.*` keys its agent scopes use and a `system-test.system-driver-adapter-channels` member per declared channel, naming each missing key; any test layout works, the shop layout is only what `init` scaffolds | `implement` (agent scopes), `run-sonar`, `init` | yes (`system.architecture` itself; the file loads without the `paths.*` keys, `implement` stops at its start when it needs one) |
| `system.config`: path to `systems.yaml` | Optional; required by `system start/stop/clean/status` and `system-test run` | those commands (`runner_helpers.go`); `implement` skips its end-of-run system block when it is empty | yes, as optional |
| `systems.yaml`: non-empty `systems[]`, each with `label` + `composeFile`; `externalSystems[]` entries with `name` + `url`; `components[]` entries with `name` | Optional; required by the same commands | `internal/build/runner/config.go` | yes, as optional |
| the compose file each `systems[].composeFile` names (relative to `systems.yaml`) | Optional; required by `system start` | `system start` | yes, as optional |
| `system-test.config`: path to `tests.yaml` | Optional; required by `system-test run` | `system-test run`; `implement` skips its tests config and preflight suite check when it is empty | yes, as optional |
| `tests.yaml`: non-empty `suites[]`, each with `id`, `name`, `command`; `path` and `testReportPath` optional (empty: the `tests.yaml` folder, no report); `setupCommands[]` entries with `name` + `command` | Optional; required by `system-test run` | `internal/build/runner/config.go` | yes, as optional |
| `spec.yaml` with `specDir` (default `docs/use-cases`) and `results` (JUnit XML glob) | Optional; required by `gh optivem spec` | `spec` (`internal/spec/config.go`); `implement`'s story merge reads `specDir` and falls back to `docs/use-cases` | yes, as optional |
| use cases in `specDir`: one markdown file per use case with `id: UC-NNN` front matter and criteria `- UC-NNN.M: ...` | Optional; required by `gh optivem spec` | `spec`, `implement` (story merge, `internal/spec/usecase.go`) | yes, as optional |
| `component-tests.yaml` next to each component | Optional; required by `component-test` for that component | `component-test` (`internal/build/componenttest`) | only for `kind: component` (at `component.path`), as optional |

### Board, for `implement`

| Item | Required? | Read by | Checked by `doctor` |
| --- | --- | --- | --- |
| `project.url`: the GitHub Project (`https://github.com/{users,orgs}/<owner>/projects/<n>`) or, with `provider: markdown`, the board directory | Required for `implement` (or pass `--project-url`) | `implement` (`internal/atdd/runtime/tracker`) | yes |
| GitHub board Status options `Ready`, `In Progress`, `In Acceptance` | Required for `implement` | `implement` moves tickets through them | yes, through `gh project field-list` |
| GitHub board Status option `In QA` | Optional, because the ATDD runtime never reads or writes it; only the QA hand-off lane of the board workflow uses it | the board workflow | yes, as optional |
| labels `subtype:system-interface-redesign`, `subtype:external-system-interface-redesign`, `subtype:system-implementation-refactoring` | Optional; required before you implement a Task ticket (a Task needs exactly one) | `implement` (`internal/atdd/process/gates`) | yes, through `gh label list -R <repo>` for each repo named in `gh-optivem.yaml` (or the `origin` remote when none is), as optional |
| markdown board directory (`project.url` with `provider: markdown`) | Required for `implement` with `provider: markdown` | `implement` (`internal/atdd/runtime/tracker/markdown`) | yes |
| markdown board folders `ready/`, `in-progress/`, `in-acceptance/`, `done/` | Required: `implement`'s preflight (the tracker's `Verify`) refuses the board if any is missing | `implement` (`internal/atdd/runtime/tracker/markdown`) | yes |

When `gh` cannot read the board or the labels within 15 seconds (not logged in, offline), `doctor` prints the item as `not checked` and exits 1.

## Minimal example

```yaml
# gh-optivem.yaml
schema-version: 1
project:
  provider: github
  url: https://github.com/users/<owner>/projects/<n>
system:
  architecture: monolith   # plus the keys it unlocks, see the table
  config: systems.yaml
system-test:
  config: tests.yaml
```

```yaml
# systems.yaml
systems:
  - label: real
    composeFile: docker-compose.yml
```

```yaml
# tests.yaml
suites:
  - id: acceptance-api
    name: Acceptance (API)
    command: npm test
    path: system-test
    testReportPath: test-results
```

```yaml
# spec.yaml (optional)
specDir: docs/use-cases
results: "**/test-results/**/*.xml"
```

Run `gh optivem doctor` to see what your repo still misses.

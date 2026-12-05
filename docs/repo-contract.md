# Repo contract

gh-optivem's ATDD and runner commands work on any repo that meets this contract, whether it was created from a template, adopted or built by hand. Nothing here depends on the shop sample's folder layout: every path below is whatever your config files say.

`gh optivem doctor` checks the contract when a `gh-optivem.yaml` is in scope and reports each missing item as `missing X, add it like this: Y`. A missing **required** item fails `doctor`; a missing **optional** item is only reported.

Paths are relative to the directory holding `gh-optivem.yaml` (your repo root) unless noted.

## Items

| Item | Required? | Read by | Checked by `doctor` |
| --- | --- | --- | --- |
| `gh-optivem.yaml` | Required | every ATDD and runner command (`internal/kernel/projectconfig/config.go`) | yes (parses and validates it) |
| `schema-version: 1` in `gh-optivem.yaml` | Required | `implement` (`internal/atdd/process/configcheck`) | yes; fix: `gh optivem config migrate` |
| `project.provider` (`github` or `markdown`) | Required | every command that loads `gh-optivem.yaml` | yes (the file does not load without it) |
| `kind` (`system` or `component`) | Optional, absent means `system` | `doctor`, the kind guards (`kind_guards.go`) | reported as the project kind |
| `system.architecture` and the keys it unlocks: `sonar.organization`, the per-tier `sonar-project` keys, `system-test.{path,repo,lang}` and the `system-test.paths.*` keys | Optional; once `system.architecture` is set they are all required | `implement` (agent scopes), `run-sonar`, `init` | yes (the file does not load when one is missing) |
| `system.config`: path to `systems.yaml` | Required | `system start/stop/clean/status`, `system-test run` (`runner_helpers.go`) | yes |
| `systems.yaml`: non-empty `systems[]`, each with `label` + `composeFile`; `externalSystems[]` entries with `name` + `url`; `components[]` entries with `name` | Required | the same commands (`internal/build/runner/config.go`) | yes |
| the compose file each `systems[].composeFile` names (relative to `systems.yaml`) | Required | `system start` | yes |
| `system-test.config`: path to `tests.yaml` | Required | `system-test run`, `implement` (suite checks in preflight) | yes |
| `tests.yaml`: non-empty `suites[]`, each with `id`, `name`, `command`; `path` and `testReportPath` optional (empty: the `tests.yaml` folder, no report); `setupCommands[]` entries with `name` + `command` | Required | the same commands (`internal/build/runner/config.go`) | yes |
| `spec.yaml` with `specDir` (default `docs/use-cases`) and `results` (JUnit XML glob) | Optional; required by `gh optivem spec` | `spec` (`internal/spec/config.go`); `implement`'s story merge reads `specDir` and falls back to `docs/use-cases` | yes, as optional |
| use cases in `specDir`: one markdown file per use case with `id: UC-NNN` front matter and criteria `- UC-NNN.M: ...` | Optional; required by `gh optivem spec` | `spec`, `implement` (story merge, `internal/spec/usecase.go`) | yes, as optional |
| `component-tests.yaml` next to each component | Optional; required by `component-test` for that component | `component-test` (`internal/build/componenttest`) | only for `kind: component` (at `component.path`), as optional |

### Board, for `implement`

| Item | Required? | Read by | Checked by `doctor` |
| --- | --- | --- | --- |
| `project.url`: the GitHub Project (`https://github.com/{users,orgs}/<owner>/projects/<n>`) or, with `provider: markdown`, the board directory | Required for `implement` | `implement` (`internal/atdd/runtime/tracker`) | yes |
| GitHub board Status options `Ready`, `In Progress`, `In Acceptance` | Required for `implement` | `implement` moves tickets through them | yes, through `gh project field-list` |
| GitHub board Status option `In QA` | Optional; the QA hand-off lane uses it, the runtime does not read it | the board workflow | yes, as optional |
| labels `subtype:system-interface-redesign`, `subtype:external-system-interface-redesign`, `subtype:system-implementation-refactoring` | Optional; required before you implement a Task ticket (a Task needs exactly one) | `implement` (`internal/atdd/process/gates`) | yes, through `gh label list`, as optional |
| markdown board folders `ready/`, `in-progress/`, `in-acceptance/`, `done/` | Required for `implement` with `provider: markdown` | `implement` (`internal/atdd/runtime/tracker/markdown`) | yes |

When `gh` cannot read the board or the labels (not logged in, offline), `doctor` prints the item as `not checked` and does not fail.

> TODO: whether `implement` needs `system.architecture` (and so the per-tier keys) for every repo is not settled in the code; `implement`'s preflight resolves the agents' scope paths from those keys. It is listed as optional until that is decided.

## Minimal example

```yaml
# gh-optivem.yaml
schema-version: 1
project:
  provider: github
  url: https://github.com/users/<owner>/projects/<n>
system:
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

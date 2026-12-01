# 2026-12-01 10:48 CET — ATDD as a standalone product: runs on any project, releases on its own track

> Unblocks Step 0 of `../20261126-2243-ep-legacy-coverage-rehearsal.md` (EP config blocker): that step should wait on Step 1 here rather than get its own one-off plan. Related: `20261125-1636-client-adoption-two-phase.md` (client projects are never scaffolded by us).

## TL;DR

**Why:** gh-optivem contains two products with different lifecycles that share one release gate:
- The **scaffolder** (`init`) runs **once** per project, on day 1. After that, its version doesn't matter to the student.
- **ATDD** (`implement`, `characterize`, ...) runs **on every ticket** for the life of the project. It should also run on projects we never scaffolded (e.g. EP / eparhija, PHP).

Every release waits on the multi-hour cross-language acceptance run, even when only ATDD changed. The config also mixes the two concerns: EP's Step 0 is blocked because `system.lang` must be a scaffolder language (no `php`), `architecture` requires `lang`, and `db-migration-path` is mandatory.

**End result:**
- **Any project, no special cases.** ATDD's only input is a project described by `gh-optivem.yaml`. `system.lang` is informational for ATDD: optional, any value accepted (`php`, ...); only `init` restricts it to its template languages. `architecture` + paths stay required (that is how ATDD locates source code). EP (PHP) declares `architecture: monolith`, its path and `lang: php`, and runs `characterize` and `implement` with no `php` special case.
- **Releases pick their own gate.** A first "pick gate" job diffs the last release tag against HEAD:
  - ATDD-only changes take the fast track, which runs in minutes: the commit stage, plus deterministic checks (config validate, path resolution, preflight, prompt render dry-run for every agent) against `testdata/` fixture A (the shop shape, monolith and multitier) and fixture B (the black-box EP shape). The matrix is skipped and the previous shop pin is kept, so what `init` produces does not change.
  - Scaffolding, shared core, unlisted paths, or a manual override run the full cross-language matrix.
- **Shop changes ship in a nightly batch.** The scheduled acceptance stage exits early when nothing is new. Otherwise one full-matrix run moves the shop pin and refreshes fixture A. A failed nightly leaves the shop version where it was.
- **Config is versioned.** `gh-optivem.yaml` carries a schema version. On an outdated schema, ATDD fails loudly with an error that names `gh optivem config migrate`. That command rewrites the file, fills deterministic defaults, and asks the operator only for what it cannot know. The student's folder layout never moves, because the config describes it.
- **Unchanged:** one repo, one binary, one version. The `gh optivem` commands, the `gh-optivem.yaml` name and `init` behaviour stay the same. Real Claude runs stay local operator rehearsals (shop, EP). No new repos. Code that ATDD wrote earlier is not migrated. Splitting out `gh-optivem-init` stays deferred (Step 5).

## ▶ Next executable step (resume here)

Step 2: add `testdata/` fixture A (shop config + skeleton, monolith and multitier) and fixture B (EP shape: monolith, `lang: php`), and a deterministic check run (config validate, placeholder/path resolution, preflight, prompt render dry-run for every agent) wired into the commit stage. Gate: `go test ./...` green with both fixtures exercised. Step 1 (system lang informational) is done. Unblocks Step 3.

## Where legacy coverage (`characterize`) belongs

In the ATDD product. The split is not "once vs repeated". It is "creates a project from our templates" (scaffolder) vs "works on any project described by `gh-optivem.yaml`" (ATDD). ATDD has several ways to bring a project in, and all of them lead into the same ticket loop:

| Starting point | Entry command | Then |
|---|---|---|
| New project from our template | scaffolder `init` (separate product) | `implement` per ticket |
| Existing legacy system | `characterize` (baseline use cases + acceptance tests, no system code changed) | `implement` per ticket |
| New product idea | planned `envision` (`20261117-1547-greenfield-use-case-modelling.md`) | `implement` per ticket |

`characterize` runs roughly once per system, like the scaffolder. It still belongs to ATDD because:
- it uses the same agents, DSL, drivers and config
- it only ever runs on projects we did not scaffold
- fixture B (Step 2, the black-box config) is exactly its shape

### Use case modelling for the whole system also belongs to ATDD

The system-wide use case model (diagram, `dependencies.md`, narratives, business rules) is the front of the same chain: use cases → acceptance criteria → acceptance tests → system code. It is written by `characterize` (legacy), `envision` (new idea), and kept current per story by `use-case-merger` during `implement`, and read by `spec generate` / `spec check`. Every entry point produces or updates it, so it is ATDD's own data, not a separate product. It would only become its own product if there were users who want use case docs without tests, and there are none today.

So the ATDD product has three activities over one model:
- **Model:** write and maintain the use case model (`characterize` part 1, `envision`, `use-case-merger`)
- **Cover:** baseline acceptance tests for existing behaviour (`characterize`)
- **Change:** add behaviour test-first, per ticket (`implement`)

## Principles

- **The boundary is the project on disk** (`gh-optivem.yaml` + the layout it describes), not Go packages. `internal/atdd` already does not import `internal/scaffolding`.
- **Layout belongs to the student; the config describes it.** ATDD never hardcodes a path; every path comes from a `${placeholder}` resolved from config.
- **A newer ATDD runs against a project made by an older scaffolder (or none).** That version skew exists today; this plan makes it explicit and tested.
- **Code previously written by ATDD is not migrated.** If ATDD conventions change (e.g. driver shape), new ATDD must work alongside old-style tests/DSL/drivers, not expect them rewritten. Principle only; nothing built for it now.

## Steps

- [ ] Step 2: **ATDD release gate = deterministic checks only, against fixture configs in `testdata/`.**
  - CI cannot run ATDD end to end: runners have no `claude`, and `_gh-acceptance-pipeline.yml` never reaches `implement` (scaffolding is all it exercises). So today the multi-hour matrix does not test ATDD at all; ATDD releases wait hours on tests that don't cover them.
  - The gate is the commit stage (Go tests) plus non-LLM checks run against fixture `gh-optivem.yaml` files + minimal directory trees: config load/validate, path/placeholder resolution, preflight, prompt render dry-run for every agent.
  - Fixture A: a copy of shop's config + skeleton (monolith and multitier).
  - Fixture B: the EP shape — monolith with an unrecognized system language (`lang: php`), no DB migrations.
  - Fixtures live in `testdata/`, no separate repo.
  - Decide for fixture B: `system.db-migration-path` is still required (Rule 22b) because ATDD uses it (`actions/scope.go` `resolveFamilyAPath`, `characterize_safety.go` `systemRepoPaths`, `system-implementer.md` / `system-updater.md`). Either EP points it at a real dir, or those three tolerate an empty value.
  - Known bug the prompt dry-run will hit: `clauderun` `renderGateMarkerExample` / `renderIsolatedMarkerExample` switch on `csharp` but the config value is `dotnet`, so `${gate-marker-example}` / `${isolated-marker-example}` stay unfilled for a dotnet system-test (`acceptance-test-writer.md`). Fix as part of this step.
  - End-to-end ATDD (real Claude runs) stays operator rehearsals run locally: shop issue rehearsals and EP. A nightly Claude-in-CI run is possible later (API key + `claude` on the runner) but is too slow, costly and non-deterministic to be a release gate.
- [ ] Step 3: **Two release tracks in one repo.**
  - A new first job in the acceptance pipeline ("pick gate") diffs the last release tag against HEAD and classifies changed paths:
    - ATDD-only (`internal/atdd/**`, runtime prompts, `internal/claude/**`, docs, plans) → fast track: skip the matrix (the existing `acceptance-mode: none` path), straight to RC → release.
    - Scaffolding (`internal/scaffolding/**`, templates) → full cross-language matrix.
    - Shared core (`config`, `kernel`, `spec`, `engine`, `build`, `go.mod`) → full matrix.
    - Any path not in a list → full matrix (fail safe). A manual input still forces the full matrix.
  - **Shop pin:** each release bakes a shop version into the binary (`ShopTag`/`ShopRef`, `internal/kernel/version/version.go`), and `init` scaffolds from it. The fast track reuses the previous release's shop version, so a fast release never changes what `init` produces. Moving to a newer shop release requires the full track.
  - **Nightly batch:** enable the (currently commented-out) `schedule:` on `gh-acceptance-stage.yml`. Each night it exits early unless there is a new shop `meta-v*` release or a scaffolding/shared change since the last release; otherwise one full-matrix run covers all of the day's shop changes and releases. A shop change never triggers the slow track by itself. A failed nightly leaves the shop version where it was.
  - Fixture A (Step 2) is refreshed from shop whenever the full track moves the shop version.
  - Branch rule: scaffolding work merges to main only after its matrix is green on the branch, so main rarely holds untested scaffolding that would block a fast ATDD release.
- [ ] Step 4: **Versioned ATDD config + `config migrate`.**
  - `gh-optivem.yaml` carries a schema version.
  - `gh optivem config migrate` rewrites the file: fills defaults where deterministically derivable, asks the operator only where it cannot know (e.g. "where should value types live?").
  - ATDD refuses to run on an outdated schema with a loud error naming the command to run. No guessing, no silent fallback.

- [ ] Step 5 (deferred, maybe never): **Split out `gh-optivem-init`.** Steps 1–4 already fix the real problem (ATDD release speed) inside one repo. Split only if separate versions become something users notice. If split, the dependency must be strictly one-way and through contracts, not code:
  - `gh-optivem-init` uses `gh-optivem` only via its CLI and the versioned `gh-optivem.yaml` schema: its matrix checks that every generated project passes `gh optivem config validate` and runs green with `gh optivem test run` (generated CI pins the same `gh-optivem` version).
  - No Go import of `gh-optivem` code (Go `internal/` packages can't be imported across modules anyway; exposing them would make them a public API). Generic helpers (shell, log, retry) are copied.
  - No `gh optivem init` forwarder; `gh-optivem` knows nothing about `init`. Students run `gh optivem-init` once; course text is a find/replace.
  - The cross-language matrix workflows (`_gh-acceptance-pipeline.yml`, `gh-acceptance-stage.yml`, `gh-acceptance-dry-run.yml`, `gh-cleanup-orphans.yml`, `gh-cleanup-prereleases.yml`) move with it.

## Repos (option 1: unchanged)

| Repo | Role | Release gate |
|---|---|---|
| `gh-optivem` | Both products in one binary: ATDD (model, cover, change) and the scaffolder (`init`). Owns the `gh-optivem.yaml` schema + `config migrate`. | Fast track (minutes) for ATDD-only changes; full matrix (hours) for scaffolding, shared core or a shop-version move; nightly batch for shop |
| `shop` | Reference project the templates come from; rehearsal target | Own CI |
| `actions` | Shared GitHub Actions | Unchanged |

No new repos: no `gh-optivem-init`, no commons repo, no fixture repo (fixture configs live in `gh-optivem/testdata/`). EP and shop are rehearsal targets for real Claude runs, run locally.

### Options considered (2026-12-01)

1. **One repo, two release tracks: chosen.** Fixes the actual cause (ATDD waiting on a matrix that doesn't test it) with no cross-repo dependency, no public API, no student-facing change. Costs: one version for both products; untested scaffolding on main blocks fast releases (handled by the branch rule).
2. Split, one-way, CLI + schema contract only: deferred as Step 5.
3. Commons repo (`gh-optivem-common` + two products): rejected. Every shared-code change (mostly the config schema, the most-changed thing in the coming months) becomes three releases; shared code must leave `internal/` and become a stable public API; the two products can sit on different schema versions. Matrix and nightly shop batch still needed, so slow runs don't go away.
4. Replace the scaffolder with GitHub template repos: possibly the cleanest end state, but a project of its own that does nothing for ATDD release speed.

## Decisions (2026-12-01)

- **Names:** keep `gh-optivem` for the ATDD product (most-used, client-facing, brand not method; renaming churns the extension, `gh-optivem.yaml`, `GH_OPTIVEM_` prefix, module path, courses). If the scaffolder is ever split out, its repo is `gh-optivem-init` (a `gh` extension's repo name is its command; a verb signals run-once).
- **No mutual dependency:** an earlier draft had init import gh-optivem code while gh-optivem forwarded `init` to it. Acyclic on paper but mutually aware; rejected. One repo with two release tracks now; any later split is contract-only (CLI + schema), one-way.
- **Config migrations:** ATDD config gets real versioned migrations (Step 4). The earlier "no migration machinery, teachers regenerate configs" preference is scoped to the scaffolder only: EP and long-lived student projects have nothing to regenerate from.
- **Split order:** release tracks inside one repo (Steps 1–4); physical split deferred (Step 5).
- **Option 1 chosen** (see Options considered). One-repo cost accepted: one binary has one version, so while scaffolding changes sit unreleased on main, a fast ATDD release must wait for the matrix (Step 3's diff picks the full gate). Keep scaffolding work on branches until its matrix is green to avoid blocking ATDD releases.
- **Shop changes ship in a nightly batch**, never per change; fast releases keep the previous shop version.
- **No `legacy-sample` repo:** CI can't run Claude, so a fixture system repo would add nothing a `testdata/` config can't check.
- **Revisit only if:** the tool needs to run outside GitHub; then the `gh` prefix (not "optivem") is what to rethink.

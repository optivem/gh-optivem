# ATDD fixture projects

Minimal project trees that the deterministic ATDD checks run against in `go test ./...` (the commit stage). Each tree has one or more `gh-optivem*.yaml` configs and only the directories those configs name. The `.gitkeep` files keep empty folders in git. No real code is needed.

Checks, per config (`internal/atdd/fixtures`, `internal/atdd/runtime/driver/fixtures_render_test.go`):

- config load + validate
- every path key resolves, and the folder exists in the tree
- preflight, with the real process engine and the network checks stubbed
- prompt render dry-run for every agent dispatch the process flow can reach (no LLM call)

## Fixture A: `shop/` (shop shape)

Shop's own `gh-optivem-<arch>-<lang>.yaml` configs, copied verbatim, plus the matching skeleton and each language's `tests.yaml`:

- `gh-optivem-monolith-java.yaml`
- `gh-optivem-multitier-java.yaml`
- `gh-optivem-monolith-dotnet.yaml` and `gh-optivem-monolith-typescript.yaml`: cover the per-language prompt snippets

### Refreshing fixture A

The refresh is manual. When the full release track moves the shop pin, the acceptance stage's Create Prerelease job prints a `Shop pin moves from <old> to <new>: refresh fixture A` warning (and the same line in the run summary). Then:

1. Check out optivem/shop at the new pin, the `<new>` tag or SHA from the warning: `gh repo clone optivem/shop /tmp/shop -- --branch <new>` (for a bare SHA: clone, then `git -C /tmp/shop checkout <sha>`).
2. Copy the configs verbatim over the ones here: `gh-optivem-monolith-java.yaml`, `gh-optivem-multitier-java.yaml`, `gh-optivem-monolith-dotnet.yaml`, `gh-optivem-monolith-typescript.yaml`.
3. Copy `system-test/<lang>/tests.yaml` for `java`, `dotnet` and `typescript` to the same paths here.
4. For every path a copied config or `tests.yaml` names that has no folder here yet, add the folder with an empty `.gitkeep`. Remove folders no config names any more.
5. Run the fixture checks: `go test ./internal/atdd/fixtures/ ./internal/atdd/runtime/driver/` (part of `go test ./...`). Fix the fixture tree, not the configs, until they pass.
6. Commit the `testdata/shop/` change on its own (the pick gate classes `testdata/` as an ATDD-only change, so it releases on the fast track and keeps the new pin).

## Fixture B: `ep/` (black-box legacy shape)

The shape `characterize` runs on: a monolith in a language with no scaffolder template (`system.lang: php`), no `db-migration-path`, no `external-systems:`, and a flat TypeScript system-test layout. Identities are generic (`acme/legacy-site`).

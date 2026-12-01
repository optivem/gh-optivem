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

**Refresh:** when the full release track moves the shop pin, copy these configs and `system-test/<lang>/tests.yaml` from the new shop version again. Add folders for any new path.

## Fixture B: `ep/` (black-box legacy shape)

The shape `characterize` runs on: a monolith in a language with no scaffolder template (`system.lang: php`), no `db-migration-path`, no `external-systems:`, and a flat TypeScript system-test layout. Identities are generic (`acme/legacy-site`).

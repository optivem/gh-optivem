// Package atdd hosts ATDD doctrinal allowlists that sit outside the runtime
// subtree. The per-phase scope SSoT itself lives inline on the
// EXECUTE_AGENT sub-flow nodes inside each writing-agent MID in
// internal/atdd/process/process-flow.yaml — see Engine.Scope
// for the accessor. This file retains the two layer-classification
// allowlists that the scope-check actions and the build-time test guards
// still consume.
package atdd

import "github.com/optivem/gh-optivem/internal/kernel/projectconfig"

// NonWritingAgents are agent names that do not need a phase-scope entry.
// `human` is the trusted-actor case — the operator is trusted to scope
// their own edits.
var NonWritingAgents = map[string]bool{
	"human": true,
}

// FamilyAPathKeysInScope lists Family A path-shaped keys that are valid
// as phase-scope layers. `system-path` and `system-db-migration-path`
// are eligible today; `system-test-path` is deliberately excluded
// because it is the parent of every Family B testkit key and admitting
// it would let any phase escape the layer partition.
//
// `system-db-migration-path` names the shared canonical migration set
// (Flyway-ordered SQL files under `system/db/migrations` by default)
// consumed by every SUT (3 languages × 2 architectures). It is a sibling
// of `system/monolith/` and `system/multitier/`, not a child of either —
// schema migrations are architecture- and language-agnostic. It is
// optional: a project with no migration set leaves it empty, and
// ResolveLayerPaths then skips the layer as not applicable.
//
// `prototype-path` is the fixed docs/prototype folder, only ever read
// (optivem/gh-optivem#616).
var FamilyAPathKeysInScope = map[string]bool{
	"system-path":                  true,
	"system-db-migration-path":     true,
	projectconfig.PrototypePathKey: true,
}

// SystemImplementationPathKeys lists the scope keys naming the system's
// implementation. A dispatch whose read:/write: names none of them is
// test-side: its PreToolUse path hook (clauderun/pathhook.go,
// optivem/gh-optivem#285) refuses Read/Glob/Grep inside these paths, except
// the system's declared outside surface. Every entry must also appear in
// FamilyAPathKeysInScope.
var SystemImplementationPathKeys = []string{
	"system-path",
	"system-db-migration-path",
}

// MonolithOnlyPathKeys lists the Family A scope keys whose backing
// gh-optivem.yaml field is populated only for monolith projects. Per the
// projectconfig.System polymorphism, a monolith config populates
// system.path while a multitier config leaves it empty by construction
// and populates system.backend.path / system.frontend.path instead. The
// phases that scope these keys (implement-system / refactor-system /
// update-system / fix-unexpected-{failing,passing}-tests) are
// monolith-only by construction, so on a multitier config the layer is
// not applicable: ResolveLayerPaths skips it rather than reporting the
// empty backing field as drift. `system-db-migration-path` is NOT here —
// the migration set is architecture-agnostic; its emptiness means "no
// migrations", not an architecture shape.
// Every entry must also appear in FamilyAPathKeysInScope.
var MonolithOnlyPathKeys = map[string]bool{
	"system-path": true,
}

// ExternalRegistryPathKeysInScope lists the registry-projected path-shaped
// scope keys — the third key family, alongside Family A (FamilyAPathKeysInScope)
// and Family B (projectconfig.CanonicalPathKeys). Unlike the other two, these
// resolve from the external-systems: registry's per-system simulator.path /
// stub.path rather than a top-level field or system-test.paths: entry, so a
// writing-agent MID can be scoped to write the producer-side stand-in dirs (the
// dockerized simulator, the WireMock stub mappings) without a duplicate
// system-test.paths: key.
//
// ResolveLayerPaths (internal/atdd/process/actions/scope.go) routes these
// through projectconfig.Config.ExternalRegistryPaths and SKIPS them when the
// optional registry declares no backing path (no simulator-kind system / no
// external-systems: at all) — the layer is not applicable on that config,
// mirroring the monolith-only skip. The render path drops them the same way
// (projectconfig.IsExternalRegistryPathKey). Every key here must be recognised
// by projectconfig.IsExternalRegistryPathKey (drift-guarded in
// internal/atdd/process/actions/bindings_test.go).
var ExternalRegistryPathKeysInScope = map[string]bool{
	projectconfig.ExternalSimulatorPathKey: true,
	projectconfig.ExternalStubPathKey:      true,
}

// TierPathKeysInScope lists the scope keys resolved from a system tier's own
// `paths:` block (projectconfig.IsTierInnerLoopPathKey) rather than
// system-test.paths: or a top-level field. Only the inner-loop phase scopes
// them; ResolveLayerPaths skips the layer when no tier configured one.
var TierPathKeysInScope = map[string]bool{
	projectconfig.ComponentTestPathKey: true,
}

// GuidelinesPathKeysInScope lists the optional, defaulted guidelines folder
// key (projectconfig.GuidelinesPathKey, plan 20261109-1259). It is accepted
// under system-test.paths: but not required there: an unset key resolves to
// projectconfig.DefaultGuidelinesPath. Scoped by the Code & Architecture
// Review agents only (the reviewer reads it, the guidelines updater writes it).
var GuidelinesPathKeysInScope = map[string]bool{
	projectconfig.GuidelinesPathKey: true,
}

// UseCasesPathKeysInScope lists the optional, defaulted use cases folder key
// (projectconfig.UseCasesPathKey, plan 20261110-1130). Accepted under
// system-test.paths: but not required; an unset key resolves to
// projectconfig.DefaultUseCasesPath. Written by the characterization test
// fixer only.
var UseCasesPathKeysInScope = map[string]bool{
	projectconfig.UseCasesPathKey: true,
}

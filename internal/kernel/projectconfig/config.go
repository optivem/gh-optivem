// Package projectconfig loads the consumer repo's per-project configuration
// file at gh-optivem.yaml (project root). The file holds project-level facts
// — board URL, repo strategy, system architecture + per-component layout,
// system-test layout, and optional external-system stand-in declarations
// — that legitimately differ between consumer repos but stay stable across
// pipeline invocations within one repo.
//
// The file is optional; absence is not an error. Callers either consult
// it as the sole source of project URL (board.ResolveProjectURL — there
// is no discovery fallback) or thread its contents into agent prompt
// context (driver.Run via Context.Params).
//
// The package sits at internal/projectconfig (not internal/config) because
// the latter is taken by the scaffold runner CLI's flag parser, and the two
// have nothing in common beyond the word "config".
//
// The schema is intentionally small. New top-level groups can be added
// without breaking existing repos — each section is independently optional.
// All non-empty values are validated against the documented enums; absence
// is accepted everywhere so that a half-populated file (e.g. only project
// URL set) keeps working.
package projectconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Path is the canonical relative location of the file inside a consumer
// repo (project root). Read from the consumer's CWD — gh-optivem is
// repo-agnostic by design.
const Path = "gh-optivem.yaml"

// EnvVar is the environment-variable equivalent of the persistent
// --config / -c flag. When set, every command resolves config lookups
// to its value (unless the flag is explicitly passed, which wins).
const EnvVar = "GH_OPTIVEM_CONFIG"

// MissingFileError returns the canonical "no gh-optivem.yaml at <path>"
// error. Single-sourced so every entry point (`gh optivem init`, the
// runner-tier commands, the configinit bridge used by `config validate`
// / `compile` / `implement`) produces identical wording.
// The message names all three ways an operator can resolve a config:
// create one (`config init`), pass --config, or set GH_OPTIVEM_CONFIG.
func MissingFileError(path string) error {
	return fmt.Errorf("no gh-optivem.yaml at %s; run `gh optivem config init` to create one, or pass --config <path> (or set %s) to point at an existing one", path, EnvVar)
}

// Repo strategy enum values, surfaced as YAML strings.
const (
	RepoStrategyMonoRepo  = "mono-repo"
	RepoStrategyMultiRepo = "multi-repo"
)

// Kind enum values for the top-level `kind:` discriminator. It answers
// "what is this project?" — a whole system under test, or a single unit
// of code that belongs to someone else's system.
//
// Absent means KindSystem: every config authored before this field
// existed describes a system, so the default keeps them working with no
// edit. Use (*Config).KindOrDefault() rather than comparing against ""
// so that default lives in exactly one place.
//
// The discriminator is deliberately top-level rather than a value of
// system.architecture: architecture answers "what shape is the system?",
// and a project with no system has nowhere inside system: to say so.
const (
	KindSystem    = "system"
	KindComponent = "component"
)

// Architecture enum values.
const (
	ArchMonolith      = "monolith"
	ArchMultitier     = "multitier"
	ArchMicroservices = "microservices"
)

// Language enum values (shared by every TierSpec.Lang).
const (
	LangJava       = "java"
	LangDotnet     = "dotnet"
	LangTypescript = "typescript"
)

// Provider enum values for project.provider. Names the tracker backend
// the runtime opens against project.url. The set is intentionally small
// — github is the production path; markdown is the network-free escape
// hatch used for offline workshops or during GitHub outages. A future
// jira value would slot in alongside.
const (
	ProviderGitHub   = "github"
	ProviderMarkdown = "markdown"
)

// CurrentSchemaVersion is the gh-optivem.yaml schema version this binary
// writes and the ATDD runtime requires. A file without `schema-version:`
// is version 0 (it predates the field). Bump it together with a new step in
// `gh optivem config migrate` whenever the config shape changes in a way an
// existing file must be upgraded for.
//
// Parsing and Validate accept any non-negative version so scaffolding,
// build and `config migrate` itself keep working on an outdated file; the
// ATDD runtime refuses anything but the current version (see
// internal/atdd/process/configcheck).
const CurrentSchemaVersion = 1

// Config mirrors the YAML schema. Top-level keys:
//   - schema-version:   integer schema version (see CurrentSchemaVersion).
//   - project:          tracker identity (the issue repository URL or markdown board).
//   - repo-strategy:    mono-repo | multi-repo (top-level scalar, not a
//     property of the project board).
//   - system:           the system being built — polymorphic by architecture.
//   - system-test:      the test suite that drives the system.
//   - external-systems: optional name-keyed map of external-system stand-ins.
//   - system-name:      human-readable system label for templating.
//   - license:          license key for the scaffolded LICENSE file.
type Config struct {
	// SchemaVersion is the schema version the file was written for. Absent
	// means 0 (unversioned). Kept as the first field so it marshals as the
	// first key of the document.
	SchemaVersion int `yaml:"schema-version,omitempty"`

	// Kind discriminates a whole-system project from a component-only
	// one. Empty means KindSystem (see the Kind* constants); read it
	// through KindOrDefault, never by comparing against "".
	//
	// kind: system  — the config describes a system under test: system:,
	//                 system-test:, channels:, external-systems:. Every
	//                 verb is available.
	// kind: component — the config describes one unit of code (component:)
	//                 and nothing else. The verbs that need a booted SUT
	//                 (system start/stop/build/compile, system-test
	//                 setup/run, init, implement) refuse it by name.
	Kind string `yaml:"kind,omitempty"`

	Project         Project         `yaml:"project"`
	RepoStrategy    string          `yaml:"repo-strategy,omitempty"`
	Sonar           Sonar           `yaml:"sonar,omitempty"`
	System          System          `yaml:"system,omitempty"`
	SystemTest      TierSpec        `yaml:"system-test,omitempty"`
	ExternalSystems ExternalSystems `yaml:"external-systems,omitempty"`

	// RefactorSignal is the static signal of a story's refactor step
	// (optivem/gh-optivem#347). Optional: without a command no signal
	// fires and the step is skipped.
	RefactorSignal RefactorSignal `yaml:"refactor-signal,omitempty"`

	// Stories configures how one `implement` run with no issue advances
	// the ready stories (optivem/gh-optivem#320): the limit on PRs waiting
	// for review. Optional: absent means 3 per reviewer, one reviewer.
	Stories Stories `yaml:"stories,omitempty"`

	// CodeReview sets the thresholds at which `gh optivem code-review
	// check` opens a review ticket (optivem/gh-optivem#396). Optional:
	// absent means 5 stories Done, 500 changed lines or 14 days.
	CodeReview CodeReview `yaml:"code-review,omitempty"`

	// Component declares the single unit of code a kind: component
	// project owns. Required (all four fields) when kind is component;
	// rejected otherwise — it is the component-kind counterpart of the
	// system: block, and a config carrying both is operator confusion.
	Component Component `yaml:"component,omitempty"`

	// LocalRepos declares the project's own constituent local repos —
	// multitier projects whose frontend, backend, and system-test live in
	// separate folders. The workspace scope cascade reads it as the
	// project-iteration row that sits between "workspace file reachable"
	// and "cwd repo only": when gh-optivem.yaml has a non-empty repos:,
	// `gh optivem commit` and the other cross-repo verbs iterate the
	// listed folders instead of falling back to the cwd repo.
	//
	// Each entry's Path is project-relative — resolved against the
	// directory containing gh-optivem.yaml. Empty or absent means
	// "single-repo project; use the cwd repo". Back-filled by
	// `gh optivem config migrate` for existing multitier configs.
	//
	// The Go field is named LocalRepos to avoid colliding with the
	// pre-existing (*Config).Repos() method that returns tier repo
	// slugs.
	LocalRepos []RepoEntry `yaml:"repos,omitempty"`

	// SystemName is the human-readable system label (e.g. "Page Turner")
	// that drives template substitution at `gh optivem init` — Java package
	// names, .NET namespaces, TypeScript package names, README headings.
	// Project-stable: an operator does not change a system's name across
	// init invocations. Validated against ValidateSystemName when set.
	SystemName string `yaml:"system-name,omitempty"`

	// License is the SPDX-like license key used to emit the scaffolded
	// repo's LICENSE file and README badge. The offered set is
	// projectconfig.LicenseKeys(): exactly the bundled texts under
	// internal/kernel/license/texts (GitHub's license keys plus mit-0 and
	// 0bsd). Validated against that set when set.
	License string `yaml:"license,omitempty"`

	// CopyrightHolder names the legal entity written into the scaffolded
	// LICENSE's copyright notice, for the licenses whose notice is inline
	// (mit, mit-0, bsd-2-clause, bsd-3-clause, 0bsd). Optional: when unset
	// the scaffolder falls back to the GitHub owner handle, which is a
	// serviceable default but not a legal name. Every other license (Apache,
	// the GNU family, MPL, EPL, BSL, CC0, Unlicense) ignores it — those
	// documents ship verbatim.
	CopyrightHolder string `yaml:"copyright-holder,omitempty"`

	// TemplateRef is the optivem/greeter ref `gh optivem init` copied the
	// scaffold from (a SHA, tag or branch). Written by init; read by
	// `gh optivem kickoff remove-sample`, which reads greeter's sample
	// manifest at that ref so it matches this scaffold after a gh-optivem
	// upgrade moves the binary's own pin. Absent on a project scaffolded
	// before init recorded it.
	TemplateRef string `yaml:"template-ref,omitempty"`

	// Channels declares the project's delivery channels — the subset of the
	// supported channel set (api, ui) this project exposes and its
	// acceptance suite drives. shop is [api, ui]; an API-only project is
	// [api]. It is the single source of truth for the channel set: the
	// scaffold generates the per-language ChannelType constants from it, and
	// the runtime drives channel-by-channel system implementation off it.
	//
	// Tokens are lowercase canonical and drawn from the closed enum in
	// channels.go (Validate rejects unknown tokens, and casing slips on a
	// real channel get a did-you-mean) because the tokens are identity for
	// the selectors derived from them — acceptance-${channel} →
	// acceptance-api / acceptance-ui. List order does not set implementation
	// order: the runtime always implements API before UI (see
	// ExecutionChannels).
	// Scaffold-authoritative: `gh optivem init` writes the value matching
	// the scaffolded testkit; operator-owned afterwards. Optional/absent is
	// accepted (a pre-this-field config keeps working; no migrate or
	// validate-time back-fill).
	Channels []string `yaml:"channels,omitempty"`

	// ProcessFlow is the repo-relative path to a process-flow YAML override.
	// When empty, the driver falls back to the canonical embedded document.
	// Validated as repo-relative (no `..`); file existence is verified at
	// load-time, not validate-time.
	ProcessFlow string `yaml:"process-flow,omitempty"`

	// TaskPrompts maps MID task-name → repo-relative path to a prompt
	// body that replaces the embedded one. Partial overrides are allowed
	// (an entry per task the operator wants to customize). Keys are the
	// task-name verbs declared on each writing-agent MID's EXECUTE_AGENT
	// sub-flow in the embedded process-flow.yaml; values pass
	// validatePath. The plan 20260526-1701 split separated task-name from
	// agent — keys here remain the task-name verb (operator-facing schema
	// is preserved), enumerated from the engine at Validate time.
	TaskPrompts map[string]string `yaml:"task-prompts,omitempty"`

	// NodeExtras maps process-flow node ID → literal text appended to that
	// node's prompt. Values are inline (project-stable advice such as
	// "prefer record types"). Node-ID keys are not validated here — the
	// driver re-validates them against the loaded process flow at startup.
	NodeExtras map[string]string `yaml:"node-extras,omitempty"`

	// NodeReplacements maps process-flow node ID → repo-relative path
	// whose file body replaces that node's prompt verbatim. Values pass
	// validatePath. Like NodeExtras, node-ID keys are validated at
	// startup, not here. A key appearing in both NodeExtras and
	// NodeReplacements is rejected — replacement strictly supersedes
	// extras, so the combination signals operator confusion.
	NodeReplacements map[string]string `yaml:"node-replacements,omitempty"`

	// Spec is the spec gate's criteria settings (specDir, threshold,
	// exclude, flags, waivers, criteriaAtGreen; optivem/gh-optivem#479),
	// kept as the raw section: the spec package parses and validates it
	// (spec.ParseSection). Optional: absent means every default.
	Spec yaml.Node `yaml:"spec,omitempty"`
}

// Project carries the tracker backend identity: which Tracker adapter
// runs the pipeline (Provider) and where its board lives (URL). Repo
// organization (mono-repo vs multi-repo) lives at top level, not here,
// because it affects every tier's repo: field across system: and
// system-test:.
//
// Provider is mandatory — Validate rejects empty and unknown values
// and routes operators at `gh optivem config migrate` to add it
// idempotently from an existing url. URL may be empty at validate-time
// (`gh optivem init` Path A populates it on first run); when set, its
// shape is checked against Provider so a github URL paired with
// `provider: markdown` (or vice versa) errors loudly with both fields
// named.
type Project struct {
	Provider string `yaml:"provider,omitempty"`
	URL      string `yaml:"url,omitempty"`
}

// Sonar carries SonarCloud account identity. Singleton at the root because
// one scaffold maps to one SonarCloud organization regardless of how many
// code tiers it produces. Per-tier project keys live on the tier (see
// System.SonarProject and TierSpec.SonarProject) — that 1:1 placement
// mirrors how path, repo, and lang already sit on each tier.
//
// Organization is `strings.ToLower(owner)` by default, materialized by
// `gh optivem config init`. The field is its own slot (not derived at
// every read) so an operator whose SonarCloud org differs from their
// GitHub owner can override the value without a schema migration.
type Sonar struct {
	Organization string `yaml:"organization,omitempty"`
}

// RefactorSignal configures the static signal that decides whether a story
// runs its refactor step (optivem/gh-optivem#347). Command is the repo's own
// tooling (a linter, a duplication or complexity check, a Sonar scanner
// wrapper) run over the story's changed system files: `{files}` in it is
// replaced by those files (repo-relative, shell-quoted), otherwise they are
// appended. It exits 0 when clean and 1 when it found something (any other
// exit is a failed check, which stops the run). Every non-empty line it prints
// on stdout is one finding. The
// signal fires when there are more findings than MaxFindings (default 0: any
// finding fires it).
type RefactorSignal struct {
	Command     string `yaml:"command,omitempty"`
	MaxFindings int    `yaml:"max-findings,omitempty"`
}

// Component describes the single unit of code a kind: component project
// owns — the same four facts a TierSpec carries for a system tier, minus
// the fields that only mean something inside a system (sonar-project,
// config, paths). It maps 1:1 onto componenttest.Component, which is the
// shape the component-test runner already operates over; this block
// surfaces that shape in the schema rather than inventing a new one.
//
// Name is the logical handle `--component <name>` selects on, mirroring
// how backend / frontend / <service> name a kind: system component.
type Component struct {
	Name string `yaml:"name,omitempty"`
	Path string `yaml:"path,omitempty"`
	Repo string `yaml:"repo,omitempty"`
	Lang string `yaml:"lang,omitempty"`

	// InnerLoop is the optional inner-loop declaration; absent means none.
	InnerLoop InnerLoop `yaml:"inner-loop,omitempty"`
}

// IsEmpty reports whether no component field is set. Mirrors
// TierSpec.IsEmpty so the "declared at all?" test reads the same for both.
func (c Component) IsEmpty() bool {
	return c.Name == "" && c.Path == "" && c.Repo == "" && c.Lang == "" && c.InnerLoop.IsEmpty()
}

// System describes the system being built. Polymorphic by architecture:
//   - monolith:      Path/Repo/Lang are populated; Backend/Frontend/BackendServices are empty.
//   - multitier:     Backend/Frontend are populated; Path/Repo/Lang/BackendServices are empty.
//   - microservices: BackendServices (>=1) and Frontend are populated;
//     Path/Repo/Lang and the singular Backend are empty.
//
// Validate enforces exclusivity. Operators reading the file should see
// exactly one shape per architecture, never a mix.
type System struct {
	Architecture string `yaml:"architecture,omitempty"`

	// Config is the repo-relative path to systems.yaml (or legacy systems.json)
	// for `gh optivem system <verb>` and `gh optivem system-test run`. Optional; when empty, runner
	// commands fall back to ./systems.yaml or the explicit --system-config flag.
	// Free-form path (no enum/shape check) — file existence is verified at
	// load-time, not validate-time, matching the convention for the other
	// path fields in this schema. Belongs on System (not at top level)
	// because it's a property of the system being run — the runner
	// orchestration config, sibling to System.Path / System.Backend.Path.
	Config string `yaml:"config,omitempty"`

	// Monolith-only.
	Path         string `yaml:"path,omitempty"`
	Repo         string `yaml:"repo,omitempty"`
	Lang         string `yaml:"lang,omitempty"`
	SonarProject string `yaml:"sonar-project,omitempty"`
	// SonarProperties are extra scanner settings for the monolith's
	// SonarCloud analysis (see TierSpec.SonarProperties).
	SonarProperties map[string]string `yaml:"sonar-properties,omitempty"`

	// InnerLoop is the monolith's optional inner-loop declaration (sibling of
	// Path/Repo/Lang); absent means none. Multitier and microservices declare
	// it per tier/service instead.
	InnerLoop InnerLoop `yaml:"inner-loop,omitempty"`

	// DbMigrationPath names the canonical Flyway-style migration set shared
	// across every SUT (3 languages × 2 architectures). Sibling of
	// system/monolith/ and system/multitier/, not a child of either: schema
	// migrations are architecture- and language-agnostic, one ordered set
	// consumed by all six SUT implementations via a Flyway sidecar.
	//
	// The field is **gh-optivem-owned in name** (Family A canonical key
	// `system-db-migration-path`) and **operator-owned in value** (paths can
	// point at a legacy SQL tree outside the gh-optivem-aware layout).
	//
	// Optional. Projects scaffolded by `gh optivem init` always have it
	// (init writes the default `system/db/migrations`, matching the shop
	// template); a project not scaffolded by gh-optivem may have no
	// migrations at all. Empty means "this project has no migration set":
	// the `system-db-migration-path` scope layer is then not applicable
	// and is skipped, never resolved to a made-up path. `gh optivem config
	// migrate` back-fills the default only when that directory exists
	// next to the config (scaffolded shape).
	//
	// The scope-eligibility side of this lives in
	// `internal/atdd/phase_scopes.go` (`FamilyAPathKeysInScope`) — without
	// that entry the per-phase scope checker rejects the key.
	DbMigrationPath string `yaml:"db-migration-path,omitempty"`

	// SurfacePaths is the system's outside surface: the repo-relative paths
	// (directories or globs: `*` within one segment, a `**` segment across
	// any number of segments) of its API routes and UI pages. A
	// test-side agent that may not read the system's implementation may still
	// read these (characterize's acceptance test agent,
	// optivem/gh-optivem#285). Optional, any architecture; empty means the
	// default per architecture (SystemSurfaceReadPaths).
	SurfacePaths []string `yaml:"surface-paths,omitempty"`

	// Multitier-only.
	Backend  TierSpec `yaml:"backend,omitempty"`
	Frontend TierSpec `yaml:"frontend,omitempty"`

	// Microservices-only. BackendServices is a name-keyed map of the
	// backend services that make up a microservices system — one entry per
	// service, keyed by the service's name (e.g. "orders"). It mirrors the
	// external-systems: map shape exactly: the key is the service identity
	// and the driver-routing handle, and each value reuses TierSpec verbatim
	// so requireSystemTier already enforces per-service path/repo
	// completeness and each service carries its own lang (heterogeneous
	// stacks, informational for ATDD) and repo (mono-repo ⇒ shared repo + distinct paths;
	// multi-repo ⇒ one repo per service). Empty/absent for monolith and
	// multitier; required (>=1 entry) for microservices. The single frontend
	// stays on Frontend — microservices multiplicity is backend-only.
	BackendServices map[string]TierSpec `yaml:"backend-services,omitempty"`
}

// TierSpec describes one body of code: where it lives, in which repo,
// and what language it is written in. Used for backend, frontend, and
// system-test. Path/Repo are mandatory whenever the tier is set; Lang is
// mandatory (and enum-checked) on system-test only — on the system tiers it
// is informational for ATDD, so any value (or none) is accepted there and
// only the scaffolder's init path enforces the enum. No defaults, no
// inference. Config is only meaningful on system-test
// (the tests.yaml path) — Validate rejects it on backend/frontend.
// SonarProject carries the SonarCloud project key for the tier, required
// when system.architecture is set (system-test, backend, frontend); see
// Rules 18/19 in Validate.
//
// Paths is the user-owned map of named-location placeholders consumed by
// phase-doc substitution at sync time — the canonical Family B keys
// (system-driver-port, system-driver-adapter, at-test, …) describing the system-test
// tier's layered layout. Each key is a named location; each value is a
// repo-relative path. The scaffolder writes a default block matching
// glossary.md doctrine into every new project. Reserved keys that would
// shadow fixed-schema Family A placeholders (language, architecture,
// system-path, system-test-path, sut-namespace) are rejected by Validate.
// Meaningful only on system-test today — Validate rejects non-empty Paths
// on backend/frontend tiers, mirroring how Config is restricted.
type TierSpec struct {
	Path         string            `yaml:"path,omitempty"`
	Repo         string            `yaml:"repo,omitempty"`
	Lang         string            `yaml:"lang,omitempty"`
	Config       string            `yaml:"config,omitempty"`
	SonarProject string            `yaml:"sonar-project,omitempty"`
	Paths        map[string]string `yaml:"paths,omitempty"`

	// SonarProperties are extra scanner settings `gh optivem sonar` passes
	// to the tier's SonarCloud analysis, property name to value (e.g.
	// sonar.exclusions, sonar.issue.ignore.multicriteria and its
	// e<N>.ruleKey/e<N>.resourceKey pairs). Optional, any tier with a
	// sonar-project.
	SonarProperties map[string]string `yaml:"sonar-properties,omitempty"`

	// InnerLoop is the optional inner-loop declaration for a backend/frontend
	// tier or microservice; absent means none. Rejected on system-test.
	InnerLoop InnerLoop `yaml:"inner-loop,omitempty"`

	// SystemDriverAdapterChannels splits the whole-layer system-driver-adapter
	// path into per-channel members (channel token → fully-resolved adapter
	// path), one per delivery channel in Config.Channels. It is the narrow
	// write-scope + resume footprint for the per-channel `--target
	// driver-adapter --channel <ch>` slice (plan 20260530-1725), and the
	// per-team ownership boundary — each channel's adapter folder is owned by
	// that channel's team. `shared` adapter code is the residual under the
	// whole-layer root, not a member.
	//
	// It is a sibling of Paths rather than a key inside it: Paths is a
	// homogeneous name→path map, and a channel→path sub-map cannot live inside
	// it without a custom (un)marshaler. The members therefore live OUTSIDE the
	// flat Paths map / CanonicalPathKeys, so every consumer that resolves them
	// (PlaceholderMap, the validator's channels-tie rule, preflight existence,
	// scoped.go's resume footprint) is taught about them explicitly — none
	// picks them up for free.
	//
	// Scaffold-authoritative: `gh optivem init` writes one member per
	// DefaultChannels() at the per-language casing the testkit uses (TS/Java
	// lowercase subfolder `.../api`, .NET PascalCase `.../Api`);
	// operator-owned afterwards, and `migrate` does not back-fill. Validate ties
	// the members 1:1 to channels:. system-test-only — rejected on
	// backend/frontend tiers (mirroring Paths).
	SystemDriverAdapterChannels map[string]string `yaml:"system-driver-adapter-channels,omitempty"`

	// Suites names the system-test suites one config runs (suite name →
	// tests config path), e.g. latest: tests.yaml, legacy: tests.legacy.yaml.
	// Optional: absent means the single suite named by Config. `latest` is
	// the default and, when absent, is Config. system-test-only. See
	// suites.go.
	Suites map[string]string `yaml:"suites,omitempty"`
}

// ExternalSystems is a name-keyed map of the third-party dependencies the
// system talks to during ATDD cycles — one entry per external system,
// keyed by the system's name (e.g. "warehouse"). It replaces the pre-plan
// flat two-tier model (a struct with shared Stubs/Simulators tiers); see
// plan 20260606-1356, option 1B. The map is optional and may be absent
// (`gh optivem init` no longer scaffolds it — operators add entries by
// hand, mirroring the Rule-22a paths posture).
//
// Each entry is self-describing: it declares what backs its contract-real
// suite (RealKind), its always-present Stub, and — iff RealKind is
// `simulator` — its Simulator. Per-system means two externals can differ
// in kind without a project-global switch.
type ExternalSystems map[string]ExternalSystem

// ExternalSystem is one external system's stand-in declaration.
//
// RealKind names what backs the system's contract-real suite:
//   - test-instance — a live third-party sandbox that already honors the
//     contract; after the Real driver (client) is implemented, contract-real
//     is expected GREEN and there is nothing to implement on the real side
//     (Simulator is absent).
//   - simulator — a stand-in we author; after the client is implemented,
//     contract-real is expected RED, then we implement the simulator and
//     re-verify GREEN. Simulator is present.
//
// The Simulator block is present **iff** RealKind == simulator. Absence is
// itself the "test instance" marker — the single SSoT, so RealKind and the
// Simulator block can never disagree (Validate enforces the iff).
type ExternalSystem struct {
	RealKind  RealKind     `yaml:"real-kind"`           // test-instance | simulator
	Stub      ExternalSpec `yaml:"stub"`                // contract-stub backing (always present)
	Simulator ExternalSpec `yaml:"simulator,omitempty"` // present iff RealKind == simulator
}

// RealKind is the closed enum naming what backs an external system's
// contract-real suite. Surfaced as a YAML string.
type RealKind string

const (
	RealKindTestInstance RealKind = "test-instance"
	RealKindSimulator    RealKind = "simulator"
)

// ExternalSpec describes one external-system stand-in (a stub or a
// simulator). Two fields, both mandatory when the spec is present. No Lang
// field — externals are config and scaffolding (WireMock JSON, ad-hoc node
// simulators), not source code in the language enum sense.
type ExternalSpec struct {
	Path string `yaml:"path,omitempty"`
	Repo string `yaml:"repo,omitempty"`
}

// External-system registry-projected scope keys. Unlike Family A (top-level
// gh-optivem.yaml fields) and Family B (system-test.paths: testkit layers),
// these resolve from the external-systems: registry's per-system
// simulator.path / stub.path — they name the producer-side stand-in dirs (the
// dockerized simulator we author, the WireMock stub mappings) so a
// writing-agent MID can be scoped to WRITE them. Projected into scope so no
// duplicate system-test.paths: key is needed. Consumed by
// internal/atdd/phase_scopes.go (ExternalRegistryPathKeysInScope), the
// ResolveLayerPaths branch in internal/atdd/process/actions/scope.go, and
// PlaceholderMap below (render view).
const (
	ExternalSimulatorPathKey = "external-system-simulator"
	ExternalStubPathKey      = "external-system-stub"
)

// IsExternalRegistryPathKey reports whether key is one of the two
// registry-projected scope keys. Shared by the consumers that must treat such
// a key as not-applicable (and drop it) when the optional external-systems:
// registry declares no backing path — the render-side counterpart of
// ResolveLayerPaths' skip.
func IsExternalRegistryPathKey(key string) bool {
	return key == ExternalSimulatorPathKey || key == ExternalStubPathKey
}

// DbMigrationPathKey is the Family A scope key for system.db-migration-path.
const DbMigrationPathKey = "system-db-migration-path"

// IsOptionalSystemPathKey reports whether key names an optional path: one a
// project may lack because it has no such layer (a project with no migration
// set has no system.db-migration-path, one without prototype no docs/prototype).
func IsOptionalSystemPathKey(key string) bool {
	return key == DbMigrationPathKey || key == PrototypePathKey
}

// externalSystemOnlyPathKeys are the canonical Family B keys that exist only
// for external systems: the external-system driver port / adapter and the
// contract tests (which only check external systems). A config that declares no
// external-systems: need not configure them.
var externalSystemOnlyPathKeys = []string{
	"external-system-driver-port",
	"external-system-driver-adapter",
	"ct-test",
}

// IsExternalSystemOnlyPathKey reports whether key is one of the Family B keys
// that is optional when the config declares no external-systems:.
func IsExternalSystemOnlyPathKey(key string) bool {
	return slices.Contains(externalSystemOnlyPathKeys, key)
}

// HasExternalSystems reports whether the config declares any external-systems:.
func (c *Config) HasExternalSystems() bool {
	return c != nil && len(c.ExternalSystems) > 0
}

// ExternalRegistryPaths returns the distinct, sorted, non-empty paths the
// external-systems: registry declares for the given registry-projected scope
// key: the simulator dirs of every real-kind: simulator system
// (ExternalSimulatorPathKey), or the stub dirs of every registered system
// (ExternalStubPathKey). The registry is per-system, but a project's
// simulator/stub dirs are shared and language-/architecture-agnostic by
// convention (shop declares external-systems/simulators + external-systems/stubs
// identically across clock/erp/tax, all langs, both archs), so the result is
// normally a single path; a future per-system-distinct layout would surface all
// of them.
//
// ok=false for an unrecognised key. An empty slice (ok=true) means the registry
// declares no path for that representation — no simulator-kind system, or no
// external-systems: at all (the registry is optional; init does not scaffold
// it). Callers treat the empty case as "layer not applicable on this config"
// and skip/drop it, mirroring the monolith-only path-key skip.
func (c *Config) ExternalRegistryPaths(key string) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	set := map[string]struct{}{}
	switch key {
	case ExternalSimulatorPathKey:
		for _, name := range c.ExternalSystemNames() {
			if p := c.ExternalSystems[name].Simulator.Path; p != "" {
				set[p] = struct{}{}
			}
		}
	case ExternalStubPathKey:
		for _, name := range c.ExternalSystemNames() {
			if p := c.ExternalSystems[name].Stub.Path; p != "" {
				set[p] = struct{}{}
			}
		}
	default:
		return nil, false
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, true
}

// KindOrDefault returns the project kind, resolving an absent value to
// KindSystem. Every call site dispatches through this rather than
// comparing Kind against "" so the default lives in exactly one place —
// a config written before `kind:` existed is a system, always.
//
// Nil-safe: a nil *Config is treated as a system, matching Validate's
// nil-is-fine posture.
func (c *Config) KindOrDefault() string {
	if c == nil || c.Kind == "" {
		return KindSystem
	}
	return c.Kind
}

// IsComponent reports whether the project declares kind: component —
// one unit of code, no system to boot, no system tests to drive.
func (c *Config) IsComponent() bool {
	return c.KindOrDefault() == KindComponent
}

// ExternalSystemNames returns the external-system map keys in sorted order.
// Used wherever deterministic iteration matters — Validate's error messages,
// preflight existence checks, the driver config banner.
func (c *Config) ExternalSystemNames() []string {
	if c == nil || len(c.ExternalSystems) == 0 {
		return nil
	}
	out := make([]string, 0, len(c.ExternalSystems))
	for name := range c.ExternalSystems {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// BackendServiceNames returns the backend-services map keys in sorted order.
// Mirrors ExternalSystemNames — used wherever deterministic iteration over
// the microservices backend matters (Validate error messages, Repos,
// scaffolding, and driver routing keyed by service name).
func (c *Config) BackendServiceNames() []string {
	if c == nil || len(c.System.BackendServices) == 0 {
		return nil
	}
	out := make([]string, 0, len(c.System.BackendServices))
	for name := range c.System.BackendServices {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// RepoEntry is one entry in Config.LocalRepos — a single local repo path
// the project iterates over for cross-repo verbs. Path is project-relative
// (resolved against the directory containing gh-optivem.yaml), validated
// against the same shape rules as every other path in this schema
// (no absolute paths, no `..` segments).
//
// The struct exists (rather than a plain []string) so future per-repo
// metadata — kind, optional, lint exclusions — can be added without a
// breaking schema change. Today only Path is set.
type RepoEntry struct {
	Path string `yaml:"path,omitempty"`
}

// Repos returns the union of every tier's Repo field, sorted. Used by
// repolocator and validation to know which repos participate, without
// requiring an explicit project.repos list.
func (c *Config) Repos() []string {
	if c == nil {
		return nil
	}
	set := map[string]struct{}{}
	add := func(r string) {
		if r != "" {
			set[r] = struct{}{}
		}
	}
	// A kind: component project's only repo is its component's. The system
	// adds below are all no-ops there (Validate Rule 0a rejects those blocks),
	// so this is an add, not a branch — but without it Repos() returns empty
	// and every consumer that resolves a local clone from a repo slug (notably
	// the preflight tier-path check) silently has nothing to resolve against.
	add(c.Component.Repo)
	add(c.System.Repo)
	add(c.System.Backend.Repo)
	add(c.System.Frontend.Repo)
	add(c.SystemTest.Repo)
	for _, svc := range c.System.BackendServices {
		add(svc.Repo)
	}
	for _, es := range c.ExternalSystems {
		add(es.Stub.Repo)
		add(es.Simulator.Repo)
	}
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// reservedPlaceholderKeys lists the Family A placeholder names that
// Paths entries (Family B) must not shadow. Names that come from existing
// top-level config fields belong here so a typo'd `paths.language: x`
// can't quietly override the canonical system-test.lang value.
//
// All keys are kebab — the project-wide YAML/identifier convention.
var reservedPlaceholderKeys = map[string]struct{}{
	"language":         {},
	"architecture":     {},
	"system-path":      {},
	DbMigrationPathKey: {},
	"system-test-path": {},
	"sut-namespace":    {},
}

// SutNamespace returns the substitution value for ${sut-namespace}.
// Derived from the last path segment of System.Repo (e.g.
// "optivem/myShop" → "myShop"). Returns "" when System.Repo is empty —
// sync-time unfilled-placeholder checks surface the gap if a doc
// references the placeholder.
func (c *Config) SutNamespace() string {
	if c == nil {
		return ""
	}
	return lastPathSegment(c.System.Repo)
}

// PlaceholderMap returns the flat name → value map consumed by phase-doc
// substitution. Family A keys come from existing top-level config fields;
// Family B keys come from the user-owned SystemTest.Paths map. The output
// namespace stays flat — Family B keys emit at the top level alongside
// Family A. Family A wins on collision — Validate also rejects the
// collision at parse time, so the in-memory precedence is defensive cover
// for callers that mutate a Config without re-validating.
//
// `language` is SystemTest.Lang: ATDD writes system-test code (tests, DSL,
// drivers), so that is the language its prompts address. The system
// language is informational and never seeds a placeholder.
func (c *Config) PlaceholderMap() map[string]string {
	if c == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(c.SystemTest.Paths)+len(c.SystemTest.SystemDriverAdapterChannels)+6)
	// Family B first; Family A overwrites on collision.
	maps.Copy(out, c.SystemTest.Paths)
	// Per-channel adapter members emit as dotted Family B keys
	// (system-driver-adapter-channels.<ch>) — they live outside the flat Paths
	// map, so a layer reference must name the member explicitly to resolve it.
	for ch, p := range c.SystemTest.SystemDriverAdapterChannels {
		out["system-driver-adapter-channels."+ch] = p
	}
	// Registry-projected external-system scope keys (simulator / stub stand-in
	// dirs). Emitted only when the optional external-systems: registry declares
	// a backing path, joined when distinct (normally a single shared dir). A
	// registry-less project omits them, and renderScopeBlock drops the
	// not-applicable key rather than erroring (IsExternalRegistryPathKey).
	for _, key := range []string{ExternalSimulatorPathKey, ExternalStubPathKey} {
		if paths, _ := c.ExternalRegistryPaths(key); len(paths) > 0 {
			out[key] = strings.Join(paths, ", ")
		}
	}
	if v := c.ComponentTestPath(); v != "" {
		out[ComponentTestPathKey] = v
	}
	out[GuidelinesPathKey] = c.GuidelinesPath()
	out[UseCasesPathKey] = c.UseCasesPath()
	out["architecture"] = c.System.Architecture
	out["system-path"] = c.System.Path
	out[DbMigrationPathKey] = c.System.DbMigrationPath
	out["system-test-path"] = c.SystemTest.Path
	out["sut-namespace"] = c.SutNamespace()
	out["language"] = c.SystemTest.Lang
	return out
}

// SystemSurfacePaths returns the production-code surface a writing-agent
// dispatch may touch, resolved from the architecture + the dispatch's
// channel. It is the single source of the architecture+channel→surface
// mapping shared by every consumer that needs it: the runtime scope check
// (actions.AddSystemSurfaceScope appends these paths to the allowed set),
// the preflight per-layer non-empty assertion, and the driver prompt
// (driver.resolveSystemSurface formats them into the ${system-surface}
// display string). Keeping the mapping here — on the config, the lowest
// layer with no import cycle — kills the "mapping lives twice" drift.
//
//   - monolith → the single System.Path.
//   - multitier + channel "api" → System.Backend.Path; "ui" → System.Frontend.Path.
//   - multitier + no channel (whole-system updater/refactorer dispatch) →
//     both tier paths [Backend.Path, Frontend.Path].
//
// Returns ok=false (never a silent "") for an unknown channel on multitier,
// the not-yet-supported microservices / unset architectures, or a nil
// receiver — callers fail-fast rather than scoping or rendering an empty
// surface.
func (c *Config) SystemSurfacePaths(channel string) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	switch c.System.Architecture {
	case ArchMonolith:
		return []string{c.System.Path}, true
	case ArchMultitier:
		switch channel {
		case "":
			return []string{c.System.Backend.Path, c.System.Frontend.Path}, true
		case "api":
			return []string{c.System.Backend.Path}, true
		case "ui":
			return []string{c.System.Frontend.Path}, true
		default:
			return nil, false
		}
	default:
		return nil, false
	}
}

// lastPathSegment returns the substring after the last "/" in s. Used by
// SutNamespace to derive ${sut-namespace} from a "owner/repo" slug; an
// absent slash returns s itself.
func lastPathSegment(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 && i < len(s)-1 {
		return s[i+1:]
	}
	return s
}

// Validate enforces the enum and cross-field rules. Empty values are
// accepted — only non-empty invalid values are errors when scope is not
// set; when scope (system.architecture) IS set, the architecture-specific
// shape is required. project.url may also be empty: `gh optivem init`
// then writes the scaffolded repository's URL into gh-optivem.yaml, so an
// empty project.url is a valid intermediate state between `config init`
// and the first `init` run. The ATDD runtime still requires a non-empty
// project.url (board.ResolveProjectURL), which is enforced there.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}

	// Rule 0a: kind enum, and the per-kind shape it selects. kind: is the
	// top-level "what is this project?" discriminator — a whole system
	// under test, or a single unit of code that belongs to someone else's
	// system. Absent means system (KindOrDefault), so every config
	// authored before this field existed keeps validating unchanged.
	//
	// The two shapes are mutually exclusive and validateKindShape enforces
	// that both ways: a component config may not carry system:,
	// system-test:, channels:, or external-systems:, and a system config
	// may not carry component:. Because a component config therefore has
	// an empty system: block, every architecture-keyed rule below (Rules
	// 7, 17/18, 22a, and the channel-adapter join) is a no-op for
	// kind: component by construction — the cascade is unreachable rather
	// than separately suppressed.

	steps := []func() error{
		c.validateSchemaVersion,
		c.validateKindShape,
		c.validateFieldShapes,
		c.validateArchitectureExclusivity,
		c.validateTiers,
		c.validateRepoStrategyConsistency,
		c.validateOverrides,
		c.validateIdentityEnums,
		c.validateSonarWhenArchitectureSet,
		c.validateProvider,
		c.validateProviderURL,
		c.validateLocalRepos,
		c.validateFamilyBPresence,
		c.validateSystemTestPaths,
		c.validateTierPathRestrictions,
		c.validateInnerLoops,
		c.validateAdapterChannelPlacement,
		c.validateSuites,
		c.validateChannelRules,
		c.validateStories,
		c.validateCodeReview,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// validateSchemaVersion rejects a negative schema-version. Old, missing and
// newer versions are accepted here on purpose — only the ATDD runtime
// enforces the current version, so scaffolding and `config migrate` can
// still read an outdated file.
func (c *Config) validateSchemaVersion() error {
	if c.SchemaVersion < 0 {
		return fmt.Errorf("config: schema-version %d is invalid: it must be a non-negative integer (current is %d)", c.SchemaVersion, CurrentSchemaVersion)
	}
	return nil
}

func (c *Config) validateFieldShapes() error {
	// Rule 0b: Config on backend/frontend tiers is meaningless — the runner
	// systems.yaml path lives on the System block, not on per-tier code
	// specs. Reject early so a typo'd `system.backend.config:` doesn't
	// silently parse as a no-op.
	if c.System.Backend.Config != "" {
		return fmt.Errorf("config: system.backend.config is not a supported field (use system.config for the runner systems.yaml)")
	}
	if c.System.Frontend.Config != "" {
		return fmt.Errorf("config: system.frontend.config is not a supported field (use system.config for the runner systems.yaml)")
	}

	// Rule 1: repo strategy enum.
	switch c.RepoStrategy {
	case "", RepoStrategyMonoRepo, RepoStrategyMultiRepo:
	default:
		return fmt.Errorf("config: repo-strategy %q must be one of %q, %q",
			c.RepoStrategy, RepoStrategyMonoRepo, RepoStrategyMultiRepo)
	}

	// Rule 2: architecture enum.
	switch c.System.Architecture {
	case "", ArchMonolith, ArchMultitier, ArchMicroservices:
	default:
		return fmt.Errorf("config: system.architecture %q must be one of %q, %q, %q",
			c.System.Architecture, ArchMonolith, ArchMultitier, ArchMicroservices)
	}

	// Rule 3: lang enum on system-test only. ATDD writes system-test code,
	// so its language must be one it knows. The system tiers' lang
	// (system.lang, system.backend.lang, system.frontend.lang,
	// system.backend-services.*.lang) is informational for ATDD: any value,
	// or none, is valid here. The scaffolder enforces its own enum on the
	// `gh optivem init` path, where it picks templates by that value.
	if err := validateLang("system-test.lang", c.SystemTest.Lang); err != nil {
		return err
	}

	// Rule 4: path validity on every tier where it is set.
	for _, tp := range []struct {
		field string
		val   string
	}{
		{"system.path", c.System.Path},
		{"system.backend.path", c.System.Backend.Path},
		{"system.frontend.path", c.System.Frontend.Path},
		{"system.db-migration-path", c.System.DbMigrationPath},
		{"system-test.path", c.SystemTest.Path},
	} {
		if err := validatePath(tp.field, tp.val); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateArchitectureExclusivity() error {
	// Rule 5: architecture exclusivity.
	switch c.System.Architecture {
	case ArchMonolith:
		return c.validateMonolithExclusivity()
	case ArchMultitier:
		return c.validateMultitierExclusivity()
	case ArchMicroservices:
		return c.validateMicroservicesExclusivity()
	}

	return nil
}

func (c *Config) validateMonolithExclusivity() error {
	if c.System.Path == "" || c.System.Repo == "" {
		return fmt.Errorf("config: system.architecture=%s requires system.{path,repo} both set",
			ArchMonolith)
	}
	if !c.System.Backend.IsEmpty() {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.backend (multitier-only field)",
			ArchMonolith)
	}
	if !c.System.Frontend.IsEmpty() {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.frontend (multitier-only field)",
			ArchMonolith)
	}
	if len(c.System.BackendServices) != 0 {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.backend-services (microservices-only field)",
			ArchMonolith)
	}
	return nil
}

func (c *Config) validateMultitierExclusivity() error {
	if c.System.Path != "" || c.System.Repo != "" || c.System.Lang != "" {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.{path,repo,lang} (monolith-only fields); use system.backend / system.frontend",
			ArchMultitier)
	}
	if c.System.Backend.IsEmpty() {
		return fmt.Errorf("config: system.architecture=%s requires system.backend",
			ArchMultitier)
	}
	if c.System.Frontend.IsEmpty() {
		return fmt.Errorf("config: system.architecture=%s requires system.frontend",
			ArchMultitier)
	}
	if len(c.System.BackendServices) != 0 {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.backend-services (microservices-only field); a multitier backend is a single system.backend",
			ArchMultitier)
	}
	return nil
}

func (c *Config) validateMicroservicesExclusivity() error {
	if c.System.Path != "" || c.System.Repo != "" || c.System.Lang != "" {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.{path,repo,lang} (monolith-only fields); declare each service under system.backend-services",
			ArchMicroservices)
	}
	if !c.System.Backend.IsEmpty() {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.backend (multitier-only field); declare each service under system.backend-services",
			ArchMicroservices)
	}
	if len(c.System.BackendServices) == 0 {
		return fmt.Errorf("config: system.architecture=%s requires at least one system.backend-services entry",
			ArchMicroservices)
	}
	if c.System.Frontend.IsEmpty() {
		return fmt.Errorf("config: system.architecture=%s requires system.frontend (microservices multiplicity is backend-only)",
			ArchMicroservices)
	}
	return nil
}

func (c *Config) validateTiers() error {
	// Rule 6: tier completeness — within any non-empty TierSpec, path and
	// repo must be set; system-test also needs lang (the system tiers' lang
	// is informational, see Rule 3). (Architecture exclusivity above already
	// enforces this for the monolith shape; this rule covers system-test,
	// backend, frontend, plus external-systems specs.)
	if err := requireFullTier("system-test", c.SystemTest); err != nil {
		return err
	}
	if err := requireSystemTier("system.backend", c.System.Backend); err != nil {
		return err
	}
	if err := requireSystemTier("system.frontend", c.System.Frontend); err != nil {
		return err
	}
	if err := c.validateExternalSystems(); err != nil {
		return err
	}
	if err := c.validateBackendServices(); err != nil {
		return err
	}

	// Rule 7: system-test presence when architecture is set.
	if c.System.Architecture != "" && c.SystemTest.IsEmpty() {
		return fmt.Errorf("config: system.architecture is set; system-test.{path,repo,lang} are required")
	}
	return nil
}

func (c *Config) validateRepoStrategyConsistency() error {
	// Rule 8: repo-strategy consistency.
	if c.RepoStrategy != "" {
		repos := c.Repos()
		switch c.RepoStrategy {
		case RepoStrategyMonoRepo:
			if len(repos) > 1 {
				return fmt.Errorf("config: repo-strategy=%s but tiers point at multiple repos %v",
					RepoStrategyMonoRepo, repos)
			}
			if c.System.Architecture != "" && len(repos) != 1 {
				return fmt.Errorf("config: repo-strategy=%s with system.architecture set requires exactly one repo across all tiers (got %d)",
					RepoStrategyMonoRepo, len(repos))
			}
		case RepoStrategyMultiRepo:
			if c.System.Architecture != "" && len(repos) == 0 {
				return fmt.Errorf("config: repo-strategy=%s with system.architecture set requires at least one tier with a non-empty repo:",
					RepoStrategyMultiRepo)
			}
		}
	}
	return nil
}

func (c *Config) validateOverrides() error {
	// Rule 9 (formerly project.url required): empty project.url is now
	// accepted at validate-time. `gh optivem init` writes the repository URL
	// on its first run; the ATDD runtime
	// re-checks presence at board-resolution time, so an empty value here
	// is not silently absorbed downstream.

	// Rule 10: process-flow path validity (when set).
	if err := validatePath("process-flow", c.ProcessFlow); err != nil {
		return err
	}

	// Rule 11: task-prompts values pass validatePath. Sorted iteration so
	// errors are deterministic. The keys-must-be-known-MID-task-names check
	// is engine-derived and lives in internal/atdd/process/configcheck
	// (enforced at the runtime entry points) — projectconfig stays a leaf and
	// only validates its own shape here.
	for _, name := range sortedKeys(c.TaskPrompts) {
		if err := validatePath("task-prompts."+name, c.TaskPrompts[name]); err != nil {
			return err
		}
	}

	// Rule 12: node-replacements paths pass validatePath. Sorted
	// iteration for deterministic errors.
	for _, node := range sortedKeys(c.NodeReplacements) {
		if err := validatePath("node-replacements."+node, c.NodeReplacements[node]); err != nil {
			return err
		}
	}

	// Rule 13: a node ID may not appear in both node-extras and
	// node-replacements — replace strictly supersedes extras, so the
	// combination signals operator confusion. Node-ID validity against
	// the resolved process flow is deferred to the driver (the process
	// flow is itself configurable, so the node-ID set isn't known here).
	for _, node := range sortedKeys(c.NodeExtras) {
		if _, dup := c.NodeReplacements[node]; dup {
			return fmt.Errorf("config: node %q appears in both node-extras and node-replacements (replace supersedes extras)", node)
		}
	}
	return nil
}

func (c *Config) validateIdentityEnums() error {
	// Rule 14: system-name format. Empty is accepted at the schema layer
	// so partial configs (project URL + repo-strategy only, no system
	// scope yet) keep working; `gh optivem init` re-checks presence at
	// invocation time. When set, the value must match the full naming
	// rule used by the templating pipeline.
	if c.SystemName != "" {
		if msg := ValidateSystemName(c.SystemName); msg != "" {
			return fmt.Errorf("config: system-name: %s", msg)
		}
	}

	// Rule 15: license enum. Empty is accepted (init layers a default
	// when reading); a non-empty value must be a known key so the
	// scaffolded LICENSE file isn't silently wrong.
	if c.License != "" && !IsValidLicense(c.License) {
		return fmt.Errorf("config: license %q must be one of %s", c.License, LicenseKeyList())
	}
	return nil
}

func (c *Config) validateSonarWhenArchitectureSet() error {
	// Rules 17/18: SonarCloud presence. The block is optional when no
	// architecture is set (a partial config — project URL + repo-strategy
	// only — has no Sonar identities to express). Once architecture is
	// set, gh-optivem.yaml must carry the org + per-code-tier project
	// keys so runtime consumers (run-sonar, finalize) can resolve them
	// from the YAML without re-deriving. The YAML is the source of truth
	// for these keys — `gh optivem init` seeds them via
	// DeriveSonarProjects but the values may be hand-edited afterwards
	// (e.g. multi-stack reference repos that need per-variant SonarCloud
	// projects the single-stack deriver cannot express).
	if c.System.Architecture != "" {
		if err := c.validateSonar(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateProvider() error {
	// Rule 19: project.provider is mandatory and must name a known
	// tracker backend. The empty case names the migrate command so an
	// operator with a pre-provider config has a one-shot fix path.
	switch c.Project.Provider {
	case ProviderGitHub, ProviderMarkdown:
		// ok
	case "":
		return fmt.Errorf("config: project.provider is required (one of %q, %q); run `gh optivem config migrate` to add it from an existing project.url",
			ProviderGitHub, ProviderMarkdown)
	default:
		return fmt.Errorf("config: project.provider %q must be one of %q, %q",
			c.Project.Provider, ProviderGitHub, ProviderMarkdown)
	}
	return nil
}

func (c *Config) validateProviderURL() error {
	// Rule 20: provider/url shape consistency. A github provider paired
	// with a non-github URL (or a markdown provider paired with an
	// HTTP URL) is operator confusion — name both fields so the fix is
	// unambiguous. Empty URL is accepted (init populates it with the
	// repository URL; runtime re-checks at board-resolution time).
	if c.Project.URL != "" {
		switch c.Project.Provider {
		case ProviderGitHub:
			if !strings.HasPrefix(c.Project.URL, "https://github.com/") {
				return fmt.Errorf("config: project.provider=%q but project.url=%q is not a github URL",
					c.Project.Provider, c.Project.URL)
			}
		case ProviderMarkdown:
			if strings.HasPrefix(c.Project.URL, "http://") || strings.HasPrefix(c.Project.URL, "https://") {
				return fmt.Errorf("config: project.provider=%q but project.url=%q is an HTTP URL, not a directory path",
					c.Project.Provider, c.Project.URL)
			}
		}
	}
	return nil
}

func (c *Config) validateLocalRepos() error {
	// Rule 21: repos[] path shape. Each entry's path must be set and
	// repo-relative — validateRepoPath rejects absolute paths but
	// (unlike validatePath, which polices intra-repo tier paths)
	// permits `..` segments because the sibling-folder layout is the
	// normal multi-repo convention (`../page-turner-backend` reaches a
	// sibling clone of the gh-optivem.yaml directory). Empty repos: is
	// accepted — the scope cascade falls back to the cwd repo.
	// Duplicate paths (after filepath.Clean) are rejected so the
	// cascade can't iterate the same folder twice.
	seenRepoPaths := map[string]struct{}{}
	for i, r := range c.LocalRepos {
		if r.Path == "" {
			return fmt.Errorf("config: repos[%d].path is required", i)
		}
		if err := validateRepoPath(fmt.Sprintf("repos[%d].path", i), r.Path); err != nil {
			return err
		}
		normalized := filepath.ToSlash(filepath.Clean(r.Path))
		if _, dup := seenRepoPaths[normalized]; dup {
			return fmt.Errorf("config: repos[%d].path %q appears more than once", i, r.Path)
		}
		seenRepoPaths[normalized] = struct{}{}
	}
	return nil
}

func (c *Config) validateFamilyBPresence() error {
	// Rule 22a: when system.architecture is set, every canonical Family B
	// key must be present in paths: with a non-empty value. The contract
	// is "explicit only — no defaults anywhere": the scaffolder writes
	// these at `gh optivem init` and the operator owns subsequent edits;
	// runtime never falls back to derived values. A missing key here
	// would otherwise reach the ATDD dispatcher as an unfilled
	// ${system-driver-adapter} (etc.) placeholder, failing deep inside a
	// per-ticket agent dispatch instead of at config load.
	//
	// Gating on architecture matches the scaffolder/migrate: partial
	// configs (project URL + repo-strategy only, no system scope yet)
	// legitimately have no paths: block.
	if c.System.Architecture != "" {
		var missing []string
		for _, k := range CanonicalPathKeys() {
			if c.SystemTest.Paths[k] == "" {
				if IsExternalSystemOnlyPathKey(k) && !c.HasExternalSystems() {
					continue
				}
				missing = append(missing, "system-test.paths."+k)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("config: system.architecture is set; %s required (canonical Family B keys must be explicitly configured — see internal/projectconfig/path-keys.md for the supported set)",
				strings.Join(missing, ", "))
		}
	}
	return nil
}

func (c *Config) validateSystemTestPaths() error {
	// Rule 22: paths.* keys must (a) not shadow reserved Family A
	// placeholder names, (b) be in the canonical Family B key set
	// (CanonicalPathKeys — nine names today), and (c) carry fully-
	// resolved values with no `${...}` substitution markers. (a) is the
	// historical wires-crossed guard (a typo'd `paths.language:
	// typescript` would otherwise quietly override system-test.lang). (b) is
	// the SSoT typo / stale-key catch (plan 20260518-1530 item 5) — see
	// internal/projectconfig/path-keys.md for the
	// canonical-key vocabulary. (c) is the SSoT no-substitution rule —
	// values must be fully resolved at scaffold time (plan item 5);
	// runtime substitution is retired (locked δ).
	canonical := map[string]struct{}{}
	for _, k := range CanonicalPathKeys() {
		canonical[k] = struct{}{}
	}
	// Optional key with a default (see GuidelinesPath): allowed, not required.
	canonical[GuidelinesPathKey] = struct{}{}
	canonical[UseCasesPathKey] = struct{}{}
	// Sorted iteration so errors are deterministic when multiple keys
	// could trip the rule.
	for _, k := range sortedKeys(c.SystemTest.Paths) {
		if _, reserved := reservedPlaceholderKeys[k]; reserved {
			return fmt.Errorf("config: system-test.paths.%s shadows a reserved fixed-schema placeholder name; rename it", k)
		}
		if _, ok := canonical[k]; !ok {
			return fmt.Errorf("config: system-test.paths.%s is not a canonical Family B key; see internal/projectconfig/path-keys.md for the supported set", k)
		}
		if strings.Contains(c.SystemTest.Paths[k], "${") {
			return fmt.Errorf("config: system-test.paths.%s %q contains a ${...} marker; under SSoT, paths must be fully resolved (substitution is scaffold-time-only)", k, c.SystemTest.Paths[k])
		}
		if err := validatePath("system-test.paths."+k, c.SystemTest.Paths[k]); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateTierPathRestrictions() error {
	// Rule 22c: paths: is system-test-only today. Reject non-empty Paths on
	// backend/frontend tiers — they have no canonical Family B vocabulary
	// to anchor against, and silently accepting the field would let a typo
	// like `system.backend.paths:` parse as a no-op. Same shape as Rule 0b
	// for TierSpec.Config (also system-test-only).
	// Relaxed for the inner loop: backend/frontend tiers accept exactly the
	// inner-loop keys (see validateTierPaths); every other key stays rejected.
	if err := validateTierPaths("system.backend", c.System.Backend); err != nil {
		return err
	}
	if err := validateTierPaths("system.frontend", c.System.Frontend); err != nil {
		return err
	}
	return nil
}

func (c *Config) validateInnerLoops() error {
	// Rule 22e: inner-loop is valid on the monolith system, backend/frontend
	// tiers and microservices (validated below); on system-test it is
	// meaningless and rejected.
	if !c.SystemTest.InnerLoop.IsEmpty() {
		return fmt.Errorf("config: system-test.inner-loop is not a supported field (inner-loop belongs on a system backend/frontend tier, service, monolith system, or component)")
	}
	for _, il := range []struct {
		prefix string
		loop   InnerLoop
	}{
		{"system.inner-loop", c.System.InnerLoop},
		{"system.backend.inner-loop", c.System.Backend.InnerLoop},
		{"system.frontend.inner-loop", c.System.Frontend.InnerLoop},
		{"component.inner-loop", c.Component.InnerLoop},
	} {
		if err := il.loop.validate(il.prefix); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.System.BackendServices)) {
		if err := c.System.BackendServices[name].InnerLoop.validate("system.backend-services." + name + ".inner-loop"); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateAdapterChannelPlacement() error {
	// Rule 22d: system-driver-adapter-channels is system-test-only, same as
	// paths: (Rule 22c) — reject it on backend/frontend so a misplaced block
	// can't parse as a silent no-op.
	if len(c.System.Backend.SystemDriverAdapterChannels) > 0 {
		return fmt.Errorf("config: system.backend.system-driver-adapter-channels is not a supported field (system-test-only; use system-test.system-driver-adapter-channels)")
	}
	if len(c.System.Frontend.SystemDriverAdapterChannels) > 0 {
		return fmt.Errorf("config: system.frontend.system-driver-adapter-channels is not a supported field (system-test-only; use system-test.system-driver-adapter-channels)")
	}
	return nil
}

func (c *Config) validateChannelRules() error {
	// Rule 23: channels: tokens are lowercase canonical members of the
	// supported channel enum (single canon, no fold layer — see
	// channels.go). Independent of architecture: the field is optional, but
	// any value present must be well-formed.
	if err := validateChannels(c.Channels); err != nil {
		return err
	}

	// Rule 24: system-driver-adapter-channels members are tied 1:1 to
	// channels:. Runs after Rule 23 so channels: is already known well-formed.
	if err := c.validateSystemDriverAdapterChannels(); err != nil {
		return err
	}
	return nil
}

// validateKindShape enforces Rule 0a: the kind enum, and the block set
// each kind is allowed to carry.
//
// The two shapes are exclusive in both directions, and the error messages
// name the other kind so an operator who put a block in the wrong config
// is told which one it belongs to:
//
//   - kind: component requires component.{name,path,repo,lang} — all four,
//     no defaults, no inference (the same "declared or absent, never
//     half-filled" contract requireFullTier applies to a system tier) —
//     and rejects system:, system-test:, channels:, and external-systems:.
//     Those four describe a system under test; a component project has
//     none.
//   - kind: system rejects component:. A system's units of code are its
//     tiers (system.backend, system.frontend, system.backend-services);
//     a second, parallel way to declare one would be a drift source.
//
// Rejecting rather than ignoring matters: a silently-ignored system:
// block in a component config would leave the operator believing the tool
// knows about a system it will never boot.
func (c *Config) validateKindShape() error {
	switch c.Kind {
	case "", KindSystem, KindComponent:
	default:
		return fmt.Errorf("config: kind %q must be one of %q, %q", c.Kind, KindSystem, KindComponent)
	}

	if !c.IsComponent() {
		if !c.Component.IsEmpty() {
			return fmt.Errorf("config: component: belongs to kind: %s; this project is kind: %s (declare its code under system.backend / system.frontend / system.backend-services)",
				KindComponent, c.KindOrDefault())
		}
		return nil
	}

	// kind: component — the four required fields, then the rejected blocks.
	for _, f := range []struct {
		field string
		val   string
	}{
		{"component.name", c.Component.Name},
		{"component.path", c.Component.Path},
		{"component.repo", c.Component.Repo},
		{"component.lang", c.Component.Lang},
	} {
		if f.val == "" {
			return fmt.Errorf("config: kind=%s requires component.{name,path,repo,lang} all set (%s is empty)",
				KindComponent, f.field)
		}
	}
	if err := validateLang("component.lang", c.Component.Lang); err != nil {
		return err
	}
	if err := validatePath("component.path", c.Component.Path); err != nil {
		return err
	}

	for _, b := range []struct {
		field string
		set   bool
	}{
		{"system", c.System.Architecture != "" || c.System.Config != "" || c.System.DbMigrationPath != "" ||
			!c.System.Backend.IsEmpty() || !c.System.Frontend.IsEmpty() || len(c.System.BackendServices) > 0 ||
			c.System.Path != "" || c.System.Repo != "" || c.System.Lang != "" || c.System.SonarProject != ""},
		{"system-test", !c.SystemTest.IsEmpty() || len(c.SystemTest.Paths) > 0 ||
			len(c.SystemTest.SystemDriverAdapterChannels) > 0 || len(c.SystemTest.Suites) > 0 || c.SystemTest.Config != "" || c.SystemTest.SonarProject != ""},
		{"channels", len(c.Channels) > 0},
		{"external-systems", len(c.ExternalSystems) > 0},
	} {
		if b.set {
			return fmt.Errorf("config: kind=%s incompatible with %s: (it describes a system under test, which a component project does not have — that block belongs to kind: %s)",
				KindComponent, b.field, KindSystem)
		}
	}
	return nil
}

// validateSystemDriverAdapterChannels enforces Rule 24: the per-channel adapter
// members and channels: are a 1:1 join. Three checks:
//
//   - Every member names a declared channel. A member for an undeclared channel
//     has no acceptance suite / driver class to back it; a casing slip on a
//     real channel (`Api`) gets a did-you-mean, mirroring validateChannels.
//   - Every member value is fully resolved (no ${...} marker) and repo-relative,
//     the same contract Rule 22 enforces on Paths entries.
//   - Once system.architecture is set, every declared channel has a member.
//     Derive is rejected, so an unbacked channel would have no resolvable
//     adapter path; gating on architecture matches Rule 22a (partial configs
//     legitimately carry neither channels: nor members).
//
// The channels:↔members join is a two-place drift source; this rule is the
// single point that keeps them consistent.
func (c *Config) validateSystemDriverAdapterChannels() error {
	members := c.SystemTest.SystemDriverAdapterChannels
	declared := map[string]struct{}{}
	for _, ch := range c.Channels {
		declared[ch] = struct{}{}
	}
	if err := validateDeclaredAdapterMembers(members, declared, c.Channels); err != nil {
		return err
	}
	return c.validateAdapterMembersCoverage(members)
}

// validateDeclaredAdapterMembers checks the first two bullets of Rule 24: every
// member names a declared channel, and every member value is a fully resolved,
// repo-relative path.
func validateDeclaredAdapterMembers(members map[string]string, declared map[string]struct{}, channels []string) error {
	for _, ch := range sortedKeys(members) {
		if _, ok := declared[ch]; !ok {
			return undeclaredAdapterChannelError(ch, channels)
		}
		val := members[ch]
		if strings.Contains(val, "${") {
			return fmt.Errorf("config: system-test.system-driver-adapter-channels.%s %q contains a ${...} marker; under SSoT, paths must be fully resolved (substitution is scaffold-time-only)", ch, val)
		}
		if err := validatePath("system-test.system-driver-adapter-channels."+ch, val); err != nil {
			return err
		}
	}
	return nil
}

// undeclaredAdapterChannelError builds the error for a member whose channel
// isn't declared, offering a did-you-mean when a casing slip on a real
// channel is the likely cause.
func undeclaredAdapterChannelError(ch string, channels []string) error {
	if lower := strings.ToLower(ch); lower != ch && isCanonicalChannel(lower) {
		return fmt.Errorf("config: system-test.system-driver-adapter-channels: member %q must be lowercase; did you mean %q?", ch, lower)
	}
	return fmt.Errorf("config: system-test.system-driver-adapter-channels: member %q is not a declared channel (channels: %v)", ch, channels)
}

// validateAdapterMembersCoverage checks the third bullet of Rule 24: once
// system.architecture is set, every declared channel has a member.
func (c *Config) validateAdapterMembersCoverage(members map[string]string) error {
	if c.System.Architecture == "" {
		return nil
	}
	var missing []string
	for _, ch := range c.Channels {
		if members[ch] == "" {
			missing = append(missing, ch)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return fmt.Errorf("config: system.architecture is set; system-test.system-driver-adapter-channels is missing a member for declared channel(s) %v (each channel needs an explicit adapter path — derive is rejected)", missing)
}

// validateSonar enforces Rules 17/18. Split out to keep Validate's body
// linear and to give the Sonar block one cohesive failure point.
func (c *Config) validateSonar() error {
	// Rule 17: sonar.organization required when architecture is set.
	if c.Sonar.Organization == "" {
		return fmt.Errorf("config: system.architecture is set; sonar.organization is required")
	}

	// Rule 18: per-code-tier sonar-project required.
	var err error
	switch c.System.Architecture {
	case ArchMonolith:
		err = c.validateMonolithSonar()
	case ArchMultitier:
		err = c.validateMultitierSonar()
	case ArchMicroservices:
		err = c.validateMicroservicesSonar()
	}
	if err != nil {
		return err
	}
	if c.SystemTest.SonarProject == "" {
		return fmt.Errorf("config: system.architecture is set; system-test.sonar-project is required")
	}
	return nil
}

func (c *Config) validateMonolithSonar() error {
	if c.System.SonarProject == "" {
		return fmt.Errorf("config: system.architecture=%s requires system.sonar-project",
			ArchMonolith)
	}
	if c.System.Backend.SonarProject != "" {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.backend.sonar-project (multitier-only)",
			ArchMonolith)
	}
	if c.System.Frontend.SonarProject != "" {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.frontend.sonar-project (multitier-only)",
			ArchMonolith)
	}
	return nil
}

func (c *Config) validateMultitierSonar() error {
	if c.System.Backend.SonarProject == "" {
		return fmt.Errorf("config: system.architecture=%s requires system.backend.sonar-project",
			ArchMultitier)
	}
	if c.System.Frontend.SonarProject == "" {
		return fmt.Errorf("config: system.architecture=%s requires system.frontend.sonar-project",
			ArchMultitier)
	}
	if c.System.SonarProject != "" {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.sonar-project (monolith-only)",
			ArchMultitier)
	}
	return nil
}

func (c *Config) validateMicroservicesSonar() error {
	for _, name := range c.BackendServiceNames() {
		if c.System.BackendServices[name].SonarProject == "" {
			return fmt.Errorf("config: system.architecture=%s requires system.backend-services.%s.sonar-project",
				ArchMicroservices, name)
		}
	}
	if c.System.Frontend.SonarProject == "" {
		return fmt.Errorf("config: system.architecture=%s requires system.frontend.sonar-project",
			ArchMicroservices)
	}
	if c.System.SonarProject != "" {
		return fmt.Errorf("config: system.architecture=%s incompatible with system.sonar-project (monolith-only)",
			ArchMicroservices)
	}
	return nil
}

// sortedKeys returns the keys of m in lexicographic order. Used by
// Validate to produce deterministic error messages when multiple entries
// could trip the same rule.
func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsEmpty reports whether t has no tier identity set (Path/Repo/Lang all
// empty). Config alone does not make a tier — `system-test: { config: x }`
// is still IsEmpty so the architecture-presence rule fires the same way
// it always did.
func (t TierSpec) IsEmpty() bool {
	return t.Path == "" && t.Repo == "" && t.Lang == "" && t.InnerLoop.IsEmpty()
}

// IsEmpty reports whether e is the zero-value ExternalSpec.
func (e ExternalSpec) IsEmpty() bool {
	return e.Path == "" && e.Repo == ""
}

// requireFullTier enforces that any TierSpec with at least one field set
// has all three fields set. Used for system-test, whose lang ATDD needs.
func requireFullTier(field string, t TierSpec) error {
	if t.IsEmpty() {
		return nil
	}
	if t.Path == "" || t.Repo == "" || t.Lang == "" {
		return fmt.Errorf("config: %s requires path, repo, and lang all set when any is set",
			field)
	}
	return nil
}

// requireSystemTier enforces that any system TierSpec (backend, frontend,
// backend service) with at least one field set has path and repo set —
// that is how ATDD locates the source code. Lang is informational for
// ATDD on system tiers, so it is neither required nor enum-checked here.
func requireSystemTier(field string, t TierSpec) error {
	if t.IsEmpty() {
		return nil
	}
	if t.Path == "" || t.Repo == "" {
		return fmt.Errorf("config: %s requires path and repo both set when any is set",
			field)
	}
	return nil
}

// validateExternalSystems enforces the per-system rules for the
// external-systems map (plan 20260606-1356, option 1B):
//
//   - real-kind is required and must be one of the enum members;
//   - stub is always required (a full path+repo ExternalSpec);
//   - simulator is present iff real-kind == simulator. Absence is the
//     "test instance" marker — the single SSoT, so the two can never
//     disagree (no cross-field reconciliation beyond this iff);
//   - stub/simulator paths pass validatePath.
//
// Iterates sorted names so errors are deterministic across the map.
func (c *Config) validateExternalSystems() error {
	for _, name := range c.ExternalSystemNames() {
		es := c.ExternalSystems[name]
		prefix := "external-systems." + name

		switch es.RealKind {
		case RealKindTestInstance, RealKindSimulator:
			// ok
		case "":
			return fmt.Errorf("config: %s.real-kind is required (one of %q, %q)",
				prefix, RealKindTestInstance, RealKindSimulator)
		default:
			return fmt.Errorf("config: %s.real-kind %q must be one of %q, %q",
				prefix, es.RealKind, RealKindTestInstance, RealKindSimulator)
		}

		// Stub is always required, both fields set.
		if es.Stub.IsEmpty() {
			return fmt.Errorf("config: %s.stub is required (path and repo)", prefix)
		}
		if err := requireFullExternal(prefix+".stub", es.Stub); err != nil {
			return err
		}

		// Simulator present iff real-kind == simulator.
		switch es.RealKind {
		case RealKindSimulator:
			if es.Simulator.IsEmpty() {
				return fmt.Errorf("config: %s.real-kind=%s requires a simulator block (path and repo)",
					prefix, RealKindSimulator)
			}
			if err := requireFullExternal(prefix+".simulator", es.Simulator); err != nil {
				return err
			}
		case RealKindTestInstance:
			if !es.Simulator.IsEmpty() {
				return fmt.Errorf("config: %s.real-kind=%s must not carry a simulator block (its absence is the test-instance marker)",
					prefix, RealKindTestInstance)
			}
		}

		if err := validatePath(prefix+".stub.path", es.Stub.Path); err != nil {
			return err
		}
		if err := validatePath(prefix+".simulator.path", es.Simulator.Path); err != nil {
			return err
		}
	}
	return nil
}

// validateBackendServices enforces the per-service rules for the
// backend-services map (the microservices backend). Mirrors
// validateExternalSystems:
//
//   - each service is a complete TierSpec (path/repo both set) —
//     requireSystemTier, the same primitive the multitier backend/frontend
//     use; lang is informational (any value or none);
//   - path is repo-relative;
//   - config / paths / system-driver-adapter-channels are system-test-only,
//     rejected here exactly as Rules 0b/22c/22d reject them on the singular
//     backend/frontend tiers, so a misplaced block can't parse as a no-op;
//   - no two services occupy the same location. The collision key is
//     repo+path, not path alone: mono-repo services share one repo with
//     distinct paths, while multi-repo services share path "." across
//     distinct repos — both are legitimate, only a repo+path clash is not.
//
// Iterates sorted names so errors are deterministic across the map. The map
// keys themselves give duplicate-name rejection for free (a YAML map cannot
// hold the same key twice).
func (c *Config) validateBackendServices() error {
	seen := map[string]struct{}{}
	for _, name := range c.BackendServiceNames() {
		svc := c.System.BackendServices[name]
		prefix := "system.backend-services." + name

		if err := requireSystemTier(prefix, svc); err != nil {
			return err
		}
		if err := validatePath(prefix+".path", svc.Path); err != nil {
			return err
		}
		if svc.Config != "" {
			return fmt.Errorf("config: %s.config is not a supported field (use system.config for the runner systems.yaml)", prefix)
		}
		if len(svc.Paths) > 0 {
			return fmt.Errorf("config: %s.paths is not a supported field (paths: is system-test-only; use system-test.paths)", prefix)
		}
		if len(svc.SystemDriverAdapterChannels) > 0 {
			return fmt.Errorf("config: %s.system-driver-adapter-channels is not a supported field (system-test-only; use system-test.system-driver-adapter-channels)", prefix)
		}

		// requireSystemTier above guarantees repo and path are non-empty here.
		key := svc.Repo + "\x00" + filepath.ToSlash(filepath.Clean(svc.Path))
		if _, dup := seen[key]; dup {
			return fmt.Errorf("config: %s occupies the same location (repo %q, path %q) as another backend service; each service needs its own location",
				prefix, svc.Repo, svc.Path)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// requireFullExternal enforces that any ExternalSpec with at least one
// field set has both fields set.
func requireFullExternal(field string, e ExternalSpec) error {
	if e.IsEmpty() {
		return nil
	}
	if e.Path == "" || e.Repo == "" {
		return fmt.Errorf("config: %s requires path and repo both set when either is set",
			field)
	}
	return nil
}

// validateLang accepts empty strings and the three enum members. Any other
// value (e.g. "react" — a framework, not a language; "rust" — unsupported)
// is rejected. Applied to system-test.lang and component.lang only — the
// languages of code gh-optivem writes or runs itself.
func validateLang(field, value string) error {
	switch value {
	case "", LangJava, LangDotnet, LangTypescript:
		return nil
	default:
		return fmt.Errorf("config: %s %q must be one of %q, %q, %q",
			field, value, LangJava, LangDotnet, LangTypescript)
	}
}

// validatePath rejects absolute paths and paths containing `..` segments.
// Empty values are accepted (the per-tier presence rules in Validate cover
// the "must be set" cases). FS existence is not checked here — that lives
// in the runtime preflight.
//
// Absolute-path detection is cross-platform: filepath.IsAbs uses host
// rules (so on Windows "/abs/path" is not absolute, on Linux "C:\foo" is
// not absolute), but `gh-optivem.yaml` is committed across platforms — a
// path that's relative on the developer's machine but absolute on the
// CI runner is still wrong. The explicit `/` / `\` / drive-letter checks
// catch every form regardless of host.
func validatePath(field, value string) error {
	if value == "" {
		return nil
	}
	if filepath.IsAbs(value) ||
		strings.HasPrefix(value, "/") ||
		strings.HasPrefix(value, "\\") ||
		looksLikeWindowsDriveAbsolute(value) {
		return fmt.Errorf("config: %s %q must be repo-relative, not absolute",
			field, value)
	}
	// Scan the raw value for `..` segments — do NOT use filepath.Clean
	// here, since Clean collapses `foo/../bar` to `bar` and would let
	// the escape attempt through.
	posix := filepath.ToSlash(value)
	for _, seg := range strings.Split(posix, "/") {
		if seg == ".." {
			return fmt.Errorf("config: %s %q must not contain a .. segment",
				field, value)
		}
	}
	return nil
}

// looksLikeWindowsDriveAbsolute reports whether v starts with a drive
// letter and colon (e.g. "C:foo" or "C:\foo"). filepath.IsAbs handles
// this on Windows but not on Linux/macOS, so we add an explicit cross-
// platform check.
func looksLikeWindowsDriveAbsolute(v string) bool {
	return len(v) >= 2 && v[1] == ':' &&
		((v[0] >= 'a' && v[0] <= 'z') || (v[0] >= 'A' && v[0] <= 'Z'))
}

// validateRepoPath enforces the path shape for entries in repos[]. Like
// validatePath it rejects absolute paths (host-rule plus explicit
// leading-slash and Windows-drive checks) so a path that's relative on
// one OS but absolute on another never slips into a committed file.
// Unlike validatePath it permits `..` segments — repos[] declares the
// project's own clones, and the sibling-folder layout used by
// multi-repo projects (`../page-turner-backend`) is a legitimate
// expression of that. FS existence is not checked here; the workspace
// cascade silently filters non-existent / non-git entries at runtime.
func validateRepoPath(field, value string) error {
	if value == "" {
		return nil
	}
	if filepath.IsAbs(value) ||
		strings.HasPrefix(value, "/") ||
		strings.HasPrefix(value, "\\") ||
		looksLikeWindowsDriveAbsolute(value) {
		return fmt.Errorf("config: %s %q must be repo-relative, not absolute",
			field, value)
	}
	return nil
}

// ResolvePath produces the gh-optivem.yaml path every command should
// read, applying flag > env > default precedence:
//
//   - flagVal non-empty (operator passed --config / -c): that path, explicit=true.
//   - $GH_OPTIVEM_CONFIG set: that path, explicit=true.
//   - otherwise: <cwd>/gh-optivem.yaml, explicit=false.
//
// The explicit return tells callers whether the path was operator-chosen
// (a typo'd path should hard-error, not silently fall back) vs the
// default (where future UX work can offer to scaffold the file in-place).
func ResolvePath(flagVal string) (path string, explicit bool) {
	if flagVal != "" {
		return flagVal, true
	}
	if v := os.Getenv(EnvVar); v != "" {
		return v, true
	}
	cwd, _ := os.Getwd()
	return filepath.Join(cwd, Path), false
}

// Load reads <repoPath>/gh-optivem.yaml and returns the parsed Config. A
// missing file returns (nil, nil) — callers treat absence as "no config,
// fall through". I/O errors other than not-found are surfaced. YAML parse
// errors and validation errors are surfaced.
func Load(repoPath string) (*Config, error) {
	if repoPath == "" {
		return nil, fmt.Errorf("config: repoPath is required")
	}
	full := filepath.Join(repoPath, Path)
	data, err := os.ReadFile(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("config: read %s: %w", full, err)
	}
	return parse(data, full)
}

// LoadFromPath reads and parses a config file at the given absolute or
// relative path. Unlike Load, missing-file is an error — when the operator
// passes an explicit path (e.g. via `--config`), they expect the file to
// exist; silently falling through to defaults would mask a typo.
func LoadFromPath(path string) (*Config, error) {
	if path == "" {
		return nil, fmt.Errorf("config: path is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	return parse(data, path)
}

// Parse parses and validates config content that is not (yet) on disk; source
// names it in errors.
func Parse(data []byte, source string) (*Config, error) { return parse(data, source) }

func parse(data []byte, source string) (*Config, error) {
	var cfg Config
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		// KnownFields(true) rejects any field not declared on the target
		// struct at every nesting level — uniform strictness so a typo like
		// `system.namepsace` errors with the same hard-fail as a root typo
		// (per plan 20260518-1530 item 5). Skipped for empty/whitespace-only
		// input because the decoder returns io.EOF in that case; Validate
		// produces the canonical "project.provider is required" error
		// against the zero-value Config below.
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil {
			return nil, fmt.Errorf("config: parse %s: %w", source, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: %s: %w", source, err)
	}
	return &cfg, nil
}

// Write marshals cfg to <repoPath>/gh-optivem.yaml (0644). Validates first so a
// caller can't accidentally persist a config that Load would reject — the
// round-trip Write→Load must always succeed for the same value.
func Write(repoPath string, cfg *Config) error {
	if repoPath == "" {
		return fmt.Errorf("config: repoPath is required")
	}
	return WriteToPath(filepath.Join(repoPath, Path), cfg)
}

// WriteToPath marshals cfg to the given exact file path (0644), allowing
// callers to choose a non-canonical filename (e.g. `gh-optivem.shop.yaml`)
// when --config points at one. Validates first.
func WriteToPath(yamlPath string, cfg *Config) error {
	if yamlPath == "" {
		return fmt.Errorf("config: yamlPath is required")
	}
	data, err := Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(yamlPath, data, 0o644); err != nil {
		return fmt.Errorf("config: write %s: %w", yamlPath, err)
	}
	return nil
}

// Marshal validates cfg and returns its YAML byte representation. Exposed
// so callers that need to layer additional bytes onto the YAML (e.g.
// prepend a banner comment in the interactive `config init` recovery
// flow) don't have to round-trip through a file. Mirrors WriteToPath's
// validate-then-marshal contract — what comes back is guaranteed to be
// the same bytes WriteToPath would have written.
func Marshal(cfg *Config) ([]byte, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config: cfg is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("config: marshal: %w", err)
	}
	return data, nil
}

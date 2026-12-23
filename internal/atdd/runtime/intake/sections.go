// Package intake holds the deterministic markdown parser that replaces the
// three LLM-driven intake agents (atdd-story / atdd-bug / task).
// Issue Forms (.github/ISSUE_TEMPLATE/*.yml) enforce the
// canonical heading shape, so the runtime can extract sections without an
// LLM. The constants in this file are the single source of truth for those
// headings; both the form labels and the parser key off them.
//
// The parser enforces a *closed* contract on the body (see Parse): it may
// contain only these canonical sections, with no unknown headings and no
// content outside a recognized section body. The whitelist is the union across
// all ticket kinds — exactly the sections below — never per-kind, because
// PARSE_TICKET runs before the ticket kind is known.
package intake

// Canonical issue-body section headings. The Issue Forms render each
// textarea as a markdown heading whose text equals the form's `label:`
// attribute. These constants must match those labels exactly, case-
// sensitive — a drift between the form YAML and these strings will surface
// as STOP_PARSE_ERROR at runtime, which is the intended behavior.
const (
	SectionDescription        = "Description"
	SectionAcceptanceCriteria = "Acceptance Criteria"
	SectionChecklist          = "Checklist"
	SectionStepsToReproduce   = "Steps to Reproduce"
	// SectionExternalSystemContractCriteria is the optional spec for the
	// inner / contract loop — present only on stories that cross an external
	// system boundary. Its presence opens the contract/stub room and each
	// `External System: <name>` line names a boundary. The register bodies
	// pass through verbatim to the contract-test writers; the parser stays
	// *semantically* dumb (it interprets only presence + names) but does
	// syntax-validate the bodies as Gherkin at intake — see gherkin.go and
	// internal/atdd/assets/runtime/shared/escc-format.md.
	SectionExternalSystemContractCriteria = "External System Contract Criteria"
	// SectionUseCaseCriteria lists the UC-NNN.M use case criteria a story
	// introduced or changed, one per line. No Issue Form declares it: the
	// LINK_STORY_CRITERIA service task writes it after the story is merged
	// into the use cases (plan 20261109-1256). It is on the whitelist so a
	// re-run of the same ticket still parses; nothing reads it back.
	SectionUseCaseCriteria = "Use Case Criteria"
	// SectionDecisions lists the decisions taken on a ticket, one bullet each.
	// No Issue Form declares it: refinement writes it, e.g. when the person
	// declines to cover a story's untested use case first
	// (optivem/gh-optivem#298). It is on the whitelist so the ticket still
	// parses; nothing reads it back.
	SectionDecisions = "Decisions"
	// SectionDesignNote flags a story that changes a boundary and holds its
	// design note (optivem/gh-optivem#557). No Issue Form declares it: the
	// person's confirmation after the business needs discovery writes it, and
	// the design review completes it (package tracker, design.go).
	SectionDesignNote = "Design Note"
)

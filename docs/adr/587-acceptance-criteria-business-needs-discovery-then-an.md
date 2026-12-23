# Acceptance criteria: business needs discovery, then an autonomous criteria writer (replaces the routine exception)

Status: accepted (2026-12-23), optivem/gh-optivem#587

- **Boundaries**:
  - The tracker owns the status names and their order. New: Business Needs In Preparation, Business Needs Prepared, Business Needs In Discovery, Business Needs Discovered; Acceptance Criteria Drafted is a live status again.
  - The old name Acceptance Criteria Prepared stays readable and means Business Needs Prepared. The old reading of Acceptance Criteria Drafted as Prepared is removed, and `migrate statuses` moves existing tickets.
  - Four roles, each with one output: the preparer writes open questions; the discovery skill records the example map (rules, examples, answered questions); the criteria writer writes mockups and criteria from the example map only; the review skill approves or has AI revise.
  - The example map is one marked comment on the ticket. It is the only thing the writer gets from the discussion.
  - Only gh optivem sets a status, after its checks. Only a person's approval sets Acceptance Criteria Approved.
- **Dependencies**: skills and agents depend on the ticket's content and the tracker, never on each other. No new external dependency. No command starts the flow here: the Three Amigos Session of optivem/gh-optivem#456 step 6 does that later.
- **Test strategy**: unit tests for status order, old names and migration on both trackers; flow tests with a stubbed agent for every status move, for discovery refusing to end with an open question, and for a person's text never being overwritten; prompt tests that the preparer never drafts criteria. No live agent run in the gate.


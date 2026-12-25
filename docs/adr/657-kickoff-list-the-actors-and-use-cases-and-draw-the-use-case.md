# kickoff: list the actors and use cases, and draw the use case diagrams from the list

Status: accepted (2026-12-24), optivem/gh-optivem#657

- **Boundaries**: the agent writes the list, kickoff draws the diagrams. Users and external systems are only referred to; the system context (optivem/gh-optivem#655) is their only source.
- **Dependencies**: the use case list depends on the system context, never the other way round. No new external dependency. The characterize (legacy) flow is not changed.
- **Test strategy**: the drawing and the check are tested directly; the page with a stand-in agent.

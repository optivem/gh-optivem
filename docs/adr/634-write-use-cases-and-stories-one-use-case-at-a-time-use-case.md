# Write use cases and stories one use case at a time (use-case narrative, use-case stories)

Status: accepted (2026-12-24), optivem/gh-optivem#634

- **Boundaries**: kickoff is one flow with three steps (description, mockups, use case diagram) and ends by naming the next command. `gh optivem use-case narrative UC-NNN` writes one use case and waits for approval. `gh optivem use-case stories UC-NNN` writes that use case's stories, waits for approval, then creates the tickets. `gh optivem use-case UC-NNN` runs the two in order. `--autopilot` stops with a message naming the new commands. The kickoff web page ends at the diagram; use cases and stories are approved in the terminal. Use cases already written and existing story tickets are not touched.
- **Dependencies**: the existing use case and story writing is reused; no new external dependency.
- **Test strategy**: only the named use case is written, and its stories cover all its unbuilt criteria; clear refusals (unknown use case, diagram or narrative not approved, open stories already there); a kickoff half-finished with today's version continues correctly; fast tests with stand-ins for GitHub and the agent.

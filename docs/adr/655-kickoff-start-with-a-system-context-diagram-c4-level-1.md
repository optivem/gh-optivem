# kickoff: start with a system context diagram (C4 level 1)

Status: accepted (2026-12-24), optivem/gh-optivem#655

- **Boundaries**: a new step between the description and the prototype, with its own agent, which writes only the lists of users and external systems. Those lists are the only source; kickoff draws the context diagram from them. The use case list and its diagrams are a separate ticket in the same epic.
- **Consistency**: list and diagram can't differ, because the diagram is generated. Kickoff itself, not an agent, checks that the later steps name only listed users and external systems: a missing one blocks the approval, an unused one is named and does not block.
- **Dependencies**: later steps read the lists, never the other way round. No new external dependency. The characterize (legacy) flow stays as it is.
- **Test strategy**: the drawing, the check and the reopening are tested directly; the page and the terminal with a stand-in agent.

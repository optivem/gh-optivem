# kickoff: review one prototype by use case, with the next click marked

Status: accepted (2026-12-24), optivem/gh-optivem#643

- **Boundaries**: the mockup agent writes `docs/mockups/use-cases.json` (kinds of user, use cases, and per use case the screens and clicks). Only kickoff reads and checks it; the page gets the checked result.
- **Checks**: a route naming a missing screen or element is shown on the page and given to the agent in the next round. A missing or unreadable file after an agent run is an error, never an empty list.
- **Your own mockups used exactly as they are**: no agent runs, so there are no routes; the page shows the plain list of screens.
- **Numbers** (UC-001) are given at the diagram step, which starts from this list.
- **Dependencies**: none new.
- **Test strategy**: reading and checking the file on its own; following a route and leaving it with a stand-in agent.

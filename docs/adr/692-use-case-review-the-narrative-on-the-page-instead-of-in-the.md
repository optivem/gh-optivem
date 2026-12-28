# use-case: review the narrative on the page instead of in the terminal

Status: accepted (2026-12-28), optivem/gh-optivem#692

- **Boundaries**: the use-case command keeps writing and approving narratives. The kickoff page gets a narrative step; it only shows the narrative and passes the answer back. The terminal review stays for runs without a browser.
- **Dependencies**: the page depends on the kickoff code, never the other way round. Nothing external is added.
- **Test strategy**: approve, comment and reopen are tested with stand-in agents, and the page with its existing page tests.

Source: decided in optivem/gh-optivem#688. The approved mockup is `docs/mockups/shared-visual-flow.html`.

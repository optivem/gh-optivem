# use-case: a mockup per use case, between a short and the final narrative

Status: accepted (2026-12-28), optivem/gh-optivem#691

- **Boundaries**: the use-case command gets three approvals in a row: short narrative, mockup, final narrative. All mockups go into the one shared prototype folder, and a use case may change only its own screens. A use case without a screen change skips the mockup.
- **Dependencies**: it uses the kickoff mockup step's code instead of a second copy. Stories need an approved final narrative. Nothing external is added.
- **Test strategy**: the three approvals, the skip, and a refused change to another use case's screen.

Source: decided in optivem/gh-optivem#688. The approved mockup is `docs/mockups/shared-visual-flow.html`.

# characterize: start from the approved use cases and only write the tests

Status: accepted (2026-12-28), optivem/gh-optivem#690

- **Boundaries**: characterize loses its diagram and narrative steps and their pull requests, and keeps the tests, the safety checks and the tests' pull requests. A use case without an approved final narrative is refused, with the command to run first.
- **Dependencies**: characterize reads the approved use cases, and kickoff never depends on characterize. Nothing external is added.
- **Test strategy**: the shorter flow from start to end, and the refusal.

Source: decided in optivem/gh-optivem#688. The approved mockup is `docs/mockups/shared-visual-flow.html`.

Added after the review of the code (2026-12-28):

- A review branch never gets tests from another narrative than the approved one. Such a use case is refused, and the user deletes the old branch; characterize removes none.
- The use case is picked before the system starts, so a call with only refused use cases left starts nothing.
- A section of the narrative that a later step can't read refuses that use case, not the whole call.

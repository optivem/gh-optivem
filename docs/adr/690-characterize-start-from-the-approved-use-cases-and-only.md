# characterize: start from the approved use cases and only write the tests

Status: accepted (2026-12-28), optivem/gh-optivem#690

- **Boundaries**: characterize loses its diagram and narrative steps and their pull requests, and keeps the tests, the safety checks and the tests' pull requests. A use case without an approved final narrative is refused, with the command to run first.
- **Dependencies**: characterize reads the approved use cases, and kickoff never depends on characterize. Nothing external is added.
- **Test strategy**: the shorter flow from start to end, and the refusal.

Source: decided in optivem/gh-optivem#688. The approved mockup is `docs/mockups/shared-visual-flow.html`.

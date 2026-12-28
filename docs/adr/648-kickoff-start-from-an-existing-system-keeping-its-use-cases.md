# kickoff: start from an existing system, keeping its use cases

Status: accepted (2026-12-28), optivem/gh-optivem#648

- **Boundaries**: the answer is stored in kickoff's progress file. Only the agents that write the first drafts differ; the files, checks, approvals and page are shared. Use cases already there keep their number, title, priority and dependencies, and a run that changes or drops one is refused.
- **Dependencies**: the shared steps don't know where a draft came from. Nothing external is added.
- **Test strategy**: both answers, the kept use cases and the refusal, with stand-in agents.

Source: decided in optivem/gh-optivem#688. The approved mockup is `docs/mockups/shared-visual-flow.html`.
Asked by the user in /optivem:refine of optivem/gh-optivem#639 on 2026-12-24; rewritten on 2026-12-28.

Added after the review of the code (2026-12-28):

- Kickoff keeps every use case the file names, or stops before an agent runs. It never keeps only some of them.
- A copy of the use case file is on disk while its agent runs, so a run that fails or is cut off loses no use case either.
- The code of each tier is read in the clone of its own repo.

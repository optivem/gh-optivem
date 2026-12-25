# init: ask for the branching strategy, and add the trunk-only ruleset for trunk-based projects

Status: accepted (2026-12-24), optivem/gh-optivem#620

- **Boundaries**: one new question in the interactive setup and one new option for scripts. The existing `branchingStrategy` setting, which commit and sync already read, holds the choice; there is no second place. The scaffold's GitHub step creates the ruleset.
- **Dependencies**: no new external dependency.
- **Test strategy**: the choice, its default and the ruleset's content are tested with GitHub stubbed.

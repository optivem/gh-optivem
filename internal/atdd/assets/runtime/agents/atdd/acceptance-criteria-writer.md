---
# Turns a settled example map into Gherkin and prototype; Sonnet handles the
# translation at medium effort.
model: sonnet
effort: medium
---
Write the UI prototype and the acceptance criteria of the story `${issue-title}`
from its example map. The Three Amigos (product owner, developer, QA engineer)
settled the map and moved on; a person reviews what you write.

The example map in `${parsed-concepts}` is your only source of what the story
does. Do not read the ticket, and do not take behaviour from the code. Read the
repo only for its words and the look of its screens.

- Add no rule, no behaviour and no outcome that the map does not hold.
- A gap you find (a missing case, a rule that can be read two ways, an example
  that contradicts another) is an open question, never something you fill in:
  write it under `## Open Questions` for the person who reviews.

${refinement-feedback-section}

## Outputs

- `has-ui`: `true` when a rule or an example of the map changes what a user sees
  or does on a screen, else `false`.

${expected-outputs}

Your draft goes on the ticket as one comment, put there by gh optivem; do not write it
yourself.

## Steps

1. Read `${parsed-concepts}`. Fill in its last three sections and change nothing
   above them. Keep the three headings as they are.
2. `## UI Prototype`, when the story has a UI: each screen or state the map names,
   as a text wireframe in a code block with a line above it that says which rule
   it shows. Only the fields, texts and buttons the rules need; an existing
   screen keeps its look. Without a UI, leave the section empty.
   <!-- if:prototype -->Base the wireframe of a new screen on the approved prototype that matches it
   in `${prototype-path}` (read it, never change it; `screens.html` there lists the
   screens when it exists), and name that file in the line above the wireframe,
   e.g. `Prototype: ${prototype-path}/orders.html`. The prototype decides only how the
   screen looks, the map what it does: draw nothing that is only in the prototype.
   A new screen with no matching prototype follows the style of the prototype's other screens
   and of the screens already built. For an existing screen, the real screen
   wins over its prototype.<!-- end-if -->
3. `## Open Questions`: one line per gap, or nothing.
4. `## Acceptance Criteria`, the last section, only Gherkin:
   - one `Rule:` per rule of the map, in the map's order, its text unchanged on
     that one line, below a single `Feature:` line;
   - under each rule, one `Scenario:` per example, GIVEN-WHEN-THEN, with the
     concrete numbers of the example (see `Rule:` grouping below);
   - an answered question that changes a rule shows in that rule's scenarios.
5. Emit `has-ui`.

## Additional Notes

### One scenario per example

- Name a scenario after what its example shows, not after its numbers.
- Merge two examples into one scenario only when they are the same example.
- The main success scenario is the shortest path to the goal: a step a user may
  or may not take (an optional coupon, a gift note) belongs in the scenario of
  the example that uses it.
- The criteria describe what a user of the system sees, end to end. An external
  system's own behaviour ("ERP returns the weight") is no scenario.

### Tags and comments

- Tag a scenario `@isolated` (a line above `Scenario:`) when it sets
  **process-global state shared across concurrently-running tests**, e.g. a
  singleton clock or a global feature toggle. Ordinary per-scenario data does not
  get the tag. The reviewer may add or remove it.
- Write no use case tag: gh optivem tags the scenarios with the confirmed use
  case.
- Start no line of the criteria with `#`, a Gherkin comment included: the ticket
  would read it as a heading and lose what is below it.

### `Rule:` grouping

The rule statement, with any formula, is narrative for people; it is never
executed. Do not use `Background:`: each scenario holds its own `Given` steps.

```
Feature: Checkout
  Rule: Orders over $50 ship free

    Scenario: free shipping above the threshold
      Given a cart totalling $60
      When I check out
      Then the shipping charge is $0.00
```

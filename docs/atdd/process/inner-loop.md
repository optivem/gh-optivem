# Inner loop (double-loop ATDD)

The ATDD process is an **outer loop**: acceptance tests drive the system implementer until the system tests pass. The **inner loop** is an optional second loop beneath it: unit/component-level tests for the component being changed. It is opt-in per component and defaults to `none`, so a config with no `inner-loop` block behaves exactly as before.

## Modes

| Mode | What runs after the acceptance run passes | Status |
|---|---|---|
| `none` (default) | Nothing. The acceptance tests are the only check; the system commit follows. | Implemented |
| `test-after` | The component's own `component` suite must pass, then the mutation gate (`gh optivem component-test mutation`) runs: with a `mutation-threshold` it must hold, without one it only reports. A failure goes to the fixer under the system implementer's scope, then re-runs. | Implemented |
| `tdd` | Each component test is written first and verified red before the code is written. | Accepted by config validation, **not implemented yet**: the process halts at the `Inner-loop mode tdd is not implemented yet` error end event. Do not select it. |

An absent block, or an empty `mode`, means `none`.

## Declaring it

Declare the block on the component that opts in: a backend or frontend tier, the monolith system, or a `kind: component` project. A backend service also accepts the block, but the process does not run a service-level inner loop yet (channels resolve only to the backend and frontend tiers). It is not valid under `system-test`.

```yaml
system:
  backend:
    inner-loop:
      mode: test-after
      mutation-threshold: 80   # optional, 0-100; requires a mode other than none
    paths:
      component-test: backend/src/test   # required whenever the mode is not none
```

- `mutation-threshold` is the minimum percentage of mutants that must be killed. Without it (or with 0) the mutation gate only reports and never fails. It is rejected with `mode: none`.
- For a backend or frontend tier, `paths.component-test` is required exactly when the mode is not `none`, and rejected otherwise.
- The mutation gate currently supports Java components only, and needs a `mutation` suite (with a `testReportPath`) in the component's `component-tests.yaml`.
- Which component applies is resolved from the delivery channel being implemented (`api` maps to the backend tier, `ui` to the frontend tier; a monolith uses its system-level block). Whole-system dispatches with no channel (redesign, refactor) run no inner loop.

## When to choose each

- **`none`**: the default. Pick it when the acceptance tests already pin the behaviour, the component is thin glue, or you want the cheapest and fastest cycle. Every extra loop costs more agent turns per ticket (see [ATDD workflow token-cost findings](../../atdd-token-cost-findings.md): cost is driven by turns per dispatch, and the system implementer is already the largest share).
- **`test-after`**: pick it for components with real domain logic that acceptance tests exercise only coarsely. The component tests are written with the code, and the mutation gate (with a threshold set) checks they would actually catch a regression, at a moderate extra cost.
- **`tdd`**: intended for the highest-risk domain logic where test-first design is worth the highest cost, but it is not available until the follow-up slice ships; use `test-after` today.

See [the process diagram](../../process-diagram.md) (`Resolve Inner Loop`, `Inner Loop Mode?`, `Verify Inner Loop`) for where the gate sits in the flow.

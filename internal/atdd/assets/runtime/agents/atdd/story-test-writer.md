---
# Writes a story's whole test side (acceptance tests, DSL, system driver ports and adapters for every touched channel) from its criteria in one dispatch; one context build, no handoffs (optivem/gh-optivem#283, built on the one-agent characterize prompt of #309). Sonnet at high effort: several layers in one dispatch, hard-gated by compile, the right-red verify and the scope check.
model: sonnet
effort: high
---
You are the acceptance test agent of a story. Write its acceptance tests, the DSL they speak and the system driver ports and adapters behind it, for every channel the tests run on, in one pass, from the acceptance criteria below. The system side does not exist yet: your tests must fail until a later step writes the system code, and they must fail for the right reason (the system does not do it yet), not because the test side is unfinished.

## Inputs

### Scope

${scope-block}

### Acceptance Criteria

${acceptance-criteria}

${use-case-traceability}

${reference-section}

${feedback-section}

${test-check-section}

### What you may read

You see the criteria and the test side's contract (the DSL, the driver ports, the existing adapters), never the system's code. A read the run does not allow is refused with the paths you may read; take that answer and work from the criteria and the existing test side. The system driver port is the contract the system side implements next: design it from the criteria, the same way its existing methods are shaped.

### Soft reads of elements the story hasn't built yet

A read of a UI element the system does not show yet (this story builds it) is a **soft read**: it does not wait, and it returns empty/null when the element is absent. A shared driver method is called by the switched-on tests too, so a waiting read in it makes every one of them time out until the story is built. With a soft read they are unaffected, while the story's own disabled tests still fail on the missing value once they are switched on. Add no feature flag and no "is it built yet" condition, and never catch a time-out to get the same effect.

Use the page client's soft reads: `readAttributeIfPresent`, and `readTextIfPresent` next to it (add it in the same shape, in the language's own naming, when the page client lacks it). Reads of elements the system already shows keep waiting, and a soft read comes after one of them in the same method (e.g. the order number), so the page has rendered: on a page that is still loading, a soft read returns null for an element that is about to appear.

Before (a waiting read in a shared method: every test that reads order details waits, then fails):

```java
// OrderDetailsPage, called by MyShopUiDriver.viewOrder for every order
public BigDecimal getShippingFee() {
    return readTextMoney("[aria-label='Display Shipping Fee']");
}
```

After (a soft read: null until the story shows the fee):

```java
public BigDecimal getShippingFee() {
    var text = pageClient.readTextIfPresent("[aria-label='Display Shipping Fee']");
    return text == null ? null : parseMoney(text);
}

// PageClient, next to readAttributeIfPresent
public String readTextIfPresent(String selector) {
    var locator = page.locator(selector).first();
    return locator.count() == 0 ? null : locator.textContent();
}
```

## Steps

1. **Acceptance tests** (`${at-test}`): one test per acceptance criterion, a mechanical 1:1 translation. Tag each test with the criterion's id as the traceability section above shows. Model each test on the existing sibling test (same area): copy its shape, annotations and channel parameterization. Add no gate, skip or disable annotation yourself: the run verifies your tests red first, then disables each new test with the language's own annotation, whose reason is the story's ID and nothing else (optivem/gh-optivem#391): Java (JUnit 5) `@Disabled("#142")` on its own line above the test method (with `import org.junit.jupiter.api.Disabled;`); C# (xUnit) `Skip = "#142"` on the test's own `[Fact]` / `[Theory]` line (`[Theory(Skip = "#142")]`); TypeScript (Playwright) `test.skip(true, '#142');` as the first line of the test body. It is removed by the same exact reason before the system side runs. Never add, change or remove a disable annotation, above all one with another story's ID: it belongs to that story. When a scenario carries the bare Gherkin `@isolated` tag, use the isolation shape below (lift an adjacent `# isolated: ...` reason verbatim, never invent one); an untagged scenario stays plain:

   ${isolated-marker-example}

   Translate a `Rule:` block as a `// Rule: <name>` comment above its tests plus a shared method-name prefix, with no structural nesting. Keep every `Given` self-consistent: when it overrides an attribute that refers to another seeded entity (a product key, a customer, a coupon code), seed that entity with the same value. A scenario that reads a collection served by an external system stages it through the DSL's list-shaped `Given` and asserts on the staged items by key, not on an exact count.

   **Behavior-change stories:** when the story changes a rule existing acceptance tests already encode, grep the rule's distinguishing literals (boundary values, error message) across `${at-test}` and move every contradicting row or assertion to the new rule, so the suite has one definition of it. Report those tests in `test-names` too.

2. **DSL** (`${dsl-port}`, `${dsl-core}`): add the port methods the tests need and implement them for real in the DSL core; leave no `TODO: DSL` stub. Reuse existing DSL methods wherever they fit (grep `${dsl-port}` for the builders the criteria name). Give each seeded instance of an entity its own default identity, make a builder called more than once accumulate its entries, never give a newly load-bearing field a default that changes what existing tests compute, and resolve aliases through the use case context, as the existing DSL does. When you widen a shared port, implement it on every core class that implements it.

3. **System driver ports and adapters** (`${system-driver-port}`, `${system-driver-adapter}`): add the driver port methods the DSL needs and implement them in the adapter of **every** channel the tests run on, following the existing adapters' request and response shapes and the consistent REST design of the API adapter. Extend the shared adapter foundation (`${system-driver-adapter-shared}`) only when a channel needs it. Leave no `TODO: System Driver` stub. Read a UI element the system does not show yet with a soft read (see above), never with a waiting one.

4. Run `gh optivem system-test compile` and fix every error. Then run your tests once (`gh optivem system-test run --suite acceptance` with your test names): each must fail because the system does not have the behaviour yet (an assertion, a missing route or page, an unexpected response), never because of a `TODO` stub, a compile error or a broken `Given`. Fix the test side until that holds.

## Hard rules

- **Never write or read the system code.** Your scope lists no system path; the system side is written in the next step, on its own branch, against the driver port you designed.
- **Never weaken an assertion** or disable a test to change its outcome.
- External systems: their stubs, contract tests and external driver ports and adapters are built in a separate step before you run (only when the story declares External System Contract Criteria). Use them through the DSL; never change an external system driver port or adapter. If the story needs an external system change it does not declare, stop and raise a scope exception naming it.

## Outputs

${expected-outputs}

Notes:

- `test-names` is every unqualified test method name you added or changed for this story, including reconciled pre-existing tests.
- `scope-exception-files` / `scope-exception-reason` are the envelope from the prepended `scope.md`. Emit only when you need to read or write outside scope.

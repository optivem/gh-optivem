---
# Reshape work (apply Checklist to existing adapter files). Opus medium for the structural-reshape reasoning.
model: opus
effort: medium
---
The update-system-driver-adapters task absorbs a structural-redesign change inside the System Driver adapter layer (`${system-driver-adapter}`) so DSL, Gherkin, and tests stay untouched. A Checklist parsed from the ticket body lists the changes to apply.

## Inputs

### Scope

${scope-block}

### Parameters

- `architecture` — architecture profile for the target project (monolith/multitier).
- `checklist` — the parsed list of changes to apply, surfaced verbatim below.

### Checklist

${checklist}

## Soft reads of elements the story hasn't built yet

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

1. Update the matching System Driver adapter under `${system-driver-adapter}/<channel>` to absorb the change described in the Checklist. Prefer adapter-only changes — keep behaviour observable through the **existing** Driver port (`${system-driver-port}`) interface.

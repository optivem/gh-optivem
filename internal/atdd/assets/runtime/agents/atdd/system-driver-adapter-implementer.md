---
# Translation work (fill TODO markers under driver-adapter). Sonnet: shallow per-channel
# translation, hard-gated by the acceptance-${channel} suite (low blast radius). Trialled
# down from opus 2026-06-17.
model: sonnet
effort: medium
---
The implement-system-driver-adapters task fills in real adapter logic for the System Driver port (`${system-driver-port}`) — replace each `TODO: System Driver` prototype with actual logic for one delivery channel, the `${channel}` channel.

Architecture: ${architecture}

## Inputs

### Scope

${scope-block}

### Parameters

- `architecture` — the target architecture for the System Driver adapter (`${system-driver-adapter}`).
- `channel` — the delivery channel whose driver adapter this dispatch must implement. Implement only the `${channel}` channel's adapter (under `${system-driver-adapter}`) and modify no other channel's adapter.

${review-findings-section}

${reference-section}

${feedback-section}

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

1. Implement the `${channel}` System Driver adapter (the `${channel}` adapter under `${system-driver-adapter}`) for real — replace each `TODO: System Driver` prototype in that channel's adapter with actual logic, and touch no adapter other than the `${channel}` one. ${re-entry-policy} The "broken/missing piece" for this agent is typically a forgotten `${channel}` Driver stub under `${system-driver-adapter}`.

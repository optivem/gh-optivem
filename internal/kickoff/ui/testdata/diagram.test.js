"use strict";
// The use case diagram: its parts, and what comes after the last step.
const assert = require("node:assert/strict");
const b = require("./browser.js").open({ "index.html": () => {} });
const $ = (id) => b.document.getElementById(id);
const file = `# Use cases

| Screen | Use cases |
|---|---|
| new.html | UC-001 |

## Diagram

\`\`\`mermaid
flowchart LR
  o[Organizer]
  subgraph s [Planner]
    a([UC-001 Plan meetup])
    c([UC-002 Edit meetup])
  end
  o --> a
\`\`\`

- **Mail**: invitations
`;
const area = (text, ...useCases) => ({ name: "Diagram", text, useCases }); // the whole file as one page
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "use-case-diagram", steps: [], log: [], chat: true, mark: "1", docs: [{ path: "docs/use-cases/use-cases.md", text: file }], pages: [area(file, "UC-001", "UC-002")], ...more });
const text = () => $("stage").textContent;
const chips = () => b.document.querySelectorAll("#compose .chip").map((c) => c.textContent);
const part = (name) => b.document.querySelectorAll("#stage g").find((e) => e.getAttribute("aria-label") === "Point at " + name);
const nav = (name) => b.document.querySelectorAll("#nav button").find((e) => e.textContent === name);

(async () => {
  b.render(state());
  assert.doesNotMatch(text(), /already written/);
  assert.deepEqual(chips(), ["Whole page · Diagram"]);
  assert.deepEqual(b.document.querySelectorAll("#nav button").map((e) => e.textContent), ["Diagram", "Plan meetup", "Edit meetup"]);

  // Click, Ctrl+click and the keyboard attach parts; so does the navigation.
  part("UC-001 Plan meetup").click();
  assert.deepEqual(chips(), ["UC-001 Plan meetup×"]);
  assert.equal(b.document.activeElement, $("draft"));
  assert.equal(nav("Plan meetup").getAttribute("aria-current"), "true");
  assert.equal(part("Organizer").getAttribute("tabindex"), "0");
  part("Organizer").onkeydown({ key: "Enter", ctrlKey: true, preventDefault() {} });
  assert.deepEqual(chips(), ["UC-001 Plan meetup×", "Organizer×"]);
  nav("Edit meetup").click();
  assert.deepEqual(chips(), ["UC-002 Edit meetup×"]);
  b.document.querySelectorAll("#stage tr")[1].onclick({ ctrlKey: true });
  b.document.querySelectorAll("#stage li")[0].onclick({ ctrlKey: true });
  assert.deepEqual(chips(), ["UC-002 Edit meetup×", "new.html, UC-001×", "Mail: invitations×"]);

  const draft = $("draft");
  draft.value = "wrong";
  draft.oninput();
  draft.onkeydown({ key: "Enter", preventDefault() {} });
  await new Promise(setImmediate);
  assert.deepEqual([b.calls[0].to, b.calls[0].page, b.calls[0].targets.map((t) => t.label)], ["/api/message", "", ["UC-002 Edit meetup", "new.html, UC-001", "Mail: invitations"]]);

  // An update by the agent keeps the focus, the typed text and the parts that
  // are still there.
  draft.value = "typed";
  draft.oninput();
  nav("Plan meetup").click();
  part("UC-002 Edit meetup").onkeydown({ key: "Enter", ctrlKey: true, preventDefault() {} });
  b.render(state({ version: 2, ask: 2, mark: "2", pages: [area(file.replace("    c([UC-002 Edit meetup])\n", ""), "UC-001")], written: ["docs/use-cases/UC-001-book.md"] }));
  assert.deepEqual([draft.value, b.document.activeElement === draft, chips()], ["typed", true, ["UC-001 Plan meetup×"]]);
  assert.match(text(), /leaves them as they are.*docs\/use-cases\/UC-001-book\.md/);
  part("UC-001 Plan meetup").focus();
  b.render(state({ version: 3, ask: 3, mark: "3" }));
  assert.equal(b.document.activeElement, part("UC-001 Plan meetup"));

  b.render(state({ version: 4, status: "done", phase: "", chat: false, docs: null, next: { text: "The next one:", command: "gh optivem use-case UC-001" } }));
  assert.match(text(), /The next one:.*gh optivem use-case UC-001/);
  assert.doesNotMatch(text(), /stories/);
})().catch((e) => { console.error(e); process.exit(1); });

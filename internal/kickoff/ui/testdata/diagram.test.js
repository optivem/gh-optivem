"use strict";
// The last step: the use case diagram, and what comes after it.
const assert = require("node:assert/strict");
const page = require("./browser.js").open({ "index.html": () => {} });
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "use-case-diagram", steps: [], log: [], docs: [{ path: "docs/use-cases/use-cases.md", text: "x" }], ...more });
const text = () => page.document.getElementById("main").textContent;

page.render(state({}));
assert.match(text(), /Check the use case diagram/);
assert.doesNotMatch(text(), /already written/);

page.render(state({ version: 2, ask: 2, written: ["docs/use-cases/UC-001-book.md"] }));
assert.match(text(), /leaves them as they are.*docs\/use-cases\/UC-001-book\.md/);

page.render(state({ version: 3, status: "done", phase: "", docs: null, next: { text: "The next one:", command: "gh optivem use-case UC-001" } }));
assert.match(text(), /The next one:.*gh optivem use-case UC-001/);
assert.doesNotMatch(text(), /stories/);

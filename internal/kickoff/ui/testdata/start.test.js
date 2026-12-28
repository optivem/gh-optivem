"use strict";
// The start: a new product or an existing system, the draft of its description,
// and the use cases that were there before.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise((done) => setTimeout(done, 0));

const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "description", commits: true, steps: [{ phase: "description", title: "Description", status: "waiting" }], log: [], messages: [], prototypeUrl: browser.prototype, ...more });
const open = (first) => {
  const b = browser.open({ "index.html": () => {} });
  b.$ = (id) => b.document.getElementById(id);
  b.render(first);
  return b;
};

(async () => {
  for (const [name, sent] of [["New product", "new"], ["Existing system", "existing"]]) {
    const b = open(state({ askStart: true }));
    assert.match(b.$("stage").textContent, /New product or existing system\?.*Only where the first draft comes from differs/);
    assert.equal(b.button("Approve the description"), undefined);
    b.document.querySelectorAll("#stage button").find((e) => e.textContent.startsWith(name)).click();
    await settled();
    assert.equal(b.calls[0].answer, sent);
  }

  { // While the agent drafts, the page says so.
    const b = open(state({ status: "running" }));
    assert.equal(b.$("stage").textContent, "Working ...");
    b.render(state({ version: 2, status: "running", agent: "description-drafter" }));
    assert.match(b.$("stage").textContent, /reads the code and drafts the description/);
  }

  { // What the code can't tell comes first, and goes with the answers.
    const fields = { name: "Page Turner", what: "Sells books.", users: [{ name: "Customer", goal: "finds a book" }], outOfScope: "" };
    const b = open(state({ describe: true, drafted: true, fields }));
    const text = b.$("stage").textContent, order = ["Why does it exist", "What is out of scope?", "Drafted from the code", "Product name"].map((q) => text.indexOf(q));
    assert.ok(order[0] >= 0 && order.every((at, i) => !i || at > order[i - 1]), text);
    const why = b.$("field-why");
    why.value = "Paper lists got lost.";
    why.oninput();
    b.button("Save").click();
    await settled();
    assert.deepEqual([b.calls[0].answer, b.calls[0].fields.why, b.calls[0].fields.what], ["describe", "Paper lists got lost.", "Sells books."]);
  }

  { // A new product is not asked why in a field of its own.
    const b = open(state({ describe: true, fields: { name: "", what: "", users: null, outOfScope: "" } }));
    assert.equal(b.$("field-why"), null);
  }

  { // Existing use cases are marked in the list and on the left; a new one is not.
    const pages = [{ text: "# Use cases\n\n| Use case | Area |\n|---|---|\n| UC-001 Order | Shop |\n| UC-002 Return | Shop |" },
      { name: "Shop", useCases: ["UC-001", "UC-002"], text: "## Shop\n\n```mermaid\nflowchart LR\n  c[Customer]\n  subgraph s [Shop]\n    a([UC-001 Order])\n    b([UC-002 Return])\n  end\n  c --> a\n```" }];
    const b = open(state({ phase: "use-case-diagram", chat: true, mark: "1", docs: [{ path: "docs/use-cases/use-cases.md", text: "" }], pages, existing: ["UC-001"], context: { notes: ["The column \"Entry points\" is not kept."] } }));
    assert.match(b.$("context").textContent, /You can still approve:The column "Entry points" is not kept\./);
    const nav = b.document.querySelectorAll("#nav button").map((e) => e.textContent);
    assert.ok(nav.includes("Order, Existing") && nav.includes("Return"), nav.join("|"));
    b.button("All use cases").click();
    const rows = b.document.querySelectorAll("#stage tr").map((r) => r.children[0].textContent);
    assert.deepEqual(rows, ["Use case", "Shop", "UC-001 Order, Existing", "UC-002 Return"]);
  }
})().catch((e) => { console.error(e); process.exit(1); });

"use strict";
// The system context: its lists and its diagram, and at a later step the names
// that are not in it.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise((done) => setTimeout(done, 0));

const text = "# System context\n\n## Users\n\n- **Customer**: orders books.\n\n## External systems\n\n- **Payment Provider**: charges the card.\n\n## Diagram\n\n```mermaid\nflowchart LR\n  system[[\"The system\"]]\n  user1([\"Customer\"]) --> system\n  system --> external1[\"Payment Provider\"]\n```\n";
const context = { phase: "system-context", mark: "c1", docs: [{ path: "docs/use-cases/system-context.md", text }], pages: [
  { name: "Diagram", text: text.slice(text.indexOf("## Diagram")) },
  { name: "Users", text: "## Users\n\n- **Customer**: orders books.\n" },
  { name: "External systems", text: "## External systems\n\n- **Payment Provider**: charges the card.\n" }] };
const titles = { description: "Description", "system-context": "System context", "use-case-diagram": "Use case diagram", prototype: "Full prototype" };
const steps = (...statuses) => Object.keys(titles).map((phase, i) => ({ phase, title: titles[phase], status: statuses[i] }));
const state = (more) => ({ version: 1, ask: 1, status: "waiting", chat: true, commits: true, log: [], messages: [], prototypeUrl: browser.prototype, ...more });

(async () => {
  const b = browser.open({ "index.html": () => {} }), $ = (id) => b.document.getElementById(id);
  let approve = "Approve the system context";
  const chips = () => b.document.querySelectorAll("#compose .chip").map((c) => c.textContent);

  // Its own step: the diagram, then both lists, and a part of it to point at.
  b.render(state({ ...context, steps: steps("done", "waiting", "todo", "todo") }));
  assert.match($("stage").textContent, /^Diagram.*Users.*Customer: orders books.*External systems.*Payment Provider: charges the card/s);
  const nodes = b.document.querySelectorAll("#stage g").map((g) => g.getAttribute("aria-label")).filter(Boolean);
  assert.deepEqual(nodes, ["Point at The system", "Point at Customer", "Point at Payment Provider"]);
  b.document.querySelectorAll("#stage g").find((g) => g.getAttribute("aria-label") === "Point at Customer").onclick({});
  assert.deepEqual(chips(), ["Customer×"]);
  b.document.querySelectorAll("#stage li")[1].onclick({ ctrlKey: true });
  assert.deepEqual(chips(), ["Customer×", "Payment Provider: charges the card.×"]);

  // The menu goes to each part, and leaves all of them on the page.
  const articles = () => b.document.querySelectorAll("#stage article");
  assert.deepEqual(b.document.querySelectorAll("#nav button").map((e) => e.textContent), ["Diagram", "Users", "External systems"]);
  b.button("External systems").click();
  assert.deepEqual(articles().map((a) => Boolean(a.shown)), [false, false, true]);
  assert.equal(chips().length, 2);

  // A change by the agent keeps the place and the parts that are still there.
  $("stage").scrollTop = 40;
  b.render(state({ ...context, version: 2, mark: "c1b", pages: [context.pages[0], context.pages[1], { name: "External systems", text: "## External systems\n\nNone.\n" }], steps: steps("done", "waiting", "todo", "todo") }));
  assert.deepEqual([$("stage").scrollTop, chips()], [40, ["Customer×"]]);
  b.document.querySelectorAll("#compose .chip")[0].querySelector("button")?.click();
  assert.deepEqual(chips(), ["Whole page · System context"]);
  assert.deepEqual([$("context").hidden, b.button(approve).disabled], [true, false]);

  // Lists that can't be used.
  b.render(state({ ...context, version: 2, ask: 2, mark: "c2", steps: steps("done", "waiting", "todo", "todo"), context: { problems: ["There is no user."] } }));
  assert.match($("context").textContent, /There is no user\./);
  assert.equal(b.button(approve).disabled, true);

  // A later step names somebody else: it blocks, and offers the other step.
  approve = "Approve the full prototype";
  const later = { phase: "prototype", mark: "m1", prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], steps: steps("done", "done", "waiting", "todo") };
  const missing = [{ kind: "user", name: "Courier", where: ["ship.html"] }, { kind: "external system", name: "ERP" }];
  b.render(state({ ...later, version: 3, ask: 3, context: { missing } }));
  assert.match($("context").textContent, /The user “Courier” \(ship\.html\)The external system “ERP”/);
  assert.equal(b.button(approve).disabled, true);
  browser.reply = { status: 200, ok: true, json: async () => context };
  b.button("Change the system context").click();
  await settled();
  await settled();
  b.settle();
  assert.match($("stage").textContent, /orders books/);
  assert.equal($("draft").value, "Add the user “Courier” and the external system “ERP”.");
  assert.equal($("context").hidden, true, "the names are about the other step");

  // An unused name, and mockups that name nobody, block nothing.
  const c = browser.open({ "index.html": () => {} }), at = c.document.getElementById;
  c.render(state({ ...later, context: { unused: [{ kind: "external system", name: "ERP" }] } }));
  assert.match(at("context").textContent, /not used here: the external system “ERP”\. You can still approve/);
  assert.equal(c.button(approve).disabled, false);
  c.render(state({ ...later, version: 2, ask: 2, context: { unnamed: true } }));
  assert.match(at("context").textContent, /can't be compared/);
  assert.equal(c.button(approve).disabled, false);
  // A system context changed by hand is said; a click on Approve looks again.
  c.render(state({ ...later, version: 3, ask: 3, context: { changed: "system-context.md changed since you approved it" } }));
  assert.match(at("context").textContent, /can't be approved yet: system-context\.md changed since you approved it\./);
  assert.equal(c.button(approve).disabled, false);
})().catch((e) => { console.error(e); process.exit(1); });

"use strict";
// "Approve": outside the chat, with a popup that lists the files, and refused
// while the agent works or unsent text is in the box.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise(setImmediate);

(async () => {
  const b = browser.open({ "index.html": () => {} }), $ = (id) => b.document.getElementById(id);
  const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, mark: "1", chat: true, commits: true, messages: [],
    files: ["docs/prototype/ (11 files)", "gh-optivem-progress.yaml"], prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], ...more });
  const approve = () => $("approve").querySelector("button");
  const go = () => $("ask").querySelectorAll("button")[1];

  b.render(state());
  assert.equal(approve().textContent, "Approve the full prototype");
  approve().click();
  assert.equal($("ask").open, true);
  assert.deepEqual(b.calls, [], "it was approved without the popup");
  assert.match($("ask").textContent, /Approve the full prototype\?.*Nothing is pushed\..*docs\/prototype\/ \(11 files\).*gh-optivem-progress\.yaml/);
  assert.equal(b.document.activeElement, go());
  go().click();
  await settled();
  assert.deepEqual([b.calls[0].to, b.calls[0].answer, b.calls[0].ask, $("ask").open], ["/api/answer", "approve", 1, false]);

  $("draft").value = "wait";
  $("draft").oninput();
  approve().click();
  assert.equal($("ask").open, false);
  assert.match($("hint").textContent, /Send this message or clear it before you approve/);
  assert.equal(b.document.activeElement, $("draft"));
  $("draft").value = "";
  $("draft").oninput();

  b.render(state({ version: 2, status: "running", agent: "ux-prototyper", started: 1 }));
  assert.equal(approve().disabled, true);
  assert.match(approve().title, /Wait until the agent is done/);
  b.render(state({ version: 3, status: "failed", error: "x" }));
  assert.equal(approve(), null);

  b.render(state({ version: 4, ask: 2, commits: false, files: null }));
  approve().click();
  assert.match($("ask").textContent, /Nothing is committed, because kickoff runs with --no-commit/);
  assert.equal(go().textContent, "Approve");

  // The edited description goes with its approval.
  b.render(state({ version: 5, ask: 3, phase: "description", chat: false, prototype: null, docs: [{ path: "docs/product.md", text: "A shop" }] }));
  $("text").value = "A shop for books";
  $("text").oninput();
  approve().click();
  go().click();
  await settled();
  assert.deepEqual([b.calls.at(-1).answer, b.calls.at(-1).text], ["approve", "A shop for books"]);
})().catch((e) => { console.error(e); process.exit(1); });

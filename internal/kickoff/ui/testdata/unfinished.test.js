"use strict";
// The menu: "Commit and stop" with the files it commits and text that is only
// on the page, and when each entry is there.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise(setImmediate);

(async () => {
  const b = browser.open({ "index.html": () => {} }), $ = (id) => b.document.getElementById(id);
  const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [{ phase: "prototype", title: "Full prototype", status: "waiting" }], log: [], prototypeUrl: browser.prototype, mark: "1", chat: true, commits: true, messages: [],
    prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], unfinished: ["docs/prototype/index.html", "gh-optivem-progress.yaml"], chatFile: "gh-optivem-chat.json", ...more });
  const entries = () => $("menu").querySelectorAll("button").map((e) => e.nodes[0]);
  const files = () => $("ask").querySelectorAll("li").map((e) => e.textContent);
  const press = (root, name) => root.querySelectorAll("button").find((e) => e.nodes[0] === name).click();

  b.render(state());
  assert.deepEqual(entries(), ["Commit and stop", "Stop for now", "Start the prototype again", "Redo everything"]);
  press($("menu"), "Commit and stop");
  assert.deepEqual(files(), ["docs/prototype/index.html", "gh-optivem-progress.yaml"]);
  assert.match($("ask").textContent, /without an approval\. Nothing is pushed/);
  press($("ask"), "Go back");
  await settled();
  assert.deepEqual([b.calls.length, $("ask").open], [0, false]);

  // Typed text goes along, and its file is listed once.
  const draft = $("draft");
  draft.value = "and larger";
  draft.oninput();
  press($("menu"), "Commit and stop");
  assert.deepEqual(files(), ["docs/prototype/index.html", "gh-optivem-chat.json", "gh-optivem-progress.yaml"]);
  press($("ask"), "Commit and stop");
  await settled();
  const { to, answer, message } = b.calls[0];
  assert.deepEqual([to, answer, message.text, message.page], ["/api/answer", "commit", "and larger", "index.html"]);
  assert.equal(draft.value, "", "it would be sent twice");
  draft.value = "x";
  draft.oninput();
  b.render(state({ version: 2, unfinished: ["gh-optivem-chat.json"] }));
  press($("menu"), "Commit and stop");
  assert.deepEqual(files(), ["gh-optivem-chat.json"]);

  // The popup belongs to its question.
  b.render(state({ version: 3, ask: 2 }));
  assert.equal($("ask").open, false);

  b.render(state({ version: 4, commits: false }));
  assert.deepEqual(entries(), ["Stop for now", "Start the prototype again", "Redo everything"], "with --no-commit");
  b.render(state({ version: 5, status: "running", agent: "ux-prototyper", started: 1 }));
  assert.deepEqual(entries(), []);
  assert.match($("menu").textContent, /Wait until the agent is done/);
  b.render(state({ version: 6, status: "failed", error: "x" }));
  assert.deepEqual(entries(), ["Stop for now"]);
  b.render(state({ version: 7, phase: "description", prototype: null, chat: false, docs: [{ path: "docs/product.md", text: "A shop" }] }));
  assert.deepEqual(entries(), ["Stop for now"]);
  $("text").value = "A shop for books";
  $("text").oninput();
  press($("menu"), "Stop for now");
  await settled();
  assert.deepEqual([b.calls.at(-1).answer, b.calls.at(-1).text], ["stop", "A shop for books"], "stopping keeps the edited description");
})().catch((e) => { console.error(e); process.exit(1); });

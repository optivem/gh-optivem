"use strict";
// The chat: sending, taking back, stopping, a failed run, and that an update
// never takes away what the user is doing.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise(setImmediate);

(async () => {
  const b = browser.open({ "index.html": () => {} }), $ = (id) => b.document.getElementById(id), draft = $("draft"), round = $("send");
  let version = 0;
  const since = Date.now();
  const state = (more) => ({ version: ++version, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, mark: "1", chat: true, commits: true, messages: [],
    project: "shop", branch: "main", prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], ...more });
  const running = (more) => state({ status: "running", agent: "ux-prototyper", started: since, ...more });
  const message = (id, how, more) => ({ id, step: "prototype", text: "text " + id, page: "index.html", state: how, ...more });
  const type = (text) => { draft.value = text; draft.oninput(); };
  const key = (more) => { let page = true; draft.onkeydown({ key: "Enter", preventDefault: () => { page = false; }, ...more }); return page; };
  const press = (id, name) => $(id).querySelectorAll("button").find((e) => e.textContent === name).click();

  // Enter sends; Shift+Enter and Enter while composing a character do not.
  b.render(state());
  assert.match($("hello").textContent, /What should change/);
  assert.equal(b.document.title, "(!) Kickoff");
  assert.equal($("status").textContent, "shopBranch: mainWaiting for youRuns only on this computer");
  assert.equal(round.disabled, true, "an empty message");
  type("faster");
  assert.equal(round.disabled, false);
  assert.equal(key({ shiftKey: true }), true, "Shift+Enter is a new line");
  assert.equal(key({ isComposing: true }), true);
  assert.equal(b.calls.length, 0);
  assert.equal(key(), false);
  await settled();
  assert.deepEqual([b.calls[0].to, b.calls[0].text, b.calls[0].targets, draft.value], ["/api/message", "faster", [], ""]);

  // The round arrow sends too. A refused message stays in the box.
  type("larger");
  browser.reply = { status: 400, ok: false, json: async () => ({ error: "there are too many" }) };
  round.click();
  await settled();
  browser.reply = null;
  assert.deepEqual([draft.value, $("hint").textContent], ["larger", "there are too many"]);

  // While the agent works the text box, its text and the focus stay, and a
  // message can still be sent.
  draft.focus();
  b.render(running({ messages: [message(1, "sending")] }));
  assert.deepEqual([$("draft") === draft, draft.value, b.document.activeElement === draft], [true, "larger", true]);
  assert.equal(b.document.title, "Working: Kickoff");
  assert.match($("status").textContent, /Agent: working/);
  assert.match($("work").textContent, /The agent is working0:0/);
  assert.equal(round.getAttribute("aria-label"), "Send");
  key();
  await settled();
  assert.equal(b.calls.at(-1).text, "larger");

  // With an empty box the round button and Esc stop the agent.
  assert.equal(round.getAttribute("aria-label"), "Stop the agent");
  round.click();
  await settled();
  assert.equal(b.calls.at(-1).to, "/api/halt");
  const calls = b.calls.length;
  b.key("Escape");
  await settled();
  assert.deepEqual([b.calls.length, b.calls.at(-1).to], [calls + 1, "/api/halt"]);

  // Only a message the agent has not read can be taken back: its text returns
  // to the box, after what is there.
  const parts = [{ element: "#a", label: "Title", x: 0, y: 0 }];
  b.render(running({ messages: [message(1, "sending"), message(2, "queued", { targets: parts })] }));
  const articles = $("messages").children.slice();
  assert.match(articles[0].textContent, /The agent has it/);
  assert.equal(articles[0].querySelectorAll(".foot button").length, 0);
  type("first");
  press("messages", "Take it back");
  await settled();
  assert.deepEqual([b.calls.at(-1).action, b.calls.at(-1).id, draft.value], ["back", 2, "first\ntext 2"]);
  assert.match($("compose").textContent, /Title/);
  type("");

  // Only what changed is drawn again.
  b.render(running({ messages: [message(1, "answered", { reply: "It is <b>done</b>." }), message(2, "queued", { targets: parts })] }));
  assert.equal($("messages").children[1], articles[1]);
  assert.match(articles[0].textContent, /It is <b>done<\/b>\./);
  assert.equal($("live").textContent, "It is <b>done</b>.", "a screen reader does not hear the reply");

  // A failed run is shown in the chat, with its message and one button.
  b.render(state({ status: "failed", error: "You reached your usage limit", messages: [message(1, "new", { note: "The agent failed." })] }));
  assert.match($("work").textContent, /The agent failed.*You reached your usage limit.*Your messages are kept/);
  assert.equal(b.document.title, "(!) Kickoff");
  assert.ok(b.prototype(), "the prototype is gone after a failure");
  assert.doesNotMatch($("messages").textContent, /Send it again/);
  press("work", "Try again");
  await settled();
  assert.equal(b.calls.at(-1).answer, "retry");

  // A stopped one is no failure; its message can be sent again.
  b.render(state({ ask: 2, status: "failed", halted: true, error: "x", messages: [message(1, "new")] }));
  assert.match($("work").textContent, /You stopped the agent/);
  assert.doesNotMatch($("work").textContent, /failed/);
  b.render(state({ ask: 3, messages: [message(1, "new", { note: "You stopped the agent." })] }));
  assert.equal($("work").textContent, "");
  press("messages", "Send it again");
  await settled();
  assert.deepEqual([b.calls.at(-1).action, b.calls.at(-1).id], ["again", 1]);

  // Each step has its own text and messages; the description has no chat.
  type("about the prototype");
  b.render(state({ ask: 4, phase: "use-case-diagram", prototype: null, docs: [{ path: "x.md", text: "x" }], messages: [message(1, "answered")] }));
  assert.deepEqual([draft.value, $("messages").children.length], ["", 0]);
  b.render(state({ ask: 5, messages: [message(1, "answered")] }));
  assert.deepEqual([draft.value, $("messages").children.length], ["about the prototype", 1]);
  b.render(state({ ask: 6, phase: "description", chat: false, prototype: null, docs: [{ path: "docs/product.md", text: "A shop" }] }));
  assert.equal($("compose").hidden, true);
  assert.match($("hello").textContent, /No agent works on the description/);

  // The chat can be made wider, with the mouse and the keyboard, within limits.
  $("drag").onpointerdown({ preventDefault() {}, pointerId: 1 });
  $("drag").onpointermove({ clientX: 900 });
  assert.equal(b.style["--chat"], "500px");
  $("drag").onpointermove({ clientX: 0 });
  assert.equal(b.style["--chat"], "630px");
  $("drag").onpointerup();
  assert.equal($("drag").onpointermove, null);
  $("drag").onkeydown({ key: "ArrowLeft", preventDefault() {} });
  assert.equal($("drag").getAttribute("aria-valuenow"), "320");
})().catch((e) => { console.error(e); process.exit(1); });

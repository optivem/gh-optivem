"use strict";
// Stopping one message and going on with the next, "Stop and send", and
// approving without the messages the agent did not work on.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise(setImmediate);

(async () => {
  const b = browser.open({ "index.html": () => {} }), $ = (id) => b.document.getElementById(id), draft = $("draft");
  let version = 0;
  const state = (more) => ({ version: ++version, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, mark: "1", chat: true, commits: true, messages: [],
    files: ["docs/prototype/index.html"], prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], ...more });
  const running = (more) => state({ status: "running", agent: "ux-prototyper", started: 1, ...more });
  const message = (id, how, more) => ({ id, step: "prototype", text: "text " + id, page: "index.html", state: how, ...more });
  const type = (text) => { draft.value = text; draft.oninput(); };
  const buttons = (id) => $(id).querySelectorAll("button").filter((e) => !e.hidden);
  const named = (id, name) => buttons(id).find((e) => e.textContent === name);
  const texts = () => $("messages").children.map((e) => /text \d+/.exec(e.textContent)[0].slice(5)).join(" ");

  // "Stop and send" is there while the agent works and there is something to
  // send.
  b.render(state());
  type("now this");
  assert.equal(named("compose", "Stop and send"), undefined, "no agent works");
  type("");
  b.render(running({ messages: [message(1, "sending"), message(2, "queued")] }));
  assert.equal(named("compose", "Stop and send"), undefined, "there is nothing to send");
  type("now this");
  named("compose", "Stop and send").click();
  await settled();
  assert.deepEqual([b.calls.length, b.calls[0].to, b.calls[0].action, b.calls[0].text, draft.value], [1, "/api/message", "stop", "now this", ""]);
  assert.equal(b.document.activeElement, draft, "the focus went away with the button");
  type("next");
  $("send").click();
  await settled();
  assert.equal(b.calls.at(-1).action, "send");

  // The new message stands before the ones that wait.
  const second = $("messages").children[1];
  b.render(running({ messages: [message(1, "stopping"), message(3, "queued"), message(2, "queued")] }));
  assert.equal(texts(), "1 3 2");
  assert.equal($("messages").children[2], second);
  assert.match($("messages").children[0].textContent, /Stopping/);

  // Holding Esc stops only one run.
  const calls = b.calls.length;
  b.key("Escape", { repeat: true });
  assert.equal(b.calls.length, calls);

  // Stopped and ignored messages can be sent again, and block nothing.
  const kept = [message(1, "stopped", { note: "You stopped the agent." }), message(2, "ignored"), message(3, "answered", { reply: "Done." })];
  b.render(state({ messages: kept }));
  assert.match($("messages").children[0].textContent, /You stopped the agent\. Send it again Take it back/);
  assert.match($("messages").children[1].textContent, /Ignored: the agent does not get it\. Send it again Take it back/);
  assert.deepEqual(buttons("approve").map((e) => [e.textContent, Boolean(e.disabled)]), [["Approve the full prototype", false]]);
  assert.equal($("blocked").hidden, true);

  // Failed ones are named beside "Approve", and a click shows one.
  const failed = [message(4, "new", { note: "The agent failed." }), message(5, "new", { text: "text 5 " + "long ".repeat(30) }), message(6, "new", { step: "use-case-diagram" })];
  b.render(state({ messages: [...failed, ...kept] }));
  assert.match($("blocked").textContent, /did not work on 2 of your messages/);
  assert.deepEqual(buttons("approve").map((e) => e.textContent.slice(0, 30)), ["Approve the full prototype", "Ignore them and approve", "text 4", "text 5 long long long long lon"]);
  assert.equal(buttons("approve")[0].disabled, true);
  assert.equal(buttons("approve")[0].getAttribute("aria-describedby"), "blocked");
  buttons("approve")[3].click();
  const shown = $("messages").children[1];
  assert.deepEqual([shown.shown, b.document.activeElement === shown], [true, true]);

  // One click and the usual popup approve without them.
  const before = b.calls.length;
  named("approve", "Ignore them and approve").click();
  assert.equal(b.calls.length, before, "it was approved without the popup");
  assert.match($("ask").textContent, /Approve the full prototype\?The agent does not get 2 messages.*docs\/prototype\/index\.html/);
  named("ask", "Go back").click();
  assert.equal(b.calls.length, before);
  named("approve", "Ignore them and approve").click();
  named("ask", "Approve and commit").click();
  await settled();
  assert.deepEqual([b.calls.at(-1).to, b.calls.at(-1).answer, b.calls.at(-1).ignore], ["/api/answer", "approve", [4, 5]]);

  // Taken back meanwhile: only one is left, then none.
  b.render(state({ messages: [failed[0], ...kept] }));
  assert.match($("blocked").textContent, /did not work on 1 of your messages/);
  b.render(state({ messages: kept }));
  assert.deepEqual([buttons("approve").length, buttons("approve")[0].getAttribute("aria-describedby")], [1, null]);
  buttons("approve")[0].click();
  named("ask", "Approve and commit").click();
  await settled();
  assert.equal("ignore" in b.calls.at(-1), false);
})().catch((e) => { console.error(e); process.exit(1); });

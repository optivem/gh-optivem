"use strict";
// The tip on how to speak a message: which key it names, and that the box's
// other hints still show beside it.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise((done) => setTimeout(done, 0));

const systems = [
  ["Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36", "To speak your message, click into the box and press Win+H."],
  ["Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15", "To speak your message, click into the box and press the dictation key."],
  ["Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", "To speak your message, click into the box and start your computer's own dictation."],
];
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, mark: "1", chat: true, commits: true, messages: [],
  prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], ...more });

(async () => {
  for (const [userAgent, tip] of systems) {
    const b = browser.open({ "index.html": () => {} }, { userAgent }), $ = (id) => b.document.getElementById(id);
    const shows = (hint) => {
      assert.deepEqual([$("hint").textContent, $("dictate").textContent], [hint, tip]);
      assert.deepEqual([$("hint").hidden, $("dictate").hidden, $("compose").hidden], [false, false, false]);
    };
    b.render(state());
    shows("");
    assert.equal($("draft").getAttribute("aria-describedby"), "dictate");
    assert.deepEqual($("compose").querySelectorAll("button").filter((e) => !e.hidden).map((e) => e.getAttribute("aria-label")), ["Send"], "a button besides Send");

    // An error.
    $("draft").value = "larger";
    $("draft").oninput();
    browser.reply = { status: 400, ok: false, json: async () => ({ error: "there are too many" }) };
    $("send").click();
    await settled();
    browser.reply = undefined;
    shows("there are too many");
    $("draft").value = "";
    $("draft").oninput();

    b.render(state({ version: 2, status: "running", agent: "ux-prototyper", started: Date.now() }));
    shows("Esc stops the agent");

    // An approved step that is opened again.
    const steps = [["description", "Description"], ["use-case-diagram", "Use case diagram"], ["prototype", "Full prototype"]].map(([phase, title]) => ({ phase, title, status: "done" }));
    b.render(state({ version: 3, status: "done", phase: "", chat: false, reopen: true, prototype: null, steps, next: { text: "The next one:", command: "gh optivem use-case UC-001" } }));
    browser.reply = { status: 200, ok: true, json: async () => ({ phase: "use-case-diagram", mark: "d1", docs: [{ path: "docs/use-cases/use-cases.md", text: "# Use cases\n" }], pages: [{ text: "# Use cases\n" }] }) };
    b.document.querySelectorAll("#steps button")[1].click();
    await settled();
    await settled();
    b.settle();
    browser.reply = undefined;
    shows("Sending a change reopens the use case diagram and the full prototype for approval.");
  }
})().catch((e) => { console.error(e); process.exit(1); });

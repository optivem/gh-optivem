"use strict";
// "Start the prototype again" and the "Browse" button: what the page asks, sends
// and keeps.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const dom = require("./dom.js");

const prototype = [{ file: "index.html", title: "Home", group: "General", start: true }];
const pages = () => ({ "index.html": (add) => { add("p", { text: "Hello", box: [0, 0, 100, 20] }); } });
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [{ phase: "prototype", title: "Full prototype", status: "waiting" }], log: [], prototypeUrl: browser.prototype, ...more });
const review = (more) => state({ prototype, mark: "1", chat: true, ...more });
const texts = (root) => root.querySelectorAll("button").map((b) => b.textContent);
const again = (b) => b.document.querySelectorAll("#menu button").find((e) => e.textContent.startsWith("Start the prototype again"));
const settled = () => new Promise((done) => setTimeout(done, 0));
const main = (page) => page.document.getElementById("stage");
const dropped = /you typed and did not send/;

(async () => {
  { // Going back keeps what was typed; replacing the prototype drops it.
    const b = browser.open(pages());
    b.render(review());
    const type = (text) => { const box = b.document.getElementById("draft"); box.value = text; box.oninput(); };
    type("faster");
    again(b).click();
    await settled();
    assert.deepEqual([b.calls[0].ask, b.calls[0].answer], [1, "start-over"]);
    b.render(state({ ask: 2, startOver: true, question: "Delete these files (1)?", notes: "  docs/prototype/index.html" }));
    assert.match(main(b).textContent, /docs\/prototype\/index\.html/);
    assert.match(main(b).textContent, dropped);
    assert.ok(!texts(b.document.body).some((t) => t.startsWith("Stop for now")));
    b.button("Go back, change nothing").click();
    await settled();
    assert.equal(b.calls[1].answer, "stop");
    b.render(review({ ask: 3 }));
    assert.equal(b.document.getElementById("draft").value, "faster");

    b.render(state({ ask: 4, startOver: true, question: "Delete these files (1)?" }));
    b.button("Yes").click();
    await settled();
    b.render(review({ ask: 5, prototypeSet: 1 }));
    assert.equal(b.document.getElementById("draft").value || "", "");
    b.render(state({ ask: 6, startOver: true, question: "Delete these files (1)?" }));
    assert.doesNotMatch(main(b).textContent, dropped);
  }

  { // While an agent works there is no button.
    const b = browser.open(pages());
    b.render(review({ status: "running", agent: "ux-prototyper", started: 1 }));
    assert.ok(!again(b));
    b.render(state({ ask: 2, phase: "use-case-diagram", chat: true, mark: "2", docs: [] }));
    assert.ok(!again(b), "only at the prototype, or when everything is approved");
    b.render(state({ ask: 3, phase: "description", docs: [{ path: "docs/product.md", text: "x" }] }));
    assert.ok(!again(b));
    b.render(state({ ask: 4, status: "done", phase: "", reopen: true }));
    assert.ok(again(b));
  }

  { // Starting again failed, so nothing was replaced: "Try again" keeps what was typed.
    const b = browser.open(pages());
    b.render(review());
    const box = b.document.getElementById("draft");
    box.value = "faster";
    box.oninput();
    b.render(state({ ask: 2, status: "failed", error: "a file is open" }));
    b.button("Try again").click();
    await settled();
    assert.equal(b.calls[0].answer, "retry");
    b.render(review({ ask: 3 }));
    assert.equal(b.document.getElementById("draft").value, "faster", "typed before the failure");
  }

  { // The command for a folder works: with prototype in place it has to start over.
    const page = dom.open();
    const text = (more) => page.run("askZip")(state({ askZip: true, ...more })).nodes.map((e) => e.textContent).join("\n");
    assert.match(text({}), /kickoff --mockups <folder>/);
    assert.match(text({ replaces: true }), /kickoff --redo prototype --from-scratch --mockups <folder>/);
  }

  { // Browse opens the file dialog and sends the file as it is, without its name.
    const calls = [];
    let answer = { status: 204 };
    const page = dom.open({ fetch: (to, options) => { calls.push({ to, ...options }); return Promise.resolve(answer); } });
    main(page).append(...page.run("askZip")(state({ ask: 7, askZip: true, maxZip: 100, notes: "refused before" })).nodes);
    const picker = main(page).querySelector("input"), notice = page.document.getElementById("notice");
    assert.deepEqual([picker.type, picker.accept, main(page).querySelectorAll("input").length], ["file", ".zip", 1]);
    assert.match(main(page).textContent, /refused before.*Zip it first.*kickoff --mockups <folder>/s);
    let opened = 0;
    picker.click = () => { opened++; };
    const browse = main(page).querySelectorAll("button").find((b) => b.textContent.startsWith("Browse"));
    browse.click();
    assert.equal(opened, 1);

    const pick = async (file) => { picker.files = file ? [file] : []; picker.onchange(); await settled(); };
    await pick(null); // the dialog was cancelled
    await pick({ name: "big.zip", size: 101 });
    assert.equal(calls.length, 0);
    assert.match(notice.textContent, /too large/);

    answer = { status: 409, ok: false, json: async () => ({ error: "already answered" }) };
    const file = { name: "mine.zip", size: 100 };
    await pick(file);
    assert.equal(calls[0].to, "/api/mockups?ask=7");
    assert.equal(calls[0].body, file);
    assert.equal(calls[0].headers["Content-Type"], "application/zip");
    assert.equal(notice.textContent, "already answered");
    assert.equal(browse.disabled, false);

    answer = { status: 204 };
    await pick(file);
    assert.equal(notice.hidden, true);
    assert.equal(browse.disabled, true);
  }
})().catch((e) => { console.error(e); process.exit(1); });

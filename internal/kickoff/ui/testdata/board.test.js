"use strict";
// The prototype step on both sides: the review page and the prototype in its frame.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const button = [100, 900, 200, 40]; // left, top, width, height
const pages = () => ({
  "index.html": (add) => { add("a", { text: "Orders", box: [0, 0, 100, 20] }); },
  "order.html": (add, page) => {
    page.height = 2000;
    add("div", { id: "list", box: [0, 100, 400, 200], scrollHeight: 1000 });
    add("button", { text: "Save  order", box: button });
  },
});
const list = (...files) => files.map((file, i) => ({ file, title: file, group: "General", start: i === 0 }));
const all = list("index.html", "order.html");
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, prototype: all, messages: [], mark: "1", chat: true, ...more });
const part = { element: "body > button", label: "Save order", x: 0.5, y: 0.5 };
const onButton = { id: 1, step: "prototype", text: "blue", page: "order.html", query: "?state=empty", targets: [part], state: "queued" };
const marked = (b) => b.document.querySelectorAll("#nav button").filter((e) => e.getAttribute("aria-current") === "page").map((e) => e.textContent);
const notice = (b) => (b.document.getElementById("notice").hidden ? "" : b.document.getElementById("notice").textContent);

// A round: the agent runs, and the next review comes with a new question.
function round(b, change, prototype = all) {
  const messages = [{ ...onButton, state: "sending" }];
  b.render(state({ version: 2, status: "running", agent: "ux-prototyper", started: 1, messages }));
  change();
  b.render(state({ version: 3, ask: 2, mark: "2", prototype, messages: [{ ...onButton, state: "answered", reply: "done" }] }));
}

{ // The prototype is loaded again after a round, on the same page, address and scroll position.
  const files = pages(), b = browser.open(files);
  b.render(state({ messages: [onButton] }));
  b.prototype().go("order.html?state=empty");
  b.prototype().scroll(b.prototype().root, 700);
  const inner = (m) => m.root.children[0].children[0];
  b.prototype().scroll(inner(b.prototype()), 300);
  const draft = b.document.getElementById("draft"), frame = b.document.querySelector("iframe");
  draft.value = "typed";
  draft.oninput();
  draft.focus();
  const before = b.loads.length;
  const old = b.prototype();
  round(b, () => {
    assert.equal(b.loads.length, before, "loaded while the agent works");
    const build = files["order.html"];
    // The new version draws itself late: at first it is too short to scroll.
    files["order.html"] = (add, page) => { build(add, page); page.height = 500; };
  });
  const now = b.prototype();
  assert.notEqual(now, old);
  assert.deepEqual(b.loads.slice(before), ["/order.html?state=empty"]);
  assert.equal(now.root.scrollTop, 0);
  now.height = 2000;
  now.changed();
  b.settle();
  assert.equal(now.root.scrollTop, 700, "the page's scroll position");
  assert.equal(inner(now).scrollTop, 300, "the scroll position of an area in the page");
  assert.deepEqual(marked(b), ["order.html"]);
  assert.equal(b.document.getElementById("draft"), draft, "the text box was made again");
  assert.equal(draft.value, "typed");
  assert.equal(b.document.activeElement, draft, "the typing position is lost");
  assert.equal(b.document.querySelector("iframe"), frame);
  assert.equal(notice(b), "");

  // The user scrolls on: the page is not pulled back.
  now.scroll(now.root, 100);
  now.changed();
  b.settle();
  assert.equal(now.root.scrollTop, 100);
}

{ // The page is gone after the round: the first page opens, and the page says so.
  const b = browser.open(pages());
  b.render(state({ messages: [onButton] }));
  b.prototype().go("order.html?state=empty");
  round(b, () => {}, list("index.html"));
  assert.equal(b.prototype().file, "index.html");
  assert.deepEqual(marked(b), ["index.html"]);
  assert.match(notice(b), /order\.html is gone after the update, so this is the first page/);
  assert.match(b.document.getElementById("messages").textContent, /this page is gone.*blue.*done/);
}

{ // The highlight in the list follows a link inside the prototype.
  const b = browser.open(pages());
  b.render(state());
  assert.deepEqual(marked(b), ["index.html"]);
  b.prototype().go("order.html");
  assert.deepEqual(marked(b), ["order.html"]);
  assert.equal(b.document.querySelector("#tools a").href, browser.prototype + "/order.html", "the link to its own tab");
  b.document.querySelectorAll("#nav button")[0].click();
  b.settle();
  assert.deepEqual([marked(b), b.prototype().file], [["index.html"], "index.html"]);
}

{ // A pin sits on its element, on its page only, and moves with the scrolling.
  // A message the agent answered loses it when a newer one comes.
  const b = browser.open(pages());
  b.render(state({ messages: [{ ...onButton, id: 9, state: "answered" }, { ...onButton, targets: [part, { ...part, element: "#gone" }, { ...part, element: "#list", x: 0, y: 0 }] }, { id: 4, step: "prototype", text: "general", state: "new" }] }));
  assert.deepEqual(b.prototype().pins(), [], "pins of another page");
  b.prototype().go("order.html");
  assert.deepEqual(b.prototype().pins(), [], "pins of the page with another query");
  b.prototype().go("order.html?state=empty");
  assert.deepEqual(b.prototype().pins(), ["… 200,920", "… 0,100"]);
  b.prototype().scroll(b.prototype().root, 700);
  assert.deepEqual(b.prototype().pins(), ["… 200,220", "… 0,-600"]);
}

{ // A message's place opens its page and scrolls to the part.
  const b = browser.open(pages());
  b.render(state({ messages: [onButton] }));
  b.button("Save order · order.html").click();
  b.settle();
  assert.equal(b.prototype().file, "order.html");
  assert.equal(b.prototype().root.scrollTop, 700);
}

(async () => {
  const b = browser.open(pages());
  b.render(state());
  b.prototype().go("order.html?state=empty");
  b.prototype().scroll(b.prototype().root, 700);
  const tryIt = b.button("Try it"), point = b.button("Point at it"), draft = b.document.getElementById("draft");
  const chips = () => b.document.querySelectorAll("#compose .chip").map((c) => c.textContent);
  const click = (y, more) => b.prototype().fire("click", { clientX: 150, clientY: y, ...more });
  const modes = () => [tryIt.getAttribute("aria-pressed"), point.getAttribute("aria-pressed"), b.prototype().shade()].join(" ");

  // Point at it: a click attaches the part, and the prototype gets no click.
  assert.equal(modes(), "false true block");
  assert.deepEqual(chips(), ["Whole page · order.html"]);
  assert.equal(click(210), false, "the prototype got the click");
  assert.deepEqual(chips(), ["Save order×"]);
  assert.equal(b.document.activeElement, draft);
  assert.deepEqual(b.prototype().chosen(), ["100,200"]);
  // Another click replaces it, Ctrl+click adds, and Ctrl+click on it removes.
  b.prototype().scroll(b.prototype().root, 0);
  click(150);
  assert.equal(chips().length, 1);
  b.prototype().scroll(b.prototype().root, 700);
  click(210, { ctrlKey: true });
  assert.equal(chips().length, 2);
  assert.equal(b.prototype().chosen().length, 2);
  click(210, { ctrlKey: true });
  assert.equal(chips().length, 1);
  b.document.querySelector("#compose .chip button").click();
  assert.deepEqual(chips(), ["Whole page · order.html"]);

  // Try it, also with Ctrl+I here and in the prototype: the prototype gets the click.
  tryIt.click();
  b.settle();
  assert.equal(modes(), "true false none");
  assert.equal(click(210), true, "the prototype did not get the click");
  b.prototype().say({ type: "pick", page: "/order.html", element: "body", label: "", x: 0, y: 0, add: false });
  assert.deepEqual(chips(), ["Whole page · order.html"], "a prototype's own script attached a part");
  assert.equal(b.key("i", { ctrlKey: true }), false, "the browser got Ctrl+I too");
  b.settle();
  assert.equal(modes(), "false true block");
  assert.equal(b.prototype().fire("keydown", { key: "i", ctrlKey: true }), false);
  assert.equal(modes(), "true false none");
  point.click();
  b.settle();

  // With the keyboard: the arrow keys go through the parts, Enter attaches.
  b.prototype().fire("keydown", { key: "ArrowDown" });
  b.prototype().fire("keydown", { key: "ArrowDown" });
  assert.equal(b.prototype().fire("keydown", { key: "Enter" }), false);
  assert.deepEqual(chips(), ["Save order×"]);

  // The message goes to the agent with its page and part.
  draft.value = "make it blue";
  draft.oninput();
  draft.onkeydown({ key: "Enter", preventDefault() {} });
  await new Promise(setImmediate);
  assert.deepEqual(b.calls, [{ to: "/api/message", action: "send", text: "make it blue", page: "order.html", query: "?state=empty", targets: [part] }]);
  assert.equal(draft.value, "");
  assert.deepEqual(chips(), ["Whole page · order.html"]);

  // Another page drops the parts: they were on the page before.
  click(210);
  b.prototype().go("index.html");
  assert.deepEqual(chips(), ["Whole page · index.html"]);

  // Esc in the prototype stops the agent only when the user is in the prototype.
  b.render(state({ version: 2, status: "running", agent: "ux-prototyper", started: 1 }));
  draft.focus();
  b.prototype().say({ type: "escape", page: "/index.html" });
  assert.equal(b.calls.length, 1, "a prototype's own script stopped the agent");
  b.document.querySelector("iframe").focus();
  b.prototype().fire("keydown", { key: "Escape" });
  assert.equal(b.calls.at(-1).to, "/api/halt");
})().catch((e) => { console.error(e); process.exit(1); });

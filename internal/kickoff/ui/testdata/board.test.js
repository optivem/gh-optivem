"use strict";
// The mockup step on both sides: the review page and the mockup in its frame.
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
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "mockup", steps: [], log: [], mockupsUrl: browser.mockups, mockups: all, comments: [], ...more });
const onButton = { id: 1, text: "blue", page: "order.html", query: "?state=empty", element: "body > button", label: "Save order", x: 0.5, y: 0.5, state: "new" };
const marked = (b) => b.document.querySelectorAll("nav button").filter((e) => e.getAttribute("aria-current") === "page").map((e) => e.textContent);
const notice = (b) => (b.document.getElementById("notice").hidden ? "" : b.document.getElementById("notice").textContent);

// A round: the agent runs, and the next review comes with a new question.
function round(b, change, mockups = all) {
  const comments = [{ ...onButton, state: "sending" }];
  b.render(state({ version: 2, status: "running", agent: "ux-prototyper", started: 1, comments }));
  change();
  b.render(state({ version: 3, ask: 2, mockups, comments: [{ ...onButton, state: "answered", reply: "done" }] }));
}

{ // The mockup is loaded again after a round, on the same page, address and scroll position.
  const files = pages(), b = browser.open(files);
  b.render(state({ comments: [onButton] }));
  b.mockup().go("order.html?state=empty");
  b.mockup().scroll(b.mockup().root, 700);
  const inner = (m) => m.root.children[0].children[0];
  b.mockup().scroll(inner(b.mockup()), 300);
  const general = b.document.getElementById("text"), frame = b.document.querySelector("iframe");
  general.value = "typed";
  general.oninput();
  const before = b.loads.length;
  const old = b.mockup();
  round(b, () => {
    assert.equal(b.loads.length, before, "loaded while the agent works");
    const build = files["order.html"];
    // The new version draws itself late: at first it is too short to scroll.
    files["order.html"] = (add, page) => { build(add, page); page.height = 500; };
  });
  const now = b.mockup();
  assert.notEqual(now, old);
  assert.deepEqual(b.loads.slice(before), ["/order.html?state=empty"]);
  assert.equal(now.root.scrollTop, 0);
  now.height = 2000;
  now.changed();
  b.settle();
  assert.equal(now.root.scrollTop, 700, "the page's scroll position");
  assert.equal(inner(now).scrollTop, 300, "the scroll position of an area in the page");
  assert.deepEqual(marked(b), ["order.html"]);
  assert.equal(b.document.getElementById("text"), general);
  assert.equal(general.value, "typed");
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
  b.render(state({ comments: [onButton] }));
  b.mockup().go("order.html?state=empty");
  round(b, () => {}, list("index.html"));
  assert.equal(b.mockup().file, "index.html");
  assert.deepEqual(marked(b), ["index.html"]);
  assert.match(notice(b), /order\.html is gone after the update, so this is the first page/);
  assert.match(b.document.querySelector(".comments").textContent, /this page is gone.*blue.*done/);
}

{ // The highlight in the list follows a link inside the mockup.
  const b = browser.open(pages());
  b.render(state());
  assert.deepEqual(marked(b), ["index.html"]);
  b.mockup().go("order.html");
  assert.deepEqual(marked(b), ["order.html"]);
  assert.equal(b.document.querySelector("a").href, browser.mockups + "/order.html", "the link to its own tab");
  b.document.querySelectorAll("nav button")[0].click();
  b.settle();
  assert.deepEqual([marked(b), b.mockup().file], [["index.html"], "index.html"]);
}

{ // A pin sits on its element, on its page only, and moves with the scrolling.
  const b = browser.open(pages());
  b.render(state({ comments: [onButton, { ...onButton, id: 2, state: "resolved" }, { ...onButton, id: 3, element: "#gone" }, { id: 4, text: "general", x: 0, y: 0, state: "new" }] }));
  assert.deepEqual(b.mockup().pins(), [], "pins of another page");
  b.mockup().go("order.html");
  assert.deepEqual(b.mockup().pins(), [], "pins of the page with another query");
  b.mockup().go("order.html?state=empty");
  assert.deepEqual(b.mockup().pins(), ["1 200,920"]);
  b.mockup().scroll(b.mockup().root, 700);
  assert.deepEqual(b.mockup().pins(), ["1 200,220"]);
}

async function comment() {
  const b = browser.open(pages());
  b.render(state());
  b.mockup().go("order.html?state=empty");
  b.mockup().scroll(b.mockup().root, 700);
  const mode = b.button("Comment on the mockup"), box = b.document.querySelector(".comment-box");
  const click = (y) => b.mockup().fire("click", { clientX: 150, clientY: y });

  // Comment mode off: the mockup gets the click, and no box opens.
  assert.equal(mode.getAttribute("aria-pressed"), "false");
  assert.equal(b.mockup().shade(), "none");
  assert.equal(click(210), true, "the mockup did not get the click");
  assert.equal(box.hidden, true);
  b.mockup().say({ type: "pick", page: "/order.html", element: "body", label: "", x: 0, y: 0, left: 0, top: 0 });
  assert.equal(box.hidden, true, "a mockup's own script opened the box");

  // On: the box opens for the clicked element, and the mockup gets no click.
  mode.click();
  b.settle();
  assert.equal(b.mockup().shade(), "block");
  assert.equal(click(210), false, "the mockup got the click");
  assert.equal(box.hidden, false);
  assert.match(box.querySelector("label").textContent, /order\.html, “Save order”/);
  const text = box.querySelector("textarea");
  assert.equal(b.document.activeElement, text);
  text.value = "make it blue";
  text.oninput();
  // A click elsewhere does not throw away the text.
  click(10);
  assert.equal(box.querySelector("textarea"), text);
  assert.equal(box.querySelector("p").hidden, false);

  box.onsubmit({ preventDefault() {} });
  await new Promise(setImmediate);
  assert.deepEqual(b.calls, [{ to: "/api/comment", action: "add", text: "make it blue", page: "order.html", query: "?state=empty", element: "body > button", label: "Save order", x: 0.25, y: 0.25 }]);
  assert.equal(box.hidden, true);
  b.render(state({ version: 2, comments: [{ ...onButton, x: 0.25, y: 0.25 }] }));
  assert.deepEqual(b.mockup().pins(), ["1 150,210"]);

  // Off again.
  mode.click();
  b.settle();
  assert.equal(b.mockup().shade(), "none");
  assert.equal(click(210), true);
  assert.equal(box.hidden, true);

  // "Commit and stop" sends text that is only on the page along.
  mode.click();
  b.settle();
  click(210);
  box.querySelector("textarea").value = "and larger";
  box.querySelector("textarea").oninput();
  b.render(state({ version: 3, ask: 2, commits: true, files: ["x"], unfinished: ["docs/mockups/index.html"], commentsFile: "comments.json" }));
  assert.match(b.document.querySelector(".commits").textContent, /commits 2 files without an approval.*git push.*comments\.json/);
  b.button("Commit and stop").click();
  await new Promise(setImmediate);
  const { to, ask, answer, comment: open } = b.calls.at(-1);
  assert.deepEqual([to, ask, answer, open.action, open.text], ["/api/answer", 2, "commit", "add", "and larger"]);
}
comment().catch((e) => { console.error(e); process.exit(1); });

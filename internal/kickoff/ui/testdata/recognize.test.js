"use strict";
// The user's own mockups, used as they are: the use cases the agent recognized,
// a route whose parts have no id, and what the page says when there are none.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const pages = () => ({
  "list.html": (add) => { add("button", { text: "Name", box: [0, 0, 50, 20] }); add("button", { id: "save", text: "Save", box: [0, 100, 80, 30] }); },
  "form.html": (add) => { add("button", { text: "Order", box: [0, 0, 50, 20] }); },
  "done.png": (add) => { add("img", { box: [0, 0, 500, 400] }); },
  "logo.png": () => {},
});
const prototype = ["list.html", "form.html", "done.png", "logo.png"].map((file, i) => ({ file, title: file, group: "General", start: i === 0 }));
const order = { title: "Place Order", route: [
  { screen: "list.html", clicks: [{ element: "", label: "Name" }, { element: "save", label: "Save" }] },
  { screen: "form.html", clicks: [{ element: "", label: "Quantity" }, { element: "", label: "Order" }] },
  { screen: "done.png", clicks: [{ element: "", label: "the button Close" }] },
] };
const found = { recognize: true, rest: ["logo.png"], routes: { actors: [{ name: "Customer", useCases: [order] }] } };
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, prototype, messages: [], mark: "1", chat: true, ...more });

function start(more) {
  const b = browser.open(pages());
  b.render(state(more));
  b.press = (text) => { const at = b.button(text); assert.ok(at, "no button " + text); at.click(); b.settle(); };
  b.words = () => b.document.querySelector("#tools p").textContent;
  b.yellow = () => b.document.querySelectorAll("#tools mark").map((e) => e.textContent);
  b.nav = () => b.document.querySelectorAll("#nav button").map((e) => e.textContent);
  b.click = (id) => { const el = b.prototype().root.querySelectorAll("*").find((e) => e.id === id); b.prototype().fire("click", { composedPath: () => [el] }); };
  return b;
}

{ // The use cases, the plain list, and the screens in no use case.
  const b = start(found);
  assert.deepEqual(b.nav(), ["Use cases", "Screens", "Place Order", "+ Add a use case", "logo.png", "Look for the use cases again"]);
  assert.deepEqual(b.document.querySelectorAll("#nav h2").map((e) => e.textContent), ["Customer", "In no use case"]);
  b.press("logo.png");
  assert.equal(b.prototype().file, "logo.png");
  assert.equal(b.button("logo.png").getAttribute("aria-current"), "page");
  b.press("Screens");
  assert.deepEqual(b.nav(), ["Use cases", "Screens", "list.html", "form.html", "done.png", "logo.png"]);
}

{ // A click on a part without an id, or on an image, is named without a mark.
  const b = start(found);
  b.press("Place Order");
  assert.equal(b.words(), "Next: click Name, then Save");
  assert.deepEqual(b.yellow(), ["Save"]);
  assert.equal(b.prototype().next(), "0,100", "the part with an id is marked");
  b.click("save");
  b.prototype().go("form.html");
  assert.equal(b.words(), "Next: click Quantity, then Order. If that does not open done.png, choose it above.");
  assert.deepEqual([b.yellow(), b.prototype().next()], [[], ""]);
  b.press("done.png"); // above the prototype
  assert.equal(b.prototype().file, "done.png");
  assert.equal(b.words(), "Next: click the button Close. That is the end of this use case.");
  assert.deepEqual([b.yellow(), b.prototype().next()], [[], ""]);
}

{ // While the agent looks, when it finds none, and trying again. The files are
  // the same all the time.
  const b = start({ status: "running", agent: "use-case-recognizer", started: 1, recognize: true });
  assert.match(b.document.querySelector("#nav p").textContent, /looks for the use cases/);
  assert.equal(b.button("Look for the use cases"), undefined);
  b.render(state({ version: 2, ask: 2, recognize: true, notRecognized: "the agent failed." }));
  assert.match(b.document.querySelector("#nav .warn").textContent, /No use cases were recognized.*the agent failed\./);
  assert.deepEqual(b.nav(), ["Try again", "list.html", "form.html", "done.png", "logo.png"]);
  assert.equal(b.button("Approve the full prototype").disabled, false, "it can't be approved");
  b.press("form.html");
  b.press("Try again");
  assert.deepEqual([b.calls.at(-1).to, b.calls.at(-1).answer, b.calls.at(-1).ask], ["/api/answer", "recognize", 2]);
  b.render(state({ version: 3, ask: 3, mark: "2", ...found }));
  assert.ok(b.button("Place Order"));
  assert.equal(b.prototype().file, "form.html", "the user's place is lost");
}

{ // Another search failed: the earlier list stays, with the reason.
  const b = start({ ...found, notRecognized: "the agent failed." });
  assert.match(b.document.querySelector("#nav .warn").textContent, /The last search for use cases failed.*The earlier list stays/);
  assert.ok(b.button("Place Order"));
  assert.ok(b.button("Try again"));
}

{ // A missing screen is a problem, and the agent that looks can solve it.
  const b = start({ ...found, routeProblems: ["Customer, \"Place Order\": the screen gone.png is missing."] });
  assert.match(b.document.querySelector("#nav .warn").textContent, /gone\.png is missing/);
  assert.equal(b.button("Ask the agent to fix it"), undefined);
  b.press("Look for the use cases again");
  assert.equal(b.calls.at(-1).answer, "recognize");
}

"use strict";
// The use cases of the prototype: the list, following a route click by click,
// leaving it, and what the page says when a route doesn't fit the prototype.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const pages = () => ({
  "index.html": (add) => { add("a", { text: "Start", box: [0, 0, 100, 20] }); },
  "books.html": (add) => { add("ul", { id: "list", text: "Dune", box: [0, 100, 200, 50] }); add("a", { id: "help", text: "Help", box: [0, 200, 50, 20] }); },
  "book.html": (add) => { add("input", { id: "count", box: [0, 60, 50, 20] }); add("button", { id: "order", text: "Order", box: [0, 100, 80, 30] }); },
  "done.html": (add) => { add("button", { id: "print", text: "Print", box: [0, 40, 80, 30] }); },
});
const titles = { "index.html": "Shop", "books.html": "Books", "book.html": "Book", "done.html": "Ordered" };
const prototype = Object.keys(titles).map((file, i) => ({ file, title: titles[file], group: "General", start: i === 0 }));
const order = { title: "Place Order", route: [
  { screen: "books.html?state=full", clicks: [{ element: "list", label: "a <b>book</b>" }] },
  { screen: "book.html", clicks: [{ element: "count", label: "Quantity" }, { element: "order", label: "Order" }] },
  { screen: "done.html", clicks: [{ element: "print", label: "Print" }] },
] };
const price = { title: "Change Price", route: [{ screen: "gone.html", clicks: [{ element: "x", label: "X" }] }, { screen: "book.html" }] };
const list = { actors: [{ name: "Customer", useCases: [order] }, { name: "Shop owner", useCases: [price] }] };
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, prototype, routes: list, messages: [], mark: "1", chat: true, ...more });

function start(more) {
  const b = browser.open(pages());
  b.render(state(more));
  b.press = (text) => { const found = b.button(text); assert.ok(found, "no button " + text); found.click(); b.settle(); };
  b.words = () => b.document.querySelector("#tools p").textContent;
  b.nav = () => b.document.querySelectorAll("#nav button").map((e) => e.textContent);
  b.path = () => (b.document.getElementById("path").hidden ? null : b.document.querySelectorAll("#path button").map((e) => (e.getAttribute("aria-current") ? "*" : "") + e.textContent));
  // A click of the user on an element of the prototype.
  b.click = (id) => { const el = b.prototype().root.querySelectorAll("*").find((e) => e.id === id); b.prototype().fire("click", { composedPath: () => [el] }); };
  b.notice = () => b.document.getElementById("notice").textContent;
  return b;
}

{ // The use cases per kind of user, or the plain list of screens.
  const b = start();
  assert.deepEqual(b.nav(), ["Use cases", "Screens", "Place Order", "+ Add a use case", "Change Price", "+ Add a use case"]);
  assert.deepEqual(b.document.querySelectorAll("#nav h2").map((e) => e.textContent), ["Customer", "Shop owner"]);
  assert.equal(b.path(), null);
  b.press("Screens");
  assert.deepEqual(b.nav(), ["Use cases", "Screens", "Shop", "Books", "Book", "Ordered"]);
  assert.equal(b.document.activeElement.textContent, "Screens", "the keyboard's place is lost");
  b.press("Books");
  assert.equal(b.prototype().file, "books.html");
  b.press("Use cases");
  assert.ok(b.button("Place Order"));
}

{ // Following a route to its end.
  const b = start();
  assert.equal(b.prototype().shade(), "block", "a click points at a part");
  b.press("Place Order");
  assert.equal(b.loads.at(-1), "/books.html?state=full");
  assert.equal(b.prototype().shade(), "none", "a click uses the prototype");
  assert.deepEqual(b.path(), ["*Books", "Book", "Ordered", "Leave the use case"]);
  assert.equal(b.words(), "Next: click a <b>book</b>");
  assert.equal(b.document.querySelector("#tools mark").textContent, "a <b>book</b>");
  assert.equal(b.document.getElementById("live").textContent, "Next: click a <b>book</b>");
  assert.equal(b.prototype().next(), "0,100");
  assert.equal(b.button("Place Order").getAttribute("aria-current"), "page");

  // The last click of a screen counts when the next one opens.
  b.click("list");
  assert.equal(b.words(), "Next: click a <b>book</b>");
  b.prototype().go("book.html?id=7");
  assert.deepEqual(b.path(), ["Books", "*Book", "Ordered", "Leave the use case"]);
  assert.equal(b.prototype().next(), "0,60");
  b.click("order"); // not the marked one
  assert.equal(b.words(), "Next: click Quantity");
  b.click("count");
  assert.equal(b.words(), "Next: click Order");
  assert.equal(b.prototype().next(), "0,100");

  // While the user points, nothing is marked.
  b.press("Point at it");
  assert.equal(b.prototype().next(), "");
  assert.match(b.words(), /Click a part to talk about it/);
  b.press("Try it");
  assert.equal(b.prototype().next(), "0,100");

  b.click("order");
  b.prototype().go("done.html");
  assert.equal(b.words(), "Next: click Print");
  b.click("print");
  assert.equal(b.words(), "That is the whole use case. Is anything missing?");
  assert.equal(b.prototype().next(), "");
  b.prototype().go("books.html"); // where the last click may lead
  assert.equal(b.words(), "That is the whole use case. Is anything missing?");

  // Again from one of its screens.
  b.press("Book");
  assert.equal(b.words(), "Next: click Quantity");
}

{ // Leaving the route, and going back to it.
  const b = start();
  b.press("Place Order");
  b.prototype().go("index.html");
  assert.equal(b.words(), "You left this use case. Click one of its screens to go back.");
  assert.equal(b.prototype().next(), "");
  b.press("Books");
  assert.equal(b.prototype().file, "books.html");
  assert.equal(b.words(), "Next: click a <b>book</b>");
  b.press("Screens"); // the plain list has no route
  assert.deepEqual([b.path(), b.prototype().next(), b.words()], [null, "", "Click through it as a real user would."]);
  b.press("Use cases");
  assert.equal(b.words(), "Next: click a <b>book</b>");
  b.press("Leave the use case");
  assert.deepEqual([b.path(), b.prototype().next(), b.words()], [null, "", "Click through it as a real user would."]);
  assert.equal(b.button("Place Order").getAttribute("aria-current"), null);
}

{ // The route stays where it was when the agent changed something else, and
  // follows the new list otherwise.
  const b = start();
  b.press("Place Order");
  b.prototype().go("book.html");
  b.click("count");
  b.render(state({ version: 2, mark: "2" }));
  assert.equal(b.words(), "Next: click Order");
  const shorter = { ...order, route: [order.route[0], { screen: "book.html", clicks: [{ element: "order", label: "Buy" }] }, order.route[2]] };
  b.render(state({ version: 3, mark: "3", routes: { actors: [{ name: "Customer", useCases: [shorter] }] } }));
  assert.equal(b.words(), "Next: click Buy");
  b.render(state({ version: 4, mark: "4", routes: { actors: [{ name: "Customer", useCases: [price] }] } }));
  assert.equal(b.path(), null);
  assert.match(b.notice(), /The use case Place Order is gone after the update/);
}

{ // "Add a use case" starts a message, after what is typed already.
  const b = start(), draft = b.document.getElementById("draft");
  draft.value = "bigger titles";
  b.document.querySelectorAll("#nav .add")[1].click();
  assert.equal(draft.value, "bigger titles\nAdd a use case for the Shop owner: ");
  assert.equal(b.document.activeElement, draft);
  assert.equal(b.calls.length, 0, "it was sent");
}

{ // What is wrong is shown, and a missing screen is named.
  const b = start({ routeProblems: ["Shop owner, \"Change Price\": the screen gone.html is missing."] });
  assert.match(b.document.querySelector("#nav .warn").textContent, /the screen gone\.html is missing/);
  b.press("Change Price");
  assert.match(b.notice(), /The screen gone\.html of this use case is missing/);
  assert.deepEqual(b.path(), ["gone.html (missing)", "Book", "Leave the use case"]);
  b.press("Book");
  assert.equal(b.prototype().file, "book.html");
  b.press("Ask the agent to fix it");
  assert.match(b.document.getElementById("draft").value, /Fix the routes/);
}

{ // Prototype without a list, such as the user's own: the plain list of screens.
  const b = start({ routes: undefined });
  assert.deepEqual(b.nav(), ["Shop", "Books", "Book", "Ordered"]);
  assert.match(b.document.querySelector("#nav p").textContent, /without a list of use cases/);
}

{ // A prototype's own script can't go on in the route with another element.
  const b = start();
  b.press("Place Order");
  b.prototype().go("book.html");
  b.prototype().say({ type: "next", page: "/book.html", element: "order" });
  b.prototype().say({ type: "next", page: "/done.html", element: "count" });
  assert.equal(b.words(), "Next: click Quantity");
}

{ // In a modal dialog the mark lies over the dialog, and nothing behind the
  // dialog is marked. The words stay, also in a browser that can't draw it.
  for (const broken of [false, true]) {
    const b = start();
    b.press("Place Order");
    b.prototype().go("book.html");
    const m = b.prototype(), parts = m.root.children[0].children;
    if (broken) m.root.children.at(-1).showPopover = () => { throw new Error("no popovers"); };
    assert.equal(m.raised, undefined);
    const dialog = m.add("dialog", { id: "sure", box: [0, 0, 300, 300] });
    dialog.modal = true;
    m.changed();
    b.settle();
    assert.equal(m.next(), "", "a part behind the dialog is marked");
    assert.equal(b.words(), "Next: click Quantity");
    dialog.append(parts.find((el) => el.id === "count"));
    m.changed();
    b.settle();
    assert.equal(m.next(), "0,60");
    assert.equal(m.raised, broken ? undefined : 1, "the marks are raised once per dialog");
    dialog.modal = false;
    m.changed();
    b.settle();
    dialog.modal = true;
    m.changed();
    b.settle();
    assert.equal(m.raised, broken ? undefined : 2);
  }
}

"use strict";
// How far each use case is, in the navigation at the prototype and at the
// diagram, also at an opened step.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const use = (title) => ({ title, route: [{ screen: "index.html" }] });
const prototype = { phase: "prototype", mark: "m1", prototype: [{ file: "index.html", title: "Home", group: "General", start: true }],
  routes: { actors: [{ name: "Customer", useCases: [use("place  order"), use("Pay"), use("Log In"), use("Send Gift"), use("Track Order")] }, { name: "Owner", useCases: [use("Log In"), use("Change Price")] }] } };
const diagram = { phase: "use-case-diagram", mark: "d1", docs: [{ path: "docs/use-cases/use-cases.md", text: "" }], prototype: null,
  pages: [{ name: "Shop", useCases: ["UC-001", "UC-002", "UC-003", "UC-004", "UC-005", "UC-006"], text: "## Shop\n\n```mermaid\nflowchart LR\n  subgraph s [Shop]\n    a([UC-001 Place Order])\n    b([UC-002 Pay])\n    c([UC-003 Log In])\n    d([UC-004 Change Price])\n    e([UC-005 Track Order])\n    f([UC-006 Track Order])\n  end\n```" }] };
const useCases = [
  { id: "UC-001", titles: ["Place Order"], state: "done" }, { id: "UC-002", titles: ["Pay"], state: "building" }, { id: "UC-003", titles: ["Log In"], state: "stories" },
  { id: "UC-004", titles: ["Change Price"], state: "none" }, { id: "UC-005", titles: ["Track Order"], state: "done" }, { id: "UC-006", titles: ["Track Order"] },
];
const settled = () => new Promise((done) => setTimeout(done, 0));

function open(at, more) {
  const b = browser.open({ "index.html": () => {} });
  browser.reply = undefined;
  const state = (extra) => ({ version: 1, ask: 1, status: "waiting", chat: true, reopen: true, log: [], messages: [], prototypeUrl: browser.prototype,
    steps: ["prototype", "use-case-diagram"].map((phase) => ({ phase, title: phase, status: phase === at.phase ? "waiting" : "done" })), ...at, ...extra });
  b.text = (id) => b.document.getElementById(id).textContent;
  b.uses = () => b.document.querySelectorAll("#nav button").map((e) => e.textContent).filter((t) => !/^\+|^Use cases$|^Screens$|^Shop$/.test(t));
  b.draw = (extra) => { b.render(state(extra)); b.settle(); };
  b.draw(more);
  return b;
}
const atPrototype = ["place  order, Done", "Pay, Building", "Log In", "Send Gift", "Track Order", "Log In", "Change Price, No stories yet"];
const atDiagram = ["Place Order, Done", "Pay, Building", "Log In, Stories", "Change Price, No stories yet", "Track Order, Done", "Track Order"];

(async () => {
  { // At the prototype. A title that is on one side more than once, or not on the other, gets no state.
    const b = open(prototype, { useCases });
    assert.deepEqual(b.uses(), atPrototype);
    assert.match(b.text("nav"), /^Use casesScreens2 of 6 use cases doneCustomer/);
    assert.doesNotMatch(b.text("path"), /Built/);
    b.button("place  order, Done").click();
    b.settle();
    assert.match(b.text("path"), /Built\. This prototype was the plan; the real product may look different by now\./);
    b.button("Pay, Building").click();
    b.settle();
    assert.doesNotMatch(b.text("path"), /Built/);
    b.button("Screens").click();
    assert.doesNotMatch(b.text("nav"), /Done|done/);
  }

  { // At the diagram, and with the prototype opened from there.
    const b = open(diagram, { useCases, useCasesUnclear: ["The state of UC-006 can't be told: x."] });
    assert.deepEqual(b.uses(), atDiagram);
    assert.match(b.text("nav"), /^2 of 6 use cases doneThe state of UC-006 can't be told: x\.Diagram by area/);
    assert.match(b.document.querySelector("#nav .badge").title, /The prototype was the plan/);
    browser.reply = { status: 200, ok: true, json: async () => prototype };
    b.document.querySelectorAll("#steps button")[0].click();
    await settled();
    await settled();
    b.settle();
    assert.deepEqual(b.uses(), atPrototype);
  }

  { // The state is about the last version, and a use case that was finished once stays counted.
    const versions = [{ ...useCases[0], version: 1 }, { ...useCases[1], version: 2, finished: 1 }, { ...useCases[2], version: 2 }, ...useCases.slice(3)], b = open(diagram, { useCases: versions });
    assert.deepEqual(b.uses().slice(0, 4), ["Place Order, V1 done", "Pay, V2 building", "Log In, V2 stories", "Change Price, No stories yet"]);
    assert.match(b.text("nav"), /^3 of 6 use cases done/);
    const titles = b.document.querySelectorAll("#nav .badge").map((e) => e.title);
    assert.match(titles[0], /^Version 1: Every story is done/);
    assert.equal(titles[1], "Version 2, after V1 was finished: It is being built.");
    assert.equal(titles[2], "Version 2: Its stories are written, none is started.", "V1 was closed without being built");
    const plan = open(prototype, { useCases: [versions[0], versions[1], ...useCases.slice(2, 3), { ...useCases[3], state: "building", version: 2 }] });
    plan.button("Pay, V2 building").click();
    plan.settle();
    assert.match(plan.text("path"), /Built\. This prototype was the plan/);
    plan.button("Change Price, V2 building").click();
    plan.settle();
    assert.doesNotMatch(plan.text("path"), /Built/);
  }

  for (const at of [prototype, diagram]) { // No use case has a story: no states and no count, until one has.
    const none = useCases.map(({ id, titles }) => ({ id, titles, state: "none" })), b = open(at), plain = b.uses();
    b.draw({ version: 2, useCases: none });
    assert.deepEqual(b.uses(), plain);
    assert.equal(b.document.querySelector("#nav .badge"), null);
    assert.doesNotMatch(b.text("nav"), /use cases done|stories/i);

    b.draw({ version: 3, useCases: [...none.slice(0, 5), useCases[5]], useCasesUnclear: ["The state of UC-006 can't be told: x."] });
    assert.deepEqual(b.uses(), plain);
    assert.match(b.text("nav"), /The state of UC-006 can't be told: x\./);
    assert.doesNotMatch(b.text("nav"), /use cases done/);

    b.draw({ version: 4, useCases: none, useCasesUnread: "gh issue list: no network" });
    assert.deepEqual(b.uses(), plain);
    assert.match(b.text("nav"), /The story tickets could not be read.*no network/s);

    b.draw({ version: 5, useCases: [none[0], { ...none[1], state: "stories" }, ...none.slice(2)] });
    assert.ok(b.uses().includes("Pay, Stories") && b.uses().includes("Change Price, No stories yet"));
    assert.match(b.text("nav"), /0 of 6 use cases done/);
  }

  for (const at of [prototype, diagram]) { // The tickets arrive, and then can't be read any more.
    const b = open(at), plain = b.uses();
    assert.ok(!plain.some((t) => /,/.test(t)));
    assert.doesNotMatch(b.text("nav"), /done|tickets/);
    const pay = b.button("Pay");
    pay.click();
    pay.focus();
    b.settle();
    b.draw({ version: 2, useCases });
    assert.deepEqual(b.uses(), at === prototype ? atPrototype : atDiagram);
    assert.equal(b.document.activeElement.textContent, "Pay, Building", "the keyboard's place is lost");
    assert.ok(b.document.activeElement.getAttribute("aria-current"), "the chosen use case is no longer marked");
    b.draw({ version: 3, useCasesUnread: "gh issue list: no network" });
    assert.match(b.text("nav"), /The story tickets could not be read.*no network/s);
    assert.deepEqual(b.uses(), plain);
  }
})().catch((e) => { console.error(e); process.exit(1); });

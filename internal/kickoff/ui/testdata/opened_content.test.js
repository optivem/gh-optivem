"use strict";
// An opened step shows its own use cases, areas and agent steps, and nothing of
// the step kickoff is at.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const contents = {
  prototype: { phase: "prototype", mark: "m1", prototype: [{ file: "index.html", title: "Home", group: "General", start: true }],
    routes: { actors: [{ name: "Customer", useCases: [{ title: "Place Order", route: [{ screen: "index.html" }] }] }] }, routeProblems: ["The screen gone.html is missing."],
    agentSteps: [{ name: "Draw", state: "completed" }, { name: "Check", state: "in_progress" }], ended: "stopped", took: 65000 },
  "use-case-diagram": { phase: "use-case-diagram", mark: "d1", docs: [{ path: "docs/use-cases/use-cases.md", text: "" }], problems: ["UC-009 is in no area"],
    pages: [{ name: "Shopping", useCases: ["UC-001"], text: "## Shopping\n\n```mermaid\nflowchart LR\n  subgraph s [Shop]\n    a([UC-001 Place Order])\n  end\n```" }],
    ended: "done", took: 5000 },
};
const phases = ["prototype", "use-case-diagram"];
const settled = () => new Promise((done) => setTimeout(done, 0));

(async () => {
  for (const [at, other] of [[1, 0], [0, 1]]) {
    const b = browser.open({ "index.html": () => {} });
    const text = (id) => b.document.getElementById(id).textContent;
    browser.reply = undefined;
    b.render({ version: 1, ask: 1, status: "waiting", chat: true, reopen: true, commits: true, log: [], messages: [], prototypeUrl: browser.prototype, prototype: null,
      steps: phases.map((phase, i) => ({ phase, title: phase, status: i === at ? "waiting" : "done" })), ...contents[phases[at]] });
    const prototype = () => {
      assert.match(text("nav"), /don't fit the prototype.*gone\.html.*Customer.*Place Order/s);
      assert.doesNotMatch(text("nav") + text("stage"), /Shopping|UC-009/);
      assert.match(text("work"), /Stopped at step 2 of 2.*1:05.*Check/s);
    };
    const diagram = () => {
      assert.match(text("nav"), /Shopping.*Place Order/s);
      assert.match(text("stage"), /UC-009 is in no area.*UC-001 Place Order/s);
      assert.doesNotMatch(text("nav"), /Customer|gone\.html/);
      assert.match(text("work"), /The agent worked.*0:05/s);
      assert.doesNotMatch(text("work"), /Check|step/);
    };
    const shows = [prototype, diagram];
    shows[at]();
    browser.reply = { status: 200, ok: true, json: async () => contents[phases[other]] };
    b.document.querySelectorAll("#steps button")[other].click();
    await settled();
    await settled();
    b.settle();
    shows[other]();
    b.document.querySelectorAll("#steps button")[at].click();
    b.settle();
    shows[at]();
  }
})().catch((e) => { console.error(e); process.exit(1); });

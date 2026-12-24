"use strict";
// The agent's steps and the time it spent, while it works and after its run.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const b = browser.open({ "index.html": () => {} }), $ = (id) => b.document.getElementById(id);
let version = 0;
const state = (more) => ({ version: ++version, ask: 1, status: "waiting", phase: "prototype", steps: [], log: [], prototypeUrl: browser.prototype, mark: "1", chat: true, commits: true, messages: [],
  project: "shop", branch: "main", prototype: [{ file: "index.html", title: "Home", group: "General", start: true }], ...more });
const running = (more) => state({ status: "running", agent: "ux-prototyper", started: Date.now() - 65000, ...more });
const named = (...states) => states.map((how, i) => ({ name: "<b>part</b> " + (i + 1), state: how }));
const items = () => $("work").querySelectorAll("li").map((li) => `${li.className} ${li.textContent}`);
const bar = () => $("work").querySelector("progress");
const neverRemaining = () => assert.doesNotMatch($("work").textContent, /remain|left|about|minutes/i);

// The first run of each step, so there is nothing to look at yet.
for (const more of [{ prototype: null }, { prototype: null, phase: "use-case-diagram" }, {}]) {
  b.render(running(more));
  assert.match($("work").textContent, /^The agent is working1:0\d$/);
  assert.equal(bar(), null, "a bar without steps");
  neverRemaining();

  b.render(running({ ...more, agentSteps: named("completed", "in_progress", "pending", "pending") }));
  assert.match($("work").textContent, /^Step 2 of 41:0\d/);
  assert.deepEqual([bar().max, bar().value, bar().getAttribute("aria-label")], [4, 1, "Steps done"]);
  assert.deepEqual(items(), ["ok <b>part</b> 1 (done)", "now <b>part</b> 2 (now)", "todo <b>part</b> 3", "todo <b>part</b> 4"]);
  assert.equal($("live").textContent, "Step 2 of 4");
  neverRemaining();
}

// A change of the steps is drawn, and the last step stays the last.
b.render(running({ agentSteps: named("completed", "completed") }));
assert.match($("work").textContent, /^Step 2 of 2/);
assert.equal(bar().value, 2);

// After the run.
const ended = { took: 74000, agentSteps: named("completed", "in_progress", "pending") };
b.render(state({ ...ended, ended: "done" }));
assert.equal($("work").textContent, "3 steps1:14");
b.render(state({ took: 74000, ended: "done" }));
assert.equal($("work").textContent, "The agent worked1:14");
b.render(state({ ...ended, ended: "stopped" }));
assert.match($("work").textContent, /^Stopped at step 2 of 31:14/);
assert.deepEqual([bar(), items()[1]], [null, "todo <b>part</b> 2"]);
b.render(state({ ...ended, ended: "stopped", status: "failed", halted: true, error: "x" }));
assert.match($("work").textContent, /^Stopped at step 2 of 31:14.*You stopped the agent/);
b.render(state({ ...ended, ended: "failed", status: "failed", error: "no network" }));
assert.match($("work").textContent, /^Stopped at step 2 of 31:14.*The agent failed.*no network/);
b.render(state({ took: 5000, ended: "failed", status: "failed", error: "no network" }));
assert.match($("work").textContent, /^Stopped0:05The agent failed/);

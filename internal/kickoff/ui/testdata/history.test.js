"use strict";
// The history of a step, opened by clicking the step.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const page = browser.open({ "index.html": () => {} });
const { document } = page;
const $ = (id) => document.getElementById(id);

const entry = (phase, text, error) => ({ phase, at: 1000, text, error });
const state = (log) => ({
  version: log.length, ask: 1, status: "waiting", phase: "prototype", commits: true, files: ["docs/prototype/index.html"], log,
  prototypeUrl: browser.prototype, messages: [], mark: "1", chat: true, prototype: [{ file: "index.html", title: "Home", group: "General", start: true }],
  steps: [
    { phase: "description", title: "Description", status: "done" },
    { phase: "prototype", title: "Full prototype", status: "waiting" },
    { phase: "use-case-diagram", title: "Use case diagram", status: "done", approvedBy: "tester", approvedAt: "2026-05-04T10:00:00Z" },
    { phase: "later", title: "Later", status: "todo" },
  ],
});
const { render } = page;
const log = [entry("description", "Wrote docs/product.md."), entry("prototype", "Running <b>it</b>"), entry("prototype", "no network", true), entry("", "Belongs to no step.")];
render(state(log));

const steps = () => document.querySelectorAll("#steps button");
const open = () => steps().map((s) => s.getAttribute("aria-expanded")).join(" ");
const statuses = () => $("steps").children.map((s) => s.className).join(" ");
const box = $("draft"), frame = document.querySelector("iframe");
box.value = "typed";
box.oninput();
const untouched = (when) => {
  assert.equal($("draft"), box, when + ": the text box was made again");
  assert.equal(box.value, "typed", when);
  assert.equal(document.querySelector("iframe"), frame, when + ": the prototype was loaded again");
  assert.equal(statuses(), "done waiting done todo", when);
};

// Closed at first. A step is a real button, so Enter and Space click it.
assert.equal($("history").hidden, true);
assert.equal(open(), "false false false false");
for (const s of steps()) {
  assert.equal(s.type, "button");
  assert.equal(s.getAttribute("aria-controls"), "history");
  assert.equal(s.getAttribute("tabindex"), null);
}

// A click opens the step's own history, as plain text and in order.
steps()[1].focus();
steps()[1].click();
assert.equal($("history").hidden, false);
assert.equal(open(), "false true false false");
assert.deepEqual($("history").querySelectorAll("pre").map((p) => p.textContent), ["Running <b>it</b>", "no network"]);
assert.equal($("history").querySelectorAll(".error").length, 1);
untouched("opened");

// It stays open, with the focus, while kickoff says more.
const button = steps()[1];
render(state([...log, entry("prototype", "The agent finished.")]));
assert.equal(document.activeElement, button, "a new state took the focus");
assert.equal($("history").querySelectorAll("pre").length, 3);
untouched("new state");

// A second click closes it.
steps()[1].click();
assert.equal($("history").hidden, true);
assert.equal(open(), "false false false false");

// Esc closes it and gives the focus back to the step; alone it does nothing.
steps()[1].click();
box.focus();
page.key("a");
assert.equal($("history").hidden, false, "only Esc closes it");
page.key("Escape");
assert.equal($("history").hidden, true);
assert.equal(document.activeElement, steps()[1]);
box.focus();
page.key("Escape");
assert.equal(document.activeElement, box, "Esc with nothing open moved the focus");

// A step without a history says so, and who approved it in an earlier run. That
// another step is opened first is in opened.test.js.
page.run("showHistory")("use-case-diagram");
assert.equal(open(), "false false true false");
assert.match($("history").textContent, /Approved in an earlier run by tester, .*2026/);
assert.match($("history").textContent, /Nothing happened in this step in this run/);
page.run("showHistory")("later");
assert.match($("history").textContent, /Nothing happened in this step in this run\.$/);
untouched("other steps");
page.run("showHistory")("");

// Esc in the prototype reaches the page too, and closes an open history. The
// prototype still gets the key, for its own dialogs.
const prototype = page.prototype();
steps()[1].click();
frame.focus();
assert.equal(prototype.fire("keydown", { key: "a" }), true);
assert.equal($("history").hidden, false, "only Esc closes it from the prototype");
assert.equal(prototype.fire("keydown", { key: "Escape" }), true, "the prototype did not get its Esc");
assert.equal($("history").hidden, true, "Esc in the prototype");
assert.equal(document.activeElement, steps()[1]);
frame.focus();
prototype.fire("keydown", { key: "Escape" });
assert.equal(document.activeElement, frame, "Esc in the prototype with nothing open moved the focus");
assert.deepEqual(page.calls, [], "a prototype's Esc sent something");
untouched("Esc in the prototype");

// What belongs to no step is on the page.
assert.equal($("general").hidden, false);
assert.equal($("general").textContent, "Belongs to no step.");
render(state(log.slice(0, 3)));
assert.equal($("general").hidden, true);

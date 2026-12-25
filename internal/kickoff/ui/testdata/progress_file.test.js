"use strict";
// A failure because gh-optivem-progress.yaml can't be used, and any other one.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const reasons = {
  "an unknown entry": '"mockup" is not an approval phase (valid: system-context, prototype, use-case-diagram)',
  "a file that can't be parsed": "yaml: line 1: did not find expected node content",
};
const state = (extra) => ({ version: 1, ask: 1, status: "failed", log: [], messages: [], steps: [], prototype: null, prototypeUrl: browser.prototype, ...extra });

for (const [name, reason] of Object.entries(reasons)) {
  const error = `gh-optivem-progress.yaml doesn't fit this version of gh optivem: ${reason}. Correct the file, or remove it to approve the steps again.`;
  for (const [where, extra] of [["stage", {}], ["work", { chat: true, phase: "prototype" }], ["work", { chat: true, phase: "prototype", halted: true }]]) {
    const b = browser.open({});
    b.render(state({ error, badProgress: true, ...extra }));
    const text = b.document.getElementById(where).textContent;
    assert.ok(text.includes(error), `${name}: ${text}`);
    assert.match(text, /The progress file can't be used.*"Try again" helps only after the file is changed\./, name);
    assert.doesNotMatch(text, /Every step you approved is kept|Something went wrong|The agent failed/, name);
    assert.ok(b.button("Try again"), name);
  }
}

const b = browser.open({});
b.render(state({ error: "no network" }));
assert.match(b.document.getElementById("stage").textContent, /^Something went wrongno networkEvery step you approved is kept\.Try again/);

"use strict";
// Opening another step from the top of the page, and changing an approved one.
const assert = require("node:assert/strict");
const browser = require("./browser.js");

const pages = { "index.html": (add) => { add("p", { text: "Hello", box: [0, 0, 100, 20] }); } };
const contents = {
  description: { phase: "description", mark: "A shop.\n", docs: [{ path: "docs/product.md", text: "A shop.\n" }] },
  prototype: { phase: "prototype", mark: "m1", prototype: [{ file: "index.html", title: "Home", group: "General", start: true }] },
  "use-case-diagram": { phase: "use-case-diagram", mark: "d1", docs: [{ path: "docs/use-cases/use-cases.md", text: "# Use cases\n" }], pages: [{ text: "# Use cases\n" }] },
};
const titles = { description: "Description", "use-case-diagram": "Use case diagram", prototype: "Full prototype" };
const steps = (...statuses) => Object.keys(titles).map((phase, i) => ({ phase, title: titles[phase], status: statuses[i] }));
const finished = (more) => ({ version: 1, ask: 1, status: "done", reopen: true, commits: true, steps: steps("done", "done", "done"), log: [], messages: [],
  prototypeUrl: browser.prototype, prototype: null, next: { text: "The next one:", command: "gh optivem use-case UC-001" }, ...more });
const atPrototype = (more) => finished({ status: "waiting", chat: true, phase: "prototype", steps: steps("done", "done", "waiting"), next: null,
  prototype: contents.prototype.prototype, mark: "m1", files: ["docs/prototype/index.html"], ...more });
const settled = () => new Promise((done) => setTimeout(done, 0));

function open(state) {
  const b = browser.open(pages);
  const $ = b.document.getElementById.bind(b.document);
  browser.reply = undefined;
  b.render(state);
  const click = async (step) => {
    browser.reply = { status: 200, ok: true, json: async () => contents[step] };
    b.document.querySelectorAll("#steps button")[Object.keys(titles).indexOf(step)].click();
    await settled();
    await settled();
    b.settle();
    browser.reply = undefined;
  };
  const type = (text) => { const box = $("draft"); box.value = text; box.oninput(); };
  const confirm = async () => { $("ask").querySelectorAll("button").at(-1).click(); await settled(); b.settle(); };
  const menu = (name) => $("menu").querySelectorAll("button").find((e) => e.textContent.startsWith(name));
  const shown = () => b.document.querySelectorAll("#steps button").findIndex((s) => s.getAttribute("aria-current") === "step");
  return { ...b, $, click, type, confirm, menu, shown };
}

(async () => {
  { // With everything approved every step opens, and looking sends nothing.
    const b = open(finished());
    assert.match(b.$("stage").textContent, /All steps are done.*Open a step.*gh optivem use-case UC-001/s);
    assert.equal(b.shown(), -1);
    await b.click("prototype");
    assert.equal(b.shown(), 2);
    assert.ok(b.document.querySelector("iframe"));
    assert.match(b.$("approve").textContent, /✓ Approved.*Back to the overview/);
    await b.click("use-case-diagram");
    assert.match(b.$("stage").textContent, /Use cases/);
    await b.click("description");
    assert.equal(b.$("text").value, "A shop.\n");
    assert.deepEqual(b.calls.map((c) => c.to), ["prototype", "use-case-diagram", "description"].map((s) => "/api/step?phase=" + s));

    // A click on the open step shows its history; another step closes it.
    await b.click("description");
    assert.equal(b.$("history").hidden, false);
    assert.equal(b.calls.length, 3);
    await b.click("prototype");
    assert.equal(b.$("history").hidden, true);
    b.button("Back to the overview").click();
    assert.match(b.$("stage").textContent, /All steps are done/);
  }

  { // A change of an approved step first says what has to be approved again.
    const b = open(finished());
    await b.click("use-case-diagram");
    assert.match(b.$("hint").textContent, /Sending a change reopens the use case diagram and the full prototype for approval/);
    b.type("add the bank");
    b.$("send").click();
    assert.equal(b.$("ask").open, true);
    assert.match(b.$("ask").textContent, /The use case diagram and the full prototype have to be approved again.*does not change the full prototype by itself/);
    assert.equal(b.calls.length, 1, "sent before the answer");
    b.$("ask").querySelectorAll("button").find((e) => e.textContent === "Go back").click();
    assert.equal(b.$("draft").value, "add the bank");
    b.$("send").click();
    await b.confirm();
    const { ask, answer, step, mark, message } = b.calls[1];
    assert.deepEqual([b.calls[1].to, ask, answer, step, mark, message.text], ["/api/answer", 1, "reopen", "use-case-diagram", "d1", "add the bank"]);
    assert.equal(b.$("draft").value, "");
    // The server is at that step now, so it is no longer only opened.
    b.render(finished({ version: 2, status: "running", phase: "use-case-diagram", agent: "use-case-diagram-writer", chat: true, reopen: false, docs: contents["use-case-diagram"].docs, pages: contents["use-case-diagram"].pages, mark: "d1", steps: steps("done", "running", "todo") }));
    assert.doesNotMatch(b.$("approve").textContent, /Back to|Go to/);
    assert.equal(b.button("Approve the use case diagram").disabled, true);
  }

  { // The prototype alone.
    const b = open(finished());
    await b.click("prototype");
    b.type("blue");
    b.$("send").click();
    assert.match(b.$("ask").textContent, /The full prototype has to be approved again\./);
    await b.confirm();
    assert.deepEqual([b.calls[1].step, b.calls[1].message.page], ["prototype", "index.html"]);
  }

  { // Without a full prototype it is no step, and the menu offers to add it.
    const b = open(finished({ steps: steps("done", "done", "done").slice(0, 2) }));
    assert.equal(b.menu("Start the prototype again"), undefined);
    b.menu("Add a full prototype").click();
    await settled();
    assert.equal(b.calls[0].answer, "start-over");
    await b.click("use-case-diagram");
    b.type("add the bank");
    b.$("send").click();
    assert.match(b.$("ask").textContent, /The use case diagram has to be approved again\. You are asked again whether to make a full prototype/);
  }

  { // The question whether to make it.
    const b = open(finished({ status: "waiting", reopen: false, phase: "prototype", next: null, question: "Make a full prototype?",
      steps: [...steps("done", "done").slice(0, 2), { phase: "prototype", title: "Full prototype", status: "waiting", leftOut: true }] }));
    assert.match(b.$("stage").textContent, /^Full prototypeMake a full prototype\?/);
    b.button("No").click();
    await settled();
    assert.equal(b.calls[0].answer, "no");
  }

  { // The description is changed in the middle.
    const b = open(finished());
    await b.click("description");
    assert.equal(b.$("compose").hidden, true);
    b.button("Change the description").click();
    assert.match(b.$("notice").textContent, /Change the text first/);
    b.$("text").value = "A better shop.";
    b.$("text").oninput();
    b.button("Change the description").click();
    assert.match(b.$("ask").textContent, /The description, the use case diagram and the full prototype have to be approved again/);
    await b.confirm();
    assert.deepEqual([b.calls[1].answer, b.calls[1].step, b.calls[1].mark, b.calls[1].text], ["reopen", "description", "A shop.\n", "A better shop."]);
  }

  { // At a review: the earlier steps open, and what is typed there stays.
    const b = open(atPrototype());
    b.type("blue");
    await b.click("use-case-diagram");
    assert.equal(b.$("draft").value, "");
    b.type("add the bank");
    b.$("send").click();
    assert.match(b.$("ask").textContent, /The use case diagram has to be approved again/);
    b.$("ask").close();
    // The menu is about the step kickoff is at, not the opened one.
    b.menu("Commit and stop").click();
    assert.equal(b.shown(), 2);
    assert.equal(b.$("draft").value, "blue");
    b.$("ask").close();
    await b.click("use-case-diagram");
    assert.equal(b.$("draft").value, "add the bank");
    b.button("Go to the full prototype").click();
    assert.equal(b.$("draft").value, "blue");
    assert.ok(b.button("Approve the full prototype"));
  }

  { // While an agent works a step is only looked at. Its files are read again after it.
    const b = open(atPrototype({ status: "running", agent: "ux-prototyper", started: 1, reopen: false, steps: steps("done", "done", "running") }));
    await b.click("use-case-diagram");
    assert.equal(b.$("compose").hidden, true);
    assert.match(b.$("approve").textContent, /when the agent is done/);
    assert.match(b.$("status").textContent, /Agent: working/);
    await b.click("description");
    assert.equal(b.$("text").readOnly, true);
    const before = b.calls.length;
    browser.reply = { status: 200, ok: true, json: async () => contents.description };
    b.render(atPrototype({ version: 2, ask: 2 }));
    await settled();
    assert.equal(b.calls.length, before + 1);
    assert.equal(b.shown(), 0);
    assert.equal(b.$("text").readOnly, false);
  }

  { // A step without content says so, and the page stays where it is.
    const b = open(atPrototype({ phase: "use-case-diagram", prototype: null, docs: contents["use-case-diagram"].docs, mark: "d1", steps: steps("done", "waiting", "todo") }));
    browser.reply = { status: 404, ok: false, json: async () => ({ error: "there is nothing to look at yet in this step" }) };
    b.document.querySelectorAll("#steps button")[2].click();
    await settled();
    await settled();
    assert.match(b.$("notice").textContent, /nothing to look at yet/);
    assert.equal(b.shown(), 1);
  }

  { // Redo everything, and closing, from the menu.
    const b = open(finished());
    b.menu("Redo everything").click();
    await settled();
    assert.equal(b.calls[0].answer, "redo-everything");
    b.render(finished({ version: 2, ask: 2, status: "waiting", phase: "description", startOver: true, everything: true, question: "Delete these files (2)?", notes: "  docs/prototype/index.html" }));
    assert.match(b.$("stage").textContent, /Redo everything.*docs\/prototype\/index\.html.*Delete these files/s);
    assert.ok(b.button("Go back, change nothing"));
    b.render(finished({ version: 3, ask: 3 }));
    b.menu("Close kickoff").click();
    await settled();
    assert.equal(b.calls[1].answer, "stop");
    b.render(finished({ version: 4, status: "stopped", closed: true, reopen: false }));
    assert.match(b.$("stage").textContent, /Kickoff is closed.*gh optivem kickoff$/s);
    assert.equal(b.$("menu").hidden, true);
  }

  { // The description that was opened again is approved as it is.
    const b = open(finished({ status: "waiting", reopen: false, phase: "description", steps: steps("waiting", "todo", "todo"), docs: contents.description.docs, mark: "A shop.\n" }));
    b.button("Approve the description").click();
    assert.match(b.$("ask").textContent, /Nothing is committed, because the last commit has it/);
  }
})().catch((e) => { console.error(e); process.exit(1); });

"use strict";
// The description: four questions in fields, or one text.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const settled = () => new Promise((done) => setTimeout(done, 0));

const fields = { name: "Page Turner", what: "Sells books.", users: [{ name: "Customer", goal: "finds a book" }], outOfScope: "" };
const text = "# Page Turner\n";
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "description", commits: true, steps: [{ phase: "description", title: "Description", status: "waiting" }], log: [], messages: [], prototypeUrl: browser.prototype, ...more });
const open = (first) => {
  const b = browser.open({ "index.html": () => {} });
  b.$ = (id) => b.document.getElementById(id);
  b.inputs = () => b.document.querySelectorAll("#users input");
  b.type = (el, value) => { el.value = value; el.oninput(); };
  b.render(first);
  return b;
};

(async () => {
  { // No description yet: the name is filled in, and users are added in rows.
    const b = open(state({ describe: true, fields: { name: "page-turner", what: "", users: null, outOfScope: "" } }));
    assert.equal(b.$("field-name").value, "page-turner");
    const shown = b.$("stage").textContent;
    for (const q of ["Product name (required)", "What is it, and what problem does it solve? (required)", "Who uses it, and what do they want to achieve? (at least one; an informal goal, not a use case)", "What is out of scope? (optional)"]) assert.ok(shown.includes(q), q);
    b.type(b.$("field-what"), "Sells books.");
    assert.equal(b.inputs().length, 2, "one empty row");
    assert.equal(b.button("Remove"), undefined, "the only row stays");
    b.type(b.inputs()[0], "Customer");
    b.type(b.inputs()[1], "finds a book");
    b.button("Add a user").click();
    assert.equal(b.document.activeElement, b.inputs()[2]);
    b.type(b.inputs()[2], "Owner");
    b.button("Add a user").click();
    b.type(b.inputs()[4], "Clerk");
    b.document.querySelectorAll("#users button")[1].click(); // the owner
    assert.deepEqual(b.inputs().map((i) => i.value), ["Customer", "finds a book", "Clerk", ""]);
    b.button("Save").click();
    await settled();
    assert.deepEqual([b.calls[0].answer, b.calls[0].text], ["describe", undefined]);
    assert.deepEqual(b.calls[0].fields, { name: "page-turner", what: "Sells books.", users: [{ name: "Customer", goal: "finds a book" }, { name: "Clerk", goal: "" }], outOfScope: "" });
  }

  { // The review has the same fields. What is typed goes with the approval, and
    // stays when the server refused it.
    browser.reply = { status: 400, ok: false, json: async () => ({ error: "missing in the product description: the product name" }) };
    const b = open(state({ docs: [{ path: "docs/product.md", text }], fields }));
    assert.deepEqual([b.$("field-what").value, b.inputs()[0].value, b.$("text")], ["Sells books.", "Customer", null]);
    b.type(b.$("field-name"), "");
    b.button("Approve the description").click();
    b.button("Approve and commit").click();
    await settled();
    assert.deepEqual([b.calls[0].answer, b.calls[0].fields.name], ["approve", ""]);
    assert.match(b.$("notice").textContent, /the product name/);
    browser.reply = undefined;
    b.render(state({ version: 2, ask: 2, docs: [{ path: "docs/product.md", text: "# Changed\n" }], fields: { ...fields, name: "Changed" } }));
    assert.equal(b.$("field-name").value, "");
    assert.match(b.$("stage").textContent, /The file changed after you started typing/);
    b.button("Use the text of the file").click();
    assert.equal(b.$("field-name").value, "Changed");
  }

  { // An approved one is changed in the same fields.
    const b = open(state({ status: "done", phase: undefined, reopen: true, steps: [{ phase: "description", title: "Description", status: "done" }] }));
    browser.reply = { status: 200, ok: true, json: async () => ({ phase: "description", mark: text, docs: [{ path: "docs/product.md", text }], fields }) };
    b.document.querySelectorAll("#steps button")[0].click();
    await settled();
    await settled();
    assert.equal(b.$("field-name").readOnly, false);
    b.type(b.$("field-name"), " Page  Turner ");
    b.button("Change the description").click();
    assert.match(b.$("notice").textContent, /Change the text first/);
    b.type(b.inputs()[1], "gets a book");
    b.button("Change the description").click();
    b.button("Change and reopen").click();
    await settled();
    const sent = b.calls.find((c) => c.answer === "reopen");
    assert.deepEqual([sent.step, sent.mark, sent.fields.users], ["description", text, [{ name: "Customer", goal: "gets a book" }]]);

    // While the agent works it can only be read.
    b.render(state({ version: 2, ask: 1, status: "running", phase: "prototype", steps: [{ phase: "description", title: "Description", status: "done" }, { phase: "prototype", title: "Full prototype", status: "running" }] }));
    await settled();
    await settled();
    assert.deepEqual([b.$("field-name").readOnly, b.button("Add a user").disabled], [true, true]);
    browser.reply = undefined;
  }

  { // One text, such as a transcript, stays one text.
    const b = open(state({ docs: [{ path: "docs/product.md", text: "A shop for books" }] }));
    assert.deepEqual([b.$("text").value, b.$("field-name")], ["A shop for books", null]);
  }
})().catch((e) => { console.error(e); process.exit(1); });

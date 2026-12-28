"use strict";
// The steps of one use case instead of kickoff's: gh optivem use-case.
const assert = require("node:assert/strict");
const browser = require("./browser.js");
const phase = "UC-003/final-narrative", file = "docs/use-cases/UC-003-cancel.md";
const pages = [{ name: "UC-003 Cancel Class", text: "# UC-003 Cancel Class\n\nActor: Member.\n" }, { name: "Main scenario", text: "## Main scenario\n1. The member cancels.\n\n- UC-003.1: A class is cancelled.\n" }];
const steps = (status) => [{ phase, title: "Final narrative", status }];
const state = (more) => ({ version: 1, ask: 1, useCase: "UC-003", command: "gh optivem use-case UC-003", stories: true, status: "waiting", phase, reopen: true, chat: true, commits: true,
  steps: steps("waiting"), log: [], messages: [], prototypeUrl: browser.prototype, prototype: null, mark: "1", docs: [{ path: file, text: "x" }], pages, files: [file], ...more });
const settled = () => new Promise((done) => setTimeout(done, 0));

function open(first) {
  const b = browser.open({ "index.html": () => {}, "cancel.html": () => {} }), $ = (id) => b.document.getElementById(id);
  browser.reply = undefined;
  b.render(first);
  const names = (where) => b.document.querySelectorAll(where + " button").map((e) => e.textContent);
  const type = (text) => { $("draft").value = text; $("draft").oninput(); };
  const send = async () => { $("draft").onkeydown({ key: "Enter", preventDefault() {} }); await settled(); };
  const confirm = async () => { $("ask").querySelectorAll("button").at(-1).click(); await settled(); };
  return { ...b, $, names, type, send, confirm };
}

(async () => {
  { // The review: the narrative with its sections, and only what fits a use case.
    const b = open(state());
    assert.equal(b.$("flow").textContent, "UC-003");
    assert.equal(b.document.title, "(!) UC-003");
    assert.match(b.$("stage").textContent, /Cancel Class.*Actor: Member\..*Main scenario.*UC-003\.1: A class is cancelled/s);
    assert.deepEqual(b.names("#nav"), ["UC-003 Cancel Class", "Main scenario"]);
    assert.deepEqual(b.names("#menu").map((n) => n.slice(0, 12)), ["Stop for now"]);

    // A comment on a part, and one on the whole narrative.
    b.document.querySelectorAll("#stage li").at(-1).onclick({});
    b.type("say when");
    await b.send();
    assert.deepEqual([b.calls[0].to, b.calls[0].targets.map((t) => t.label)], ["/api/message", ["UC-003.1: A class is cancelled."]]);
    assert.equal(b.document.querySelectorAll("#compose .chip")[0].textContent, "Whole page · Final narrative");
    b.type("shorter");
    await b.send();
    assert.deepEqual(b.calls[1].targets, []);

    // The new version replaces the old one, with the message and its reply.
    b.render(state({ version: 2, ask: 2, mark: "2", pages: [pages[0]], messages: [{ id: 1, step: phase, text: "shorter", state: "answered", reply: "It is." }] }));
    assert.doesNotMatch(b.$("stage").textContent, /Main scenario/);
    assert.match(b.$("messages").textContent, /Final narrative.*shorter.*It is\./);

    b.document.querySelectorAll("#approve button")[0].click();
    assert.match(b.$("ask").textContent, /Approve the final narrative\?.*UC-003-cancel\.md/);
    await b.confirm();
    assert.deepEqual([b.calls[2].to, b.calls[2].answer], ["/api/answer", "approve"]);
  }

  { // Approved: on to the stories, or back to the narrative.
    const done = state({ status: "done", phase: "", chat: false, docs: null, pages: null, files: null, steps: steps("done") });
    const b = open(state());
    b.render(done);
    assert.match(b.$("stage").textContent, /UC-003 is approved.*goes on in the terminal/);
    assert.deepEqual(b.names("#stage"), ["Go on to its stories", "Open the final narrative"]);
    assert.equal(b.names("#menu").length, 1);
    assert.match(b.$("stage").textContent, /The commits are only on this computer/);
    b.render({ ...done, version: 3, ask: 3, files: [file] }); // a commit failed
    assert.match(b.$("stage").textContent, /not committed yet\. Commit these files yourself:.*UC-003-cancel\.md/);
    assert.doesNotMatch(b.$("stage").textContent, /only on this computer/);
    b.render({ ...done, version: 4, ask: 4 });
    browser.reply = { status: 200, ok: true, json: async () => ({ phase, mark: "m1", docs: [{ path: file, text: "x" }], pages }) };
    b.document.querySelectorAll("#stage button")[1].click();
    await settled(); await settled();
    browser.reply = undefined;
    assert.equal(b.calls[0].to, "/api/step?phase=UC-003%2Ffinal-narrative");
    assert.match(b.$("stage").textContent, /Main scenario/);
    b.type("add a fee");
    await b.send();
    assert.match(b.$("ask").textContent, /Change the final narrative\?The final narrative has to be approved again\./);
    assert.doesNotMatch(b.$("ask").textContent, /already wrote/);
    await b.confirm();
    assert.deepEqual([b.calls[1].answer, b.calls[1].step, b.calls[1].mark, b.calls[1].message.text], ["reopen", phase, "m1", "add a fee"]);
  }

  { // The final narrative: what the short one does not say is highlighted.
    const added = (b) => b.document.querySelectorAll("#stage ins").map((e) => e.textContent);
    const short = "---\nid: UC-003\n---\n\n# UC-003 Cancel Class\n\nActor: Member.\n\n## Main scenario\n1. The **member** cancels.\n";
    const more = [pages[0], { name: "Main scenario", text: "## Main scenario\n1. The member cancels. It is free until the day before.\n\n- UC-003.1: A class is cancelled.\n" }];
    const b = open(state({ short, pages: more }));
    assert.deepEqual(added(b), ["highlighted text", "It is free until the day before.", "UC-003.1: A class is cancelled."]);
    assert.match(b.$("stage").textContent, /The member cancels\. It is free/);
    b.render(state({ version: 2, ask: 2, mark: "2" })); // without a short one nothing is
    assert.deepEqual(added(b), []);
  }

  { // The mockup: the prototype, and messages about its places.
    const mockup = "UC-003/mockup", shown = (more) => state({ phase: mockup, docs: null, pages: null, steps: [{ phase: "UC-003/short-narrative", title: "Short narrative", status: "done" }, { phase: mockup, title: "Mockup", status: "waiting" }, ...steps("todo")],
      prototype: [{ area: "General", name: "cancel", file: "cancel.html", start: true }], routes: { actors: [{ name: "Member", useCases: [{ title: "Cancel Class", route: [{ screen: "cancel.html" }] }] }] }, ...more });
    const b = open(shown());
    assert.equal(b.$("stage").className, "prototype");
    assert.equal(b.names("#nav").some((n) => /Add a use case/.test(n)), false);
    assert.equal(b.names("#menu").length, 1);
    b.document.querySelectorAll("#approve button")[0].click();
    assert.match(b.$("ask").textContent, /Approve the mockup\?/);
  }

  { // The ends, and the narrative command without stories.
    const b = open(state());
    b.render(state({ status: "running", agent: "use-case-writer", docs: null, pages: null }));
    assert.match(b.$("stage").textContent, /The final narrative appears here when the agent has written it/);
    b.render(state({ version: 2, status: "stopped", closed: true, chat: false, docs: null }));
    assert.match(b.$("stage").textContent, /Go on in the terminal: its stories/);
    const narrative = open(state());
    narrative.render(state({ status: "done", phase: "", chat: false, docs: null, stories: false, steps: steps("done") }));
    assert.equal(narrative.names("#stage")[0], "Close");
    narrative.render(state({ version: 2, status: "stopped", chat: false, docs: null, command: "gh optivem use-case narrative UC-003" }));
    assert.match(narrative.$("stage").textContent, /Stopped.*gh optivem use-case narrative UC-003/);
  }
})().catch((e) => { console.error(e); process.exit(1); });

"use strict";
// The areas of the use case diagram: one page each, their use cases on the
// left, and the lists. state.pages is what the server makes of the file.
const assert = require("node:assert/strict");
const b = require("./browser.js").open({ "index.html": () => {} });
const $ = (id) => b.document.getElementById(id);
const area = (name, ...nodes) => ({ name, useCases: nodes.map((n) => n.match(/UC-\d+/)[0]), text: `## ${name}\n\n\`\`\`mermaid\nflowchart LR\n  o[Organizer]\n  subgraph s [${name}]\n${nodes.map((n, i) => `    n${i}([${n}])`).join("\n")}\n  end\n  o --> n0\n\`\`\`` });
const pages = [
  { text: "# Use cases\n\n| Use case | Who | Screens |\n|---|---|---|\n| UC-001 Plan meetup | Organizer | New meetup |\n| UC-002 Invite speaker | Organizer | Meetup |\n| UC-003 Edit meetup | Organizer | Meetup |\n| UC-009 Lost | Organizer | Meetup |" },
  { name: "Users (primary actors)", text: "| User | What they do | Use cases |\n|---|---|---|\n| Organizer | plans meetups | UC-001 Plan meetup, UC-002 Invite speaker |" },
  { name: "External systems (secondary actors)", text: "| External system | What it is for | Use cases |\n|---|---|---|\n| Email service | invitations | UC-002 Invite speaker |" },
  area("Planning", "UC-001 Plan meetup", "UC-003 Edit meetup"),
  area("Speakers", "UC-002 Invite speaker"),
];
const state = (more) => ({ version: 1, ask: 1, status: "waiting", phase: "use-case-diagram", steps: [], log: [], chat: true, mark: "1", docs: [{ path: "docs/use-cases/use-cases.md", text: "" }], pages, ...more });
const text = () => $("stage").textContent;
const chips = () => b.document.querySelectorAll("#compose .chip").map((c) => c.textContent);
const nav = (name) => b.document.querySelectorAll("#nav button").find((e) => e.textContent === name);
const current = () => b.document.querySelectorAll("#nav button").filter((e) => e.getAttribute("aria-current")).map((e) => e.textContent);
const marked = () => b.document.querySelectorAll("#stage g").filter((e) => e.getAttribute("data-on") !== null).map((e) => e.getAttribute("aria-label"));
async function send(words) {
  $("draft").value = words;
  $("draft").oninput();
  $("draft").onkeydown({ key: "Enter", preventDefault() {} });
  await new Promise(setImmediate);
  return b.calls[b.calls.length - 1].targets.map((t) => t.label);
}

(async () => {
  b.render(state());
  assert.deepEqual($("nav").children.map((e) => e.textContent), ["Diagram by area", "Planning", "Plan meetup", "Edit meetup", "Speakers", "Invite speaker", "Lists", "All use cases", "Users (primary actors)", "External systems (secondary actors)"]);

  // The first area is open, alone.
  assert.match(text(), /UC-001 Plan meetup/);
  assert.doesNotMatch(text(), /UC-002|Email service/);
  assert.deepEqual([current(), chips()], [["Planning"], ["Whole page · Planning"]]);

  // A use case opens its area's diagram, marked and attached. The node ids are
  // the same in both areas, and must not be mixed up.
  nav("Invite speaker").click();
  assert.match(text(), /UC-002 Invite speaker/);
  assert.doesNotMatch(text(), /UC-001/);
  assert.deepEqual([current(), chips(), marked()], [["Invite speaker"], ["UC-002 Invite speaker×"], ["Point at UC-002 Invite speaker"]]);
  nav("Plan meetup").onclick({ ctrlKey: true });
  assert.deepEqual(chips(), ["UC-002 Invite speaker×", "UC-001 Plan meetup×"]);
  assert.deepEqual(marked(), ["Point at UC-001 Plan meetup"]);
  assert.deepEqual(await send("wrong"), ["UC-002 Invite speaker", "UC-001 Plan meetup"]);

  // A message about a whole area names it; one about the list is about all.
  nav("Speakers").click();
  assert.deepEqual(current(), ["Speakers"]);
  assert.deepEqual(await send("split it"), ["Speakers"]);

  // The lists.
  nav("All use cases").click();
  assert.deepEqual([current(), chips()], [["All use cases"], ["Whole page · Use case diagram"]]);
  assert.deepEqual(b.document.querySelectorAll("#stage tr").map((r) => r.children[0].textContent),
    ["Use case", "Planning", "UC-001 Plan meetup", "UC-003 Edit meetup", "Speakers", "UC-002 Invite speaker", "In no area", "UC-009 Lost"]);
  assert.deepEqual(await send("more"), []);
  nav("Users (primary actors)").click();
  assert.match(text(), /Organizer.*plans meetups.*UC-001 Plan meetup, UC-002 Invite speaker/);
  nav("External systems (secondary actors)").click();
  assert.match(text(), /Email service.*invitations.*UC-002 Invite speaker/);

  // An update stays at the open page.
  b.render(state({ version: 2, ask: 2, mark: "2" }));
  assert.match(text(), /Email service/);
  assert.deepEqual(current(), ["External systems (secondary actors)"]);
  // An open page that is gone gives way to the first area.
  b.render(state({ version: 3, ask: 3, mark: "3", pages: pages.filter((p) => !p.name?.startsWith("External")) }));
  assert.deepEqual(current(), ["Planning"]);
  // A use case whose diagram can't be drawn is still there to point at.
  b.render(state({ version: 4, ask: 4, mark: "4", pages: [{ name: "Talks", useCases: ["UC-005"], text: "## Talks\n\n```mermaid\nsequenceDiagram\n```" }] }));
  nav("UC-005").click();
  assert.deepEqual(chips(), ["UC-005×"]);
})().catch((e) => { console.error(e); process.exit(1); });

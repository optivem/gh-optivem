"use strict";
// Above the content: what does not fit the system context. A name that is not
// in its lists blocks the approval; the user adds it there, or has it changed
// here.

let shownContext = "";

const namedAs = (n) => `the ${n.kind} “${n.name}”`;
const contextBlocks = (state) => Boolean(state.context?.problems?.length || state.context?.missing?.length);

function drawContext(state) {
  const check = state.status === "waiting" && !state.question && !state.askZip ? state.context || {} : {};
  const { changed, problems = [], missing = [], unused = [], notes = [], unnamed } = check;
  const now = JSON.stringify([state.phase, check]);
  if (now === shownContext) return;
  shownContext = now;
  const nodes = [];
  // "Approve" stays possible: it looks at the file again, e.g. after an undo.
  if (changed) nodes.push(h("div", { className: "warn" }, h("p", {}, `This step can't be approved yet: ${changed}.`)));
  if (problems.length) {
    nodes.push(h("div", { className: "warn" }, h("p", {}, "The list can't be used as it is. Ask for a change of these before you approve:"),
      h("ul", {}, problems.map((p) => h("li", {}, p)))));
  }
  if (missing.length) {
    nodes.push(h("div", { className: "warn" }, h("p", {}, "Not in the system context, so this step can't be approved. Add them there, or ask for a change here:"),
      h("ul", {}, missing.map((n) => h("li", {}, capital(namedAs(n)) + ((n.where || []).length ? ` (${n.where.join(", ")})` : "")))),
      state.useCase ? h("p", {}, "To add them, stop here and run ", h("code", {}, 'gh optivem kickoff --redo system-context --feedback "..."'), ".")
        : button("Change the system context", () => addToContext(missing))));
  }
  if (unused.length) nodes.push(h("p", { className: "soft" }, `In the system context, but not used here: ${unused.map(namedAs).join(", ")}. You can still approve.`));
  if (notes.length) {
    nodes.push(h("div", { className: "warn" }, h("p", {}, "From the use cases that were there before. You can still approve:"), h("ul", {}, notes.map((n) => h("li", {}, n)))));
  }
  if (unnamed) nodes.push(h("p", { className: "soft" }, "This step names no users and no external systems, so it can't be compared with the system context."));
  $("context").replaceChildren(...nodes);
  $("context").hidden = !nodes.length;
}

// addToContext opens the system context with a message that asks for the names.
// The user can change it, and sends it to open that step again.
function addToContext(missing) {
  const step = "system-context";
  if (!drafts[step]?.trim()) drafts[step] = `Add ${inWords(missing.map(namedAs))}.`;
  clickStep(step);
}

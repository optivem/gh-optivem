"use strict";
// The review page of `gh optivem kickoff`: it asks the server for the
// state and gives it to the parts of the page, which are one file each.

let shownView = null; // the view in the middle: { nodes, nav, tools, update, mark, about }
let shownName = "", shownKey = "";
let prototypeSet = 0;    // the prototype the typed text is about

function viewName(state) {
  if (state.status === "done" || state.status === "stopped") return state.status;
  if (state.status === "failed" && !state.chat) return "failed";
  if (state.status === "waiting") {
    if (state.askStart) return "askStart";
    if (state.describe) return "describe";
    if (state.question) return "question";
    if (state.askZip) return "askZip";
  }
  if (state.prototype) return "prototype";
  if (state.docs && state.phase === "description") return "description";
  return state.docs ? "diagram" : "empty";
}

const contentViews = { prototype: prototypeView, diagram: diagramView }; // they stay, and are brought up to date

function drawMiddle(state) {
  const name = viewName(state), key = contentViews[name] ? name : [name, state.ask, state.phase, state.chat].join("|");
  if (key !== shownKey) {
    shownName = name;
    shownKey = key;
    shownView?.close?.();
    descriptionBox = null;
    shownView = (contentViews[name] || questionViews[name])(state);
    $("stage").className = contentViews[name] ? name : "";
    $("stage").replaceChildren(...shownView.nodes.filter(Boolean));
    $("tools").replaceChildren(...[shownView.tools].flat().filter(Boolean).map((t) => (typeof t === "string" ? h("p", {}, t) : t)));
    if (!contentViews[name]) $("nav").replaceChildren(...(shownView.nav ? [h("p", { className: "soft" }, shownView.nav)] : []));
  }
  shownView.update?.(state);
  const notes = state.status === "waiting" && !["question", "askZip"].includes(name) ? state.notes || "" : "";
  $("notes").textContent = notes;
  $("notes").hidden = !notes;
}

function redrawMiddle() {
  shownKey = "";
  drawMiddle(current);
}

function render(newest) {
  knowSteps(newest);
  const state = current = shownState(newest);
  if ((state.prototypeSet || 0) !== prototypeSet) {
    prototypeSet = state.prototypeSet || 0;
    for (const step of chatSteps) { delete drafts[step]; delete attached[step]; }
    boxStep = ""; // the box is filled again
    forgetPrototypePlace();
    shownKey = "";
  }
  drawSteps(state);
  drawMenu(newest);
  drawAsk(state);
  drawMiddle(state);
  drawProgress(state);
  drawContext(state);
  drawApprove(state);
  const toEnd = drawMessages(state);
  drawWork(state);
  drawBox(state);
  if (toEnd) $("list").scrollTop = $("list").scrollHeight;
  drawStatus(newest);
  const general = (state.log || []).filter((e) => !e.phase); // from before the first step or after the last
  $("general").hidden = !general.length;
  $("general").textContent = general.map((e) => e.text).join("\n");
}

async function poll() {
  let seen = -1, failures = 0;
  for (;;) {
    let state;
    try {
      state = await call("/api/state?seen=" + seen);
    } catch (e) {
      if (e.status) { notice(e.message); return; }
      if (++failures < 3) { await new Promise((r) => setTimeout(r, 1000)); continue; }
      render({ ...server, status: "stopped", chat: false, notes: "" });
      $("stage").replaceChildren(...questionViews.gone().nodes);
      return;
    }
    failures = 0;
    seen = state.version;
    render(state);
    if (state.status === "stopped") return;
  }
}

// escapePressed does one thing: close what is open, stop the agent, or drop the parts
// that are attached. mayStop is false when it is not surely the user's own key.
function escapePressed(mayStop) {
  if ($("ask").open || closeHistory() || closeMenu()) return; // the popup closes itself
  if (agentWorks(current)) { if (mayStop) haltAgent(); return; }
  if (partsNow().length) setParts([]);
}

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && !e.isComposing && !e.repeat) escapePressed(true);
  if (e.key?.toLowerCase() === "i" && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && shownName === "prototype") {
    e.preventDefault();
    toggleMode();
  }
});
document.addEventListener("click", (e) => {
  if ($("menu").open && !e.target.closest("#menu")) $("menu").open = false;
});

if (secret) poll();
else {
  $("stage").replaceChildren(h("div", { className: "doc" }, h("h2", {}, "This address is incomplete"),
    h("p", {}, "Open the full address the command printed in the terminal, including the part after the #.")));
}

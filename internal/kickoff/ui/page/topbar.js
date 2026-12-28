"use strict";
// The top bar: the steps with their history, and the menu to stop or start
// again. "Approve" is in approve.js.

const stateNames = { done: "Done", waiting: "Waiting for you", running: "Running", failed: "Failed", todo: "To do" };
let openStep = "";     // the step whose history is open
let shownHistory = ""; // what the history panel shows now
let shownMenu = "";

// drawSteps keeps the buttons it made, so a new state doesn't take the focus.
function drawSteps(state) {
  const steps = state.steps || [], items = $("steps").children;
  if (items.length !== steps.length) $("steps").replaceChildren(...steps.map((s) => {
    const step = button("", () => clickStep(s.phase));
    step.setAttribute("aria-controls", "history");
    return h("li", {}, step);
  }));
  steps.forEach((s, i) => {
    const step = items[i].firstChild;
    items[i].className = s.status;
    if (s.phase === state.phase) step.setAttribute("aria-current", "step");
    else step.removeAttribute("aria-current");
    step.title = `${stateNames[s.status]}${s.detail ? ": " + s.detail : ""}. ${s.phase === state.phase ? "Click to see what happened." : "Click to open it."}`;
    step.replaceChildren((s.status === "done" ? "✓ " : "") + s.title, h("span", { className: "sr" }, ", " + stateNames[s.status]));
  });
  drawHistory();
}

function showHistory(phase) {
  openStep = phase;
  drawHistory();
}

// drawHistory fills the panel under the steps. It never touches the open
// question, so typed text and the content stay as they are.
function drawHistory() {
  const steps = current.steps || [], panel = $("history");
  steps.forEach((s, i) => $("steps").children[i].firstChild.setAttribute("aria-expanded", String(s.phase === openStep)));
  const step = steps.find((s) => s.phase === openStep);
  panel.hidden = !step;
  if (!step) { shownHistory = ""; return; }
  const entries = (current.log || []).filter((e) => e.phase === openStep);
  const now = [openStep, entries.length, step.status, step.approvedAt].join("|");
  if (now === shownHistory) return;
  const top = shownHistory.startsWith(openStep + "|") ? panel.scrollTop : 0;
  shownHistory = now;
  panel.setAttribute("aria-label", "History of " + step.title);
  let last = "";
  const rows = entries.map((e) => {
    const time = new Date(e.at).toLocaleTimeString();
    const row = h("li", {}, h("time", {}, time === last ? "" : time), h("pre", { className: e.error ? "error" : "" }, e.text));
    last = time;
    return row;
  });
  panel.replaceChildren(h("h2", {}, step.title), ...(step.detail ? [h("p", { className: "soft" }, step.detail)] : []),
    ...(step.approvedAt ? [h("p", {}, `Approved in an earlier run by ${step.approvedBy}, ${new Date(step.approvedAt).toLocaleString()}.`)] : []),
    rows.length ? h("ol", {}, rows) : h("p", {}, "Nothing happened in this step in this run."
      + (step.status === "done" && !step.approvedAt ? " It was done before; the progress file doesn't record who approved it." : "")));
  panel.scrollTop = top;
}

// closeHistory reports whether there was an open one.
function closeHistory() {
  if (!openStep) return false;
  const at = (current.steps || []).findIndex((s) => s.phase === openStep);
  showHistory("");
  if (at >= 0) $("steps").children[at].firstChild.focus();
  return true;
}

function closeMenu() {
  if (!$("menu").open) return false;
  $("menu").open = false;
  $("menu").querySelector("summary").focus();
  return true;
}

// drawMenu offers what can be done now. While an agent works it says why there
// is nothing.
function drawMenu(state) {
  const items = [];
  const item = (name, about, onclick) => {
    const b = button(name, () => { $("menu").open = false; if (opened) closeOpened(); onclick(); });
    b.append(h("span", { className: "soft" }, about));
    items.push(b);
  };
  const finished = state.status === "done";
  const canStop = state.status === "failed" || state.status === "waiting" && !state.startOver;
  if (reviewing(state) && state.commits && !state.useCase) item("Commit and stop", "Commits the unfinished work and your messages, without an approval. Run git push after it to go on from another computer.", commitAndStop);
  if (canStop) item("Stop for now", "Everything stays on this computer. Nothing is committed.", () => answer(current, "stop", typedDescription()));
  if (!state.useCase && (finished || reviewing(state) && state.phase === "prototype")) item(prototypeAgain(state), stepIn(state, "prototype") ? "Shows what will be deleted and asks first." : "Every screen, for example to show a client the whole product early.", () => answer(current, "start-over"));
  if ((reviewing(state) || finished) && !state.useCase) {
    item("Redo everything", "Starts at the description again. Shows what will be deleted and asks first.", () => answer(current, "redo-everything"));
  }
  if (finished) item(state.useCase ? goOn(state) : "Close kickoff", goOnNote(state), () => answer(current, "stop"));
  const over = state.status === "stopped";
  const now = JSON.stringify([over, items.map((b) => b.textContent)]);
  if (now === shownMenu) return;
  shownMenu = now;
  $("menu").hidden = over;
  $("menu").replaceChildren(h("summary", {}, state.useCase ? "Stop" : "Stop or start again"),
    h("div", {}, items.length ? items : h("p", { className: "soft" }, state.startOver ? "Answer the question first, or go back." : "Wait until the agent is done, or stop it with Esc.")));
}

// prototypeAgain names what "start-over" does: the prototype can be left out.
const prototypeAgain = (state) => (stepIn(state, "prototype") ? "Start the prototype again" : "Add a full prototype");

// commitAndStop asks with the files first. A typed message is kept with them.
function commitAndStop() {
  const state = current, typed = typedMessage(), files = unfinishedFiles(state, typed);
  openAsk(state, {
    title: "Commit the unfinished work and stop?",
    text: files.length ? "These files are committed on this computer, without an approval. Nothing is pushed."
      : "There is nothing to commit: the last commit has everything.",
    files, go: files.length ? "Commit and stop" : "Stop",
    run: async () => { if (await answer(state, "commit", "", typed)) clearBox(state.phase, typed?.text); },
  });
}

// unfinishedFiles lists what "Commit and stop" commits: typed text is saved to
// the chat's file first.
function unfinishedFiles(state, typed) {
  const files = state.unfinished || [];
  return typed && !files.includes(state.chatFile) ? [...files, state.chatFile].sort() : files;
}

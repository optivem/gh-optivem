"use strict";
// The box to write to the agent: what the message is about, its text, and one
// round button that sends it or stops the agent.

const attached = {}; // per step: the parts the next message is about, [{ element, label, x, y }]
const partsNow = () => attached[current.phase] || [];

const boxParts = h("div", { className: "chips" });
const draft = h("textarea", { id: "draft", rows: 2, oninput: () => { drafts[current.phase] = draft.value; boxHint(""); drawBox(current); } });
const hint = h("span", { id: "hint", className: "soft" });
const sendIcon = icon("M9 15V3M4 8l5-5 5 5"), stopIcon = icon("M5 5h8v8H5z");
const round = button("", () => (stops(current) ? haltAgent() : sendBox()), "round go");
const stopAndSend = button("Stop and send", () => { sendBox("stop"); focusBox(); }, "instead");
stopAndSend.title = "Stop the agent and give it this message first";
const boxButtons = h("div", { className: "bar" }, hint, stopAndSend, round);
round.id = "send";
hint.setAttribute("role", "status");
// The page records nothing: the computer's own dictation types into the box.
// It has its own line, so it never takes the place of a hint.
const dictateWith = /Windows/.test(navigator.userAgent) ? "press Win+H" : /Macintosh/.test(navigator.userAgent) ? "press the dictation key" : "start your computer's own dictation";
const dictateTip = h("p", { id: "dictate", className: "soft" }, `To speak your message, click into the box and ${dictateWith}.`);
draft.setAttribute("aria-describedby", "dictate");
$("compose").append(boxParts, h("label", { htmlFor: "draft", className: "sr" }, "Message to the agent"), draft, boxButtons, dictateTip);

let hinted = "", boxStep = "", sending = false;
const agentWorks = (state) => state.status === "running" && Boolean(state.agent);
const stops = (state) => agentWorks(state) && !draft.value.trim(); // what the round button does

function boxHint(text) {
  hinted = text;
  hint.textContent = text || (agentWorks(current) ? "Esc stops the agent" : reopenHint(current));
}
const focusBox = () => draft.focus();

// drawBox never makes the text box again and never sets its text while the
// step stays, so typing goes on during an update.
function drawBox(state) {
  $("compose").hidden = !state.chat;
  if (state.phase !== boxStep) {
    boxStep = state.phase;
    draft.value = drafts[state.phase] || "";
    hinted = "";
  }
  draft.placeholder = agentWorks(state) ? "Add another message ..." : "Ask for a change ...";
  boxHint(hinted);
  const stop = stops(state), name = stop ? "Stop the agent" : "Send";
  stopAndSend.hidden = !agentWorks(state) || stop || Boolean(state.opened);
  stopAndSend.disabled = sending;
  round.disabled = !stop && (!draft.value.trim() || sending);
  if (round.getAttribute("aria-label") !== name) {
    round.setAttribute("aria-label", name);
    round.title = stop ? "Stop the agent (Esc)" : "Send (Enter)";
    round.replaceChildren(stop ? stopIcon : sendIcon);
  }
  drawParts();
}

let shownParts = "";
function drawParts() {
  const parts = partsNow(), page = aboutNow().name;
  const now = JSON.stringify([current.phase, parts, page]);
  if (now === shownParts) return;
  shownParts = now;
  boxParts.replaceChildren(...(parts.length ? parts.map((t, i) => {
    const name = t.label || "A place on the image";
    const drop = button("×", () => { setParts(partsNow().filter((_, at) => at !== i)); focusBox(); });
    drop.setAttribute("aria-label", "Remove " + name);
    return h("span", { className: "chip" }, h("span", {}, name), drop);
  }) : [h("span", { className: "chip page" }, "Whole page · " + page)]));
}

function setParts(parts) {
  attached[current.phase] = parts;
  drawParts();
  shownView?.mark?.(parts);
}

// pickPart attaches a part to the message: alone, or with add to the others. A
// part that is there already is removed with add.
function pickPart(part, add) {
  const same = (t) => t.element === part.element && (part.element !== "" || t.x === part.x && t.y === part.y);
  const parts = partsNow();
  setParts(!add ? [part] : parts.some(same) ? parts.filter((t) => !same(t)) : [...parts, part]);
  focusBox();
}

// aboutNow is the page the next message is about: { page, query, name, targets },
// where targets stand for the page when no part of it is attached.
const aboutNow = () => shownView?.about?.() || { name: current.phase === "prototype" ? "The prototype" : "Use case diagram" };

// typedMessage is the text in the box with what it is about, or undefined.
function typedMessage() {
  if (!current.chat || !draft.value.trim()) return undefined;
  const { page, query, targets = [] } = aboutNow();
  return { action: "send", text: draft.value, page: page || "", query: query || "", targets: partsNow().length ? partsNow() : targets };
}

// clearBox empties the box of a step, unless the user typed on meanwhile.
function clearBox(step, text) {
  if (text === undefined || (drafts[step] ?? "") !== text) return;
  delete drafts[step];
  attached[step] = [];
  if (step === boxStep) { draft.value = ""; setParts([]); }
  drawBox(current);
}

// sendBox sends the text in the box. With "stop" the agent stops what it is
// doing and gets this message first.
async function sendBox(action = "send") {
  if (current.opened) { sendChange(); return; }
  const message = typedMessage(), step = current.phase;
  if (!message || sending) return;
  sending = true;
  boxHint("");
  try {
    await call("/api/message", { method: "POST", body: JSON.stringify({ ...message, action }) });
    clearBox(step, message.text);
  } catch (e) {
    boxHint(why(e));
  } finally {
    sending = false;
    drawBox(current);
  }
}

async function haltAgent() {
  try {
    await call("/api/halt", { method: "POST" });
  } catch (e) {
    boxHint(why(e));
  }
}

// putInBox gives a message that was taken back to the user, after what they
// are writing already.
function putInBox(m) {
  if (m.step !== current.phase) return;
  if (m.page && hasPage(m.page) && !isPageOpen(m)) showPage(m);
  draft.value = [draft.value.trim(), m.text].filter(Boolean).join("\n");
  drafts[m.step] = draft.value;
  setParts(m.targets || []);
  drawBox(current);
  focusBox();
}

// hasTyped reports text to an agent that is only on this page.
const hasTyped = () => chatSteps.some((step) => drafts[step]?.trim());

draft.addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || e.shiftKey || e.isComposing) return;
  e.preventDefault();
  sendBox();
});

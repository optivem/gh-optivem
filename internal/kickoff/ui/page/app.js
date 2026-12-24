"use strict";
// The review page of `gh optivem kickoff --ui`. It shows the state the server
// sends and posts the user's answers. Text from files only ever becomes text
// nodes, never HTML.

const secret = location.hash.slice(1);
const $ = (id) => document.getElementById(id);
const drafts = {}; // unsent text per phase, kept when the page redraws
let shown = "";    // the question and status on screen
let clock = 0;
let board = null;  // the mockup step (comments.js), while it is on screen
let mockupSet = 0; // the mockups the typed text is about, see forgetOldMockups

function h(tag, props, ...children) {
  const el = Object.assign(document.createElement(tag), props);
  el.append(...children.flat().filter((c) => c !== null && c !== undefined));
  return el;
}

function notice(text) {
  $("notice").textContent = text;
  $("notice").hidden = !text;
}

async function call(path, { type = "application/json", ...options } = {}) {
  const res = await fetch(path, { ...options, headers: { "X-Kickoff-Secret": secret, "Content-Type": type } });
  if (res.status === 204) return null;
  const body = await res.json();
  if (!res.ok) throw Object.assign(new Error(body.error), { status: res.status });
  return body;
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
      document.body.classList.remove("mockup-step");
      $("main").replaceChildren(h("h2", {}, "Kickoff is not running any more"),
        h("p", {}, "Every step you approved is kept. To continue at the same step, run this in the terminal:"),
        h("pre", {}, "gh optivem kickoff --ui"));
      return;
    }
    failures = 0;
    seen = state.version;
    render(state);
    if (state.status === "done" || state.status === "stopped") return;
  }
}

async function send(state, answer, text, comment) {
  notice("");
  const buttons = [...document.querySelectorAll(".actions button")];
  buttons.forEach((b) => { b.disabled = true; });
  try {
    await call("/api/answer", { method: "POST", body: JSON.stringify({ ask: state.ask, answer, text: text || "", comment }) });
    // Starting the mockups again keeps it until they are replaced: the user can
    // go back, or try again after a failure.
    if (answer !== "start-over" && answer !== "retry" && !state.startOver) delete drafts[state.phase];
    return true;
  } catch (e) {
    notice(e.status ? e.message : "Kickoff did not answer. Is the command still running in the terminal?");
    buttons.forEach((b) => { b.disabled = false; });
    return false;
  }
}

const stateNames = { done: "Done", waiting: "Waiting for you", running: "Running", failed: "Failed", todo: "To do" };
const agentNames = {
  "mockup": "The agent is making the mockups",
  "use-case-diagram": "The agent is drawing the use case diagram",
  "use-cases": "The agent is writing the use cases",
  "stories": "The agent is writing the stories",
};

function render(state) {
  if ((state.mockupSet || 0) !== mockupSet) forgetOldMockups(state);
  drawSteps(state);
  const general = (state.log || []).filter((e) => !e.phase); // from before the first step or after the last
  $("general").hidden = !general.length;
  $("general").textContent = general.map((e) => e.text).join("\n");
  // Redraw only for a new question, so typing isn't interrupted.
  const key = [state.status, state.ask, state.agent, state.started].join("|");
  const fresh = key !== shown;
  if (fresh) {
    shown = key;
    clearInterval(clock);
    document.title = (state.status === "waiting" ? "(!) " : "") + "Kickoff";
  }
  // The mockups stay on screen while the agent works on them.
  if (state.mockups) {
    const first = !board;
    if (first) {
      board = mockupBoard(state);
      document.body.classList.add("mockup-step");
      $("main").replaceChildren(...board.nodes);
    }
    board.update(state, fresh || first);
    if (first) board.resume();
    return;
  }
  if (!fresh) return;
  board = null;
  document.body.classList.remove("mockup-step");
  $("main").replaceChildren(...views[state.status](state).filter(Boolean));
}

let current = {};       // the newest state
let openStep = "";      // the step whose history is open
let shownHistory = "";  // what the history panel shows now

// drawSteps keeps the buttons it made, so a new state doesn't take the focus.
function drawSteps(state) {
  current = state;
  const steps = state.steps || [], items = $("steps").children;
  if (items.length !== steps.length) $("steps").replaceChildren(...steps.map((s) => {
    const step = h("button", { type: "button", onclick: () => showHistory(openStep === s.phase ? "" : s.phase) });
    step.setAttribute("aria-controls", "history");
    return h("li", {}, step);
  }));
  steps.forEach((s, i) => {
    items[i].className = s.status;
    items[i].firstChild.replaceChildren(h("strong", {}, `${i + 1}. ${s.title}`),
      h("small", { className: "state" }, stateNames[s.status]), ...(s.detail ? [h("small", {}, s.detail)] : []));
  });
  drawHistory();
}

function showHistory(phase) {
  openStep = phase;
  drawHistory();
}

// drawHistory fills the panel under the steps. It never touches the open
// question, so typed text and the mockup stay as they are.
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
  panel.replaceChildren(h("h2", {}, step.title),
    ...(step.approvedAt ? [h("p", {}, `Approved in an earlier run by ${step.approvedBy}, ${new Date(step.approvedAt).toLocaleString()}.`)] : []),
    rows.length ? h("ol", {}, rows) : h("p", {}, "Nothing happened in this step in this run."
      + (step.status === "done" && !step.approvedAt ? " It was done before; the progress file doesn't record who approved it." : "")));
  panel.scrollTop = top;
}

// closeHistory is for Esc, pressed here or in the mockup.
function closeHistory() {
  if (!openStep) return;
  const at = (current.steps || []).findIndex((s) => s.phase === openStep);
  showHistory("");
  if (at >= 0) $("steps").children[at].firstChild.focus();
}
document.addEventListener("keydown", (e) => { if (e.key === "Escape") closeHistory(); });

function elapsed(started) {
  const s = Math.max(0, Math.round((Date.now() - started) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

const views = {
  running(state) {
    if (!state.agent) return [h("h2", {}, "Working ...")];
    const time = h("span", {});
    const tick = () => { time.textContent = elapsed(state.started); };
    tick();
    clock = setInterval(tick, 1000);
    return [h("h2", {}, agentNames[state.phase] + " ..."),
      h("p", {}, "Running for ", time, ". This can take a few minutes; the page changes by itself when it is ready."),
      state.feedback ? h("p", {}, "Your feedback: " + state.feedback) : null];
  },
  failed: (state) => [h("h2", {}, "Something went wrong"),
    h("pre", { className: "error" }, state.error),
    h("p", {}, "Every step you approved is kept."),
    state.phase === "mockup" && (state.comments || []).some((c) => c.state === "new")
      ? h("p", {}, "Your comments are kept too. “Try again” sends the same ones again.") : null,
    h("div", { className: "actions" }, button("Try again", () => send(state, "retry"), true), stopButton(state))],
  stopped: (state) => [h("h2", {}, "Stopped"),
    state.notes ? h("pre", {}, state.notes) : null,
    h("p", {}, "Every step you approved is kept. To continue at the same step, run this in the terminal:"),
    h("pre", {}, "gh optivem kickoff --ui")],
  done: (state) => [h("h2", {}, "All steps are done"),
    h("p", {}, "The stories are in your tracker. Build them one at a time from the terminal:"),
    h("pre", {}, "gh optivem implement <issue>"),
    h("p", {}, (state.commits ? "The commits are only on this computer until you run git push."
      : "Commit the approved files yourself.") + " You can close this page."),
    state.files ? h("ul", {}, state.files.map((f) => h("li", {}, h("code", {}, f)))) : null,
    state.notes ? h("p", { className: "error" }, state.notes) : null],
  waiting(state) {
    if (state.describe) return describe(state);
    if (state.stories) return stories(state);
    if (state.question) return question(state);
    if (state.askZip) return askZip(state);
    return [state.notes ? h("p", { className: "error" }, state.notes) : null, ...review(state)];
  },
};

function review(state) {
  if (state.phase === "description") return description(state);
  if (state.phase === "use-case-diagram") return [h("h2", {}, "Check the use case diagram"),
    h("p", {}, "Check the screen to use case table, the diagram and the external systems."),
    ...state.docs.map((d) => article(d, true)), ...answers(state)];
  return [h("h2", {}, "Check the use cases"),
    h("p", {}, "Check the criteria (UC-NNN.M) closely: the tests are built from them."),
    ...state.docs.map((d, i) => article(d, i === 0)), ...answers(state)];
}

function button(text, onclick, primary) {
  return h("button", { type: "button", onclick, className: primary ? "primary" : "" }, text);
}

const stopButton = (state) => button("Stop for now", () => send(state, "stop"));

function describe(state) {
  const box = h("textarea", { id: "text", rows: 10, value: drafts.describe || "", oninput: () => { drafts.describe = box.value; } });
  return [h("h2", {}, "Describe your product"),
    h("p", {}, "Write a few informal sentences: who uses it, what they do with it, and what is out of scope."),
    h("label", { htmlFor: "text" }, "Description"), box,
    h("div", { className: "actions" }, button("Save", () => send(state, "describe", box.value), true), stopButton(state))];
}

function question(state) {
  return [h("h2", {}, state.startOver ? "Start the mockups again" : "Your mockups"),
    state.notes ? h("pre", {}, state.notes) : null,
    h("p", {}, state.question),
    h("div", { className: "actions" }, button("Yes", () => send(state, "yes")), button("No", () => send(state, "no")), leaveButton(state)), typedNote(state)];
}

// leaveButton ends the questions: the run, or only "Start the mockups again".
const leaveButton = (state) => (state.startOver ? button("Go back, change nothing", () => send(state, "stop")) : stopButton(state));

// typedNote says what replacing the mockups also throws away.
function typedNote(state) {
  if (!state.startOver || !hasTyped()) return null;
  return h("p", {}, "The text you typed at the last step and did not save or send is dropped too, once the mockups are replaced.");
}

function askZip(state) {
  const command = "gh optivem kickoff --ui" + (state.replaces ? " --redo mockup --from-scratch" : "") + " --mockups <folder>";
  const picker = h("input", { type: "file", accept: ".zip", hidden: true, onchange: () => {
    const [file] = picker.files;
    picker.value = ""; // so the same file can be picked again
    if (file) sendZip(state, file, sending);
  } });
  const sending = h("p", { hidden: true }, "Sending the file to kickoff on this computer ...");
  return [h("h2", {}, "Pick your mockups"),
    state.notes ? h("pre", { className: "error" }, state.notes) : null,
    h("p", {}, "Pick the .zip file that holds them, as images or HTML pages. Is it a folder? Zip it first, or stop kickoff and give the folder in the terminal:"),
    h("pre", {}, command),
    picker, sending,
    h("div", { className: "actions" }, button("Browse ...", () => picker.click(), true), leaveButton(state)), typedNote(state)];
}

async function sendZip(state, file, sending) {
  notice("");
  if (file.size > state.maxZip) {
    notice(`This file is too large: a zip can be at most ${Math.floor(state.maxZip / 1048576)} MB. Pick another one.`);
    return;
  }
  const buttons = [...document.querySelectorAll(".actions button")];
  buttons.forEach((b) => { b.disabled = true; });
  sending.hidden = false;
  try {
    await call("/api/mockups?ask=" + state.ask, { method: "POST", type: "application/zip", body: file });
  } catch (e) {
    notice(e.status ? e.message : "The file did not arrive. Is it still there, and is the command still running in the terminal?");
    buttons.forEach((b) => { b.disabled = false; });
    sending.hidden = true;
  }
}

function description(state) {
  const file = state.docs[0].text;
  const draft = drafts.description; // { text, file }: what was typed, and the file it was typed over
  const box = h("textarea", { id: "text", rows: 12, value: draft ? draft.text : file,
    oninput: () => { drafts.description = { text: box.value, file: draft ? draft.file : file }; } });
  const changed = !draft || draft.file === file ? null : h("div", { className: "error" },
    "The file changed after you started typing. Your text below replaces it when you approve or stop. The file now says:",
    h("pre", {}, file),
    button("Use the text of the file", () => { delete drafts.description; $("main").replaceChildren(...description(state).filter(Boolean)); }));
  return [h("h2", {}, "Check your description"),
    h("p", {}, "Everything else is built on it. You can edit it here; your changes are saved when you approve or stop."),
    changed, h("label", { htmlFor: "text" }, state.docs[0].path), box,
    commitNote(state),
    h("div", { className: "actions" }, button(approveText(state), () => send(state, "approve", box.value), true),
      button("Stop for now", () => send(state, "stop", box.value)))];
}

const approveText = (state) => (state.commits ? "Approve and commit" : "Approve");

function commitNote(state) {
  if (!state.files) return null;
  // Folded at the mockups, where the list would take the mockup's space.
  if (state.phase === "mockup") return h("details", { className: "commit" },
    h("summary", {}, `Approving commits ${state.files.length} file${state.files.length === 1 ? "" : "s"} (not pushed): show them`),
    h("ul", {}, state.files.map((f) => h("li", {}, h("code", {}, f)))));
  return h("div", { className: "commit" }, "Approving commits these files (they are not pushed):",
    h("ul", {}, state.files.map((f) => h("li", {}, h("code", {}, f)))));
}

// unfinishedNote lists what "Commit and stop" commits; show brings it up to date.
function unfinishedNote() {
  const summary = h("summary", {}), list = h("ul", {});
  return { el: h("details", { className: "commit" }, summary, list),
    show(files) {
      summary.textContent = files.length ? `“Commit and stop” commits ${files.length} file${files.length === 1 ? "" : "s"} without an approval. To continue on another computer, run git push after it.`
        : "“Commit and stop”: nothing to commit now";
      list.replaceChildren(...files.map((f) => h("li", {}, h("code", {}, f))));
    } };
}

// decide holds the buttons that end a step. refuse returns why it can't be
// approved yet, or "". unfinished is "Commit and stop": its note and what the
// button does. It is only there when kickoff commits.
function decide(state, refuse, unfinished) {
  return [h("div", { className: "commits" }, commitNote(state), state.commits ? unfinished.note.el : null),
    h("div", { className: "actions" }, button(approveText(state), () => {
      const why = refuse();
      if (why) { notice(why); return; }
      send(state, "approve");
    }, true), state.commits ? button("Commit and stop", unfinished.commit) : null, stopButton(state),
    button("Start the mockups again", () => send(state, "start-over")))];
}

function answers(state) {
  const box = h("textarea", { id: "text", rows: 3, value: drafts[state.phase] || "", oninput: () => { drafts[state.phase] = box.value; } });
  const note = unfinishedNote();
  note.show(state.unfinished || []);
  // The server refuses "Commit and stop" while the box holds text.
  return [...decide(state, () => (box.value.trim() ? "You wrote feedback that was not sent. Send it, or clear the box to approve." : ""),
    { note, commit: () => send(state, "commit", box.value) }),
    h("label", { htmlFor: "text" }, "What should change?"), box,
    state.commits ? h("p", { className: "soft" }, "Text in this box is only on this page until you send it. “Commit and stop” does not keep it, so it asks you to send it or clear the box first.") : null,
    h("div", { className: "actions" }, button("Send feedback", () => send(state, "feedback", box.value)))];
}

function stories(state) {
  return [h("h2", {}, state.stories.length === 1 ? "Create 1 story?" : `Create ${state.stories.length} stories?`),
    h("p", {}, "Each becomes a ticket in your tracker, in this order. This can't be undone from here."),
    ...state.stories.map((s, i) => h("article", {}, h("details", {},
      h("summary", {}, `${i + 1}. ${s.title} (covers ${s.covers.join(", ")})`), markdown(s.body)))),
    h("div", { className: "actions" }, button("Create the stories", () => send(state, "approve"), true), stopButton(state))];
}

function article(doc, open) {
  return h("article", {}, h("details", { open }, h("summary", {}, doc.path), markdown(doc.text)));
}

// markdown draws the parts of Markdown the kickoff files use.
function markdown(text) {
  const out = h("div", {});
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  let i = 0;
  if (lines[0] === "---") { // frontmatter
    const end = lines.indexOf("---", 1);
    if (end > 0) i = end + 1;
  }
  const special = /^\s*(```|#{1,6}\s|[-*+]\s|\d+[.)]\s|\|)/;
  while (i < lines.length) {
    const line = lines[i];
    let m;
    if (!line.trim()) {
      i++;
    } else if ((m = line.match(/^\s*(`{3,})\s*(\w*)/))) {
      const code = [];
      for (i++; i < lines.length && !lines[i].trim().startsWith(m[1]); i++) code.push(lines[i]);
      i++;
      const source = h("pre", {}, code.join("\n"));
      const drawing = m[2] === "mermaid" ? diagram(code) : null;
      out.append(...(drawing ? [drawing, h("details", {}, h("summary", {}, "Source of the diagram"), source)] : [source]));
    } else if ((m = line.match(/^(#{1,6})\s+(.*)/))) {
      out.append(inline(h("h" + Math.min(6, m[1].length + 1), {}), m[2]));
      i++;
    } else if (line.trim().startsWith("|")) {
      const table = h("table", {});
      for (; i < lines.length && lines[i].trim().startsWith("|"); i++) {
        const cells = lines[i].trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
        if (cells.every((c) => /^:?-+:?$/.test(c))) continue;
        table.append(h("tr", {}, cells.map((c) => inline(h(table.rows.length ? "td" : "th", {}), c))));
      }
      out.append(table);
    } else if ((m = line.match(/^(\s*)([-*+]|\d+[.)])\s+(.*)/))) {
      const ordered = /\d/.test(m[2]);
      const list = h(ordered ? "ol" : "ul", {});
      const indent = m[1].length;
      if (ordered) list.start = parseInt(m[2], 10);
      if (indent) list.style.marginLeft = indent / 2 + "em";
      while (i < lines.length && (m = lines[i].match(/^(\s*)([-*+]|\d+[.)])\s+(.*)/)) && m[1].length === indent && /\d/.test(m[2]) === ordered) {
        let item = m[3];
        for (i++; i < lines.length && lines[i].trim() && !special.test(lines[i]); i++) item += " " + lines[i].trim();
        list.append(inline(h("li", {}), item));
      }
      out.append(list);
    } else {
      let para = line.trim();
      for (i++; i < lines.length && lines[i].trim() && !special.test(lines[i]); i++) para += " " + lines[i].trim();
      out.append(inline(h("p", {}), para));
    }
  }
  return out;
}

function inline(el, text) {
  for (const part of text.split(/(`[^`]+`|\*\*[^*]+\*\*)/)) {
    if (/^`.+`$/.test(part)) el.append(h("code", {}, part.slice(1, -1)));
    else if (/^\*\*.+\*\*$/.test(part)) el.append(h("strong", {}, part.slice(2, -2)));
    else if (part) el.append(part);
  }
  return el;
}

const shapes = [["([", "])"], ["[[", "]]"], ["[(", ")]"], ["((", "))"], ["{{", "}}"], ["[/", "/]"], ["[\\", "\\]"], ["[", "]"], ["(", ")"], ["{", "}"], [">", "]"]];

// flowchart reads the nodes and arrows of a mermaid flowchart. Lines it can't
// read are counted, and the page says so.
function flowchart(lines) {
  const nodes = new Map(), edges = [];
  let depth = 0, title = "", unread = 0;
  const clean = (t) => t.trim().replace(/^["'/\\]+|["'/\\]+$/g, "").replace(/<br\s*\/?>/gi, " ").trim();
  function node(s) {
    const id = s.t.match(/^\s*([\p{L}\p{N}_]+(?:-[\p{L}\p{N}_]+)*)/u);
    if (!id) return null;
    s.t = s.t.slice(id[0].length);
    const n = nodes.get(id[1]) || { id: id[1], text: id[1], inside: depth > 0 };
    const shape = shapes.find(([open]) => s.t.startsWith(open));
    if (shape) {
      const quoted = s.t.slice(shape[0].length).match(/^\s*"[^"]*"\s*/);
      const end = s.t.indexOf(shape[1], shape[0].length + (quoted ? quoted[0].length : 0));
      if (end < 0) return null;
      n.text = clean(s.t.slice(shape[0].length, end));
      n.inside = depth > 0;
      s.t = s.t.slice(end + shape[1].length);
    }
    s.t = s.t.replace(/^:::\S+/, "");
    nodes.set(n.id, n);
    return n;
  }
  function group(s) {
    const all = [node(s)];
    while (all[all.length - 1] && /^\s*&/.test(s.t)) {
      s.t = s.t.replace(/^\s*&/, "");
      all.push(node(s));
    }
    return all.includes(null) ? null : all;
  }
  for (const raw of lines) {
    const line = raw.trim().replace(/;$/, "");
    if (!line || /^(%%|classDef\s|class\s|style\s|linkStyle\s|direction\s|click\s|flowchart\b|graph\b)/.test(line)) continue;
    if (/^subgraph\b/.test(line)) {
      const m = line.match(/^subgraph\s+(?:[^\s[]+\s*\[(.*)\]|(.*))$/);
      if (m && !title) title = clean(m[1] || m[2] || "");
      depth++;
      continue;
    }
    if (line === "end") { depth--; continue; }
    const s = { t: line };
    let from = group(s);
    while (from && s.t.trim()) {
      const plain = s.t.match(/^\s*<?(?:-{2,}[>xo]|-{3,}|={2,}>|={3,}|-\.+->?)\s*(?:\|([^|]*)\|)?/);
      const named = plain ? null : s.t.match(/^\s*<?(?:--|==|-\.)\s*(.+?)\s*(?:-{2,}>?|={2,}>?|\.+->?)(?=[\s\p{L}\p{N}_])/u);
      const arrow = plain || named;
      if (!arrow) { from = null; break; }
      s.t = s.t.slice(arrow[0].length);
      const to = group(s);
      if (to) for (const a of from) for (const b of to) edges.push({ a, b, text: clean(arrow[1] || "") });
      from = to;
    }
    if (!from) unread++;
  }
  return { nodes: [...nodes.values()], edges, title, unread };
}

// diagram draws a use case diagram: who starts a use case on the left, the
// system's use cases in the middle, the other systems on the right.
function diagram(lines) {
  const { nodes, edges, title, unread } = flowchart(lines);
  if (!nodes.some((n) => n.inside)) return null;
  const svg = (tag, attrs, ...children) => {
    const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    el.append(...children);
    return el;
  };
  const row = 62, width = 210, height = 44, left = 20, middle = 370, right = 760;
  const starts = new Set(edges.filter((e) => !e.a.inside && e.b.inside).map((e) => e.a));
  const columns = [[left, nodes.filter((n) => !n.inside && starts.has(n))], [middle, nodes.filter((n) => n.inside)], [right, nodes.filter((n) => !n.inside && !starts.has(n))]];
  const rows = Math.max(...columns.map(([, c]) => c.length));
  const total = rows * row + 60;
  const picture = svg("svg", { viewBox: `0 0 ${right + width + 20} ${total}`, width: right + width + 20, role: "img", "aria-label": "Use case diagram" });
  picture.append(svg("rect", { class: "frame", x: middle - 25, y: 5, width: width + 90, height: total - 10, rx: 6 }), svg("text", { x: middle - 12, y: 25 }, title));
  for (const [x, column] of columns) column.forEach((n, i) => { n.x = x; n.y = 40 + ((rows - column.length) * row) / 2 + i * row; });
  const boxes = svg("g", {});
  for (const n of nodes) {
    const words = n.text.split(/\s+/), out = [""];
    for (const w of words) {
      if ((out[out.length - 1] + " " + w).trim().length > 28 && out.length < 2) out.push(w);
      else out[out.length - 1] = (out[out.length - 1] + " " + w).trim();
    }
    boxes.append(svg("rect", { class: n.inside ? "inside" : "outside", x: n.x, y: n.y, width, height, rx: n.inside ? 22 : 3 }),
      ...out.map((t, i) => svg("text", { x: n.x + width / 2, y: n.y + height / 2 + 5 + (i - (out.length - 1) / 2) * 15, "text-anchor": "middle" }, t.length > 32 ? t.slice(0, 31) + "…" : t)),
      svg("title", {}, n.text));
  }
  for (const { a, b, text } of edges) {
    const ay = a.y + height / 2, by = b.y + height / 2;
    let d, lx, ly = (ay + by) / 2 - 4;
    if (a.x === b.x) { // between two use cases, e.g. an include
      const x = a.x + width;
      d = `M${x} ${ay} C${x + 45} ${ay} ${x + 45} ${by} ${x} ${by}`;
      lx = x + 8;
    } else {
      const [from, to] = a.x < b.x ? [a.x + width, b.x] : [a.x, b.x + width];
      d = `M${from} ${ay} L${to} ${by}`;
      lx = (from + to) / 2 - 20;
    }
    picture.append(svg("path", { class: "edge", d }), svg("text", { class: "label", x: lx, y: ly }, text));
  }
  picture.append(boxes);
  return h("figure", {}, picture, h("figcaption", { className: "soft" }, "Simplified drawing of the diagram in the file."
    + (unread ? ` ${unread} line${unread === 1 ? "" : "s"} of its source could not be drawn: check the source below.` : "")));
}

if (secret) poll();
else {
  $("main").replaceChildren(h("h2", {}, "This address is incomplete"),
    h("p", {}, "Open the full address kickoff printed in the terminal, including the part after the #."));
}

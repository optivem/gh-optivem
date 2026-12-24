"use strict";
// The mockup step of the review page: the pages, the shown mockup and the
// comments on it. A mockup is not trusted. Its messages can say which page is
// shown, how far it is scrolled, where the user clicked and that they pressed
// Esc, which only closes an open history; every other thing is done with this
// page's own buttons. Their text only becomes text nodes.

// mockupMessage returns a checked copy of a message from a mockup, or null.
function mockupMessage(event, frame, origin) {
  const d = event.data;
  if (!frame.contentWindow || event.source !== frame.contentWindow || event.origin !== origin) return null;
  if (d === null || typeof d !== "object") return null;
  const text = (v, max) => typeof v === "string" && v.length <= max;
  const number = (v, min, max) => typeof v === "number" && v >= min && v <= max;
  const page = text(d.page, 2000) ? pageOf(d.page) : null;
  if (!page) return null;
  if (d.type === "escape") return { type: "escape", page };
  if (d.type === "pick") {
    if (!text(d.element, 2000) || !text(d.label, 200) || !number(d.x, 0, 1) || !number(d.y, 0, 1) || !number(d.left, 0, 1e5) || !number(d.top, 0, 1e5)) return null;
    return { type: "pick", page, element: d.element, label: d.label, x: d.x, y: d.y, left: d.left, top: d.top };
  }
  if (d.type !== "ready" && d.type !== "place") return null;
  if (!Array.isArray(d.scroll) || d.scroll.length > 20) return null;
  const scroll = [];
  for (const s of d.scroll) {
    if (s === null || typeof s !== "object" || !text(s.element, 5000) || !number(s.x, -1e7, 1e7) || !number(s.y, -1e7, 1e7)) return null;
    scroll.push({ element: s.element, x: s.x, y: s.y });
  }
  return { type: d.type, page, scroll };
}

// pageOf splits an address such as "/shop/order.html?state=empty" into the
// mockup's file and the rest, or returns null.
function pageOf(address) {
  const m = /^\/([^?#]*)(.*)$/s.exec(address);
  if (!m) return null;
  try {
    const file = decodeURIComponent(m[1]);
    return { file: file === "" || file.endsWith("/") ? file + "index.html" : file, query: m[2] };
  } catch {
    return null;
  }
}

const isImage = (file) => /\.(png|jpe?g|gif|webp|svg)$/i.test(file);

// A plain anchor (#top) is the same page; an app's own address (#/orders) isn't.
const samePage = (a, b) => a.file === b.file && a.query.replace(/#(?![/!]).*$/, "") === b.query.replace(/#(?![/!]).*$/, "");

// boxRequest is what saving the open comment box asks for: { id, text, page,
// query, element, label, x, y, after }.
function boxRequest(w) {
  const { id, text, page, query, element, label, x, y, after } = w;
  return id ? { action: "edit", id, text } : { action: "add", text, page, query, element, label, x, y, after };
}

// typedComments is the text that is only on this page: the general box and the
// open comment box. "Commit and stop" sends it along, to be kept.
function typedComments(general, writing) {
  const typed = {};
  if (general.trim()) typed.text = general;
  if (writing?.text.trim()) typed.comment = boxRequest(writing);
  return typed;
}

// unfinishedFiles lists what "Commit and stop" commits: typed text is saved to
// the comments file first.
function unfinishedFiles(state, typed) {
  const files = state.unfinished || [];
  return (typed.text || typed.comment) && !files.includes(state.commentsFile) ? [...files, state.commentsFile].sort() : files;
}

// These outlive the board, e.g. when a failure takes its place on the page.
let place = null;    // the page the user is on: { file, query, scroll }
let writing = null;  // the open comment box: { id, text, page, query, element, label, x, y, after }
let commenting = false;

const typedAt = ["mockup", "use-case-diagram", "use-cases"]; // the steps with a feedback box

// hasTyped reports text of these steps that is only on this page.
const hasTyped = () => Boolean(writing?.text.trim()) || typedAt.some((step) => drafts[step]?.trim());

// forgetOldMockups drops what belongs to mockups that were replaced.
function forgetOldMockups(state) {
  mockupSet = state.mockupSet || 0;
  typedAt.forEach((step) => { delete drafts[step]; });
  place = writing = board = null;
}

// mockupBoard draws the step once. update(state, fresh) brings it up to date
// without redrawing what the user works in; fresh says that the step itself
// changed: a new question, or an agent that started.
function mockupBoard(state) {
  let current = state, files = new Map(), comments = [], drawn = "", back = null, find = 0, opened = false;
  let working = null; // the line that says the agent works
  const stopping = { note: unfinishedNote(), commit: commitAndStop };

  const heading = h("h2", {}, "Try the mockups");
  const intro = h("p", {}, "Use the product as each kind of user. The mockups are throwaway: they show what to build.");
  const link = h("a", { target: "_blank", rel: "noopener noreferrer" }, "Open in its own tab");
  const mode = button("Comment on the mockup", () => { commenting = !commenting; show(); });
  const frame = h("iframe", { title: "Mockup" });
  // No top navigation: a mockup can't replace this page.
  frame.setAttribute("sandbox", "allow-scripts allow-same-origin allow-forms allow-modals allow-popups");
  const box = h("form", { className: "comment-box", hidden: true, onsubmit: (e) => { e.preventDefault(); save(); } });
  const stage = h("div", { className: "stage" }, frame, box);
  const pages = h("nav", { className: "pages", ariaLabel: "Mockup pages" });
  const list = h("section", { className: "comments", ariaLabel: "Comments" });
  const notes = h("p", { className: "error", hidden: true });
  const slot = h("div", { className: "decide" }); // the answers, or what the agent does
  const general = h("textarea", { id: "text", rows: 3, value: drafts.mockup || "", oninput: () => { drafts.mockup = general.value; counts(); } });
  const add = button("Add to the comments", () => change({ action: "add", text: general.value }, clearGeneral));
  const sendAll = button("Send", sendComments);

  const addressOf = (page) => current.mockupsUrl + "/" + page.file.split("/").map(encodeURIComponent).join("/");
  const titleOf = (page) => files.get(page.file)?.title || page.file;
  const unsent = () => comments.filter((c) => c.state === "new").length;

  function mark() {
    for (const [file, { entry }] of files) {
      if (file === place?.file) entry.setAttribute("aria-current", "page");
      else entry.removeAttribute("aria-current");
    }
    if (place) link.href = addressOf(place) + place.query;
  }

  // open loads a page. Taking the frame out makes it load the same address too.
  function open(page, scroll) {
    place = { file: page.file, query: page.query || "", scroll: scroll || [] };
    back = scroll ? { ...place } : null;
    frame.remove();
    frame.src = addressOf(place) + (isImage(place.file) ? "?kickoff-image" : place.query);
    stage.prepend(frame);
    mark();
  }

  function setPages(all) {
    files = new Map();
    pages.replaceChildren();
    let group, items;
    for (const page of all) {
      if (page.group !== group) {
        group = page.group;
        items = h("ul", {});
        pages.append(h("h3", {}, group), items);
      }
      const entry = h("button", { type: "button", title: page.file, onclick: () => { find = 0; open(page); } }, page.title);
      files.set(page.file, { entry, title: page.title });
      items.append(h("li", {}, entry));
    }
    mark();
  }

  // show gives the mockup its pins and the comment mode.
  function show(more) {
    mode.setAttribute("aria-pressed", commenting);
    mode.classList.toggle("primary", commenting);
    if (!place || !frame.contentWindow) return;
    const pins = comments.filter((c) => c.state !== "resolved" && c.page && samePage({ file: c.page, query: c.query || "" }, place))
      .map((c) => ({ id: c.id, element: c.element || "", x: c.x, y: c.y, state: c.state }));
    // Only a page from the mockups' address gets it.
    frame.contentWindow.postMessage({ type: "show", commenting, pins, ...more }, current.mockupsUrl);
  }

  addEventListener("message", (event) => {
    if (board?.frame !== frame) return; // an older board
    const m = mockupMessage(event, frame, current.mockupsUrl);
    if (!m) return;
    if (m.type === "escape") { closeHistory(); return; }
    if (m.type === "pick") {
      if (!commenting) return;
      // A click never throws away what was typed.
      if (writing?.text.trim()) { box.querySelector("p").hidden = false; return; }
      write({ text: "", page: m.page.file, query: isImage(m.page.file) ? "" : m.page.query, element: m.element, label: m.label, x: m.x, y: m.y }, m);
      return;
    }
    const moved = !place || !samePage(m.page, place);
    place = { ...m.page, scroll: m.scroll };
    mark();
    if (m.type === "ready") {
      const more = {};
      if (back && samePage(back, place)) more.scroll = back.scroll;
      if (find) more.find = find;
      back = null;
      find = 0;
      show(more);
    } else if (moved) show();
  });

  // The box to write a comment in, over the mockup but not part of it.
  function write(comment, at) {
    writing = comment;
    const area = h("textarea", { id: "comment", rows: 3, value: comment.text, oninput: () => { comment.text = area.value; counts(); },
      onkeydown: (e) => {
        if (e.key === "Escape" && !area.value.trim()) { e.stopPropagation(); close(); } // an open history stays
        if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) save();
      } });
    box.replaceChildren(h("label", { htmlFor: "comment" }, (comment.id ? `Comment ${comment.id}: ` : "Comment on ") + whereOf(comment)), area,
      h("div", { className: "tools" }, h("button", { type: "submit", className: "primary" }, "Save"), button("Cancel", close)),
      h("p", { className: "soft", hidden: true }, "Save or cancel this comment before you click something else."));
    box.hidden = false;
    box.style.left = Math.max(0, Math.min(at ? at.left + 12 : 12, stage.clientWidth - box.offsetWidth - 4)) + "px";
    box.style.top = Math.max(0, Math.min(at ? at.top + 12 : 12, stage.clientHeight - box.offsetHeight - 4)) + "px";
    counts();
    focusBox();
  }
  const focusBox = () => box.querySelector("textarea")?.focus();
  function close() {
    writing = null;
    box.hidden = true;
    box.replaceChildren();
    counts();
    mode.focus();
  }
  function save() {
    const w = writing;
    if (!w) return;
    change(boxRequest(w), () => { if (writing === w) close(); });
  }

  // change asks the server; the new list comes with the next state.
  async function change(what, done) {
    notice("");
    try {
      await call("/api/comment", { method: "POST", body: JSON.stringify(what) });
      if (done) done(what);
    } catch (e) {
      notice(e.status ? e.message : "Kickoff did not answer. Is the command still running in the terminal?");
    }
  }
  function clearGeneral(sentText) {
    if (general.value === sentText.text) { general.value = ""; delete drafts.mockup; }
    counts();
  }

  const unfinished = () => (writing?.text.trim() ? "You are still writing a comment. Save or cancel it first." : "");
  async function sendComments() {
    if (unfinished()) { notice(unfinished()); focusBox(); return; }
    const text = general.value;
    sendAll.disabled = true;
    if (await send(current, "feedback", text)) clearGeneral({ text });
    else counts();
  }

  async function commitAndStop() {
    const w = writing, typed = typedComments(general.value, w);
    if (await send(current, "commit", typed.text, typed.comment) && writing === w) writing = null; // it is in the list now
  }

  function counts() {
    stopping.note.show(unfinishedFiles(current, typedComments(general.value, writing)));
    const n = unsent() + (general.value.trim() ? 1 : 0);
    sendAll.textContent = n ? `Send ${n} comment${n === 1 ? "" : "s"}` : "Send";
    sendAll.disabled = !n || Boolean(working);
    add.disabled = !general.value.trim();
  }

  const whereOf = (c) => (!c.page ? "the mockups as a whole"
    : titleOf({ file: c.page }) + (c.element ? ", " + (c.label ? `“${c.label}”` : "an element") : ""));

  function drawComments() {
    const item = (c) => {
      const gone = c.page && !files.has(c.page);
      const target = !c.page || gone ? h("span", {}, whereOf(c) + (gone ? " (this page is gone)" : ""))
        : h("button", { type: "button", className: "where", title: "Show it in the mockup", onclick: () => {
          const page = { file: c.page, query: c.query || "" };
          if (samePage(page, place)) show({ find: c.id });
          else { open(page); find = c.id; }
        } }, whereOf(c));
      const again = () => {
        if (unfinished()) { notice(unfinished()); focusBox(); return; }
        write({ text: c.state === "unanswered" ? c.text : "", page: c.page, query: c.query, element: c.element, label: c.label, x: c.x, y: c.y, after: c.id });
      };
      const edit = () => {
        if (unfinished()) { notice(unfinished()); focusBox(); return; }
        write({ ...c });
      };
      const state = {
        new: ["Not sent yet"], sending: ["The agent is working on it"], answered: ["Reply"], unanswered: ["Not answered"], resolved: ["Resolved"],
      }[c.state];
      return h("li", { className: c.state },
        h("div", {}, h("strong", { className: "number" }, String(c.id)), " ", target),
        h("p", {}, c.text),
        h("p", { className: "reply" }, h("strong", {}, state[0]), c.reply ? ": " + c.reply : null, c.note ? ": " + c.note : null),
        c.state === "new" ? h("div", { className: "tools" }, button("Edit", edit), button("Delete", () => change({ action: "delete", id: c.id }))) : null,
        c.state === "answered" || c.state === "unanswered"
          ? h("div", { className: "tools" }, button("Resolve", () => change({ action: "resolve", id: c.id })), button("Comment again", again)) : null);
    };
    const resolved = comments.filter((c) => c.state === "resolved"), open_ = comments.filter((c) => c.state !== "resolved");
    const wasOpen = list.querySelector("details")?.open;
    list.replaceChildren(h("h3", {}, "Comments"),
      comments.length ? h("ol", {}, open_.map(item))
        : h("p", { className: "soft" }, "None yet. Press “Comment on the mockup” and click what you mean, or write a general comment below."),
      ...(resolved.length ? [h("details", { open: Boolean(wasOpen) }, h("summary", {}, `Resolved (${resolved.length})`), h("ol", {}, resolved.map(item)))] : []));
  }

  function agentLine() {
    const time = h("span", { ariaLive: "off" });
    const tick = () => { time.textContent = current.started ? " Running for " + elapsed(current.started) + "." : ""; };
    tick();
    clock = setInterval(tick, 1000);
    return h("p", { className: "working" }, h("strong", {}, "The agent is updating the mockups."), time,
      " You can look around and add comments: they wait for your next Send. The mockup may change under you; it is loaded again when the agent is done.");
  }

  function update(next, fresh) {
    current = next;
    const changed = JSON.stringify([next.comments, fresh && next.mockups]);
    comments = next.comments || [];
    if (fresh) {
      notes.textContent = next.notes || "";
      notes.hidden = !next.notes;
      const running = next.status === "running";
      working = running ? agentLine() : null;
      slot.replaceChildren(...(working ? [working] : decide(next, () => unfinished()
        || (general.value.trim() ? "You wrote a general comment that was not sent. Send it, or clear the box to approve." : ""), stopping)).filter(Boolean));
      if (!opened || !running) {
        setPages(next.mockups);
        const start = next.mockups.find((p) => p.start) || next.mockups[0];
        stage.hidden = mode.hidden = link.hidden = !start;
        intro.textContent = start ? intro.textContent : "docs/mockups holds no page or image.";
        const gone = place && !files.has(place.file);
        // The user may have gone on to a page that is not in the list yet.
        if (gone && start) notice(`The page ${place.file} is gone after the update, so this is the first page.`);
        if (start) {
          if (place && !gone) open(place, place.scroll);
          else open(start);
        } else place = null;
        opened = true;
      }
    }
    if (changed !== drawn) {
      drawn = changed;
      drawComments();
      show();
    }
    counts();
  }

  return { frame, update,
    nodes: [notes, h("div", { className: "side" }, pages, list),
      h("section", { className: "mockup" }, h("div", { className: "bar" }, heading, intro, mode, link), stage),
      h("section", { className: "answers" }, slot, h("label", { htmlFor: "text" }, "General comment, about no element"), general,
        h("div", { className: "tools" }, add, sendAll))],
    // A comment that was being written when the board went away.
    resume: () => { if (writing) write(writing); } };
}

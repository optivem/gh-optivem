"use strict";
// The mockups in the middle: the open mockup in its frame, and what a click in
// it does. A mockup is not trusted. Its messages can say which page is shown,
// how far it is scrolled, which part the user pointed at, that they clicked the
// marked part, and that they pressed Esc or Ctrl+I; every other thing is done with this page's own buttons. Their
// text only becomes text nodes. The left navigation is in nav_mockups.js.

// mockupMessage returns a checked copy of a message from a mockup, or null.
function mockupMessage(event, frame, origin) {
  const d = event.data;
  if (!frame.contentWindow || event.source !== frame.contentWindow || event.origin !== origin) return null;
  if (d === null || typeof d !== "object") return null;
  const text = (v, max) => typeof v === "string" && v.length <= max;
  const number = (v, min, max) => typeof v === "number" && v >= min && v <= max;
  const page = text(d.page, 2000) ? pageOf(d.page) : null;
  if (!page) return null;
  if (d.type === "escape" || d.type === "mode") return { type: d.type, page };
  if (d.type === "next") return text(d.element, 2000) ? { type: "next", page, element: d.element } : null;
  if (d.type === "pick") {
    if (!text(d.element, 2000) || !text(d.label, 200) || !number(d.x, 0, 1) || !number(d.y, 0, 1) || typeof d.add !== "boolean") return null;
    return { type: "pick", page, element: d.element, label: d.label, x: d.x, y: d.y, add: d.add };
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

// These outlive the view, e.g. when a question takes its place on the page.
let place = null;    // the page the user is on: { file, query, scroll }
let pointing = true; // a click points at a part instead of using the mockup
let board = null;    // the view, while it is on screen

function forgetMockupPlace() { place = null; routes.chosen = null; }
const titleOfMockup = (file) => (current.mockups || []).find((p) => p.file === file)?.title || file;
const hasMockup = (file) => Boolean(board) && (current.mockups || []).some((p) => p.file === file);
const isMockupOpen = (m) => Boolean(place) && samePage({ file: m.page, query: m.query || "" }, place);
function toggleMode() { board?.setMode(!pointing); }
// showMockup opens the page of a message and scrolls to the first part it is about.
function showMockup(m) { board?.show(m); }

function mockupsView(state) {
  let mark = null, back = null, find = null;
  const frame = h("iframe", { title: "Mockup" });
  // No top navigation: a mockup can't replace this page.
  frame.setAttribute("sandbox", "allow-scripts allow-same-origin allow-forms allow-modals allow-popups");
  const tryIt = button("Try it", () => setMode(false)), point = button("Point at it", () => setMode(true));
  const modes = h("div", { className: "toggle" }, tryIt, point);
  modes.setAttribute("role", "group");
  modes.setAttribute("aria-label", "What a click in the mockup does");
  tryIt.title = "Ctrl+I";
  point.title = "Ctrl+I. With the keyboard: in the mockup, the arrow keys go through its parts and Enter picks one.";
  const about = h("p", {});
  const link = h("a", { target: "_blank", rel: "noopener noreferrer" }, "Open in its own tab");
  const none = h("p", { className: "big soft", hidden: true }, "docs/mockups holds no page or image.");

  const addressOf = (page) => state.mockupsUrl + "/" + page.file.split("/").map(encodeURIComponent).join("/");

  function setMode(on) {
    pointing = on;
    tell();
  }

  // open loads a page. Taking the frame out makes it load the same address too.
  function open(page, scroll) {
    if (place && !samePage({ file: page.file, query: page.query || "" }, place)) setParts([]); // they are on the page that was open
    place = { file: page.file, query: page.query || "", scroll: scroll || [] };
    back = scroll ? { ...place } : null;
    frame.remove();
    frame.src = addressOf(place) + (isImage(place.file) ? "?kickoff-image" : place.query);
    $("stage").prepend(frame);
    moved();
  }

  function moved() {
    mockupNav.mark(place?.file);
    routes.arrived(place?.file);
    if (place) link.href = addressOf(place) + place.query;
    drawParts();
  }

  // pins are where the messages on this page point: the ones the agent is not
  // done with, and the last one.
  function pins() {
    const all = (current.messages || []).filter((m) => m.step === "mockup");
    return all.filter((m, i) => m.page && isMockupOpen(m) && (m.state !== "answered" || i === all.length - 1))
      .flatMap((m) => (m.targets || []).map((t) => ({ element: t.element || "", x: t.x, y: t.y, state: m.state })));
  }

  // tell gives the mockup what it shows: the pins, the parts that are attached
  // and what a click does.
  function tell(more) {
    tryIt.setAttribute("aria-pressed", String(!pointing));
    point.setAttribute("aria-pressed", String(pointing));
    about.textContent = pointing ? "Click a part to talk about it. Ctrl+click adds more."
      : "Click through it as a real user would.";
    if (!pointing) routes.tellNext(about);
    if (!place || !frame.contentWindow) return;
    const chosen = partsNow().map((t) => ({ element: t.element, x: t.x, y: t.y }));
    // Only a page from the mockups' address gets it.
    frame.contentWindow.postMessage({ type: "show", pointing, pins: pins(), chosen, next: pointing ? "" : routes.next()?.element || "", ...more }, state.mockupsUrl);
  }

  function hear(event) {
    const m = mockupMessage(event, frame, state.mockupsUrl);
    if (!m) return;
    if (m.type === "escape") { escapePressed(document.activeElement === frame); return; }
    if (m.type === "mode") { toggleMode(); return; }
    if (m.type === "next") {
      if (!pointing && place && m.page.file === place.file) { routes.clicked(m.element); tell(); }
      return;
    }
    if (m.type === "pick") {
      if (pointing) pickPart({ element: m.element, label: m.label, x: m.x, y: m.y }, m.add);
      return;
    }
    const other = !place || !samePage(m.page, place);
    place = { ...m.page, scroll: m.scroll };
    if (other) setParts([]);
    moved();
    if (m.type === "ready") {
      const more = {};
      if (back && samePage(back, place)) more.scroll = back.scroll;
      if (find) more.find = find;
      back = find = null;
      tell(more);
    } else if (other) tell();
  }
  addEventListener("message", hear);

  function update(next) {
    if (next.mark === mark) { tell(); return; }
    // The agent, or the user in an editor, changed the mockups.
    mark = next.mark;
    routes.draw(next, { open: (page) => { find = null; open(page); }, use: () => setMode(false), tell: () => tell() });
    const start = next.mockups.find((p) => p.start) || next.mockups[0];
    none.hidden = Boolean(start);
    frame.hidden = modes.hidden = link.hidden = !start;
    const gone = place && !next.mockups.some((p) => p.file === place.file);
    // The user may have gone on to a page that is not in the list yet.
    if (gone && start) notice(`The page ${place.file} is gone after the update, so this is the first page.`);
    if (!start) place = null;
    else if (place && !gone) open(place, place.scroll);
    else open(start);
  }

  board = {
    frame, nodes: [none], tools: [modes, about, link], update, setMode, drawNav: () => { routes.drawNav(); routes.drawPath(); }, mark: () => tell(),
    about: () => (place ? { page: place.file, query: isImage(place.file) ? "" : place.query, name: titleOfMockup(place.file) } : { name: "The mockups" }),
    show(m) {
      const part = (m.targets || [])[0] || null;
      if (isMockupOpen(m)) { if (part) tell({ find: part }); return; }
      open({ file: m.page, query: m.query || "" });
      find = part;
    },
    close() { removeEventListener("message", hear); routes.close(); board = null; },
  };
  return board;
}

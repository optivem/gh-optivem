"use strict";
// Added to every prototype page while kickoff serves it; the files on disk never
// change. It shows where the messages point and what to click next, lets the user
// pick a part, and tells the review page which page is shown, how far it is
// scrolled, that the marked part was clicked and that Esc or Ctrl+I was pressed. It can do nothing else: the review page checks every
// message, and a prototype's own scripts could send the same ones.
(() => {
  document.currentScript?.remove();
  const review = "REVIEW_ORIGIN";
  // Only as the page inside the review page: not in its own tab, and not in a
  // frame of a prototype.
  if (parent === window || parent !== top) return;

  const image = document.documentElement.hasAttribute("data-kickoff-image");
  const settle = 3000; // how long a page may take to draw itself, in ms
  let pointing = false, pins = [], chosen = [], at = null, restore = null, wanted = null, next = "", sent = "", waiting = false;
  const scrollers = new Set(); // elements that were scrolled

  const find = (selector) => {
    try { return document.querySelector(selector); } catch { return null; }
  };

  function selectorOf(el) {
    const parts = [];
    for (; el && el !== document.documentElement; el = el.parentElement) {
      const id = el.id && "#" + CSS.escape(el.id);
      if (id && document.querySelectorAll(id).length === 1) return [id, ...parts].join(" > ");
      if (el === document.body) return ["body", ...parts].join(" > ");
      const same = [...(el.parentElement?.children || [])].filter((s) => s.localName === el.localName);
      parts.unshift(CSS.escape(el.localName) + (same.length > 1 ? `:nth-of-type(${same.indexOf(el) + 1})` : ""));
    }
    return ["html", ...parts].join(" > ");
  }

  const pageOf = () => location.pathname + (image ? "" : location.search + location.hash);
  const scrollOf = () => [{ element: "", x: scrollX, y: scrollY },
    ...[...scrollers].filter((el) => el.isConnected).slice(-19).map((el) => ({ element: selectorOf(el), x: el.scrollLeft, y: el.scrollTop }))];
  const tell = (message) => parent.postMessage(message, review);

  // The pins sit in their own element outside <body>, with a closed shadow
  // tree, so the page's styles and scripts don't meet them. Styles are set one
  // by one, because a page can forbid <style>.
  const make = (style) => {
    const el = document.createElement("div");
    Object.assign(el.style, style);
    return el;
  };
  const host = document.createElement("kickoff-pins");
  const whole = { all: "initial", display: "block", position: "fixed", inset: "0", "z-index": "2147483647", "pointer-events": "none" };
  for (const [k, v] of Object.entries(whole)) host.style.setProperty(k, v, "important");
  const layer = host.attachShadow({ mode: "closed" });
  const shade = make({ position: "fixed", inset: "0", cursor: "crosshair", pointerEvents: "auto", display: "none" });
  const outline = make({ position: "fixed", display: "none", boxSizing: "border-box", border: "2px solid #1f5fbf", background: "#1f5fbf22" });
  const marks = make({});
  layer.append(shade, outline, marks);
  document.documentElement.append(host);
  host.popover = "manual";

  // onTop puts the marks over a dialog or popover of the page: those lie in the
  // browser's top layer, over everything else, the newest over the others.
  const inTop = (selector) => { try { return [...document.querySelectorAll(selector)].filter((el) => el !== host); } catch { return []; } };
  let above = [], raised = false; // what the marks lie over
  function onTop() {
    const now = inTop(":modal, :popover-open");
    if (now.some((el) => !above.includes(el))) {
      try {
        if (raised) host.hidePopover();
        raised = false;
        host.showPopover();
        raised = true;
      } catch { /* the marks stay under it; the review page still says what to click */ }
    }
    above = now;
  }
  // A part behind a modal dialog can't be reached, so nothing marks it.
  const reachable = (el) => { const modals = inTop(":modal"); return !modals.length || modals.some((m) => m.contains(el)); };

  function under(x, y) {
    const el = document.elementsFromPoint(x, y).find((e) => e !== host);
    return image ? (el?.localName === "img" ? el : null) : el;
  }

  // The part to click next, by its id. An image has none.
  const nextPart = () => (next && !image && !pointing ? find("#" + CSS.escape(next)) : null);
  const partOf = (part) => (image ? document.querySelector("img") : part.element ? find(part.element) : null);

  function drawNext() {
    const el = nextPart(), box = el?.getBoundingClientRect();
    if (!box || !box.width || !box.height || !reachable(el) || el.checkVisibility?.({ visibilityProperty: true }) === false) return [];
    return [make({ position: "fixed", boxSizing: "border-box", border: "4px solid #ffd21f", borderRadius: "6px", background: "#ffd21f33", boxShadow: "0 0 0 1px #7a5c00",
      left: box.left - 4 + "px", top: box.top - 4 + "px", width: box.width + 8 + "px", height: box.height + 8 + "px" })];
  }

  function draw() {
    onTop();
    const placed = (list, mark) => list.flatMap((part) => {
      const el = partOf(part), box = el?.getBoundingClientRect();
      if (!box || !box.width || !box.height || !reachable(el) || el.checkVisibility?.({ visibilityProperty: true }) === false) return [];
      return [mark(part, box)];
    });
    const round = (text, part, box, more) => {
      const mark = make({ position: "fixed", left: box.left + part.x * box.width + "px", top: box.top + part.y * box.height + "px",
        transform: "translate(-50%, -50%)", minWidth: "24px", height: "24px", padding: "0 4px", boxSizing: "border-box", borderRadius: "12px",
        font: "bold 13px/20px system-ui, sans-serif", textAlign: "center", color: "#fff", border: "2px solid #fff", boxShadow: "0 1px 4px #0008", ...more });
      mark.textContent = text;
      return mark;
    };
    const frame = (box, border) => make({ position: "fixed", boxSizing: "border-box", border, borderRadius: "4px",
      left: box.left - 3 + "px", top: box.top - 3 + "px", width: box.width + 6 + "px", height: box.height + 6 + "px" });
    marks.replaceChildren(
      ...drawNext(),
      // On an image the attached part is a place, not all of it.
      ...placed(chosen, (part, box) => (image ? round("+", part, box, { background: "#1f4fbf" }) : frame(box, "3px solid #1f4fbf"))),
      ...placed(wanted ? [wanted] : [], (part, box) => (image ? round("", part, box, { background: "#f5b301" }) : frame(box, "4px solid #f5b301"))),
      ...placed(pins, (pin, box) => round({ answered: "✓", unanswered: "!", new: "!", stopped: "!", ignored: "!" }[pin.state] || "…", pin, box,
        { background: { answered: "#17191f", unanswered: "#a32217", new: "#a32217", queued: "#565b69", stopped: "#565b69", ignored: "#565b69" }[pin.state] || "#1f4fbf" })));
  }

  // back scrolls to where the user was. The page may still be drawing itself,
  // so it is tried again until it fits or the time is up.
  function back() {
    let there = true;
    for (const s of restore.scroll) {
      const el = s.element ? find(s.element) : document.scrollingElement;
      if (!el) { there = false; continue; }
      el.scrollTo({ left: s.x, top: s.y, behavior: "instant" });
      if (Math.abs(el.scrollLeft - s.x) > 2 || Math.abs(el.scrollTop - s.y) > 2) there = false;
    }
    if (there || Date.now() > restore.until) restore = null;
  }

  function update() {
    waiting = false;
    if (restore) back();
    draw();
    if (restore) return;
    const now = { type: "place", page: pageOf(), scroll: scrollOf() };
    if (JSON.stringify(now) !== sent) {
      sent = JSON.stringify(now);
      tell(now);
    }
  }
  function later() {
    if (!waiting) requestAnimationFrame(update);
    waiting = true;
  }

  function pick(el, x, y, add) {
    while (el && selectorOf(el).length > 2000) el = el.parentElement;
    if (!el) return;
    const box = el.getBoundingClientRect();
    const share = (at, from, size) => (size ? Math.min(1, Math.max(0, (at - from) / size)) : 0);
    const label = image ? "" : [el.innerText, el.getAttribute("aria-label"), el.getAttribute("alt"), el.getAttribute("placeholder"), el.value]
      .map((t) => (typeof t === "string" ? t.replace(/[\s\p{Cc}]+/gu, " ").trim() : "")).find(Boolean) || "";
    tell({ type: "pick", page: pageOf(), element: image ? "" : selectorOf(el), label: [...label].slice(0, 80).join(""),
      x: share(x, box.left, box.width), y: share(y, box.top, box.height), add });
  }

  // step goes to the next part with the arrow keys: what has text of its own, or
  // can be used.
  function step(by) {
    const parts = [...document.body.querySelectorAll("*")].filter((el) => {
      const box = el.getBoundingClientRect();
      return box.width && box.height && el.checkVisibility?.({ visibilityProperty: true }) !== false
        && (/^(a|button|input|select|textarea|img|svg)$/.test(el.localName) || [...el.childNodes].some((n) => n.nodeType === 3 && n.data.trim()));
    });
    const now = parts.indexOf(at);
    at = parts[now < 0 ? (by > 0 ? 0 : parts.length - 1) : Math.max(0, Math.min(parts.length - 1, now + by))] || null;
    at?.scrollIntoView({ block: "nearest", behavior: "instant" });
    surround(at);
  }

  function surround(el) {
    const box = image ? null : el?.getBoundingClientRect();
    outline.style.display = box ? "block" : "none";
    if (box) Object.assign(outline.style, { left: box.left + "px", top: box.top + "px", width: box.width + "px", height: box.height + "px" });
  }

  // While the user points, the shade gets the clicks. A page's modal dialog lies
  // over it, so clicks there are caught on their way to the page.
  for (const type of ["pointerdown", "pointerup", "mousedown", "mouseup", "click", "dblclick", "contextmenu"]) {
    addEventListener(type, (e) => {
      if (!pointing || !e.isTrusted) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      if (type === "click") pick(under(e.clientX, e.clientY), e.clientX, e.clientY, Boolean(e.ctrlKey || e.metaKey));
    }, true);
  }
  addEventListener("click", (e) => {
    const el = nextPart();
    if (el && e.isTrusted && e.composedPath().includes(el)) tell({ type: "next", page: pageOf(), element: next });
  }, true);
  addEventListener("pointermove", (e) => {
    if (pointing) surround(at = under(e.clientX, e.clientY));
  }, true);

  addEventListener("keydown", (e) => {
    if (!e.isTrusted) return;
    // The page still gets this key, e.g. to close a dialog of its own.
    if (e.key === "Escape") { tell({ type: "escape", page: pageOf() }); return; }
    const own = () => { e.preventDefault(); e.stopImmediatePropagation(); };
    if (e.key.toLowerCase() === "i" && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) { own(); tell({ type: "mode", page: pageOf() }); return; }
    if (!pointing) return;
    const by = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    if (by) { own(); step(by); return; }
    if (e.key !== "Enter" && e.key !== " ") return;
    own();
    const el = at || (image ? document.querySelector("img") : document.activeElement !== document.body && document.activeElement);
    const box = el?.getBoundingClientRect?.();
    if (box) pick(el, box.left + box.width / 2, box.top + box.height / 2, Boolean(e.ctrlKey || e.metaKey));
  }, true);

  // The user goes on by hand: don't pull the page back.
  for (const type of ["wheel", "pointerdown", "keydown", "touchstart"]) addEventListener(type, () => { restore = null; }, { capture: true, passive: true });
  addEventListener("scroll", (e) => {
    if (e.target instanceof Element && e.target !== document.scrollingElement) {
      scrollers.delete(e.target);
      scrollers.add(e.target);
    }
    outline.style.display = "none";
    later();
  }, true);
  for (const type of ["resize", "load", "hashchange", "popstate", "transitionend", "toggle"]) addEventListener(type, later, true);
  new MutationObserver(later).observe(document.documentElement, { subtree: true, childList: true, attributes: true, characterData: true });

  addEventListener("message", (e) => {
    if (e.source !== parent || e.origin !== review || e.data?.type !== "show") return;
    const show = e.data;
    if (pointing !== show.pointing) at = null;
    pointing = show.pointing;
    shade.style.display = pointing ? "block" : "none";
    if (!pointing) outline.style.display = "none";
    pins = show.pins;
    chosen = show.chosen;
    if (next !== show.next) {
      next = show.next;
      if (!show.scroll?.length) nextPart()?.scrollIntoView({ block: "nearest", behavior: "instant" });
    }
    if (show.scroll) {
      restore = { scroll: show.scroll, until: Date.now() + settle };
      setTimeout(later, settle + 100);
    }
    if (show.find) {
      wanted = show.find;
      const el = partOf(wanted);
      if (el && !image) el.scrollIntoView({ block: "center", behavior: "instant" });
      if (el && image) scrollTo({ top: el.getBoundingClientRect().height * wanted.y - innerHeight / 2, behavior: "instant" });
      setTimeout(() => { wanted = null; later(); }, 2000);
    }
    later();
  });
  tell({ type: "ready", page: pageOf(), scroll: scrollOf() });
})();

"use strict";
// Added to every mockup page while kickoff serves it; the files on disk never
// change. It shows the pins of the comments, lets the user pick what a comment
// is about, and tells the review page which page is shown, how far it is
// scrolled and that Esc was pressed. It can do nothing else: the review page checks every message, and
// a mockup's own scripts could send the same ones.
(() => {
  document.currentScript?.remove();
  const review = "REVIEW_ORIGIN";
  // Only as the page inside the review page: not in its own tab, and not in a
  // frame of a mockup.
  if (parent === window || parent !== top) return;

  const image = document.documentElement.hasAttribute("data-kickoff-image");
  const settle = 3000; // how long a page may take to draw itself, in ms
  let commenting = false, pins = [], restore = null, wanted = "", sent = "", waiting = false;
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
  const host = document.createElement("kickoff-comments");
  const whole = { all: "initial", display: "block", position: "fixed", inset: "0", "z-index": "2147483647", "pointer-events": "none" };
  for (const [k, v] of Object.entries(whole)) host.style.setProperty(k, v, "important");
  const layer = host.attachShadow({ mode: "closed" });
  const shade = make({ position: "fixed", inset: "0", cursor: "crosshair", pointerEvents: "auto", display: "none" });
  const outline = make({ position: "fixed", display: "none", boxSizing: "border-box", border: "2px solid #1f5fbf", background: "#1f5fbf22" });
  const marks = make({});
  layer.append(shade, outline, marks);
  document.documentElement.append(host);

  function under(x, y) {
    const el = document.elementsFromPoint(x, y).find((e) => e !== host);
    return image ? (el?.localName === "img" ? el : null) : el;
  }

  function draw() {
    marks.replaceChildren(...pins.flatMap((pin) => {
      const el = image ? document.querySelector("img") : pin.element && find(pin.element);
      const box = el?.getBoundingClientRect();
      if (!box || !box.width || !box.height || el.checkVisibility?.({ visibilityProperty: true }) === false) return [];
      const found = pin.id === wanted;
      const mark = make({ position: "fixed", left: box.left + pin.x * box.width + "px", top: box.top + pin.y * box.height + "px",
        transform: "translate(-50%, -50%)", minWidth: "24px", height: "24px", padding: "0 4px", boxSizing: "border-box", borderRadius: "12px",
        font: "bold 13px/20px system-ui, sans-serif", textAlign: "center", color: "#fff", border: "2px solid #fff", boxShadow: found ? "0 0 0 4px #f5b301" : "0 1px 4px #0008",
        background: { answered: "#1d7a46", unanswered: "#b3261e", sending: "#5b6878" }[pin.state] || "#1f5fbf" });
      mark.textContent = pin.id;
      return [mark];
    }));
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

  function pick(x, y) {
    let el = under(x, y);
    while (el && selectorOf(el).length > 2000) el = el.parentElement;
    if (!el) return;
    const box = el.getBoundingClientRect();
    const share = (at, from, size) => (size ? Math.min(1, Math.max(0, (at - from) / size)) : 0);
    const label = image ? "" : [el.innerText, el.getAttribute("aria-label"), el.getAttribute("alt"), el.getAttribute("placeholder"), el.value]
      .map((t) => (typeof t === "string" ? t.replace(/[\s\p{Cc}]+/gu, " ").trim() : "")).find(Boolean) || "";
    tell({ type: "pick", page: pageOf(), element: image ? "" : selectorOf(el), label: [...label].slice(0, 80).join(""),
      x: share(x, box.left, box.width), y: share(y, box.top, box.height), left: Math.max(0, x), top: Math.max(0, y) });
  }

  // With comment mode on, the shade gets the clicks. A page's modal dialog lies
  // over it, so clicks there are caught on their way to the page.
  for (const type of ["pointerdown", "pointerup", "mousedown", "mouseup", "click", "dblclick", "contextmenu"]) {
    addEventListener(type, (e) => {
      if (!commenting || !e.isTrusted) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      if (type === "click") pick(e.clientX, e.clientY);
    }, true);
  }
  addEventListener("pointermove", (e) => {
    if (!commenting) return;
    const box = image ? null : under(e.clientX, e.clientY)?.getBoundingClientRect();
    outline.style.display = box ? "block" : "none";
    if (box) Object.assign(outline.style, { left: box.left + "px", top: box.top + "px", width: box.width + "px", height: box.height + "px" });
  }, true);

  // The page still gets the key, e.g. to close a dialog of its own.
  addEventListener("keydown", (e) => { if (e.key === "Escape" && e.isTrusted) tell({ type: "escape", page: pageOf() }); }, true);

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
  for (const type of ["resize", "load", "hashchange", "popstate", "transitionend"]) addEventListener(type, later, true);
  new MutationObserver(later).observe(document.documentElement, { subtree: true, childList: true, attributes: true, characterData: true });

  addEventListener("message", (e) => {
    if (e.source !== parent || e.origin !== review || e.data?.type !== "show") return;
    const show = e.data;
    commenting = show.commenting;
    shade.style.display = commenting ? "block" : "none";
    if (!commenting) outline.style.display = "none";
    pins = show.pins;
    if (show.scroll) {
      restore = { scroll: show.scroll, until: Date.now() + settle };
      setTimeout(later, settle + 100);
    }
    if (show.find) {
      wanted = show.find;
      const pin = pins.find((p) => p.id === wanted);
      const el = pin && (image ? document.querySelector("img") : find(pin.element));
      if (el && !image) el.scrollIntoView({ block: "center", behavior: "instant" });
      if (el && image) scrollTo({ top: el.getBoundingClientRect().height * pin.y - innerHeight / 2, behavior: "instant" });
      setTimeout(() => { wanted = ""; later(); }, 2000);
    }
    later();
  });
  tell({ type: "ready", page: pageOf(), scroll: scrollOf() });
})();

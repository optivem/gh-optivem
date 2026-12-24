"use strict";
// The prototype step in a browser: the real scripts of the page, and in its frame
// a window that runs the real prototype_page.js. It is only as much of a browser
// as these scripts need: every element has a fixed box, and nothing is drawn.
const fs = require("node:fs"), path = require("node:path"), vm = require("node:vm");
const dom = require("./dom.js");

const review = "http://127.0.0.1:1", prototype = "http://127.0.0.1:2";
exports.prototype = prototype;

// open starts the review page. pages holds the prototype: the file's name, and
// build(add, page) that puts its elements in place with
// add(tag, { id, text, box: [left, top, width, height], scrollHeight }).
// A page's height is page.height; a window shows 500 of it.
exports.open = function open(pages, { userAgent } = {}) {
  const calls = [], tasks = [], loads = [];
  const reviewListeners = [];
  const page = dom.open({
    userAgent,
    window: (type, f) => { if (type === "message") reviewListeners.push(f); },
    fetch: (to, options) => { calls.push({ to, ...(options.body ? JSON.parse(options.body) : {}) }); return Promise.resolve(exports.reply || { status: 204 }); },
  });
  const { document } = page, Element = document.body.constructor;
  let inside = null; // the prototype in the frame

  Object.assign(Element.prototype, { clientWidth: 1000, clientHeight: 500, offsetWidth: 300, offsetHeight: 150 });
  Element.prototype.prepend = function prepend(el) {
    el.remove();
    el.parent = this;
    this.set([el, ...this.nodes]);
    if (el.tagName === "IFRAME") tasks.push(() => load(el));
  };

  // Text in messages, not objects: a message is a copy, as in a browser.
  const post = (listeners, data, source, origin, target) => {
    const copy = JSON.stringify(data);
    if (target === origin.to) tasks.push(() => listeners().forEach((f) => f({ data: JSON.parse(copy), source, origin: origin.from })));
  };

  function load(frame) {
    const url = new URL(frame.src), file = decodeURIComponent(url.pathname.slice(1)) || "index.html";
    loads.push(url.pathname + url.search + url.hash);
    const listeners = {}, frames = [], parts = [];
    const root = new Element("html"), body = new Element("body");
    const scroller = (el, height, visible) => {
      let top = 0;
      Object.defineProperty(el, "scrollTop", { get: () => top });
      Object.assign(el, { scrollLeft: 0, scrollTo: (to) => { top = Math.max(0, Math.min(to.top, height() - visible)); } });
    };
    const win = { file, height: 500, root, frames };
    const parent = { postMessage: (data, target) => { if (inside === win) post(() => reviewListeners, data, frame.contentWindow, { from: prototype, to: review }, target); } };
    win.say = (data) => { parent.postMessage(data, review); settle(); }; // a message of the prototype's own script
    // Where an element is on the screen, with the page scrolled.
    const box = (el) => {
      const [left, top, width, height] = el.box || [0, 0, 0, 0];
      return { left, top: top - root.scrollTop, width, height };
    };
    const extend = (el) => {
      Object.defineProperties(el, {
        childNodes: { get: () => el.nodes.map((n) => (typeof n === "string" ? { nodeType: 3, data: n } : { nodeType: 1 })) },
        localName: { get: () => el.tagName.toLowerCase() }, parentElement: { get: () => el.parent },
        isConnected: { value: true }, innerText: { get: () => el.textContent },
      });
      el.style.setProperty = (name, value) => { el.style[name] = value; };
      return Object.assign(el, {
        contains: (other) => { for (let at = other; at; at = at.parent) if (at === el) return true; return false; },
        // The top layer: an element that is shown last lies over the others.
        showPopover: () => { win.raised = (win.raised || 0) + 1; }, hidePopover: () => {},
        getBoundingClientRect: () => box(el),
        scrollIntoView: () => root.scrollTo({ top: el.box[1] - 200 }),
        attachShadow: () => (win.layer = extend(new Element("shadow"))),
      });
    };
    extend(root); extend(body);
    root.append(body);
    root.hasAttribute = () => false;
    scroller(root, () => win.height, 500);
    // "#id", or tags from the top with " > " and :nth-of-type.
    const find = (selector) => {
      let at = null;
      for (const part of selector.split(" > ")) {
        if (part[0] === "#") { at = parts.find((el) => el.id === part.slice(1)); continue; }
        const [, tag, nth] = /^([\w-]+)(?::nth-of-type\((\d+)\))?$/.exec(part);
        at = tag === "body" ? body : at && at.children.filter((el) => el.localName === tag)[(nth || 1) - 1];
      }
      return at || null;
    };
    win.add = (tag, { id = "", text = "", box: at, scrollHeight } = {}) => {
      const el = extend(new Element(tag));
      Object.assign(el, { id, box: at });
      el.append(text);
      if (scrollHeight) scroller(el, () => scrollHeight, at[3]);
      body.append(el);
      parts.push(el);
      return el;
    };
    pages[file](win.add, win);

    const listen = (type, f) => { (listeners[type] ??= []).push(f); };
    const window = {
      document: {
        currentScript: null, documentElement: root, body, scrollingElement: root,
        get activeElement() { return body; },
        createElement: (tag) => extend(new Element(tag)), querySelector: find,
        querySelectorAll: (s) => parts.filter((el) => (s.startsWith(":modal") ? el.modal : "#" + el.id === s)),
        elementsFromPoint: (x, y) => [...parts.filter((el) => { const b = box(el); return x >= b.left && x < b.left + b.width && y >= b.top && y < b.top + b.height; }).reverse(), body],
      },
      Element, CSS: { escape: (s) => s }, location: url, innerHeight: 500, Date,
      MutationObserver: class { constructor(f) { win.changed = f; } observe() {} },
      requestAnimationFrame: (f) => frames.push(f), setTimeout: (f, ms) => setTimeout(f, ms).unref(),
      parent, top: parent, addEventListener: listen,
    };
    Object.defineProperties(window, { scrollX: { get: () => 0 }, scrollY: { get: () => root.scrollTop } });
    window.window = window;
    // fire is what the user does. It returns whether the page itself gets it.
    win.fire = (type, event = {}) => {
      let page = true;
      const stop = () => { page = false; };
      (listeners[type] || []).forEach((f) => f({ isTrusted: true, target: null, preventDefault: stop, stopImmediatePropagation: stop, ...event }));
      settle();
      return page;
    };
    win.scroll = (el, top) => { el.scrollTo({ top }); win.fire("scroll", { target: el }); };
    // The pins on the screen, as "<sign> <left>,<top>".
    win.pins = () => win.layer.children[2].children.filter((m) => m.textContent).map((m) => `${m.textContent} ${parseFloat(m.style.left)},${parseFloat(m.style.top)}`);
    // The frames around the attached parts, as "<left>,<top>".
    win.chosen = () => win.layer.children[2].children.filter((m) => !m.textContent).map((m) => `${parseFloat(m.style.left) + 3},${parseFloat(m.style.top) + 3}`);
    // The yellow mark of the next click, as "<left>,<top>".
    win.next = () => win.layer.children[2].children.filter((m) => /#ffd21f/.test(m.style.border)).map((m) => `${parseFloat(m.style.left) + 4},${parseFloat(m.style.top) + 4}`).join(" ");
    win.shade = () => win.layer.children[0].style.display;
    win.go = (address) => { frame.src = new URL(address, url).href; tasks.push(() => load(frame)); settle(); };

    frame.contentWindow = { postMessage: (data, target) => { if (inside === win) post(() => listeners.message || [], data, parent, { from: review, to: prototype }, target); } };
    inside = win;
    const script = fs.readFileSync(path.join(__dirname, "../page/prototype_page.js"), "utf8").replace("REVIEW_ORIGIN", review);
    vm.runInContext(script, vm.createContext(window), { filename: "prototype_page.js" });
  }

  // settle runs what waits: loading pages, messages and drawing.
  function settle() {
    for (let i = 0; tasks.length || inside?.frames.length; i++) {
      if (i > 1000) throw new Error("the page never gets quiet");
      (tasks.shift() || inside.frames.shift())();
    }
  }

  const render = (state) => { page.run("render")(state); settle(); };
  return { document, calls, loads, render, settle, prototype: () => inside, run: page.run, key: page.key, style: page.style, html: page.html,
    button: (text) => document.querySelectorAll("button").find((b) => b.textContent === text) };
};

"use strict";
// A small stand-in for the browser's document, only as large as the page's
// code needs. It draws nothing: styles, sizes and what a browser does by itself
// (Enter on a button clicks it) are not covered here.

const fs = require("node:fs"), path = require("node:path"), vm = require("node:vm");

class Element {
  constructor(tag) {
    // Links upwards are left out of what a failed assertion prints, or it would
    // print the whole page many times over.
    for (const up of ["parent", "ownerDocument"]) Object.defineProperty(this, up, { value: null, writable: true, enumerable: false });
    this.tagName = tag.toUpperCase(); this.nodes = []; this.children = []; this.attributes = {}; this.className = ""; this.hidden = false; this.style = {};
  }
  // children is one list that follows every change, as in a browser.
  set(nodes) { this.nodes = nodes; this.children.splice(0, Infinity, ...nodes.filter((n) => n instanceof Element)); }
  get rows() { return this.tagName === "TABLE" ? this.querySelectorAll("tr") : this.height; }
  set rows(n) { this.height = n; }
  get firstChild() { return this.nodes[0] ?? null; }
  get textContent() { return this.nodes.map((n) => (n instanceof Element ? n.textContent : n)).join(""); }
  set textContent(text) { this.replaceChildren(String(text)); }
  set innerHTML(_) { throw new Error("the page must not write HTML"); }
  append(...nodes) {
    for (const n of nodes) {
      if (n instanceof Element) { n.remove(); n.parent = this; }
      this.set([...this.nodes, n instanceof Element ? n : String(n)]);
    }
  }
  insertBefore(n, next) {
    n.remove();
    n.parent = this;
    const at = next ? this.nodes.indexOf(next) : this.nodes.length;
    this.set([...this.nodes.slice(0, at), n, ...this.nodes.slice(at)]);
  }
  remove() { if (this.parent) this.parent.set(this.parent.nodes.filter((n) => n !== this)); this.parent = null; }
  replaceChildren(...nodes) { [...this.children].forEach((c) => c.remove()); this.set([]); this.append(...nodes); }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name] ?? null; }
  removeAttribute(name) { delete this.attributes[name]; }
  get classList() {
    const all = () => this.className.split(/\s+/).filter(Boolean);
    const toggle = (name, on = !all().includes(name)) => { this.className = [...all().filter((c) => c !== name), ...(on ? [name] : [])].join(" "); };
    return { toggle, add: (name) => toggle(name, true), remove: (name) => toggle(name, false), contains: (name) => all().includes(name) };
  }
  closest(selector) { for (let el = this; el; el = el.parent) if (el.matches(selector)) return el; return null; }
  addEventListener(type, f) { this["on" + type] = f; }
  setPointerCapture() {}
  scrollIntoView() { this.shown = true; }
  // A <dialog>.
  showModal() { this.open = true; }
  close() { this.open = false; }
  click() { if (!this.disabled && this.onclick) this.onclick({ target: this }); }
  focus() { this.ownerDocument.focused = this; }
  // Selectors of tags, .classes and #ids, with spaces between them.
  matches(simple) {
    if (simple === "*") return true;
    return simple.match(/[.#]?[\w-]+/g).every((p) => (p[0] === "." ? this.classList.contains(p.slice(1)) : p[0] === "#" ? this.id === p.slice(1) : this.tagName === p.toUpperCase()));
  }
  querySelectorAll(selector) {
    const [first, ...rest] = selector.trim().split(/\s+/);
    const below = (el) => el.children.flatMap((c) => [c, ...below(c)]);
    const found = below(this).filter((el) => el.matches(first));
    return rest.length ? [...new Set(found.flatMap((el) => el.querySelectorAll(rest.join(" "))))] : found;
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] ?? null; }
}

// open loads the real index.html and every script it names. run evaluates code inside the
// page, so a test reaches the page's own functions: page.run("render")(state).
// fetch stands in for the server; with a hash the page polls it. userAgent says
// which browser and system it is.
exports.open = function open({ hash = "", userAgent = "", window = () => {}, fetch = () => { throw new Error("this test has no server"); } } = {}) {
  const dir = path.join(__dirname, "..", "page");
  const listeners = {}, page = { style: {} };
  const make = (tag) => Object.assign(new Element(tag), { ownerDocument: document });
  const document = {
    title: "", focused: null,
    createElement: make, createElementNS: (_, tag) => make(tag),
    documentElement: { style: { setProperty: (name, value) => { page.style[name] = value; } } },
    getElementById: (id) => document.body.querySelector("#" + id),
    querySelectorAll: (s) => document.body.querySelectorAll(s),
    querySelector: (s) => document.body.querySelector(s),
    addEventListener: (type, f) => { (listeners[type] ??= []).push(f); },
    // An element that left the page loses the focus, as in a browser.
    get activeElement() {
      let el = document.focused;
      while (el && el !== document.body) el = el.parent;
      return el ? document.focused : document.body;
    },
  };
  document.body = make("body");
  const html = fs.readFileSync(path.join(dir, "index.html"), "utf8");
  // The elements with an id, side by side: the page's code finds them by id.
  for (const [, tag, attributes, id] of html.matchAll(/<(\w+)([^>]*\sid="([^"]+)"[^>]*)>/g)) {
    document.body.append(Object.assign(make(tag), { id, hidden: /\shidden\b/.test(attributes) }));
  }
  const context = vm.createContext({
    document, fetch, location: { hash }, navigator: { userAgent }, setTimeout, clearTimeout, clearInterval, console,
    innerWidth: 1400, addEventListener: (type, f) => window(type, f), removeEventListener: () => {},
    setInterval: (f, ms) => setInterval(f, ms).unref(), // a clock must not keep the test running
  });
  const run = (code) => vm.runInContext(code, context);
  for (const [, file] of html.matchAll(/<script src="([^"]+)">/g)) vm.runInContext(fs.readFileSync(path.join(dir, file), "utf8"), context, { filename: file });
  const key = (name, more) => {
    let page = true;
    (listeners.keydown || []).forEach((f) => f({ key: name, preventDefault: () => { page = false; }, ...more }));
    return page;
  };
  return { document, html, run, key, style: page.style };
};

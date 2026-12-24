"use strict";
// The left navigation at the prototype: the pages, by kind of user.

const prototypeNav = {
  entries: new Map(), // the button per file

  // draw lists the pages; open(page) shows one.
  draw(pages, open) {
    this.entries = new Map();
    const nodes = [];
    let group;
    for (const page of pages) {
      if (page.group !== group) nodes.push(h("h2", {}, group = page.group));
      const entry = button(page.title, () => open(page));
      entry.title = page.file;
      this.entries.set(page.file, entry);
      nodes.push(entry);
    }
    $("nav").replaceChildren(...nodes);
  },

  // mark shows which page is open.
  mark(file) {
    for (const [name, entry] of this.entries) {
      if (name === file) entry.setAttribute("aria-current", "page");
      else entry.removeAttribute("aria-current");
    }
  },
};

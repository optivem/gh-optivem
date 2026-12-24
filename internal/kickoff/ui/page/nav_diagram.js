"use strict";
// The left navigation at the use case diagram: its use cases and the sections
// of the file.

const diagramNav = {
  entries: new Map(), // the button per part of the diagram

  // draw lists the use cases and the headings; pick(part, add) attaches a use
  // case to the message and shows it.
  draw(useCases, headings, pick) {
    this.entries = new Map();
    const nodes = [];
    if (useCases.length) nodes.push(h("h2", {}, "Use cases"));
    for (const part of useCases) {
      const entry = button(part.label, (e) => pick(part, Boolean(e?.ctrlKey || e?.metaKey)), "slim");
      this.entries.set(part.element, entry);
      nodes.push(entry);
    }
    if (headings.length) nodes.push(h("h2", {}, "In this file"));
    for (const el of headings) nodes.push(button(el.textContent, () => el.scrollIntoView({ block: "start" }), "slim"));
    $("nav").replaceChildren(...nodes);
  },

  // mark shows which use cases the message is about.
  mark(targets) {
    for (const [element, entry] of this.entries) {
      if (targets.some((t) => t.element === element)) entry.setAttribute("aria-current", "true");
      else entry.removeAttribute("aria-current");
    }
  },
};

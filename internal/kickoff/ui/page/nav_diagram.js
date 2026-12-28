"use strict";
// The left navigation at the system context, its parts, and at the use case
// diagram: the areas of the product with their use cases, and the lists, such as
// the one of all use cases. At a step of a use case: the sections of its file.

const diagramNav = {
  entries: [], // { page, button, element }; element is the use case, "" for the page

  // draw lists the pages of diagram_pages.js; open(page) goes to one, and
  // pick(part, page, add) attaches a use case to the message and shows it.
  draw(pages, open, pick) {
    this.entries = [];
    const nodes = current.useCase ? [] : progressSummary();
    const entry = (page, text, onclick, className, element = "") => {
      const el = button(text, onclick, "slim " + className);
      this.entries.push({ page, button: el, element });
      nodes.push(el);
      return el;
    };
    const areas = pages.filter((p) => p.useCases), lists = pages.filter((p) => !p.useCases);
    if (areas.length) nodes.push(h("h2", {}, "Diagram by area"));
    for (const page of areas) {
      entry(page, page.label, () => open(page), "area-name");
      for (const part of page.useCaseParts) {
        const el = entry(page, part.label.replace(/^UC-\d+[\s:]+/, ""), (e) => pick(part, page, Boolean(e?.ctrlKey || e?.metaKey)), "in-area", part.element);
        el.title = part.label;
        const id = part.element.replace("use case ", "");
        if (current.existing?.includes(id)) el.append(existingBadge());
        addState(el, useCaseById(id));
      }
    }
    if (areas.length) nodes.push(h("h2", {}, current.useCase ? "Sections" : "Lists"));
    for (const page of lists) entry(page, page.label, () => open(page), "");
    $("nav").replaceChildren(...nodes);
  },

  // mark shows which page is open and which use cases the message is about.
  mark(targets, shown) {
    const on = (e) => e.element && targets.some((t) => t.element === e.element);
    const about = this.entries.some((e) => e.page === shown && on(e));
    for (const e of this.entries) {
      if (on(e)) e.button.setAttribute("aria-current", "true");
      else if (!e.element && e.page === shown && !about) e.button.setAttribute("aria-current", "page");
      else e.button.removeAttribute("aria-current");
    }
  },
};

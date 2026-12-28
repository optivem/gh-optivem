"use strict";
// The pages of the system context and the use case diagram: the server splits the
// file into its parts, and each is drawn here once.

// diagramPages draws the pages of the state: { name, label, useCases, article,
// found, useCaseParts }. found are the parts of the page, { part, el }; parts
// is the view's map of all parts, which register fills.
function diagramPages(state, parts, register) {
  const text = state.short ? markAdded(state.short) : inline;
  const pages = (state.pages || []).map((p) => {
    const found = [];
    const article = h("article", {}, markdown(p.text, (el, ...rest) => {
      const part = register(el, ...rest);
      if (part) found.push({ part, el });
    }, text));
    // A use case that could not be drawn is still listed.
    const useCaseParts = (p.useCases || []).map((id) => {
      const element = "use case " + id;
      if (!parts.has(element)) parts.set(element, { part: { element, label: id, x: 0, y: 0 }, els: [] });
      return parts.get(element).part;
    });
    return { ...p, label: p.name || "All use cases", article, found, useCaseParts };
  });
  markExisting(pages, state.existing);
  groupByArea(pages);
  return pages;
}

// existingBadge marks a use case that was there before kickoff.
const existingBadge = () => h("span", { className: "badge", title: "It was there before kickoff, and stays as it is" }, h("span", { className: "sr" }, ", "), "Existing");

// markExisting marks them in the use case table.
function markExisting(pages, existing) {
  const table = existing?.length && pages.find((p) => !p.name)?.article.querySelectorAll("table")[0];
  for (const row of table ? [...table.rows].slice(1) : []) {
    const cell = row.children[0];
    if (existing.includes(cell?.textContent.match(/\bUC-\d+\b/)?.[0])) cell.append(existingBadge());
  }
}

// groupByArea puts the rows of the use case table under the name of their area.
function groupByArea(pages) {
  const table = pages.find((p) => !p.name)?.article.querySelectorAll("table")[0];
  if (!table) return;
  const [head, ...rows] = [...table.rows];
  const idOf = (row) => row.children[0]?.textContent.match(/\bUC-\d+\b/)?.[0];
  if (!rows.some(idOf)) return;
  const groups = pages.filter((p) => p.useCases).map((p) => [p.label, []]), none = [];
  for (const row of rows) {
    const at = pages.filter((p) => p.useCases).findIndex((p) => p.useCases.includes(idOf(row)));
    (at < 0 ? none : groups[at][1]).push(row);
  }
  for (const [name, group] of [...groups, ["In no area", none]]) {
    if (group.length) table.append(h("tr", {}, h("th", { className: "area", colSpan: head.children.length }, name)), ...group);
  }
}

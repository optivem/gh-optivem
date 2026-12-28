"use strict";
// The system context, the use case diagram or a step of a use case in the middle,
// with a drawing of the diagram. diagram_pages.js makes pages of the file: the use case diagram
// shows one at a time, an area or a list; the others show all of them
// below each other, because they are approved together.
// Every use case, actor, table row and list item is a part the user can point
// at. The left navigation is in nav_diagram.js.

function diagramView() {
  let mark = null, shown = null, notes = [], pages = [];
  let whole = null; // what is shown when all pages are together: { name }
  let parts = new Map(); // element → { part, els }, of all pages
  const content = h("div", { className: "doc" });

  // register makes el a part to point at, with the mouse or the keyboard.
  function register(el, element, label, isButton) {
    const part = { element: element.slice(0, 300), label: label.replace(/\s+/g, " ").trim().slice(0, 200), x: 0, y: 0 };
    if (!part.label) return undefined;
    const known = parts.get(part.element) || { part, els: [] };
    known.els.push(el);
    parts.set(part.element, known);
    el.setAttribute("tabindex", "0");
    el.setAttribute("data-part", part.element);
    if (isButton) {
      el.setAttribute("role", "button");
      el.setAttribute("aria-label", "Point at " + part.label);
    }
    el.onclick = (e) => { e.stopPropagation?.(); pickPart(part, Boolean(e.ctrlKey || e.metaKey)); };
    el.onkeydown = (e) => {
      if (e.key !== "Enter" && e.key !== " ") return;
      e.preventDefault();
      pickPart(part, Boolean(e.ctrlKey || e.metaKey));
    };
    return part;
  }

  // open shows one page, from its top. When all are shown, it scrolls to it.
  function open(page) {
    if (whole) {
      page.article.scrollIntoView({ block: "start" });
      return;
    }
    shown = page;
    content.replaceChildren(...notes, ...(page ? [page.article] : []));
    $("stage").scrollTop = 0;
    showParts(partsNow());
    drawParts();
  }

  function pick(part, page, add) {
    if (page !== shown) open(page);
    page.found.find((f) => f.part.element === part.element)?.el.scrollIntoView({ block: "nearest" });
    pickPart(part, add);
  }

  function update(state) {
    if (state.mark === mark) return;
    mark = state.mark;
    const top = $("stage").scrollTop, focused = document.activeElement?.getAttribute?.("data-part");
    parts = new Map();
    notes = [];
    if (state.written?.length) notes.push(h("p", {}, "These use cases are already written, and kickoff leaves them as they are. Check that they still fit the diagram:"),
      h("ul", {}, state.written.map((f) => h("li", {}, h("code", {}, f)))));
    if (state.short) notes.push(h("p", { className: "soft" }, "The ", h("ins", {}, "highlighted text"), " was added since the short narrative."));
    pages = diagramPages(state, parts, register);
    const before = whole;
    whole = state.phase === "system-context" ? { name: "System context" } : state.useCase ? { name: nameOfStep(state.phase), file: true } : null;
    if (whole) {
      shown = null;
      drawNav();
      content.replaceChildren(...notes, ...pages.map((p) => p.article));
      $("stage").scrollTop = before ? top : 0;
      if (focused) parts.get(focused)?.els[0].focus({ preventScroll: true });
      keepParts();
      return;
    }
    const page = pages.find((p) => shown && p.name === shown.name) || pages.find((p) => p.useCases) || pages[0];
    const stays = Boolean(shown && page && page.name === shown.name);
    drawNav();
    open(page);
    if (stays) $("stage").scrollTop = top;
    if (focused) page?.found.find((f) => f.part.element === focused)?.el.focus({ preventScroll: true });
    keepParts();
  }

  // keepParts drops the parts that are gone: they can't be pointed at any more.
  function keepParts() {
    const sections = [...pages, whole].filter((p) => p?.name).map((p) => sectionPart(p).element);
    setParts(partsNow().filter((t) => parts.has(t.element) || sections.includes(t.element)));
  }

  function drawNav() {
    diagramNav.draw(pages, open, pick);
    diagramNav.mark(partsNow(), shown);
  }

  function showParts(targets) {
    for (const [element, { els }] of parts) {
      for (const el of els) {
        if (targets.some((t) => t.element === element)) el.setAttribute("data-on", "");
        else el.removeAttribute("data-on");
      }
    }
    diagramNav.mark(targets, shown);
  }

  // A message about a whole page names it to the agent, except at the list of
  // all use cases, where it is about the whole diagram.
  const sectionPart = (page) => ({ element: ("section " + page.name).slice(0, 300), label: page.name.slice(0, 200), x: 0, y: 0 });
  const about = () => {
    const page = whole || shown;
    return page?.file ? { name: page.name } : page?.name ? { name: page.name, targets: [sectionPart(page)] } : { name: "Use case diagram" };
  };

  return { nodes: [content], tools: "Click a part to talk about it. Ctrl+click adds more.", update, drawNav, mark: showParts, about };
}

// markdown draws the parts of Markdown the kickoff files use, and gives
// register every part to point at. fill puts the text of one part in its element.
function markdown(text, register, fill = inline) {
  const out = h("div", {});
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  let i = 0;
  if (lines[0] === "---") { // frontmatter
    const end = lines.indexOf("---", 1);
    if (end > 0) i = end + 1;
  }
  const special = /^\s*(```|#{1,6}\s|[-*+]\s|\d+[.)]\s|\|)/;
  while (i < lines.length) {
    const line = lines[i];
    let m;
    if (!line.trim()) {
      i++;
    } else if ((m = line.match(/^\s*(`{3,})\s*(\w*)/))) {
      const code = [];
      for (i++; i < lines.length && !lines[i].trim().startsWith(m[1]); i++) code.push(lines[i]);
      i++;
      const source = h("pre", {}, code.join("\n"));
      const picture = m[2] === "mermaid" ? drawing(code, register) : null;
      out.append(...(picture ? [picture, h("details", {}, h("summary", {}, "Source of the diagram"), source)] : [source]));
    } else if ((m = line.match(/^(#{1,6})\s+(.*)/))) {
      out.append(fill(h("h" + Math.min(6, m[1].length + 1), {}), m[2]));
      i++;
    } else if (line.trim().startsWith("|")) {
      const table = h("table", {});
      for (; i < lines.length && lines[i].trim().startsWith("|"); i++) {
        const cells = lines[i].trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, "|"));
        if (cells.every((c) => /^:?-+:?$/.test(c))) continue;
        const row = h("tr", {}, cells.map((c) => fill(h(table.rows.length ? "td" : "th", {}), c)));
        if (table.rows.length) register(row, "row " + cells[0], [...row.children].map((c) => c.textContent).join(", "));
        table.append(row);
      }
      out.append(table);
    } else if ((m = line.match(/^(\s*)([-*+]|\d+[.)])\s+(.*)/))) {
      const ordered = /\d/.test(m[2]);
      const list = h(ordered ? "ol" : "ul", {});
      const indent = m[1].length;
      if (ordered) list.start = parseInt(m[2], 10);
      if (indent) list.style.marginLeft = indent / 2 + "em";
      while (i < lines.length && (m = lines[i].match(/^(\s*)([-*+]|\d+[.)])\s+(.*)/)) && m[1].length === indent && /\d/.test(m[2]) === ordered) {
        let item = m[3];
        for (i++; i < lines.length && lines[i].trim() && !special.test(lines[i]); i++) item += " " + lines[i].trim();
        const entry = fill(h("li", {}), item);
        register(entry, "item " + entry.textContent, entry.textContent);
        list.append(entry);
      }
      out.append(list);
    } else {
      let para = line.trim();
      for (i++; i < lines.length && lines[i].trim() && !special.test(lines[i]); i++) para += " " + lines[i].trim();
      out.append(fill(h("p", {}), para));
    }
  }
  return out;
}

function inline(el, text) {
  for (const part of text.split(/(`[^`]+`|\*\*[^*]+\*\*)/)) {
    if (/^`.+`$/.test(part)) el.append(h("code", {}, part.slice(1, -1)));
    else if (/^\*\*.+\*\*$/.test(part)) el.append(h("strong", {}, part.slice(2, -2)));
    else if (part) el.append(part);
  }
  return el;
}

const shapes = [["([", "])"], ["[[", "]]"], ["[(", ")]"], ["((", "))"], ["{{", "}}"], ["[/", "/]"], ["[\\", "\\]"], ["[", "]"], ["(", ")"], ["{", "}"], [">", "]"]];

// flowchart reads the nodes and arrows of a mermaid flowchart. Lines it can't
// read are counted, and the page says so.
function flowchart(lines) {
  const nodes = new Map(), edges = [];
  let depth = 0, title = "", unread = 0;
  const clean = (t) => t.trim().replace(/^["'/\\]+|["'/\\]+$/g, "").replace(/<br\s*\/?>/gi, " ").trim();
  function node(s) {
    const id = s.t.match(/^\s*([\p{L}\p{N}_]+(?:-[\p{L}\p{N}_]+)*)/u);
    if (!id) return null;
    s.t = s.t.slice(id[0].length);
    const n = nodes.get(id[1]) || { id: id[1], text: id[1], inside: depth > 0 };
    const shape = shapes.find(([open]) => s.t.startsWith(open));
    if (shape) {
      const quoted = s.t.slice(shape[0].length).match(/^\s*"[^"]*"\s*/);
      const end = s.t.indexOf(shape[1], shape[0].length + (quoted ? quoted[0].length : 0));
      if (end < 0) return null;
      n.text = clean(s.t.slice(shape[0].length, end));
      n.inside = depth > 0;
      s.t = s.t.slice(end + shape[1].length);
    }
    s.t = s.t.replace(/^:::\S+/, "");
    nodes.set(n.id, n);
    return n;
  }
  function group(s) {
    const all = [node(s)];
    while (all[all.length - 1] && /^\s*&/.test(s.t)) {
      s.t = s.t.replace(/^\s*&/, "");
      all.push(node(s));
    }
    return all.includes(null) ? null : all;
  }
  for (const raw of lines) {
    const line = raw.trim().replace(/;$/, "");
    if (!line || /^(%%|classDef\s|class\s|style\s|linkStyle\s|direction\s|click\s|flowchart\b|graph\b)/.test(line)) continue;
    if (/^subgraph\b/.test(line)) {
      const m = line.match(/^subgraph\s+(?:[^\s[]+\s*\[(.*)\]|(.*))$/);
      if (m && !title) title = clean(m[1] || m[2] || "");
      depth++;
      continue;
    }
    if (line === "end") { depth--; continue; }
    const s = { t: line };
    let from = group(s);
    while (from && s.t.trim()) {
      const plain = s.t.match(/^\s*<?(?:-{2,}[>xo]|-{3,}|={2,}>|={3,}|-\.+->?)\s*(?:\|([^|]*)\|)?/);
      const named = plain ? null : s.t.match(/^\s*<?(?:--|==|-\.)\s*(.+?)\s*(?:-{2,}>?|={2,}>?|\.+->?)(?=[\s\p{L}\p{N}_])/u);
      const arrow = plain || named;
      if (!arrow) { from = null; break; }
      s.t = s.t.slice(arrow[0].length);
      const to = group(s);
      if (to) for (const a of from) for (const b of to) edges.push({ a, b, text: clean(arrow[1] || "") });
      from = to;
    }
    if (!from) unread++;
  }
  return { nodes: [...nodes.values()], edges, title, unread };
}

// drawing draws a use case diagram: who starts a use case on the left, the
// system's use cases in the middle, the other systems on the right.
function drawing(lines, register) {
  const { nodes, edges, title, unread } = flowchart(lines);
  // The system context has the system itself as one box in the middle.
  const system = nodes.find((n) => n.id === "system" && !n.inside);
  if (system) system.inside = true;
  if (!nodes.some((n) => n.inside)) return null;
  const svg = (tag, attrs, ...children) => {
    const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    el.append(...children);
    return el;
  };
  const row = 62, width = 210, height = 44, left = 20, middle = 370, right = 760;
  const starts = new Set(edges.filter((e) => !e.a.inside && e.b.inside).map((e) => e.a));
  const columns = [[left, nodes.filter((n) => !n.inside && starts.has(n))], [middle, nodes.filter((n) => n.inside)], [right, nodes.filter((n) => !n.inside && !starts.has(n))]];
  const rows = Math.max(...columns.map(([, c]) => c.length));
  const total = rows * row + 60;
  const picture = svg("svg", { viewBox: `0 0 ${right + width + 20} ${total}`, width: right + width + 20, role: "group", "aria-label": system ? "System context diagram" : "Use case diagram" });
  if (!system) picture.append(svg("rect", { class: "frame", x: middle - 25, y: 5, width: width + 90, height: total - 10, rx: 6 }), svg("text", { x: middle - 12, y: 25 }, title));
  for (const [x, column] of columns) column.forEach((n, i) => { n.x = x; n.y = 40 + ((rows - column.length) * row) / 2 + i * row; });
  const boxes = svg("g", {});
  for (const n of nodes) {
    const words = n.text.split(/\s+/), out = [""];
    for (const w of words) {
      if ((out[out.length - 1] + " " + w).trim().length > 28 && out.length < 2) out.push(w);
      else out[out.length - 1] = (out[out.length - 1] + " " + w).trim();
    }
    const box = svg("g", {}, svg("rect", { class: n.inside ? "inside" : "outside", x: n.x, y: n.y, width, height, rx: n.inside ? 22 : 3 }),
      ...out.map((t, i) => svg("text", { x: n.x + width / 2, y: n.y + height / 2 + 5 + (i - (out.length - 1) / 2) * 15, "text-anchor": "middle" }, t.length > 32 ? t.slice(0, 31) + "…" : t)),
      svg("title", {}, n.text));
    // The areas have a diagram each, so the name holds what is the same in all
    // of them: the number of the use case, or the text.
    register(box, (n === system ? "" : n.inside ? "use case " : "actor ") + ((n.id + " " + n.text).match(/\bUC-\d+\b/)?.[0] || n.text), n.text, true);
    boxes.append(box);
  }
  for (const { a, b, text } of edges) {
    const ay = a.y + height / 2, by = b.y + height / 2;
    let d, lx, ly = (ay + by) / 2 - 4;
    if (a.x === b.x) { // between two use cases, e.g. an include
      const x = a.x + width;
      d = `M${x} ${ay} C${x + 45} ${ay} ${x + 45} ${by} ${x} ${by}`;
      lx = x + 8;
    } else {
      const [from, to] = a.x < b.x ? [a.x + width, b.x] : [a.x, b.x + width];
      d = `M${from} ${ay} L${to} ${by}`;
      lx = (from + to) / 2 - 20;
    }
    picture.append(svg("path", { class: "edge", d }), svg("text", { class: "label", x: lx, y: ly }, text));
  }
  picture.append(boxes);
  return h("figure", {}, picture, h("figcaption", { className: "soft" }, "Simplified drawing of the diagram in the file."
    + (unread ? ` ${unread} line${unread === 1 ? "" : "s"} of its source could not be drawn: check the source below.` : "")));
}

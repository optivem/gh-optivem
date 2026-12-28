"use strict";
// The use cases of the prototype in the left navigation, and the one the user
// follows: its screens above the prototype, and what to click next. Only this page
// knows the route; a prototype is told the one element to mark, and says when it
// was clicked.

const screenOf = (step) => {
  const [, file, query] = /^([^?#]*)(.*)$/s.exec(step.screen);
  return { file, query };
};

// startMessage writes the start of a message to the agent, for the user to go
// on with.
function startMessage(text) {
  if (!current.chat) { notice("The agent takes no messages now."); return; }
  draft.value = [draft.value.trim(), text].filter(Boolean).join("\n");
  draft.oninput();
  focusBox();
}

const routes = {
  list: "uses",     // what the navigation lists: "uses" or "screens"
  chosen: null,     // the use case the user follows: { who, title, route }
  at: 0, click: 0,  // the step of the route, and the click on its screen
  off: false,       // the user is on a page outside the route
  state: null, view: null,
  entries: [],      // [button, who, title] of the use cases
  path: [], pathKey: "", // the buttons above the prototype, and what they are for
  said: "",

  // draw lists the use cases or the screens. view is what the prototype can do:
  // open(page), use() to click through them, and tell() to mark the next click.
  draw(state, view) {
    this.state = state;
    this.view = view;
    this.follow();
    this.drawNav();
  },

  // refresh is for a state with the same prototype.
  refresh(state) {
    if (recognizeKey(state) === recognizeKey(this.state)) return;
    this.state = state;
    this.drawNav();
  },

  drawNav() {
    const { routes: found, routeProblems: problems, prototype } = this.state;
    prototypeNav.draw(prototype, this.view.open);
    prototypeNav.mark(place?.file);
    this.entries = [];
    const top = aboutUseCases(this.state);
    if (problems?.length) {
      top.push(h("div", { className: "warn" }, h("strong", {}, "The use cases don't fit the prototype"),
        h("ul", {}, problems.map((p) => h("li", {}, p))),
        recognizeAgain(this.state, "Look for the use cases again") || button("Ask the agent to fix it", () => startMessage("Fix the routes of the use cases."))));
    }
    if (!found) {
      $("nav").replaceChildren(...top, ...$("nav").children);
      return;
    }
    const by = (list, text) => {
      const b = button(text, () => { this.show(list); $("nav").querySelectorAll(".toggle button")[list === "uses" ? 0 : 1].focus(); });
      b.setAttribute("aria-pressed", String(this.list === list));
      return b;
    };
    const toggle = h("div", { className: "toggle" }, by("uses", "Use cases"), by("screens", "Screens"));
    toggle.setAttribute("role", "group");
    toggle.setAttribute("aria-label", "List by");
    top.push(toggle);
    $("nav").replaceChildren(...top, ...(this.list === "uses" ? [...progressSummary(), ...this.uses(found), ...underUseCases(this.state, (file) => prototypeNav.entries.get(file))] : $("nav").children));
    this.mark();
  },

  uses(found) {
    return found.actors.flatMap((actor) => {
      const add = button("+ Add a use case", () => startMessage(`Add a use case for the ${actor.name}: `), "slim add");
      add.setAttribute("aria-label", `Add a use case for the ${actor.name}`);
      return [h("h2", {}, actor.name), ...(actor.useCases || []).map((use) => {
        const entry = button(use.title, () => this.choose(actor.name, use), "slim");
        this.entries.push([entry, actor.name, use.title]);
        return addState(entry, useCaseOf(use.title));
      }), current.useCase ? null : add].filter(Boolean); // a mockup is of one use case only
    });
  },

  show(list) {
    this.list = list;
    this.drawNav();
    this.changed();
  },

  // now is the use case on screen. The list of screens has none; the user finds
  // it again where it was with the use cases.
  now() { return this.list === "uses" ? this.chosen : null; },

  choose(who, use) {
    this.chosen = { who, title: use.title, route: use.route || [] };
    this.view.use();
    this.go(0);
  },

  leave() {
    this.chosen = null;
    this.changed();
  },

  // go opens a screen of the route.
  go(at) {
    Object.assign(this, { at, click: 0, off: false });
    const step = this.chosen.route[at];
    if (step) {
      const screen = screenOf(step);
      if (hasPage(screen.file)) this.view.open(screen);
      else notice(`The screen ${screen.file} of this use case is missing.`);
    }
    this.changed();
  },

  // follow finds the chosen use case in the list the agent changed.
  follow() {
    if (!this.chosen) return;
    const { who, title, route } = this.chosen;
    const use = this.state.routes?.actors.find((a) => a.name === who)?.useCases?.find((u) => u.title === title);
    if (!use) {
      notice(`The use case ${title} is gone after the update.`);
      this.chosen = null;
    } else if (JSON.stringify(use.route || []) !== JSON.stringify(route)) {
      this.chosen = { who, title, route: use.route || [] };
      const at = this.chosen.route.findIndex((s) => screenOf(s).file === place?.file);
      Object.assign(this, { at: Math.max(0, at), click: 0, off: at < 0 });
    }
    this.drawPath();
  },

  clicksAt(at) { return this.chosen.route[at]?.clicks || []; },
  ended() { return this.at >= this.chosen.route.length - 1 && this.click >= this.clicksAt(this.at).length; },

  // arrived is told which page is open, as often as it likes.
  arrived(file) {
    if (this.chosen && file && !this.ended()) {
      const files = this.chosen.route.map((s) => screenOf(s).file);
      if (files[this.at] !== file) {
        const later = files.indexOf(file, this.at + 1), at = later < 0 ? files.indexOf(file) : later;
        if (at >= 0) Object.assign(this, { at, click: 0, off: false });
        else this.off = true;
      } else if (this.off) Object.assign(this, { click: 0, off: false });
    }
    this.drawPath();
  },

  // ahead is what to click now on the open screen, up to the first click that
  // can be marked: one on a part without an id is only named, and nothing tells
  // when the user did it.
  ahead() {
    if (!this.now() || this.off || this.ended() || screenOf(this.chosen.route[this.at]).file !== place?.file) return [];
    const { route } = this.chosen, clicks = [];
    for (let at = this.at, from = this.click; at < route.length && screenOf(route[at]).file === place.file; at++, from = 0) {
      for (let click = from; click < this.clicksAt(at).length; click++) {
        clicks.push({ ...this.clicksAt(at)[click], at, click });
        if (clicks.at(-1).element) return clicks;
      }
    }
    return clicks;
  },

  // next is the click to mark, or null.
  next() {
    const click = this.ahead().at(-1);
    return click?.element ? click : null;
  },

  // clicked is told that the marked element was clicked. The last click of a
  // screen is done when the next screen opens: a form can refuse it.
  clicked(element) {
    const next = this.next();
    if (!next || next.element !== element) return;
    Object.assign(this, { at: next.at, click: next.click });
    const { route } = this.chosen, last = this.at === route.length - 1;
    if (last || this.click + 1 < this.clicksAt(this.at).length) this.click++;
    else if (screenOf(route[this.at + 1]).file === place.file) { this.at++; this.click = 0; }
    this.drawPath();
  },

  changed() {
    this.mark();
    this.drawPath();
    this.view?.tell();
  },

  mark() {
    for (const [entry, who, title] of this.entries) {
      if (this.chosen?.who === who && this.chosen.title === title) entry.setAttribute("aria-current", "page");
      else entry.removeAttribute("aria-current");
    }
  },

  // drawPath shows the screens of the route. The buttons stay while the user
  // follows it, so the keyboard's place is not lost.
  drawPath() {
    const use = this.now();
    $("path").hidden = !use;
    if (!use) { this.pathKey = ""; return; }
    const key = JSON.stringify([use, this.state.mark, useCaseOf(use.title)?.state]);
    if (key !== this.pathKey) {
      this.pathKey = key;
      this.path = [];
      const nodes = [h("strong", {}, use.title)];
      use.route.forEach((step, at) => {
        const { file } = screenOf(step);
        if (at && screenOf(use.route[at - 1]).file === file) { this.path.at(-1).to = at; return; }
        const there = hasPage(file);
        const b = button(there ? titleOfPage(file) : file + " (missing)", () => this.go(at));
        b.disabled = !there;
        this.path.push({ button: b, from: at, to: at, file });
        if (at) nodes.push(h("span", { ariaHidden: "true" }, "→"));
        nodes.push(b);
      });
      $("path").replaceChildren(...nodes, button("Leave the use case", () => this.leave(), "link"), planNote(use.title) || "");
    }
    for (const { button: b, from, to, file } of this.path) {
      if (this.at >= from && this.at <= to && file === place?.file) b.setAttribute("aria-current", "step");
      else b.removeAttribute("aria-current");
    }
  },

  // tellNext says in words what to do next, in place of what about says.
  tellNext(about) {
    const use = this.now();
    if (!use) { this.said = ""; return; }
    const ahead = this.ahead(), after = use.route[this.at + 1];
    if (!use.route.length) about.textContent = "This use case has no route yet.";
    else if (this.ended()) about.textContent = "That is the whole use case. Is anything missing?";
    else if (ahead.at(-1)?.element) about.replaceChildren("Next: click ", ...ahead.flatMap((c) => (c.element ? [h("mark", {}, c.label)] : [h("strong", {}, c.label), ", then "])));
    else if (ahead.length) {
      const then = use.route.slice(this.at).find((s) => screenOf(s).file !== place.file);
      about.replaceChildren("Next: click ", ...ahead.flatMap((c, i) => [i ? ", then " : "", h("strong", {}, c.label)]),
        then ? `. If that does not open ${titleOfPage(screenOf(then).file)}, choose it above.` : ". That is the end of this use case.");
    }
    else if (this.off || screenOf(use.route[this.at]).file !== place?.file || !after) about.textContent = "You left this use case. Click one of its screens to go back.";
    else about.textContent = `Next: go to ${titleOfPage(screenOf(after).file)}. The use case does not say what to click.`;
    if (about.textContent !== this.said) say(this.said = about.textContent);
  },

  close() {
    $("path").hidden = true;
    this.pathKey = this.said = "";
  },
};

"use strict";
// How far each use case is, from its story tickets: a word at each use case in
// the left navigation, and how many are done above the list. It is the same at
// every step, also at an opened one. A use case with versions shows its last one.

const progressWords = {
  none: ["No stories yet", "No story ticket exists for it yet"],
  stories: ["Stories", "Its stories are written, none is started"],
  building: ["Building", "It is being built"],
  done: ["Done", "Every story is done. The prototype was the plan; the real product may look different by now"],
};
let shownProgress = ""; // what the navigation shows now

// useCaseOf finds the use case of the diagram that is the prototype's use case
// with this title. Its number is only given at the diagram, so it is null
// unless exactly one on each side has the title.
function useCaseOf(title) {
  const plain = (text) => text.trim().replace(/\s+/g, " ").toLowerCase(), same = (text) => plain(text) === plain(title);
  const here = (current.routes?.actors || []).flatMap((a) => a.useCases || []).filter((u) => same(u.title));
  const found = (current.useCases || []).filter((u) => (u.titles || []).some(same));
  return here.length === 1 && found.length === 1 ? found[0] : null;
}

const useCaseById = (id) => (current.useCases || []).find((u) => u.id === id);

// anyStories tells whether a use case has a story ticket. Until then every
// state would be the same, so the page shows none.
const anyStories = () => (current.useCases || []).some((u) => u.state && u.state !== "none");

// addState puts the state of a use case at its button; without one it adds nothing.
function addState(entry, useCase) {
  const words = anyStories() && progressWords[useCase?.state];
  if (words) entry.append(h("span", { className: "badge " + useCase.state, title: versionNote(useCase) + words[1] + "." }, h("span", { className: "sr" }, ", "), versionWord(useCase, words[0])));
  return entry;
}

// versionWord is the state with the version, like "V1 done".
const versionWord = (useCase, word) => (useCase.version ? `V${useCase.version} ${word.toLowerCase()}` : word);

const versionNote = (useCase) => (!useCase.version ? "" : `Version ${useCase.version}${useCase.finished && useCase.state !== "done" ? `, after V${useCase.finished} was finished` : ""}: `);

// wasBuilt tells whether a use case is done or an earlier version of it was. One
// closed without being built doesn't count.
const wasBuilt = (useCase) => useCase?.state === "done" || useCase?.finished > 0;

// progressSummary is what stands above the list of use cases.
function progressSummary() {
  if (current.useCasesUnread) {
    return [h("div", { className: "warn" }, h("strong", {}, "The story tickets could not be read"),
      h("p", {}, "So the page can't show how far each use case is. Load the page again to try it once more."), h("pre", {}, current.useCasesUnread))];
  }
  const all = current.useCases || [], done = all.filter(wasBuilt).length;
  const unclear = (current.useCasesUnclear || []).map((why) => h("p", { className: "soft" }, why));
  if (!anyStories()) return unclear.length ? [h("div", { className: "sum" }, unclear)] : [];
  const bar = h("progress", { max: all.length, value: done });
  bar.setAttribute("aria-label", "Use cases done");
  return [h("div", { className: "sum" }, h("strong", {}, `${done} of ${all.length} use cases done`), bar, unclear)];
}

// planNote is for the prototype of a use case that is built.
const planNote = (title) => (wasBuilt(useCaseOf(title)) ? h("span", { className: "built" }, "Built. This prototype was the plan; the real product may look different by now.") : null);

// drawProgress draws the navigation again when the states changed, and keeps
// the keyboard's place in it.
function drawProgress(state) {
  const now = JSON.stringify([state.useCases, state.useCasesUnclear, state.useCasesUnread]);
  if (now === shownProgress) return;
  shownProgress = now;
  if (!shownView?.drawNav) return;
  const buttons = () => [...$("nav").querySelectorAll("button")];
  const at = buttons().indexOf(document.activeElement);
  shownView.drawNav();
  if (at >= 0) buttons()[at]?.focus();
}

"use strict";
// The user's own mockups, used as they are: whether their use cases were
// recognized, and the button to let the agent look again.

const looksForUseCases = (state) => state.status === "running" && state.agent === "use-case-recognizer";

// recognizeAgain is the button, null when it can't be used now.
function recognizeAgain(state, text) {
  if (!state.recognize || state.opened || !reviewing(state)) return null;
  return button(text, () => answer(current, "recognize"));
}

// aboutUseCases stands above the list on the left, or in place of it.
function aboutUseCases(state) {
  if (looksForUseCases(state)) {
    return [h("p", { className: "soft" }, "The agent looks for the use cases in your mockups. Your files stay as they are.")];
  }
  if (state.notRecognized) {
    return [h("div", { className: "warn" }, h("strong", {}, state.routes ? "The last search for use cases failed" : "No use cases were recognized"),
      h("p", {}, state.notRecognized),
      h("p", {}, state.routes ? "The earlier list stays." : "You can review and approve the mockups without them."),
      recognizeAgain(state, "Try again") || "")];
  }
  if (state.routes || state.routeProblems?.length) return [];
  return [h("p", { className: "soft" }, "This prototype comes without a list of use cases."), recognizeAgain(state, "Look for the use cases")].filter(Boolean);
}

// underUseCases follows the list: the screens in no use case, and another try.
function underUseCases(state, entryOf) {
  const nodes = [];
  if (state.rest?.length) nodes.push(h("h2", {}, "In no use case"), ...state.rest.map(entryOf).filter(Boolean));
  const again = !state.notRecognized && recognizeAgain(state, "Look for the use cases again");
  if (again) {
    again.className = "slim add";
    nodes.push(again);
  }
  return nodes;
}

// recognizeKey changes when these have to be drawn again though the prototype's
// files are the same.
const recognizeKey = (state) => JSON.stringify([looksForUseCases(state), state.notRecognized, Boolean(state.recognize && !state.opened && reviewing(state)), state.rest]);

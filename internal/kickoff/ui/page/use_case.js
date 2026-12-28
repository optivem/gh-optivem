"use strict";
// What differs when the page shows the steps of one use case (state.useCase)
// instead of kickoff's.

const commandOf = (state) => state.command || "gh optivem kickoff";
const flowName = (state) => state.useCase || "Kickoff";

// knowSteps gives the steps of a use case their names. An agent works on each.
function knowSteps(state) {
  if ($("flow").textContent !== flowName(state)) $("flow").textContent = flowName(state);
  if (!state.useCase) return;
  for (const { phase, title } of state.steps || []) {
    if (stepNames[phase]) continue;
    stepNames[phase] = "the " + title.toLowerCase();
    chatSteps.push(phase);
  }
}

// goOn ends the page once every step is approved.
const goOn = (state) => (state.stories ? "Go on to its stories" : "Close");
const goOnNote = (state) => (state.stories ? "Its stories are written next. The command goes on in the terminal." : "Ends the command. Open it again at any time.");

// sentencesOf splits the text of a paragraph, a list item or a table cell.
const sentencesOf = (text) => text.split(/(?<=[.!?])\s+/).filter((s) => s.trim());
const plainSentence = (text) => text.replace(/[*`]/g, "").replace(/\s+/g, " ").trim().toLowerCase();

// markAdded fills an element like inline, with every sentence highlighted that is
// not in the short narrative.
function markAdded(short) {
  const known = new Set();
  markdown(short, () => undefined, (el, text) => {
    for (const s of sentencesOf(text)) known.add(plainSentence(s));
    return el;
  });
  return (el, text) => {
    sentencesOf(text).forEach((s, i) => {
      if (i) el.append(" ");
      if (known.has(plainSentence(s))) inline(el, s);
      else el.append(inline(h("ins", {}), s));
    });
    return el;
  };
}

const useCaseViews = {
  done: (state) => [h("h2", {}, `${state.useCase} is approved`),
    h("p", {}, goOnNote(state)),
    h("div", { className: "actions" }, button(goOn(state), () => answer(state, "stop"), "main"),
      ...(state.steps || []).map((s) => button(`Open ${stepNames[s.phase]}`, () => clickStep(s.phase)))),
    h("p", { className: "soft" }, "Open a step to look at it or to change it.")],

  closed: (state) => [h("h2", {}, `${state.useCase} is approved`),
    h("p", {}, state.stories ? "Go on in the terminal: its stories are written there." : "To open it again at any time, run this in the terminal:"),
    ...(state.stories ? [] : [h("pre", {}, commandOf(state))])],
};

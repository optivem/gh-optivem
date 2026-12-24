"use strict";
// The steps the agent named itself, how many are done, and the time it spent.
// Only facts: nobody can tell how long it still takes.

const stepsDone = (state) => state.agentSteps.filter((s) => s.state === "completed").length;

// stepTitle is "" when the agent named no steps.
function stepTitle(state) {
  const all = (state.agentSteps || []).length;
  if (!all) return "";
  if (state.ended === "done") return all === 1 ? "1 step" : `${all} steps`;
  const at = `${Math.min(stepsDone(state) + 1, all)} of ${all}`;
  return state.ended ? `Stopped at step ${at}` : `Step ${at}`;
}

function stepNodes(state) {
  const steps = state.agentSteps || [];
  if (!steps.length || state.ended === "done") return [];
  const item = (s) => {
    const how = s.state === "completed" ? "ok" : s.state === "in_progress" && !state.ended ? "now" : "todo";
    const li = h("li", { className: how }, s.name, h("span", { className: "sr" }, { ok: " (done)", now: " (now)", todo: "" }[how]));
    if (how === "now") li.setAttribute("aria-current", "step");
    return li;
  };
  const list = h("ul", {}, steps.map(item));
  if (state.ended) return [h("div", { className: "named" }, list)];
  const bar = h("progress", { max: steps.length, value: stepsDone(state) });
  bar.setAttribute("aria-label", "Steps done");
  return [h("div", { className: "named" }, bar, list)];
}

// endedNodes is the last run after its end.
function endedNodes(state) {
  if (!state.ended) return [];
  const title = stepTitle(state) || { done: "The agent worked", stopped: "Stopped", failed: "Stopped" }[state.ended];
  return [h("div", { className: "activity" }, h("strong", {}, title), h("span", {}, elapsed(Date.now() - (state.took || 0)))), ...stepNodes(state)];
}

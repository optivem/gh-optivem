"use strict";
// The agent's work in the chat: that it runs and for how long, and how a run
// ended that did not succeed.

let shownWork = "", workClock = 0;

function drawWork(state) {
  const key = JSON.stringify([state.status, state.ask, state.agent, state.started, state.chat, state.error, state.agentSteps, state.ended, state.phase, state.took]);
  if (key === shownWork) return;
  shownWork = key;
  clearInterval(workClock);
  $("work").replaceChildren(...workNodes(state));
}

function workNodes(state) {
  if (!state.chat) return [];
  if (state.status === "running") return runningNodes(state);
  if (state.status !== "failed") return endedNodes(state);
  if (state.halted && !state.badProgress) {
    say("The agent is stopped.");
    return [...endedNodes(state), h("div", { className: "warn" }, h("p", {}, "You stopped the agent before it was done. Your messages are kept."), button("Start it again", () => answer(current, "retry")))];
  }
  const box = h("div", { className: "warn" }, h("strong", {}, state.badProgress ? badProgress.title : "The agent failed"), h("pre", {}, state.error),
    state.badProgress ? h("p", {}, badProgress.retry) : null, h("p", {}, "Nothing was committed. Your messages are kept."), button("Try again", () => answer(current, "retry")));
  box.setAttribute("role", "alert");
  return [...endedNodes(state), box];
}

function runningNodes(state) {
  const time = h("span", {});
  const tick = () => { time.textContent = state.started ? elapsed(state.started) : ""; };
  tick();
  if (state.started) {
    workClock = setInterval(tick, 1000);
    say(stepTitle(state) || "The agent started.");
  }
  return [h("div", { className: "activity" }, h("span", { className: "spin" }), h("strong", {}, stepTitle(state) || (state.agent ? "The agent is working" : "The agent starts")), time), ...stepNodes(state)];
}

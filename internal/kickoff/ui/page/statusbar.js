"use strict";
// The status bar at the bottom, and the title of the browser tab.

function agentStatus(state) {
  if (state.status === "running") return state.agent ? "Agent: working" : (state.useCase ? "Command" : "Kickoff") + ": working";
  if (state.status === "failed") return state.halted ? "Agent: stopped" : "Failed";
  return { done: "Done", stopped: "Stopped" }[state.status] || "Waiting for you";
}

const statusFields = ["project", "branch", "agent", "where"].map((name) => h("span", { id: "status-" + name }));

function drawStatus(state) {
  if (!$("status").children.length) $("status").append(...statusFields);
  const texts = [state.project || "", "Branch: " + (state.branch || "unknown"), agentStatus(state), "Runs only on this computer"];
  statusFields.forEach((field, i) => { if (field.textContent !== texts[i]) field.textContent = texts[i]; });
  document.title = (state.status === "waiting" || state.status === "failed" ? "(!) " : state.status === "running" ? "Working: " : "") + flowName(state);
}

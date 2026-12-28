"use strict";
// "Approve", at the top and outside the chat.

let approveButton = null, approveAt = "";

function drawApprove(state) {
  if (state.opened) {
    approveButton = null;
    drawOpened(state);
    return;
  }
  const name = stepNames[state.phase] && "Approve " + stepNames[state.phase];
  const review = reviewing(state) || state.status === "waiting" && state.phase === "description" && !state.describe && !state.askStart;
  const working = state.status === "running" && Boolean(state.chat);
  if (!name || !review && !working) {
    $("approve").replaceChildren();
    approveButton = null;
    return;
  }
  if (!approveButton || approveAt !== state.phase) {
    approveAt = state.phase;
    approveButton = button(name, () => approve(), "main");
    $("approve").replaceChildren(approveButton, ...blockedNodes);
  }
  const blocking = working ? [] : blockingMessages(state);
  drawBlocked(state, blocking);
  approveButton.disabled = working || blocking.length > 0 || contextBlocks(state);
  approveButton.title = working ? "Wait until the agent is done" : contextBlocks(state) ? "Something does not fit the system context yet: see above the content" : "";
}

// approve asks for the approval. ignore are the messages it leaves behind.
function approve(ignore = []) {
  const state = current;
  if (typedMessage()) {
    boxHint("Send this message or clear it before you approve.");
    focusBox();
    return;
  }
  const text = typedDescription(), what = stepNames[state.phase];
  const without = ignore.length ? `The agent does not get ${ignore.length === 1 ? "1 message" : ignore.length + " messages"} it did not work on. ` : "";
  openAsk(state, {
    title: `Approve ${what}?`,
    text: without + (state.commits ? (state.files ? "These files are committed on this computer. Nothing is pushed." : "Nothing is committed, because the last commit has it as it is.") : `The approval is recorded. Nothing is committed, because ${state.useCase ? "the command" : "kickoff"} runs with --no-commit.`),
    files: state.files, go: state.commits ? "Approve and commit" : "Approve",
    run: () => answer(state, "approve", text, undefined, ignore.length ? ignore : undefined),
  });
}

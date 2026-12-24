"use strict";
// Beside "Approve": the messages the agent did not work on, and one button that
// approves without them.

const blockedText = h("p", {}), blockedList = h("ul", {});
const ignoreButton = button("Ignore them and approve", () => approve(blockingMessages(current).map((m) => m.id)));
const blockedNodes = [ignoreButton, h("div", { id: "blocked" }, blockedText, blockedList)];
let shownBlocked = "";

// blockingMessages are the ones an approval would leave behind. A message the
// user stopped or ignored is not one of them.
const blockingMessages = (state) => (state.messages || []).filter((m) => m.step === state.phase && ["new", "queued"].includes(m.state));

function drawBlocked(state, blocking) {
  for (const el of blockedNodes) el.hidden = !blocking.length;
  if (blocking.length) approveButton.setAttribute("aria-describedby", "blocked");
  else approveButton.removeAttribute("aria-describedby");
  const now = JSON.stringify(blocking.map((m) => [m.id, m.text]));
  if (now === shownBlocked) return;
  shownBlocked = now;
  const one = blocking.length === 1;
  blockedText.textContent = `The agent did not work on ${one ? "1 of your messages. Send it again, take it back or ignore it:" : blocking.length + " of your messages. Send them again, take them back or ignore them:"}`;
  blockedList.replaceChildren(...blocking.map((m) => h("li", {}, Object.assign(button(shortText(m.text), () => showMessage(m.id), "link"), { title: "Show it in the chat" }))));
}

const shortText = (text) => { const line = text.replace(/\s+/g, " "); return line.length > 60 ? line.slice(0, 60).trimEnd() + " ..." : line; };

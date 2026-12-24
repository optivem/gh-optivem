"use strict";
// The messages in the chat: what the user wrote, and what the agent replied.

const messageItems = new Map(); // per message number: { key, el }

// drawMessages changes only what is new, so a focused button and the scroll
// position stay.
function drawMessages(state) {
  const all = (state.messages || []).filter((m) => m.step === state.phase);
  const list = $("list"), atEnd = list.scrollHeight - list.scrollTop - list.clientHeight < 60, before = $("messages").children.length;
  for (const [id, item] of messageItems) {
    if (!all.some((m) => m.id === id)) { item.el.remove(); messageItems.delete(id); }
  }
  let place = 0;
  for (const m of all) {
    const key = JSON.stringify([m, whereOf(m), state.status === "failed", Boolean(state.chat)]);
    let item = messageItems.get(m.id);
    if (!item) {
      item = { el: h("article", {}) };
      messageItems.set(m.id, item);
    }
    // A message can move before the ones that wait. The others stay where they
    // are, so a focused button keeps its focus.
    if ($("messages").children[place++] !== item.el) placeMessage(item.el, place - 1);
    if (item.key === key) continue;
    if (m.reply && item.key) say(m.reply);
    item.key = key;
    item.el.className = m.state;
    item.el.replaceChildren(...messageNodes(m, state));
  }
  drawHello(state, all.length);
  return atEnd || all.length > before;
}

function placeMessage(el, at) {
  const box = $("messages"), others = [...box.children].filter((other) => other !== el);
  box.insertBefore(el, others[at] || null);
}

// showMessage scrolls the chat to a message.
function showMessage(id) {
  const el = messageItems.get(id)?.el;
  if (!el) return;
  el.tabIndex = -1;
  el.scrollIntoView({ block: "center" });
  el.focus({ preventScroll: true });
}

// whereOf says what a message is about.
function whereOf(m) {
  const names = (m.targets || []).map((t) => t.label || "A place on the image").join(", ");
  const page = m.step === "prototype" ? (m.page ? titleOfPage(m.page) : "The prototype") : "Use case diagram";
  return (names || "Whole page") + " · " + page;
}

function messageNodes(m, state) {
  const where = m.page && hasPage(m.page) ? Object.assign(button(whereOf(m), () => showPage(m), "link"), { title: "Show it in the prototype" })
    : h("p", { className: "soft" }, whereOf(m) + (m.page && state.prototype ? " (this page is gone)" : ""));
  const again = state.chat && !state.opened && state.status !== "failed" ? button("Send it again", () => changeMessage({ action: "again", id: m.id }), "link") : null;
  const back = state.chat ? button("Take it back", () => takeBack(m), "link") : null;
  const foot = {
    stopping: ["Stopping ..."],
    stopped: [m.note + " ", again, " ", back],
    ignored: ["Ignored: the agent does not get it. ", again, " ", back],
    queued: ["Waiting for the agent. ", back],
    sending: ["The agent has it."],
    new: [(m.note || "Not sent.") + " ", again, " ", back],
    unanswered: [m.note],
  }[m.state];
  return [h("div", { className: "mine" }, where, h("p", { className: "text" }, m.text)),
    m.reply ? h("p", { className: "reply" }, m.reply) : null,
    foot ? h("p", { className: "foot soft" }, foot.filter(Boolean)) : null].filter(Boolean);
}

async function changeMessage(what) {
  notice("");
  try {
    await call("/api/message", { method: "POST", body: JSON.stringify(what) });
    return true;
  } catch (e) {
    notice(why(e));
    return false;
  }
}

// takeBack puts the text back in the box, to change it or to drop it.
async function takeBack(m) {
  if (await changeMessage({ action: "back", id: m.id })) putInBox(m);
}

function drawHello(state, count) {
  const texts = count || state.status === "running" ? null
    : state.chat ? ["What should change?", "Point at a part of the page, or just write."]
    : state.phase === "description" ? ["Change the text yourself", "No agent works on the description. Edit it in the middle, then approve it."] : null;
  const now = texts ? texts.join("\n") : "";
  if ($("hello").title === now) return;
  $("hello").title = now;
  $("hello").replaceChildren(...(texts ? [h("h2", {}, texts[0]), h("p", { className: "soft" }, texts[1])] : []));
}

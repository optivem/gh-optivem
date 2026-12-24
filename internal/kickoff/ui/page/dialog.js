"use strict";
// The popup that asks before something is committed.

let askedAt = 0; // the question the popup belongs to

// openAsk shows the popup. go is the text of the button that calls run.
function openAsk(state, { title, text, files, go, run }) {
  askedAt = state.ask;
  const box = $("ask");
  const yes = button(go, () => { box.close(); run(); }, "main");
  box.replaceChildren(h("h2", { id: "askTitle" }, title), h("p", {}, text),
    ...(files?.length ? [h("ul", {}, files.map((f) => h("li", {}, h("code", {}, f))))] : []),
    h("div", { className: "actions" }, button("Go back", () => box.close()), yes));
  box.showModal();
  yes.focus();
}

// drawAsk closes a popup whose question is not open any more: its files may be
// others now.
function drawAsk(state) {
  if ($("ask").open && (state.ask !== askedAt || state.status !== "waiting")) $("ask").close();
}

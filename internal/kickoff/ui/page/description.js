"use strict";
// The description as four questions, each in its own field. The third takes a
// row for each kind of user.

const productQuestions = { name: "Product name", what: "What is it, and what problem does it solve?",
  users: "Who uses it, and what do they want to achieve?", outOfScope: "What is out of scope?" };

// tidyFields are the answers as the file has them, without the empty rows.
function tidyFields(fields) {
  const line = (t) => (t || "").trim().replace(/\s+/g, " "), text = (t) => (t || "").replace(/\r\n/g, "\n").trim();
  return { name: line(fields.name), what: text(fields.what), outOfScope: text(fields.outOfScope),
    users: (fields.users || []).map((u) => ({ name: line(u.name), goal: line(u.goal) })).filter((u) => u.name || u.goal) };
}
const sameFields = (a, b) => JSON.stringify(tidyFields(a)) === JSON.stringify(tidyFields(b));

// descriptionForm draws the fields, and calls typed with all answers at every
// change. Like a text box it has a value, readOnly and focus.
function descriptionForm(fields, typed) {
  const value = { ...fields, users: (fields.users || []).map((u) => ({ ...u })) };
  let readOnly = false;
  if (!value.users.length) value.users.push({ name: "", goal: "" });

  const input = (tag, props, holder, key) => {
    const el = h(tag, { ...props, value: holder[key] || "", oninput: () => { holder[key] = el.value; typed(value); } });
    return el;
  };
  const question = (tag, key, note) => [
    h("label", { htmlFor: "field-" + key }, productQuestions[key], h("span", { className: "soft" }, " " + note)),
    input(tag, { id: "field-" + key }, value, key)];

  const rows = h("div", { id: "users" });
  const add = button("Add a user", () => {
    value.users.push({ name: "", goal: "" });
    drawUsers();
    rows.children[value.users.length - 1].querySelector("input").focus();
  });
  function drawUsers() {
    rows.replaceChildren(...value.users.map((user, i) => h("div", { className: "user" },
      h("label", {}, "User", input("input", { type: "text" }, user, "name")),
      h("label", { className: "goal" }, "What they want to achieve", input("input", { type: "text" }, user, "goal")),
      value.users.length < 2 ? null : button("Remove", () => {
        value.users.splice(i, 1);
        typed(value);
        drawUsers();
        add.focus();
      }))));
    lock();
  }
  function lock() {
    for (const tag of ["input", "textarea"]) node.querySelectorAll(tag).forEach((el) => { el.readOnly = readOnly; });
    node.querySelectorAll("button").forEach((b) => { b.disabled = readOnly; });
  }

  const users = h("div", { id: "field-users" }, h("p", { id: "users-question" }, productQuestions.users, h("span", { className: "soft" }, " (at least one; an informal goal, not a use case)")), rows, add);
  users.setAttribute("role", "group");
  users.setAttribute("aria-labelledby", "users-question");
  const node = h("div", { className: "fields" }, question("input", "name", "(required)"), question("textarea", "what", "(required)"),
    users, question("textarea", "outOfScope", "(optional)"));
  drawUsers();
  return { node, value, focus: () => node.querySelector("input").focus(),
    get readOnly() { return readOnly; }, set readOnly(on) { if (on !== readOnly) { readOnly = on; lock(); } } };
}

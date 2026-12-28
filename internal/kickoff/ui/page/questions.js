"use strict";
// The middle of the page where the agent has made nothing to review: the
// description, the questions about the user's own mockups, and the end. Each
// view is { nodes, nav, tools }.

const plain = (nodes) => ({ nodes: [h("div", { className: "doc" }, nodes)] });
// state.badProgress: gh-optivem-progress.yaml can't be used. state.error says why, and to correct or remove it.
const badProgress = { title: "The progress file can't be used", retry: "\"Try again\" helps only after the file is changed." };

// What the description is typed in, when it is on screen: a box, or the fields
// of description.js. Its value is a text, or the answers.
let descriptionBox = null;
const typedDescription = () => (current.phase === "description" && !current.describe && !current.opened && descriptionBox ? descriptionBox.value : "");
const describing = { nav: "Everything else is built on this text.", tools: "A few informal sentences are enough. The next step works out the details." };

const questionViews = {
  // The first question of kickoff.
  askStart(state) {
    const pick = (what, name, about) => h("button", { type: "button", onclick: () => answer(state, what) }, h("strong", {}, name), about);
    return plain([h("h2", {}, "New product or existing system?"),
      h("p", {}, "The steps and the review are the same. Only where the first draft comes from differs."),
      h("div", { className: "pick" }, pick("new", "New product", "You describe it, and the drafts come from your answers."),
        pick("existing", "Existing system", "The drafts come from the code. You correct them.")),
      h("p", { className: "soft" }, "Kickoff asks this once.")]);
  },

  describe(state) {
    const form = descriptionForm(drafts.describe || state.fields, (value) => { drafts.describe = value; }, state.drafted);
    const about = state.drafted ? { nav: "Drafted from the code. The next steps are built on this text.", tools: "Answer what the code can't tell, and correct the rest." } : describing;
    return { ...about, nodes: [h("div", { className: "write" }, form.node,
      h("div", { className: "actions" }, button("Save", () => answer(state, "describe", form.value), "main")))] };
  },

  // The description is shown in fields when the file has the answers to them,
  // otherwise as the one text it is, e.g. a transcript.
  description(state) {
    const file = state.docs[0].text, typed = drafts.description; // { text, file }: what was typed, and the file it was typed over
    const shown = typed ? typed.text : state.fields || file;
    const keep = (text) => { drafts.description = { text, file: typed ? typed.file : file }; };
    const path = h("code", {}, state.docs[0].path);
    let nodes;
    if (typeof shown === "object") {
      descriptionBox = descriptionForm(shown, keep);
      nodes = [h("p", { className: "soft" }, "Saved in ", path), descriptionBox.node];
    } else {
      const box = descriptionBox = h("textarea", { id: "text", value: shown, oninput: () => keep(box.value) });
      nodes = [h("label", { htmlFor: "text" }, "Your product in a few sentences (", path, ")"), box];
    }
    const changed = !typed || typed.file === file ? null : h("div", { className: "warn" },
      "The file changed after you started typing. Your text below replaces it when you approve or stop. The file now says:",
      h("pre", {}, file), button("Use the text of the file", () => { delete drafts.description; redrawMiddle(); }));
    return { ...describing, nodes: [h("div", { className: "write" }, changed, nodes)] };
  },

  question: (state) => plain([h("h2", {}, state.everything ? "Redo everything" : stepIn(state, "prototype")?.leftOut ? "Full prototype" : state.startOver ? "Start the prototype again" : "Your mockups"),
    state.notes ? h("pre", {}, state.notes) : null, h("p", {}, state.question),
    h("div", { className: "actions" }, button("Yes", () => answer(state, "yes")), button("No", () => answer(state, "no")), leaveButton(state)), typedNote(state)]),

  askZip,

  failed: (state) => plain([h("h2", {}, state.badProgress ? badProgress.title : state.halted ? "Stopped" : "Something went wrong"), h("pre", { className: "error" }, state.error),
    h("p", {}, state.badProgress ? badProgress.retry : "Every step you approved is kept."),
    h("div", { className: "actions" }, button("Try again", () => answer(state, "retry"), "main"), button("Stop for now", () => answer(state, "stop")))]),

  stopped: (state) => plain(state.closed && state.useCase ? useCaseViews.closed(state) : state.closed ? [h("h2", {}, "Kickoff is closed"),
    h("p", {}, "Every step is approved. To open it again at any time, run this in the terminal:"), h("pre", {}, "gh optivem kickoff")] : [h("h2", {}, "Stopped"), state.notes ? h("pre", {}, state.notes) : null,
    h("p", {}, "Every step you approved is kept. To continue at the same step, run this in the terminal:"), h("pre", {}, commandOf(state))]),

  done: (state) => plain([...(state.useCase ? useCaseViews.done(state) : [h("h2", {}, "All steps are done"),
    h("p", {}, "Open a step at the top of the page to look at it or to change it. Come back at any time with ", h("code", {}, "gh optivem kickoff"), "."),
    ...(state.next ? [h("p", {}, state.next.text), h("pre", {}, state.next.command)] : [])]),
    h("p", {}, (!state.commits ? "Commit the approved files yourself." : state.files ? "Approved, but not committed yet. Commit these files yourself:" : "The commits are only on this computer until you run git push.")),
    state.files ? h("ul", {}, state.files.map((f) => h("li", {}, h("code", {}, f)))) : null,
    state.notes ? h("p", { className: "error" }, state.notes) : null]),

  gone: () => plain([h("h2", {}, (server.useCase ? "The command" : "Kickoff") + " is not running any more"),
    h("p", {}, "Every step you approved is kept. To continue at the same step, run this in the terminal:"), h("pre", {}, commandOf(server))]),

  // Nothing to review yet.
  empty(state) {
    if (state.phase === "description") {
      const text = h("p", { className: "big soft" });
      return { nodes: [text], update: (s) => { text.textContent = s.agent ? "The agent reads the code and drafts the description. This can take a few minutes. Esc stops it." : "Working ..."; } };
    }
    const what = { "system-context": "The users and the external systems of the product appear here when the agent has listed them. The next steps use only these.", "use-case-diagram": "The use case diagram appears here when the agent has drawn it.", prototype: "The prototype appears here when the agent has made it. It is a throwaway prototype to agree on the screens, not the start of the product." }[state.phase]
      || (state.useCase && stepNames[state.phase] && `${capital(stepNames[state.phase])} appears here when the agent has written it.`);
    return { nodes: [h("p", { className: "big soft" }, state.chat && what ? what : "Working ...")] };
  },
};

// leaveButton ends the questions: the run, or only "Start the prototype again".
const leaveButton = (state) => button(state.startOver ? "Go back, change nothing" : "Stop for now", () => answer(state, "stop"));

// typedNote says what replacing the prototype also throws away.
function typedNote(state) {
  if (!state.startOver || !hasTyped()) return null;
  return h("p", {}, "The message you typed and did not send is dropped too, once the prototype is replaced.");
}

function askZip(state) {
  const command = commandOf(state) + (state.replaces ? " --redo prototype --from-scratch" : "") + " --mockups <folder>";
  const picker = h("input", { type: "file", accept: ".zip", hidden: true, onchange: () => {
    const [file] = picker.files;
    picker.value = ""; // so the same file can be picked again
    if (file) sendZip(state, file, busy);
  } });
  const busy = h("p", { hidden: true }, "Sending the file to kickoff on this computer ...");
  return plain([h("h2", {}, "Pick your mockups"), state.notes ? h("pre", { className: "error" }, state.notes) : null,
    h("p", {}, "Pick the .zip file that holds them, as images or HTML pages. Is it a folder? Zip it first, or stop kickoff and give the folder in the terminal:"),
    h("pre", {}, command), picker, busy,
    h("div", { className: "actions" }, button("Browse ...", () => picker.click(), "main"), leaveButton(state)), typedNote(state)]);
}

async function sendZip(state, file, busy) {
  notice("");
  if (file.size > state.maxZip) {
    notice(`This file is too large: a zip can be at most ${Math.floor(state.maxZip / 1048576)} MB. Pick another one.`);
    return;
  }
  const buttons = [...document.querySelectorAll("#stage .actions button")];
  buttons.forEach((b) => { b.disabled = true; });
  busy.hidden = false;
  try {
    await call("/api/mockups?ask=" + state.ask, { method: "POST", type: "application/zip", body: file });
  } catch (e) {
    notice(e.status ? e.message : "The file did not arrive. Is it still there, and is the command still running in the terminal?");
    buttons.forEach((b) => { b.disabled = false; });
    busy.hidden = true;
  }
}

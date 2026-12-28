"use strict";
// Looking at another step than the one kickoff is at, and changing an approved
// one. Looking only reads files. The parts of the page draw the opened step
// like any other: they get shownState instead of the server's state.

let server = {};     // the newest state from the server
let opened = null;   // the content of the opened step, as /api/step gives it
let openedAt = "";   // the question it was read at
let opening = 0;     // the last request for a step
let openedBar = "";  // what drawOpened shows now

const stepIn = (state, phase) => (state.steps || []).find((s) => s.phase === phase);
const questionOf = (state) => [state.ask, state.status].join("|");

// shownState is the state with the opened step in place of kickoff's own.
function shownState(state) {
  server = state;
  if (opened && (state.status === "stopped" || state.phase === opened.phase || (state.prototypeSet || 0) !== prototypeSet)) opened = null;
  if (!opened) {
    openedBar = "";
    return state;
  }
  if (openedAt !== questionOf(state)) loadStep(opened.phase); // its files may be others now
  const change = Boolean(state.reopen) && stepIn(state, opened.phase)?.status === "done";
  return { ...state, docs: null, prototype: null, written: null, routes: null, routeProblems: null, recognize: false, notRecognized: "", rest: null, pages: null, existing: null, context: null, fields: null, short: "",
    agentSteps: null, ended: "", took: 0, ...opened, opened: true, change,
    status: state.status === "running" ? "running" : "waiting", chat: change && chatSteps.includes(opened.phase),
    describe: false, askStart: false, drafted: false, question: "", askZip: false, startOver: false, notes: "", files: null, next: null };
}

// clickStep opens a step. A click on the one that is shown opens its history.
function clickStep(phase) {
  if (phase === current.phase) { showHistory(openStep === phase ? "" : phase); return; }
  showHistory("");
  notice("");
  if (phase === server.phase) closeOpened();
  else loadStep(phase);
}

function closeOpened() {
  opened = null;
  opening++; // one that is on its way is not wanted any more
  render(server);
}

async function loadStep(phase) {
  const turn = ++opening;
  openedAt = questionOf(server);
  let content = null;
  try {
    content = await call("/api/step?phase=" + encodeURIComponent(phase));
  } catch (e) {
    if (turn !== opening) return;
    notice(why(e));
    if (!opened) return;
  }
  if (turn !== opening) return;
  if (phase === "description" && opened?.mark !== content?.mark) shownKey = ""; // the text box is made again
  opened = content || (opened.phase === phase ? null : opened);
  render(server);
}

// drawOpened is the place of "Approve" while a step is opened.
function drawOpened(state) {
  const done = stepIn(state, state.phase)?.status === "done", edit = state.change && state.phase === "description";
  if (descriptionBox) descriptionBox.readOnly = !state.change;
  const back = server.phase ? "Go to " + stepNames[server.phase] : "Back to the overview";
  const locked = !done || state.change ? "" : server.status === "running" ? "You can change it when the agent is done." : "You can change it after you answered the open question.";
  const now = [state.phase, done, edit, back, locked].join("|");
  if (now === openedBar) return;
  openedBar = now;
  $("approve").replaceChildren(...[h("strong", {}, done ? "✓ Approved" : "Not approved yet"),
    locked ? h("span", { className: "soft" }, locked) : null,
    edit ? button("Change the description", changeDescription, "main") : null,
    button(back, closeOpened)].filter(Boolean));
}

// approvedAgain names the steps a change of phase reopens.
function approvedAgain(phase) {
  const steps = server.steps || [];
  return steps.slice(steps.findIndex((s) => s.phase === phase)).filter((s) => s.status === "done").map((s) => stepNames[s.phase]);
}
const inWords = (names) => (names.length < 2 ? names.join("") : names.slice(0, -1).join(", ") + " and " + names.at(-1));

const reopenHint = (state) => (state.change ? `Sending a change reopens ${inWords(approvedAgain(state.phase))} for approval.` : "");

// askChange says which steps have to be approved again, and sends the change
// once the user confirms it.
function askChange(state, change, sent) {
  const names = approvedAgain(state.phase), one = names.length === 1;
  const then = { description: " The agent does not change them by itself: ask for a change where they no longer fit the description.",
    "system-context": " The agents do not change the later steps by themselves: ask for a change where they no longer fit.",
    "use-case-diagram": stepIn(server, "prototype") ? " The agent does not change the full prototype by itself: ask for a change where it no longer fits." : " You are asked again whether to make a full prototype." }[state.phase]
    || (state.useCase && !one ? " The agent then works on the later steps again, where they no longer fit." : "");
  openAsk(state, {
    title: `Change ${stepNames[state.phase]}?`,
    text: `${capital(inWords(names))} ${one ? "has" : "have"} to be approved again.${then}${state.useCase ? "" : " Use cases you already wrote stay as they are."}`,
    go: "Change and reopen",
    run: async () => {
      notice("");
      try {
        await call("/api/answer", { method: "POST", body: JSON.stringify({ ask: state.ask, answer: "reopen", step: state.phase, mark: state.mark, ...change }) });
        sent();
      } catch (e) {
        notice(why(e));
        if (e.status) loadStep(state.phase); // the files may have changed
      }
    },
  });
}

// sendChange is what the chat's box does at an approved step.
function sendChange() {
  const state = current, message = typedMessage();
  if (message && state.change) askChange(state, { message }, () => clearBox(state.phase, message.text));
}

function changeDescription() {
  const value = descriptionBox.value, plain = (t) => t.replace(/\r\n/g, "\n").trim();
  if (typeof value === "object" ? current.fields && sameFields(value, current.fields) : plain(value) === plain(current.docs[0].text)) {
    notice("Change the text first.");
    descriptionBox.focus();
    return;
  }
  askChange(current, textOrFields(value), () => { delete drafts.description; });
}

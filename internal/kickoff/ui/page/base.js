"use strict";
// What every part of the review page uses. Text from files and from the agent
// only ever becomes text nodes, never HTML.

const secret = location.hash.slice(1);
const $ = (id) => document.getElementById(id);
let current = {};  // the newest state from the server
const drafts = {}; // text per step that is only on this page

const stepNames = { description: "the description", "system-context": "the system context", "use-case-diagram": "the use case diagram", prototype: "the full prototype" };
const capital = (text) => text[0].toUpperCase() + text.slice(1);
const nameOfStep = (phase) => capital(stepNames[phase].replace("the ", ""));
// showsPrototype tells whether a step is about the prototype: the full one, or the
// mockup of one use case.
const showsPrototype = (phase) => phase === "prototype" || /^UC-\d+\/mockup$/.test(phase || "");
const chatSteps = ["system-context", "use-case-diagram", "prototype"]; // the steps an agent works on

function h(tag, props, ...children) {
  const el = Object.assign(document.createElement(tag), props);
  el.append(...children.flat().filter((c) => c !== null && c !== undefined));
  return el;
}

function button(text, onclick, className = "") {
  return h("button", { type: "button", onclick, className }, text);
}

function icon(...paths) {
  const make = (tag, attrs, ...inside) => {
    const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    el.append(...inside);
    return el;
  };
  return make("svg", { width: 18, height: 18, viewBox: "0 0 18 18", fill: "none", stroke: "currentColor", "stroke-width": 2, "stroke-linecap": "round", "stroke-linejoin": "round", "aria-hidden": "true" },
    ...paths.map((d) => make("path", { d })));
}

function notice(text) {
  $("notice").textContent = text;
  $("notice").hidden = !text;
}

// say is for a screen reader.
const say = (text) => { $("live").textContent = text; };

const noAnswer = "The command did not answer. Is it still running in the terminal?";
const why = (e) => (e.status ? e.message : noAnswer);

async function call(path, { type = "application/json", ...options } = {}) {
  const res = await fetch(path, { ...options, headers: { "X-Kickoff-Secret": secret, "Content-Type": type } });
  if (res.status === 204) return null;
  const body = await res.json();
  if (!res.ok) throw Object.assign(new Error(body.error), { status: res.status });
  return body;
}

const textOrFields = (value) => (typeof value === "object" ? { fields: value } : { text: value });

let answering = false; // an answer is on its way

// answer replies to the open question. message is the chat's unsent text, and
// ignore the messages an approval leaves behind. text can be the answers in the
// description's fields.
async function answer(state, what, text, message, ignore) {
  if (answering) return false;
  notice("");
  answering = true;
  try {
    await call("/api/answer", { method: "POST", body: JSON.stringify({ ask: state.ask, answer: what, ...textOrFields(text || ""), message, ignore }) });
    if (state.phase === "description") delete drafts.description;
    if (state.describe) delete drafts.describe;
    return true;
  } catch (e) {
    notice(why(e));
    return false;
  } finally {
    answering = false;
  }
}

function elapsed(started) {
  const s = Math.max(0, Math.round((Date.now() - started) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

// at reports whether the user can answer a review of one of the chat's steps.
const reviewing = (state) => state.status === "waiting" && Boolean(state.chat);

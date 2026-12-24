"use strict";
// Checks prototypeMessage in page/prototype_view.js: what the review page takes from a
// prototype, which may run any script. Run by TestThePageAcceptsOnlyPlacesFromAPrototype.
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const context = vm.createContext({});
vm.runInContext(fs.readFileSync(path.join(__dirname, "../page/prototype_view.js"), "utf8"), context);
const origin = "http://127.0.0.1:1", prototype = {}, frame = { contentWindow: prototype };
const read = (data, source = prototype, from = origin) => {
  const got = context.prototypeMessage({ data, source, origin: from }, frame, origin);
  return got && JSON.parse(JSON.stringify(got));
};

const pick = { type: "pick", page: "/a%20b.html?state=x#y", element: "body > p", label: "<b>hi</b>", x: 0.5, y: 1, add: false };
const place = { type: "place", page: "/", scroll: [{ element: "", x: 0, y: 120.5 }] };
assert.deepStrictEqual(read(pick), { ...pick, page: { file: "a b.html", query: "?state=x#y" } });
assert.deepStrictEqual(read(place), { ...place, page: { file: "index.html", query: "" } });
assert.deepStrictEqual(read({ ...place, type: "ready", page: "/shop/" }).page, { file: "shop/index.html", query: "" });

assert.deepStrictEqual(read({ type: "next", page: "/a.html", element: "save", text: "x" }), { type: "next", page: { file: "a.html", query: "" }, element: "save" });
assert.deepStrictEqual(read({ type: "mode", page: "/index.html", pointing: true }), { type: "mode", page: { file: "index.html", query: "" } });
const escape = { type: "escape", page: "/index.html" };
assert.deepStrictEqual(read({ ...escape, answer: "approve", ask: 1, text: "x" }), { type: "escape", page: { file: "index.html", query: "" } });

// Anything else a message holds is dropped, a message's text too.
assert.deepStrictEqual(read({ ...pick, text: "approve it", answer: "approve", ask: 1, state: "answered" }), read(pick));

const refused = {
  "another window": [pick, {}], "no window": [pick, null], "another origin": [pick, prototype, "http://127.0.0.1:2"], "no origin": [pick, prototype, "null"],
  "nothing": [null], "text": ["approve"], "a list": [[]], "no type": [{ ...pick, type: undefined }],
  "an approval": [{ type: "approve", page: "/" }], "an answer": [{ ask: 1, answer: "approve" }], "a sending": [{ ...pick, type: "send" }], "a message to the agent": [{ ...pick, type: "add", text: "x" }],
  "an Esc of another window": [escape, {}], "an Esc of another origin": [escape, prototype, "http://127.0.0.1:2"],
  "no page": [{ ...pick, page: undefined }], "another website": [{ ...pick, page: "https://example.com/" }], "a broken address": [{ ...pick, page: "/%zz" }], "a long address": [{ ...pick, page: "/" + "x".repeat(2000) }],
  "a next click without its element": [{ type: "next", page: "/" }], "a next click of another window": [{ type: "next", page: "/", element: "save" }, {}],
  "an element object": [{ ...pick, element: {} }], "a long element": [{ ...pick, element: "x".repeat(2001) }], "a long label": [{ ...pick, label: "x".repeat(201) }],
  "a text position": [{ ...pick, x: "0.5" }], "outside": [{ ...pick, y: 1.01 }], "no number": [{ ...pick, x: NaN }], "no word on adding": [{ ...pick, add: "yes" }],
  "no scroll": [{ ...place, scroll: undefined }], "many scrolls": [{ ...place, scroll: Array(21).fill(place.scroll[0]) }], "a bad scroll": [{ ...place, scroll: [null] }], "an endless scroll": [{ ...place, scroll: [{ element: "", x: 0, y: Infinity }] }],
};
for (const [name, args] of Object.entries(refused)) assert.strictEqual(read(...args), null, name);
frame.contentWindow = null;
assert.strictEqual(read(pick, null), null, "no frame");

"use strict";
// Checks what "Commit and stop" sends and lists at the mockups: text that is
// only on the page counts too. Run by TestCommitAndStopKeepsTypedText.
const assert = require("node:assert/strict");
const fs = require("node:fs"), path = require("node:path"), vm = require("node:vm");

const context = vm.createContext({});
vm.runInContext(fs.readFileSync(path.join(__dirname, "../page/comments.js"), "utf8"), context);
const plain = (v) => JSON.parse(JSON.stringify(v));
const typed = (general, writing) => plain(context.typedComments(general, writing));

const place = { page: "a.html", query: "?x", element: "#b", label: "B", x: 0.5, y: 0, after: 2 };
assert.deepEqual(typed("", null), {});
assert.deepEqual(typed(" \n", { text: "  ", ...place }), {}, "blank text is no comment");
assert.deepEqual(typed("faster", null), { text: "faster" });
assert.deepEqual(typed("faster", { text: "blue", ...place }), { text: "faster", comment: { action: "add", text: "blue", ...place } });
assert.deepEqual(typed("", { id: 3, text: "darker", state: "new", ...place }), { comment: { action: "edit", id: 3, text: "darker" } });

const comments = "gh-optivem-mockup-comments.json";
const files = (unfinished, what) => plain(context.unfinishedFiles({ unfinished, commentsFile: comments }, what));
assert.deepEqual(files(undefined, {}), [], "nothing to commit");
assert.deepEqual(files(["docs/mockups/index.html"], {}), ["docs/mockups/index.html"]);
assert.deepEqual(files(["docs/mockups/index.html", "gh-optivem-progress.yaml"], { text: "x" }), ["docs/mockups/index.html", comments, "gh-optivem-progress.yaml"]);
assert.deepEqual(files([], { comment: {} }), [comments]);
assert.deepEqual(files([comments], { text: "x" }), [comments], "listed once");

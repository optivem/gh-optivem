"use strict";
// The width of the chat, with the mouse or the arrow keys.

function setChatWidth(px) {
  const width = Math.round(Math.max(280, Math.min(640, innerWidth * 0.45, px)));
  document.documentElement.style.setProperty("--chat", width + "px");
  $("drag").setAttribute("aria-valuenow", width);
}

$("drag").addEventListener("pointerdown", (e) => {
  e.preventDefault();
  $("drag").setPointerCapture(e.pointerId); // also over the prototype's frame
  $("drag").onpointermove = (m) => setChatWidth(innerWidth - m.clientX);
});
for (const end of ["pointerup", "pointercancel"]) $("drag").addEventListener(end, () => { $("drag").onpointermove = null; });
$("drag").addEventListener("keydown", (e) => {
  const by = { ArrowLeft: 20, ArrowRight: -20 }[e.key];
  if (!by) return;
  e.preventDefault();
  setChatWidth($("chat").offsetWidth + by);
});

/* Edit mode for the overview board. It only loads on /?edit=1. It moves and resizes tiles on the
   grid, then puts the result in the Save form: it makes no requests of its own. */
(function () {
  "use strict";
  document.documentElement.classList.add("js");
  var board = document.getElementById("board");
  var form = document.getElementById("layoutform");
  var data = document.getElementById("layoutdata");
  var live = document.getElementById("editlive");
  if (!board || !form || !data) return;
  // Under 640px the board is one flowing column (see board.css), so grid positions mean nothing there.
  var narrow = window.matchMedia && window.matchMedia("(max-width:640px)").matches;
  var locked = board.getAttribute("data-locked") === "1" || narrow;
  var dirty = false;
  var note = document.querySelector(".editnarrow");
  if (note && narrow) note.hidden = false;
  var cols = parseInt(board.getAttribute("data-cols"), 10) || 12;
  var MAXROWS = 200, MAXH = 24;
  var items = [], pin = null; // pin: the table of all systems, always under everything else
  var kids = board.children;
  for (var i = 0; i < kids.length; i++) {
    var el = kids[i], key = el.getAttribute("data-i");
    if (!key) continue;
    var it0 = { el: el, key: key, name: el.getAttribute("data-name") || key,
      minh: +el.getAttribute("data-minh") || 1, x: +el.getAttribute("data-x"), y: +el.getAttribute("data-y"), w: +el.getAttribute("data-w"), h: +el.getAttribute("data-h") };
    if (el.hasAttribute("data-pin")) pin = it0; else items.push(it0);
  }
  var flag = document.getElementById("editdirty");
  function markDirty() { dirty = true; if (flag) flag.hidden = false; }
  function layoutJSON() {
    var out = {};
    items.concat(pin || []).forEach(function (i) { out[i.key] = { X: i.x, Y: i.y, W: i.w, H: i.h }; });
    return JSON.stringify(out);
  }
  function say(t) { if (live) live.textContent = t; }
  function paint(it) {
    it.el.style.gridColumn = it.x + 1 + " / span " + it.w;
    it.el.style.gridRow = it.y + 1 + " / span " + it.h;
  }
  function hit(a, b) { return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h; }
  // Put "moved" where it was dropped and push anything it now covers down, row by row.
  function settle(moved) {
    var rest = items.filter(function (i) { return i !== moved; });
    rest.sort(function (a, b) { return a.y - b.y || a.x - b.x; });
    var fixed = [moved];
    rest.forEach(function (o) {
      var again = true;
      while (again) {
        again = false;
        for (var k = 0; k < fixed.length; k++) {
          if (hit(fixed[k], o)) { o.y = fixed[k].y + fixed[k].h; again = true; }
        }
      }
      fixed.push(o);
    });
    // then let every tile fall back up into the gaps, so a move never leaves empty rows behind
    var all = items.slice();
    all.sort(function (a, b) { return a.y - b.y || a.x - b.x || (a === moved ? -1 : 0); });
    var placed = [];
    all.forEach(function (o) {
      while (o.y > 0) {
        o.y--;
        if (placed.some(function (f) { return hit(f, o); })) { o.y++; break; }
      }
      placed.push(o);
    });
  }
  function clamp(it) {
    it.w = Math.max(1, Math.min(it.w, cols));
    it.h = Math.max(it.minh, Math.min(it.h, MAXH));
    it.x = Math.max(0, Math.min(it.x, cols - it.w));
    it.y = Math.max(0, Math.min(it.y, MAXROWS - it.h));
  }
  function apply(moved) {
    clamp(moved);
    settle(moved);
    items.forEach(function (i) { if (i.y + i.h > MAXROWS) i.y = MAXROWS - i.h; paint(i); });
    if (pin) { pin.y = items.reduce(function (m, i) { return Math.max(m, i.y + i.h); }, 0); paint(pin); }
  }
  function geometry() {
    var cs = getComputedStyle(board);
    var gap = parseFloat(cs.columnGap) || 0;
    var rect = board.getBoundingClientRect();
    var cw = (rect.width - gap * (cols - 1)) / cols;
    var rh = parseFloat(cs.gridAutoRows) || cw;
    return { left: rect.left, top: rect.top, cw: cw, rh: rh, gx: cw + gap, gy: rh + gap };
  }
  var drag = null, ghost = null;
  function startGhost(it) {
    ghost = document.createElement("div");
    ghost.className = "ghost";
    board.appendChild(ghost);
    showGhost(it);
  }
  function showGhost(p) {
    ghost.style.gridColumn = p.x + 1 + " / span " + p.w;
    ghost.style.gridRow = p.y + 1 + " / span " + p.h;
  }
  function end(commit) {
    if (!drag) return;
    var it = drag.it;
    it.el.classList.remove("drag");
    it.el.style.transform = "";
    it.el.style.width = it.el.style.height = "";
    if (ghost) { ghost.remove(); ghost = null; }
    if (commit) {
      it.x = drag.to.x; it.y = drag.to.y; it.w = drag.to.w; it.h = drag.to.h;
      apply(it);
      markDirty();
      say(it.name + " is at column " + (it.x + 1) + ", row " + (it.y + 1) + ", " + it.w + " by " + it.h + ". Not saved yet.");
    }
    drag = null;
  }
  function onDown(e, it, resize) {
    if (e.button !== undefined && e.button !== 0) return;
    e.preventDefault();
    var g = geometry(), r = it.el.getBoundingClientRect();
    drag = { it: it, resize: resize, g: g, sx: e.clientX, sy: e.clientY, ox: e.clientX - r.left, oy: e.clientY - r.top,
      from: { x: it.x, y: it.y, w: it.w, h: it.h }, to: { x: it.x, y: it.y, w: it.w, h: it.h }, id: e.pointerId };
    it.el.setPointerCapture && it.el.setPointerCapture(e.pointerId);
    it.el.classList.add("drag");
    it.el.focus({ preventScroll: true });
    startGhost(it);
  }
  function onMove(e) {
    if (!drag || e.pointerId !== drag.id) return;
    var g = drag.g, it = drag.it, f = drag.from, t = drag.to;
    if (drag.resize) {
      t.w = Math.max(1, Math.min(cols - f.x, f.w + Math.round((e.clientX - drag.sx) / g.gx)));
      t.h = Math.max(it.minh, Math.min(MAXH, f.h + Math.round((e.clientY - drag.sy) / g.gy)));
      it.el.style.gridColumn = f.x + 1 + " / span " + t.w;
      it.el.style.gridRow = f.y + 1 + " / span " + t.h;
    } else {
      t.x = Math.max(0, Math.min(cols - f.w, Math.round((e.clientX - drag.ox - g.left) / g.gx)));
      t.y = Math.max(0, Math.min(MAXROWS - f.h, Math.round((e.clientY - drag.oy - g.top) / g.gy)));
      // the tile follows the pointer; the dashed ghost shows the cell it will snap to
      it.el.style.transform = "translate(" + (e.clientX - drag.sx) + "px," + (e.clientY - drag.sy) + "px)";
    }
    showGhost(t);
  }
  items.forEach(function (it) {
    it.el.setAttribute("tabindex", "0");
    it.el.setAttribute("aria-label", it.name + ". Arrow keys move, Shift and arrows resize.");
    var grip = document.createElement("span");
    grip.className = "grip";
    grip.setAttribute("aria-hidden", "true");
    it.el.appendChild(grip);
    if (locked) return;
    it.el.addEventListener("pointerdown", function (e) { if (e.target.closest("[data-nodrag]")) return; onDown(e, it, e.target === grip); });
    it.el.addEventListener("pointermove", onMove);
    it.el.addEventListener("pointerup", function (e) { if (drag && e.pointerId === drag.id) end(true); });
    it.el.addEventListener("pointercancel", function () { end(false); });
    it.el.addEventListener("click", function (e) { if (e.target.closest("[data-nodrag]")) return; e.preventDefault(); });
    it.el.addEventListener("keydown", function (e) {
      if (e.target !== it.el) return;
      var dx = 0, dy = 0;
      if (e.key === "ArrowLeft") dx = -1; else if (e.key === "ArrowRight") dx = 1;
      else if (e.key === "ArrowUp") dy = -1; else if (e.key === "ArrowDown") dy = 1;
      else return;
      e.preventDefault();
      if (e.shiftKey) { it.w += dx; it.h += dy; } else { it.x += dx; it.y += dy; }
      apply(it);
      markDirty();
      say(it.name + " is at column " + (it.x + 1) + ", row " + (it.y + 1) + ", " + it.w + " by " + it.h + ". Not saved yet.");
    });
  });
  document.addEventListener("keydown", function (e) { if (e.key === "Escape") end(false); });
  form.addEventListener("submit", function (e) {
    var reset = e.submitter && e.submitter.name === "reset";
    data.value = reset ? "" : layoutJSON();
    dirty = false;
  });
  // Every other form on the page (add, remove, widget settings, lock) carries the unsaved moves with it,
  // so the page reload that follows does not throw them away.
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (f === form || !f.matches || !f.matches('form[method="post"]') || f.getAttribute("action") === "/board/preset") return;
    if (!dirty || locked) return;
    var h = f.querySelector('input[name="layout"]');
    if (!h) { h = document.createElement("input"); h.type = "hidden"; h.name = "layout"; f.appendChild(h); }
    h.value = layoutJSON();
    dirty = false;
  }, true);
  window.addEventListener("beforeunload", function (e) { if (dirty) { e.preventDefault(); e.returnValue = ""; } });
})();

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
  var locked = board.getAttribute("data-locked") === "1";
  var cols = parseInt(board.getAttribute("data-cols"), 10) || 12;
  var MAXROWS = 200, MAXH = 24;
  var items = [];
  var kids = board.children;
  for (var i = 0; i < kids.length; i++) {
    var el = kids[i], key = el.getAttribute("data-i");
    if (!key) continue;
    items.push({ el: el, key: key, name: el.getAttribute("data-name") || key,
      x: +el.getAttribute("data-x"), y: +el.getAttribute("data-y"), w: +el.getAttribute("data-w"), h: +el.getAttribute("data-h") });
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
  }
  function clamp(it) {
    it.w = Math.max(1, Math.min(it.w, cols));
    it.h = Math.max(1, Math.min(it.h, MAXH));
    it.x = Math.max(0, Math.min(it.x, cols - it.w));
    it.y = Math.max(0, Math.min(it.y, MAXROWS - it.h));
  }
  function apply(moved) {
    clamp(moved);
    settle(moved);
    items.forEach(function (i) { if (i.y + i.h > MAXROWS) i.y = MAXROWS - i.h; paint(i); });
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
      say(it.name + " is at column " + (it.x + 1) + ", row " + (it.y + 1) + ", " + it.w + " by " + it.h + ".");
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
      t.h = Math.max(1, Math.min(MAXH, f.h + Math.round((e.clientY - drag.sy) / g.gy)));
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
      say(it.name + " is at column " + (it.x + 1) + ", row " + (it.y + 1) + ", " + it.w + " by " + it.h + ".");
    });
  });
  document.addEventListener("keydown", function (e) { if (e.key === "Escape") end(false); });
  form.addEventListener("submit", function (e) {
    var out = {};
    items.forEach(function (i) { out[i.key] = { X: i.x, Y: i.y, W: i.w, H: i.h }; });
    var reset = e.submitter && e.submitter.name === "reset";
    data.value = reset ? "" : JSON.stringify(out);
  });

})();

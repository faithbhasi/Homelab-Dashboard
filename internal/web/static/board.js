/* Edit mode for the Overview board. It only loads on /?edit=1. It moves and resizes widgets on the grid of small
   squares and shows the result while you drag, then puts it in the Save form: it makes no requests of its own. */
(function () {
  "use strict";
  document.documentElement.classList.add("js");
  var board = document.getElementById("board");
  var form = document.getElementById("layoutform");
  var data = document.getElementById("layoutdata");
  var live = document.getElementById("editlive");
  var note = document.getElementById("editnote");
  if (!form || !data) return;
  // Under 640px the board is one flowing column (see board.css), so grid positions mean nothing there.
  var narrow = window.matchMedia("(max-width:640px)").matches;
  if (narrow) { document.querySelector(".editnarrow").hidden = false; note.hidden = true; form.hidden = true; }
  if (!board) return;
  var locked = board.getAttribute("data-locked") === "1" || narrow;
  var cols = +board.getAttribute("data-cols"), MAXROWS = 800, MAXH = 160, MINW = 4, MINH = 3; // as in board.go
  var KEEP = "lh_moves"; // moves that wait for a reload of this page, which a change to the apps needs
  var dirty = false;
  var items = [], pin = null; // pin: the table of all systems, always under everything else

  Array.prototype.forEach.call(board.children, function (el) {
    var key = el.getAttribute("data-i"), at = function (k) { return +el.getAttribute("data-" + k); };
    if (!key) return;
    var it = { el: el, key: key, name: el.getAttribute("data-name") || key, grow: el.hasAttribute("data-grow"), x: at("x"), y: at("y"), w: at("w"), h: at("h") };
    if (el.hasAttribute("data-pin")) pin = it; else items.push(it);
  });

  function geo() {
    var r = board.getBoundingClientRect(), row = parseFloat(getComputedStyle(board).getPropertyValue("--row")) * parseFloat(getComputedStyle(document.documentElement).fontSize);
    return { left: r.left + window.scrollX, top: r.top + window.scrollY, cw: r.width / cols, rh: row };
  }
  function clampTo(n, lo, hi) { return Math.max(lo, Math.min(n, hi)); }
  function hit(a, b) { return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h; }
  function copy(i) { return { x: i.x, y: i.y, w: i.w, h: i.h }; }
  function paint(it) {
    it.el.style.gridColumn = it.x + 1 + " / span " + it.w;
    it.el.style.gridRow = it.y + 1 + " / span " + (it === pin ? 1 : it.h);
  }
  // the tiles of an apps widget are never cut off, so it is at least as high as they are at its width
  function fitApps(it) {
    if (!it.grow) return;
    paint(it);
    it.el.style.height = "auto"; it.el.style.alignSelf = "start";
    var gap = parseFloat(getComputedStyle(it.el).marginTop) * 2;
    it.h = clampTo(it.h, Math.ceil((it.el.offsetHeight + gap) / geo().rh), MAXH);
    it.el.style.height = it.el.style.alignSelf = "";
  }
  function draw() {
    items.forEach(paint);
    if (pin) { pin.y = items.reduce(function (m, i) { return Math.max(m, i.y + i.h); }, 0); pin.x = 0; pin.w = cols; paint(pin); }
  }
  function byPlace(a, b) { return a.y - b.y || a.x - b.x; }

  // Moved over at least half of a widget beside, above or under it, the two change places.
  function trade(moved, from) {
    var rest = items.filter(function (i) { return i !== moved; });
    return rest.some(function (o) {
      if (!hit(o, moved)) return false;
      var over = { x: Math.min(o.x + o.w, moved.x + moved.w) - Math.max(o.x, moved.x), y: Math.min(o.y + o.h, moved.y + moved.h) - Math.max(o.y, moved.y) };
      return [["x", "w", "y", "h"], ["y", "h", "x", "w"]].some(function (k) {
        var a = k[0], len = k[1], after = o[a] >= from[a] + from[len], ahead = from[a] >= o[a] + o[len];
        if ((!after && !ahead) || over[a] * 2 < Math.min(o[len], moved[len]) || over[k[2]] * 2 < Math.min(o[k[3]], moved[k[3]])) return false;
        var O = copy(o), M = copy(moved), end = o[a] + o[len];
        if (after) { O[a] = from[a]; M[a] = end - moved[len]; } else { M[a] = o[a]; O[a] = from[a] + from[len] - o[len]; }
        M[k[2]] = from[k[2]];
        if (O[a] < 0 || M[a] < 0 || hit(O, M) || rest.some(function (n) { return n !== o && (hit(n, O) || hit(n, M)); })) return false;
        Object.assign(o, O); Object.assign(moved, M);
        return true;
      });
    });
  }
  // Everything that "moved" now covers makes room: it takes the place that became free when it fits there, or else it
  // goes down, and pushes on what is under it. Nothing else moves.
  function makeRoom(moved, from) {
    var rest = items.filter(function (i) { return i !== moved; }).sort(byPlace);
    if (from && !trade(moved, from)) rest.forEach(function (o) {
      if (!hit(o, moved)) return;
      var to = { x: clampTo(from.x, 0, cols - o.w), y: from.y, w: o.w, h: o.h };
      if (!hit(to, moved) && rest.every(function (n) { return n === o || !hit(n, to); })) { o.x = to.x; o.y = to.y; }
    });
    var fixed = [moved];
    rest.sort(byPlace).forEach(function (o) {
      for (var k = 0; k < fixed.length; k++) if (hit(fixed[k], o)) { o.y = fixed[k].y + fixed[k].h; k = -1; }
      fixed.push(o);
    });
  }
  // rows that no widget uses any more are taken out
  function closeRows() {
    var end = 0;
    items.slice().sort(byPlace).forEach(function (i) {
      if (i.y > end) { var d = i.y - end, from = i.y; items.forEach(function (o) { if (o.y >= from) o.y -= d; }); }
      end = Math.max(end, i.y + i.h);
    });
  }

  function setDirty(on) {
    dirty = on;
    if (on) { note.textContent = "Not saved yet. Press Save layout to keep it."; note.classList.add("unsaved"); }
  }
  function tell(it) { live.textContent = it.name + " is at column " + (it.x + 1) + ", row " + (it.y + 1) + ", " + it.w + " by " + it.h + ". Not saved yet."; }
  function layoutJSON() {
    var out = {};
    finish();
    items.concat(pin || []).forEach(function (i) { out[i.key] = { X: i.x, Y: i.y, W: i.w, H: i.h }; });
    return JSON.stringify(out);
  }

  // ---- one change: from picking a widget up to letting go. Each step starts again from how the board was, so passing
  // over a widget does not leave it somewhere else.
  var now = null, ghost = null;
  function begin(it) {
    finish();
    now = { it: it, from: copy(it), was: items.map(copy) };
  }
  function put(p) {
    var it = now.it;
    items.forEach(function (i, n) { Object.assign(i, now.was[n]); });
    p.w = clampTo(p.w, MINW, cols); p.h = clampTo(p.h, MINH, MAXH);
    p.x = clampTo(p.x, 0, cols - p.w); p.y = clampTo(p.y, 0, MAXROWS - p.h);
    Object.assign(it, p);
    if (it.w !== now.from.w || it.h !== now.from.h) fitApps(it);
    now.changed = ["x", "y", "w", "h"].some(function (k) { return it[k] !== now.from[k]; });
    makeRoom(it, it.w === now.from.w && it.h === now.from.h ? now.from : null);
    draw();
  }
  function finish() {
    var n = now;
    now = null;
    if (!n || !n.changed) return;
    closeRows();
    draw();
    setDirty(true);
    tell(n.it);
  }
  function undo() {
    if (!now) return;
    items.forEach(function (i, n) { Object.assign(i, now.was[n]); });
    now = null;
    draw();
  }

  // ---- mouse, pen and finger
  var drag = null;
  function edges(e, el) { // which edges of the widget the pointer is on; a finger gets more room
    var r = el.getBoundingClientRect(), z = Math.min(e.pointerType === "touch" ? 26 : 12, r.width / 4, r.height / 4), c = z * 1.8;
    var x = e.clientX - r.left, y = e.clientY - r.top, X = r.width - x, Y = r.height - y;
    var s = (y < z || (y < c && (x < z || X < z)) ? "n" : Y < z || (Y < c && (x < z || X < z)) ? "s" : "") + (x < z || (x < c && (y < z || Y < z)) ? "w" : X < z || (X < c && (y < z || Y < z)) ? "e" : "");
    return s;
  }
  var CURSOR = { n: "ns", s: "ns", e: "ew", w: "ew", ne: "nesw", sw: "nesw", nw: "nwse", se: "nwse" };
  function step() {
    var g = drag.g, f = now.from, m = drag.mode;
    var px = drag.x + window.scrollX - drag.sx, py = drag.y + window.scrollY - drag.sy;
    var dx = Math.round(px / g.cw), dy = Math.round(py / g.rh), p = copy(f);
    if (m) {
      if (m.indexOf("e") >= 0) p.w = clampTo(f.w + dx, MINW, cols - f.x);
      if (m.indexOf("s") >= 0) p.h = f.h + dy;
      if (m.indexOf("w") >= 0) { p.x = clampTo(f.x + dx, 0, f.x + f.w - MINW); p.w = f.x + f.w - p.x; }
      if (m.indexOf("n") >= 0) { p.y = clampTo(f.y + dy, 0, f.y + f.h - MINH); p.h = f.y + f.h - p.y; }
    } else { p.x = f.x + dx; p.y = f.y + dy; }
    var at = [p.x, p.y, p.w, p.h].join();
    if (at !== drag.at) { drag.at = at; put(p); }
    if (m) return;
    // the widget stays under the pointer, the dashed box shows where it will be
    var it = now.it, to = copy(it);
    ghost.style.gridColumn = to.x + 1 + " / span " + to.w; ghost.style.gridRow = to.y + 1 + " / span " + to.h;
    it.el.style.transform = "translate(" + (px - (to.x - f.x) * g.cw) + "px," + (py - (to.y - f.y) * g.rh) + "px)";
  }
  function roll() { // near the top or the bottom of the window the page scrolls along
    if (!drag) return;
    var top = document.getElementById("editbar").getBoundingClientRect().bottom + 20, low = window.innerHeight - 50, by = 0;
    if (drag.y < top) by = -Math.min(24, (top - drag.y) / 3); else if (drag.y > low) by = Math.min(24, (drag.y - low) / 2);
    if (by && drag.on) { window.scrollBy({ top: by, behavior: "instant" }); step(); }
    requestAnimationFrame(roll);
  }
  function end(e, commit) {
    if (!drag || (e && e.pointerId !== drag.id)) return;
    var el = drag.it.el, on = drag.on;
    drag = null;
    el.classList.remove("drag"); el.style.transform = "";
    if (ghost) { ghost.remove(); ghost = null; }
    if (on) { if (commit) finish(); else undo(); }
  }
  function down(e, it) {
    if (e.button || drag || e.target.closest("[data-nodrag]")) return;
    e.preventDefault();
    it.el.focus({ preventScroll: true });
    it.el.setPointerCapture(e.pointerId);
    drag = { it: it, id: e.pointerId, mode: edges(e, it.el), g: geo(), x: e.clientX, y: e.clientY, sx: e.clientX + window.scrollX, sy: e.clientY + window.scrollY };
    requestAnimationFrame(roll);
  }
  function move(e, it) {
    if (!drag) { var m = edges(e, it.el); it.el.style.cursor = m ? CURSOR[m] + "-resize" : ""; return; }
    if (e.pointerId !== drag.id) return;
    drag.x = e.clientX; drag.y = e.clientY;
    if (!drag.on) {
      if (Math.abs(drag.x + window.scrollX - drag.sx) + Math.abs(drag.y + window.scrollY - drag.sy) < 4) return;
      drag.on = true;
      begin(it);
      it.el.classList.add("drag");
      if (!drag.mode) { ghost = document.createElement("div"); ghost.className = "ghost"; board.appendChild(ghost); }
    }
    step();
  }

  // ---- start: a board that arranges itself has no exact places yet, so they are read from what it looks like
  function measure() {
    var g = geo();
    items.forEach(function (it) {
      var r = it.el.getBoundingClientRect(), gap = parseFloat(getComputedStyle(it.el).marginTop);
      var x = r.left + window.scrollX - gap - g.left, y = r.top + window.scrollY - gap - g.top, R = Math.round((x + r.width + 2 * gap) / g.cw);
      it.x = clampTo(Math.round(x / g.cw), 0, cols - MINW); it.w = clampTo(R - it.x, MINW, cols - it.x);
      it.y = Math.max(0, Math.round(y / g.rh)); it.h = clampTo(Math.ceil((r.height + 2 * gap - 1) / g.rh), MINH, MAXH);
    });
    var done = [];
    items.sort(byPlace).forEach(function (o) {
      for (var k = 0; k < done.length; k++) if (hit(done[k], o)) { o.y = done[k].y + done[k].h; k = -1; }
      done.push(o);
    });
    closeRows();
  }
  if (!narrow) {
    if (!board.classList.contains("exact")) measure();
    board.classList.remove("fit", "exact");
    try {
      var kept = JSON.parse(sessionStorage.getItem(KEEP) || "null");
      sessionStorage.removeItem(KEEP);
      if (kept) { items.forEach(function (i) { var p = kept[i.key]; if (p) Object.assign(i, { x: p.X, y: p.Y, w: p.W, h: p.H }); }); setDirty(true); }
    } catch (e) { /* a private window may have no storage */ }
    items.slice().sort(byPlace).forEach(function (i) { var h = i.h; fitApps(i); if (i.h !== h) makeRoom(i); });
    draw();
  }

  if (!locked) items.forEach(function (it) {
    it.el.setAttribute("tabindex", "0");
    it.el.setAttribute("aria-label", it.name + ". Arrow keys move it, Shift and the arrow keys resize it.");
    var grip = document.createElement("span");
    grip.className = "grip"; grip.setAttribute("aria-hidden", "true");
    it.el.appendChild(grip);
    it.el.addEventListener("pointerdown", function (e) { down(e, it); });
    it.el.addEventListener("pointermove", function (e) { move(e, it); });
    it.el.addEventListener("pointerup", function (e) { end(e, true); });
    it.el.addEventListener("pointercancel", function (e) { end(e, false); });
    it.el.addEventListener("dragstart", function (e) { e.preventDefault(); });
    it.el.addEventListener("focusout", function (e) { if (e.target === it.el && !drag) finish(); });
    it.el.addEventListener("keydown", function (e) {
      var d = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key];
      if (e.target !== it.el || !d || drag) return;
      e.preventDefault();
      if (!now) { begin(it); now.to = copy(it); }
      var t = now.to;
      if (e.shiftKey) { t.w = clampTo(t.w + d[0], MINW, cols - t.x); t.h = clampTo(t.h + d[1], MINH, MAXH); }
      else { t.x = clampTo(t.x + d[0], 0, cols - t.w); t.y = Math.max(0, t.y + d[1]); }
      put(copy(t));
      if (it.h > t.h) t.h = it.h;
      setDirty(true); tell(it);
      it.el.scrollIntoView({ block: "nearest", behavior: "instant" });
    });
  });
  document.addEventListener("click", function (e) { var a = e.target.closest(".board.editing a, .board.editing .hc"); if (a) e.preventDefault(); });
  document.addEventListener("keydown", function (e) { if (e.key === "Escape") { if (drag) end(null, false); else undo(); } });

  form.addEventListener("submit", function (e) {
    data.value = e.submitter && e.submitter.name === "reset" ? "" : layoutJSON();
    dirty = false;
  });
  // Every other form on the page (add, remove, widget settings, lock) carries the unsaved moves with it,
  // so the page reload that follows does not throw them away.
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (f === form || !f.matches('form[method="post"]') || f.closest("dialog") || f.getAttribute("action") === "/board/preset") return;
    finish();
    if (!dirty || locked) return;
    var h = f.querySelector('input[name="layout"]');
    if (!h) { h = document.createElement("input"); h.type = "hidden"; h.name = "layout"; f.appendChild(h); }
    h.value = layoutJSON();
    dirty = false;
  }, true);
  window.addEventListener("beforeunload", function (e) { if (dirty) { e.preventDefault(); e.returnValue = ""; } });
  window.addEventListener("load", function () { // after shell.js, which replaces only a part of a page
    window.LH.refresh = function () {
      finish();
      if (dirty) try { sessionStorage.setItem(KEEP, layoutJSON()); dirty = false; } catch (e) { /* the browser asks before it reloads */ }
      location.reload();
    };
  });

  // a widget that was just added: show it and make it easy to go on with
  var added = new URLSearchParams(location.search).get("new");
  var el = added && Array.prototype.find.call(board.children, function (c) { return c.getAttribute("data-i") === added; });
  if (el) {
    history.replaceState(history.state, "", "/?edit=1");
    el.focus({ preventScroll: true });
    el.scrollIntoView({ block: "center", behavior: "instant" });
  }
})();

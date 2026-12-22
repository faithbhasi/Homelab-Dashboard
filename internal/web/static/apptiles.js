// Rearranging the app tiles of the Apps widget while customising the Overview. Drag a tile with the mouse, or hold
// it with a finger, and drop it in its new place, also into another group. From the keyboard: focus a tile, press
// Space to pick it up, the arrow keys to move it, Space or Enter to drop it, Escape to put it back. The order is
// saved on the server as soon as a tile is dropped.
(function () {
  'use strict';
  var root = document.querySelector('.agroups[data-rearrange]');
  if (!root) return;
  var csrf = root.getAttribute('data-csrf');
  var live = document.createElement('p');
  live.className = 'sr'; live.setAttribute('role', 'status'); live.setAttribute('aria-live', 'polite');
  root.parentNode.appendChild(live);
  var toast = document.createElement('p');
  toast.className = 'help rearrange-note'; toast.setAttribute('role', 'status');
  root.parentNode.insertBefore(toast, root);
  toast.textContent = 'Drag a tile to move it, also into another group. With the keyboard: Space picks a tile up, the arrow keys move it, Space drops it.';

  function say(t, bad) { live.textContent = t; toast.textContent = t; toast.classList.toggle('bad', !!bad); }
  function tiles() { return Array.prototype.slice.call(root.querySelectorAll('.app[data-id]')); }
  function grids() { return Array.prototype.slice.call(root.querySelectorAll('.agrid')); }
  function gname(el) { var g = el.closest('[data-gname]'); return g ? g.getAttribute('data-gname') : ''; }

  function save() {
    var order = tiles().map(function (t) { return { id: +t.getAttribute('data-id'), group: gname(t) }; });
    var fd = new URLSearchParams(); fd.set('csrf', csrf); fd.set('order', JSON.stringify(order));
    return fetch('/apps/order', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } })
      .then(function (r) { return r.json(); })
      .then(function (j) { if (!j.ok) say(j.error || 'Could not save the order.', true); else say('Order saved.'); })
      .catch(function () { say('Could not reach Lighthouse, so the order was not saved.', true); });
  }

  // ---- keyboard
  var held = null, from = null, moving = false;
  function nameOf(t) { var b = t.querySelector('b'); return b ? b.textContent : 'tile'; }
  function drop(commit) {
    if (!held) return;
    held.classList.remove('lifted'); held.removeAttribute('aria-grabbed');
    var t = held; held = null;
    if (commit) { say(nameOf(t) + ' dropped. Saving…'); save(); }
    else if (from) { from.parent.insertBefore(t, from.next); say('Move cancelled.'); }
    var l = t.querySelector('a.open'); if (l) l.focus();
  }
  function step(dir) {
    var all = tiles(), i = all.indexOf(held), j = i + dir;
    if (j < 0 || j >= all.length) return;
    var other = all[j];
    moving = true;
    if (dir > 0) other.parentNode.insertBefore(held, other.nextSibling); else other.parentNode.insertBefore(held, other);
    var l = held.querySelector('a.open'); if (l) l.focus();
    moving = false;
    var g = gname(held);
    say(nameOf(held) + ' moved to position ' + (tiles().indexOf(held) + 1) + ' of ' + all.length + (g ? ' in ' + g : ''));
  }
  root.addEventListener('keydown', function (e) {
    var t = e.target.closest && e.target.closest('.app[data-id]');
    if (!t) return;
    if (!held && (e.key === ' ' || e.key === 'Spacebar')) {
      e.preventDefault(); held = t; from = { parent: t.parentNode, next: t.nextSibling };
      t.classList.add('lifted'); t.setAttribute('aria-grabbed', 'true');
      say(nameOf(t) + ' picked up. Use the arrow keys to move it, Space to drop it, Escape to cancel.');
      return;
    }
    if (!held) return;
    if (e.key === 'ArrowRight' || e.key === 'ArrowDown') { e.preventDefault(); step(1); }
    else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') { e.preventDefault(); step(-1); }
    else if (e.key === ' ' || e.key === 'Enter') { e.preventDefault(); drop(true); }
    else if (e.key === 'Escape') { e.preventDefault(); drop(false); }
  });
  root.addEventListener('focusout', function (e) { if (held && !moving && !root.contains(e.relatedTarget)) drop(false); });

  // ---- pointer (mouse at once, touch after a short hold so the page can still scroll)
  var drag = null, suppress = false;
  function place(x, y) {
    var el = document.elementFromPoint(x, y);
    if (!el) return;
    var over = el.closest && el.closest('.app[data-id]');
    if (over && over !== drag.el) {
      var r = over.getBoundingClientRect();
      var after = (x - r.left) > r.width / 2 && Math.abs(y - (r.top + r.height / 2)) < r.height / 2 + 1 || y > r.bottom - r.height / 3;
      over.parentNode.insertBefore(drag.el, after ? over.nextSibling : over);
      return;
    }
    var g = el.closest && el.closest('.agrid');
    if (g && !g.querySelector('.app[data-id]:not(.dragging)')) g.appendChild(drag.el);
  }
  root.addEventListener('pointerdown', function (e) {
    var t = e.target.closest && e.target.closest('.app[data-id]');
    if (!t || e.button > 0) return;
    e.stopPropagation(); // the board must not move the whole widget while a tile is dragged
    drag = { el: t, x: e.clientX, y: e.clientY, on: false, id: e.pointerId, touch: e.pointerType === 'touch', timer: null };
    if (drag.touch) drag.timer = setTimeout(function () { if (drag) start(); }, 350);
  });
  function start() { drag.on = true; drag.el.classList.add('dragging'); document.body.classList.add('dragtiles'); say('Dragging ' + nameOf(drag.el) + '.'); }
  window.addEventListener('pointermove', function (e) {
    if (!drag) return;
    if (!drag.on) {
      var d = Math.abs(e.clientX - drag.x) + Math.abs(e.clientY - drag.y);
      if (drag.touch) { if (d > 10) { clearTimeout(drag.timer); drag = null; } return; }
      if (d < 6) return;
      start();
    }
    e.preventDefault();
    place(e.clientX, e.clientY);
  }, { passive: false });
  function end(commit) {
    if (!drag) return;
    clearTimeout(drag.timer);
    var d = drag; drag = null;
    document.body.classList.remove('dragtiles'); d.el.classList.remove('dragging');
    if (d.on) { suppress = true; setTimeout(function () { suppress = false; }, 0); if (commit) save(); }
  }
  window.addEventListener('pointerup', function () { end(true); });
  window.addEventListener('pointercancel', function () { end(false); });
  // a drag must not open the app
  root.addEventListener('click', function (e) { if (suppress) { e.preventDefault(); e.stopPropagation(); } }, true);
  // links and images would start the browser's own drag, which cancels ours
  root.addEventListener('dragstart', function (e) { e.preventDefault(); });
  root.addEventListener('contextmenu', function (e) { if (drag && drag.on) e.preventDefault(); });
})();

// The tiles of Apps and bookmarks on the Overview. Drag one with the mouse, or hold it with a finger: holding shows
// its card, moving on drags it, also into another group or another widget with apps. From the keyboard: focus a tile, Space picks it up, the arrow
// keys move it, Space or Enter drops it, Escape puts it back. The order is saved as soon as a tile is dropped.
// Everything listens on the document, because a live refresh replaces the tiles.
(function () {
  'use strict';
  var LH = (window.LH = window.LH || {});
  var live = document.createElement('p');
  live.className = 'sr'; live.setAttribute('role', 'status'); live.setAttribute('aria-live', 'polite');
  document.body.appendChild(live);
  function say(t, bad) { live.textContent = t; if (bad && LH.toast) LH.toast(t, true); }
  function tileAt(e) { return e.target.closest && e.target.closest('[data-rearrange] .app[data-id]'); }
  function tiles() { return Array.prototype.slice.call(document.querySelectorAll('[data-rearrange] .app[data-id]')); }
  function gname(el) { return el.closest('[data-gname]').getAttribute('data-gname'); }
  function nameOf(t) { return t.querySelector('b').textContent; }

  function save(root) {
    var order = tiles().map(function (t) { return { id: +t.getAttribute('data-id'), group: gname(t) }; });
    var fd = new URLSearchParams(); fd.set('csrf', root.getAttribute('data-csrf')); fd.set('order', JSON.stringify(order));
    return fetch('/apps/order', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } })
      .then(function (r) { return r.json(); })
      .then(function (j) { if (j.ok) say('Order saved.'); else say(j.error || 'Could not save the order.', true); })
      .catch(function () { say('Could not reach Lighthouse, so the order was not saved.', true); });
  }
  function back(t, from) { from.parent.insertBefore(t, from.next); }
  function where(t) { return { parent: t.parentNode, next: t.nextSibling }; }

  // ---- keyboard
  var held = null, from = null, moving = false;
  function drop(commit) {
    var t = held; held = null;
    t.classList.remove('lifted');
    if (commit) { say(nameOf(t) + ' dropped. Saving…'); save(t.closest('[data-rearrange]')); }
    else { back(t, from); say('Move cancelled.'); }
  }
  function step(dir) {
    var all = tiles(), other = all[all.indexOf(held) + dir];
    if (!other) return;
    moving = true;
    other.parentNode.insertBefore(held, dir > 0 ? other.nextSibling : other);
    held.querySelector('a.open').focus();
    moving = false;
    say(nameOf(held) + ' moved to position ' + (all.indexOf(held) + 1 + dir) + ' of ' + all.length + (gname(held) ? ' in ' + gname(held) : ''));
  }
  document.addEventListener('keydown', function (e) {
    var t = tileAt(e);
    if (!t) return;
    if (!held) {
      if (e.key !== ' ') return;
      e.preventDefault(); held = t; from = where(t);
      t.classList.add('lifted');
      say(nameOf(t) + ' picked up. Use the arrow keys to move it, Space to drop it, Escape to cancel.');
      return;
    }
    var dir = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (dir) step(dir);
    else if (e.key === ' ' || e.key === 'Enter') drop(true);
    else if (e.key === 'Escape') drop(false);
    else return;
    e.preventDefault();
  });
  document.addEventListener('focusout', function (e) { if (held && !moving && held.contains(e.target)) drop(false); });

  // ---- mouse at once, a finger after a short hold so the page can still scroll
  var drag = null, suppress = false;
  function place(x, y) {
    var el = document.elementFromPoint(x, y), over = el && el.closest('[data-rearrange] .app[data-id]');
    if (!over) { // the free part of a group, or a group that has no tiles yet: it becomes the last one
      var group = el && el.closest('[data-rearrange] .agroup');
      if (group && !group.contains(drag.el)) group.querySelector('.agrid').appendChild(drag.el);
      return;
    }
    if (over === drag.el) return;
    var r = over.getBoundingClientRect();
    over.parentNode.insertBefore(drag.el, x > r.left + r.width / 2 ? over.nextSibling : over);
  }
  function hideCard() { document.querySelectorAll('.app.show').forEach(function (t) { t.classList.remove('show'); }); }
  function start() { drag.on = true; drag.from = where(drag.el); hideCard(); drag.el.classList.add('dragging'); }
  document.addEventListener('pointerdown', function (e) {
    var t = tileAt(e);
    hideCard();
    if (!t || e.button > 0 || drag) return;
    drag = { el: t, x: e.clientX, y: e.clientY, id: e.pointerId, touch: e.pointerType === 'touch' };
    if (drag.touch) drag.timer = setTimeout(function () { drag.ready = true; t.classList.add('show'); }, 350);
  });
  document.addEventListener('pointermove', function (e) {
    if (!drag || e.pointerId !== drag.id) return;
    if (!drag.on) {
      var d = Math.abs(e.clientX - drag.x) + Math.abs(e.clientY - drag.y);
      if (drag.touch && !drag.ready) { if (d > 10) { clearTimeout(drag.timer); drag = null; } return; }
      if (d < 6) return;
      start();
    }
    place(e.clientX, e.clientY);
  });
  function end(e, commit) {
    if (!drag || e.pointerId !== drag.id) return;
    var d = drag; drag = null;
    clearTimeout(d.timer);
    d.el.classList.remove('dragging');
    if (d.on || d.ready) { suppress = true; setTimeout(function () { suppress = false; }, 50); }
    if (!d.on) return;
    if (commit) save(d.el.closest('[data-rearrange]')); else back(d.el, d.from);
  }
  document.addEventListener('pointerup', function (e) { end(e, true); });
  document.addEventListener('pointercancel', function (e) { end(e, false); });
  // once a tile is held the page must not scroll under it
  document.addEventListener('touchmove', function (e) { if (drag && drag.ready) e.preventDefault(); }, { passive: false });
  document.addEventListener('contextmenu', function (e) { if (drag && drag.touch) e.preventDefault(); });
  // a drag must not open the app
  document.addEventListener('click', function (e) { if (suppress && tileAt(e)) { e.preventDefault(); e.stopPropagation(); } }, true);
  // links and pictures would start the browser's own drag, which cancels ours
  document.addEventListener('dragstart', function (e) { if (tileAt(e)) e.preventDefault(); });
})();

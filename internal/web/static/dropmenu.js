// Drop-down menus. A menu is a popover, so it opens, and closes with Esc or a click outside, without JavaScript.
// This places it under the button that opened it (a second level beside its item), and lets the arrow keys move
// through it. Everything is delegated, so menus in swapped-in content work too.
(function () {
  'use strict';
  var from = null; // the button that opens the next menu
  function btnOf(menu) {
    return from && from.getAttribute('popovertarget') === menu.id ? from : document.querySelector('[popovertarget="' + menu.id + '"]');
  }
  function isMenu(m) { return m && m.matches && m.matches('.dropmenu[popover]'); }
  function place(menu) {
    var b = btnOf(menu);
    menu.style.cssText = '';
    if (!b || window.matchMedia('(max-width: 640px)').matches) return; // a sheet at the bottom of a phone
    var r = b.getBoundingClientRect(), w = menu.offsetWidth, h = menu.offsetHeight, W = document.documentElement.clientWidth, H = window.innerHeight;
    var sub = menu.classList.contains('sub'), x, y;
    if (sub) {
      y = r.top - 5;
      x = r.right + 4;
      if (x + w > W - 8) x = r.left - w - 4;
    } else {
      y = r.bottom + 6;
      if (y + h > H - 8 && r.top - h - 6 > 8) y = r.top - h - 6;
      x = menu.dataset.align === 'left' ? r.left : r.right - w;
    }
    menu.style.inset = 'auto';
    menu.style.left = Math.round(Math.max(8, Math.min(x, W - w - 8))) + 'px';
    menu.style.top = Math.round(Math.max(8, Math.min(y, H - h - 8))) + 'px';
  }
  function items(menu) {
    return Array.prototype.filter.call(menu.querySelectorAll('[role^=menuitem]'), function (x) { return x.closest('.dropmenu') === menu && !x.hidden; });
  }
  document.addEventListener('click', function (e) { var b = e.target.closest && e.target.closest('[popovertarget]'); if (b) from = b; }, true);
  document.addEventListener('toggle', function (e) {
    var menu = e.target;
    if (!isMenu(menu)) return;
    var b = btnOf(menu), open = e.newState === 'open';
    if (b) b.setAttribute('aria-expanded', String(open));
    if (open) {
      place(menu);
      var f = menu.querySelector('input') || items(menu)[0];
      if (f) f.focus({ preventScroll: true });
    } else if (b && document.contains(b) && (menu.contains(document.activeElement) || document.activeElement === document.body)) b.focus({ preventScroll: true });
  }, true);
  document.addEventListener('keydown', function (e) {
    var menu = e.target.closest && e.target.closest('.dropmenu[popover]');
    if (!isMenu(menu)) return;
    var list = items(menu), i = list.indexOf(e.target), to = null;
    if (e.key === 'ArrowDown') to = list[(i + 1) % list.length];
    else if (e.key === 'ArrowUp') to = list[(i - 1 + list.length) % list.length];
    else if (e.key === 'Home' && i >= 0) to = list[0];
    else if (e.key === 'End' && i >= 0) to = list[list.length - 1];
    else if (e.key === 'ArrowRight' && e.target.classList.contains('subm')) { e.preventDefault(); e.target.click(); return; }
    else if (e.key === 'ArrowLeft' && menu.classList.contains('sub')) { e.preventDefault(); menu.hidePopover(); return; }
    else if (e.key === 'Tab' && !menu.querySelector('input, form')) { menu.hidePopover(); return; }
    if (to) { e.preventDefault(); to.focus(); }
  });
  function again() { document.querySelectorAll('.dropmenu:popover-open').forEach(place); }
  window.addEventListener('resize', again);
  // the page under an open menu may scroll on a small screen: the menu stays with its button
  window.addEventListener('scroll', again, { passive: true });
})();

// Anchored drop-down menus (the Customise button). The page already makes a popover that opens without
// JavaScript; this places it directly under its button, lets the arrow keys move through it and puts the
// focus back on the button when it closes.
(function () {
  'use strict';
  document.querySelectorAll('.dropmenu[popover]').forEach(function (menu) {
    var btn = document.querySelector('[popovertarget="' + menu.id + '"]');
    if (!btn) return;
    btn.setAttribute('aria-haspopup', 'menu');
    function place() {
      if (window.matchMedia('(max-width: 640px)').matches) { menu.style.cssText = ''; return; }
      var r = btn.getBoundingClientRect();
      menu.style.top = Math.round(r.bottom + 6) + 'px';
      if (menu.getAttribute('data-align') === 'left') { menu.style.left = Math.max(8, Math.round(r.left)) + 'px'; menu.style.right = 'auto'; return; }
      menu.style.right = Math.max(8, Math.round(window.innerWidth - r.right)) + 'px';
      menu.style.left = 'auto';
    }
    function items() { return Array.prototype.slice.call(menu.querySelectorAll('[role=menuitem]')); }
    menu.addEventListener('beforetoggle', function (e) { if (e.newState === 'open') place(); });
    menu.addEventListener('toggle', function (e) {
      btn.setAttribute('aria-expanded', e.newState === 'open' ? 'true' : 'false');
      if (e.newState === 'open') { var f = items()[0]; if (f) f.focus(); }
      else if (!menu.contains(document.activeElement) || document.activeElement === document.body) btn.focus();
    });
    menu.addEventListener('keydown', function (e) {
      var list = items(), i = list.indexOf(document.activeElement);
      if (e.key === 'ArrowDown') { e.preventDefault(); list[(i + 1) % list.length].focus(); }
      else if (e.key === 'ArrowUp') { e.preventDefault(); list[(i - 1 + list.length) % list.length].focus(); }
      else if (e.key === 'Home') { e.preventDefault(); list[0].focus(); }
      else if (e.key === 'End') { e.preventDefault(); list[list.length - 1].focus(); }
      else if (e.key === 'Tab') { menu.hidePopover(); }
    });
    window.addEventListener('resize', function () { if (menu.matches(':popover-open')) place(); });
  });
})();

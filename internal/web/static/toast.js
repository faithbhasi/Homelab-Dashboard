// A confirmation such as "Settings saved." becomes a toast that fades after a few seconds. Without JavaScript it
// stays where it is, as a banner.
(function () {
  'use strict';
  document.querySelectorAll('[data-toast]').forEach(function (el) {
    el.classList.add('toast');
    el.setAttribute('role', 'status');
    setTimeout(function () { el.classList.add('gone'); }, 3500);
    setTimeout(function () { el.remove(); }, 4200);
  });
})();

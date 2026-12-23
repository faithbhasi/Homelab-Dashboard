// A confirmation such as "Settings saved." becomes a toast that fades after a few seconds. Without JavaScript it
// stays where it is, as a banner. LH.toast(text) shows one for something that finished without a new page.
(function () {
  'use strict';
  var LH = (window.LH = window.LH || {});
  function fade(el, ms) {
    el.classList.add('toast');
    setTimeout(function () { el.classList.add('gone'); }, ms);
    setTimeout(function () { el.remove(); }, ms + 700);
  }
  function all() {
    document.querySelectorAll('main [data-toast]:not(.toast)').forEach(function (el) {
      el.setAttribute('role', 'status');
      fade(el, 3500);
    });
  }
  LH.toast = function (text, bad) {
    if (!text) return;
    var p = document.createElement('p');
    p.className = 'msg ' + (bad ? 'bad' : 'ok'); p.setAttribute('role', bad ? 'alert' : 'status'); p.textContent = text;
    document.body.appendChild(p);
    fade(p, bad ? 9000 : 3500);
  };
  document.addEventListener('lh:page', all);
  all();
})();

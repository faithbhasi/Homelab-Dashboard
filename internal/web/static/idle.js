// Sign out when idle. The server decides (Settings > Security); this only tells it about real use, warns one
// minute before the end, and leaves for the sign-in page when it is over. Every tab asks the server, so using
// one tab keeps the others signed in.
(function () {
  'use strict';
  var me = document.currentScript, csrf = me && me.dataset.csrf;
  if (!csrf || !window.fetch || typeof HTMLDialogElement === 'undefined') return;
  var used = false, sent = 0, timer = null, dlg = null, end = 0, tick = null;

  function ask(post) {
    var o = { credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } };
    if (post) { o.method = 'POST'; o.body = new URLSearchParams({ csrf: csrf }); sent = Date.now(); used = false; }
    return fetch('/alive', o).then(function (r) {
      if (r.redirected) { location.assign('/login'); return; }
      if (!r.ok) throw new Error('alive');
      return r.json().then(function (d) { plan(d); });
    }).catch(function () { clearTimeout(timer); timer = setTimeout(ask, 30000); }); // offline: try again later
  }
  function plan(d) {
    end = Date.now() + d.left * 1000;
    clearTimeout(timer);
    if (d.left > 60) { hide(); timer = setTimeout(ask, Math.min((d.left - 60) * 1000, 6e5)); return; }
    warn(d.fixed > d.left);
  }
  function hide() { clearInterval(tick); if (dlg && dlg.open) dlg.close(); }
  function warn(canStay) {
    if (!dlg) {
      dlg = document.createElement('dialog');
      dlg.className = 'modal small idlewarn'; dlg.setAttribute('aria-labelledby', 'idle-t');
      dlg.innerHTML = '<header><h3 id="idle-t">Signing you out soon</h3></header><div class="pad"><p role="status"></p><div class="actions"><button type="button">Stay signed in</button></div></div>';
      dlg.querySelector('button').addEventListener('click', function () { ask(true); });
      dlg.addEventListener('cancel', function (e) { e.preventDefault(); ask(true); });
      document.body.appendChild(dlg);
    }
    dlg.querySelector('button').hidden = !canStay;
    if (!dlg.open) dlg.showModal();
    clearInterval(tick);
    var n = 0;
    var say = function () {
      var s = Math.max(0, Math.round((end - Date.now()) / 1000));
      dlg.querySelector('p').textContent = (canStay ? 'You have not used Lighthouse for a while.' : 'This sign-in has reached its longest time.') + ' You are signed out in ' + s + ' seconds. Running jobs carry on.';
      // another tab may have been used meanwhile, and at the end the server has the last word
      if (s <= 0 || ++n % 10 === 0) { if (s <= 0) clearInterval(tick); ask(); }
    };
    say(); tick = setInterval(say, 1000);
  }
  function real(e) {
    if (!e.isTrusted || (dlg && dlg.open)) return;
    used = true;
    if (Date.now() - sent > 60000) ask(true);
  }
  ['pointerdown', 'keydown', 'wheel', 'touchstart'].forEach(function (t) { document.addEventListener(t, real, { passive: true, capture: true }); });
  // use that came less than a minute after the last report is still reported
  setInterval(function () { if (used && Date.now() - sent > 60000) ask(true); }, 15000);
  document.addEventListener('visibilitychange', function () { if (!document.hidden) ask(); });
  sent = Date.now(); // opening the page counted
  ask();
})();

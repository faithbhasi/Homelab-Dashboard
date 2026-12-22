// Systems page: a click on a container, VM, LXC or host opens its details in a popup over the page
// instead of unfolding the row. The popup shows what the row's drawer holds (state, numbers, pending
// updates, recent activity, actions), so nothing is loaded again. Without JavaScript the row unfolds as before.
(function () {
  'use strict';
  var list = document.querySelector('.syslist');
  if (!list || typeof HTMLDialogElement === 'undefined') return;
  var dlg = document.createElement('dialog');
  dlg.className = 'modal wide sysdlg';
  dlg.setAttribute('aria-labelledby', 'sysdlg-title');
  dlg.innerHTML = '<header><h3 id="sysdlg-title"></h3><button type="button" class="icon" aria-label="Close">×</button></header><div class="pad sysdlg-body"></div>';
  document.body.appendChild(dlg);
  var title = dlg.querySelector('h3'), body = dlg.querySelector('.sysdlg-body'), opener = null;
  function close() { if (dlg.open) dlg.close(); }
  dlg.querySelector('button.icon').addEventListener('click', close);
  dlg.addEventListener('click', function (e) { if (e.target === dlg) close(); });
  dlg.addEventListener('close', function () { body.textContent = ''; if (opener && document.contains(opener)) opener.focus(); opener = null; });

  function open(summary, kind) {
    var det = summary.parentNode;
    var src = det.matches('.hostgroup') ? det.querySelector('.hostdetail .sysx') : det.querySelector('.sysx');
    if (!src) return false;
    var nm = summary.querySelector('.nmt');
    title.textContent = nm ? nm.textContent : 'Details';
    body.textContent = '';
    body.appendChild(src.cloneNode(true));
    opener = summary;
    dlg.showModal();
    return true;
  }
  list.addEventListener('click', function (e) {
    var t = e.target;
    if (!t.closest || t.closest('a, button, form, .rowmenu, input, select, label')) return;
    var summary = t.closest('summary');
    if (!summary || !list.contains(summary)) return;
    var det = summary.parentNode;
    if (det.matches('.hostgroup') && !t.closest('.nm')) return; // the rest of a host line still folds its containers
    if (det.matches('.hostdetail')) return;
    if (open(summary)) e.preventDefault();
  });
  list.addEventListener('keydown', function (e) {
    if ((e.key === 'Enter' || e.key === ' ') && e.target.matches && e.target.matches('summary')) {
      var det = e.target.parentNode;
      if (det.matches('.hostgroup') || det.matches('.hostdetail')) return;
      if (open(e.target)) e.preventDefault();
    }
  });

  // Restart, Stop, Reboot, Shut down: the password and code step opens here too, not on a page of its own.
  // The step is the page the link leads to (the same form, with its CSRF token); sending it is a fetch, and
  // a refusal is shown in the popup. Without JavaScript the link just goes to that page.
  function note(msg, bad) {
    var n = body.querySelector('.popnote');
    if (!n) { n = document.createElement('p'); n.className = 'popnote msg'; n.setAttribute('role', 'alert'); body.insertBefore(n, body.firstChild); }
    n.className = 'popnote msg' + (bad ? ' bad' : ''); n.textContent = msg;
  }
  function askHere(a) {
    return fetch(a.href, { credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }).then(function (r) { return r.text(); }).then(function (html) {
      var doc = new DOMParser().parseFromString(html, 'text/html');
      var form = doc.querySelector('main form.card, #live form.card, form.card');
      if (!form) throw new Error('no form');
      var h = form.querySelector('h2');
      title.textContent = h ? h.textContent : 'Confirm';
      if (h) h.remove();
      form.classList.remove('card');
      body.textContent = '';
      body.appendChild(document.importNode(form, true));
      opener = a.closest('details') ? a.closest('details').querySelector('summary') : null;
      var cancel = body.querySelector('a.btn.secondary'); // Cancel closes the popup
      if (cancel) cancel.addEventListener('click', function (e) { e.preventDefault(); close(); });
      if (!dlg.open) dlg.showModal();
      var f = body.querySelector('form');
      f.addEventListener('submit', function (e) {
        e.preventDefault();
        var btn = f.querySelector('button:not([type=button])'); if (btn) btn.disabled = true;
        fetch(f.action, { method: 'POST', body: new URLSearchParams(new FormData(f)), credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }).then(function (r) {
          if (r.redirected && r.ok) { location.reload(); return; }
          return r.text().then(function (t) {
            var d = new DOMParser().parseFromString(t, 'text/html');
            var bad = d.querySelector('.msg.bad[role=alert], .msg.bad');
            note(bad ? bad.textContent.trim() : 'That did not work. Nothing was changed.', true);
            if (btn) btn.disabled = false;
          });
        }).catch(function () { note('Could not reach Lighthouse. Nothing was changed.', true); if (btn) btn.disabled = false; });
      });
    });
  }
  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[data-popup]');
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
    e.preventDefault();
    askHere(a).catch(function () { location.href = a.href; });
  });
})();

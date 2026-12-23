// The update dialog as a real modal: it opens over the page you are on, runs and shows its log there, and
// closes without a page change. Without JavaScript the same links open the same dialog as a page.
(function () {
  'use strict';
  var LH = (window.LH = window.LH || {});
  var layer = null, opener = null, shell = null, dirty = false, down = null;

  function csrfOf(root) { var i = root.querySelector('input[name=csrf]'); return i ? i.value : ''; }

  function close() {
    if (!layer) return;
    layer.remove(); layer = null; dirty = false;
    if (shell) { shell.removeAttribute('inert'); shell = null; }
    document.documentElement.classList.remove('updopen');
    if (opener && opener.focus) opener.focus();
    document.dispatchEvent(new Event('lh:update'));
  }

  function leave() { LH.leave(layer.querySelector('.updlg') || layer, dirty, close); }

  function show(html) {
    dirty = false;
    var doc = new DOMParser().parseFromString(html, 'text/html');
    var scrim = doc.querySelector('.updscrim');
    if (!scrim) {
      // never close without a word: show what the server said inside the dialog
      var m = doc.querySelector('.msg, [role=alert]');
      scrim = failure(m ? m.textContent.trim() : 'Something went wrong and nothing was started. Try again, or open the page of the system.');
    }
    if (!layer) {
      layer = document.createElement('div');
      layer.id = 'updlayer';
      document.body.appendChild(layer);
      layer.addEventListener('input', function (e) { if (e.isTrusted) dirty = true; });
      layer.addEventListener('pointerdown', function (e) { down = e.target; });
      shell = document.querySelector('.shell');
      if (shell) shell.setAttribute('inert', '');
      document.documentElement.classList.add('updopen');
    }
    layer.innerHTML = '';
    layer.appendChild(document.importNode(scrim, true));
    if (LH.pickers) LH.pickers(layer);
    if (LH.livelog) LH.livelog(layer);
    var h = layer.querySelector('h2'); if (h) { h.setAttribute('tabindex', '-1'); h.focus(); }
    return true;
  }

  function failure(text) {
    var d = document.createElement('div'); d.className = 'updscrim';
    d.innerHTML = '<dialog open class="updlg" aria-labelledby="updt"><header class="updhead"><h2 id="updt">Update</h2><a class="icon" href="#" aria-label="Close">×</a></header><div class="updbody"><p class="msg bad" role="alert"></p><div class="actions"><a class="btn secondary" href="#">Close</a></div></div></dialog>';
    d.querySelector('p').textContent = text;
    return d;
  }

  // the Update now button of a bulk bar is off, with its reason, while nothing is ticked
  function bulk() {
    document.querySelectorAll('form.selbar').forEach(function (f) {
      var boxes = document.querySelectorAll('input[name=sel][form="' + f.id + '"]');
      var b = f.querySelector('button[name=op][value=update]');
      if (!b || !boxes.length) return;
      var hint = f.querySelector('.selhint');
      if (!hint) { hint = document.createElement('span'); hint.className = 'help selhint'; hint.textContent = 'Tick at least one system to update.'; f.appendChild(hint); }
      var any = Array.prototype.some.call(boxes, function (x) { return x.checked; });
      b.disabled = !any; b.title = any ? '' : 'Tick at least one system first'; hint.hidden = any;
    });
  }
  document.addEventListener('change', function (e) { if (e.target.name === 'sel') bulk(); });
  document.addEventListener('lh:update', bulk);
  document.addEventListener('lh:page', bulk);
  bulk();

  // inline validation inside the dialog instead of the browser's own bubbles
  function validate(f) {
    f.querySelectorAll('.fielderr').forEach(function (n) { n.remove(); });
    var bad = null;
    f.querySelectorAll('[required]').forEach(function (el) {
      var empty = el.type === 'checkbox' ? !el.checked : !el.value.trim();
      if (!empty || el.closest('.armpane') && f.querySelector('input[name=pane][value=now]:checked')) return;
      var p = document.createElement('p'); p.className = 'msg bad fielderr'; p.setAttribute('role', 'alert');
      p.textContent = el.type === 'checkbox' ? 'Tick this box to go on.' : 'This is needed to go on.';
      el.closest('label') ? el.closest('label').after(p) : el.after(p);
      bad = bad || el;
    });
    if (bad) bad.focus();
    return !bad;
  }

  function load(url, opts) {
    return fetch(url, Object.assign({ credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }, opts || {}))
      .then(function (r) {
        if (r.redirected && !/\/updates\//.test(r.url)) { close(); location.href = r.url; return; }
        if (!r.ok && r.status >= 500) { return show('<div class="msg bad">The server could not do that (' + r.status + '). Nothing was started.</div>'); }
        return r.text().then(function (t) { return show(t); });
      });
  }

  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href^="/updates/start"]');
    if (a && !e.defaultPrevented && e.button === 0 && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
      e.preventDefault(); opener = a;
      var menu = a.closest('[popover]'); if (menu && menu.hidePopover) menu.hidePopover();
      if (LH.popup) LH.popup.close();
      load(a.getAttribute('href')).catch(function () { location.href = a.href; });
      return;
    }
    if (layer && e.target === down && e.target.classList.contains('updscrim')) { leave(); return; }
    if (layer && e.target.closest) {
      var x = e.target.closest('.updhead a.icon, .updbody .actions a.btn');
      if (x && layer.contains(x) && (x.classList.contains('icon') || /^(Close|Back)$/.test(x.textContent.trim()))) { e.preventDefault(); leave(); }
    }
  });

  document.addEventListener('submit', function (e) {
    var f = e.target;
    // an Update button anywhere opens the dialog over this page
    if ((!layer || !layer.contains(f)) && f.method && f.method.toLowerCase() === 'post' && f.dataset.noDialog === undefined) {
      var act = f.getAttribute('action') || '';
      var isUpd = act === '/updates/pending' || /^\/systems\/\d+\/update$/.test(act) ||
        (act === '/systems/apply' && ((e.submitter && e.submitter.name === 'op' ? e.submitter.value : (f.elements.op ? f.elements.op.value : 'update')) === 'update'));
      if (isUpd) {
        e.preventDefault(); opener = e.submitter || f.querySelector('button');
        var fd0 = new FormData(f); if (e.submitter && e.submitter.name) fd0.set(e.submitter.name, e.submitter.value);
        load(act, { method: 'POST', body: new URLSearchParams(fd0) }).catch(function () { show('<p class="msg bad">Could not reach Lighthouse, so nothing was started.</p>'); });
      }
      return;
    }
    if (!layer || !layer.contains(f)) return;
    e.preventDefault();
    f.noValidate = true;
    if (!/\/(cancel|test)$/.test(f.getAttribute('formaction') || (e.submitter && e.submitter.getAttribute('formaction')) || '') && !validate(f)) return;
    var btn = e.submitter, url = (btn && btn.getAttribute('formaction')) || f.getAttribute('action');
    var fd = new FormData(f);
    if (btn && btn.name) fd.set(btn.name, btn.value);
    if (/\/cancel$/.test(url)) {
      fetch(url, { method: 'POST', credentials: 'same-origin', body: new URLSearchParams(fd) }).then(close, close);
      return;
    }
    load(url, { method: 'POST', body: new URLSearchParams(fd) }).catch(function () { f.submit(); });
  });

  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && layer && !document.querySelector('.tppop')) { e.preventDefault(); leave(); }
  });

  // a finished job: fetch the dialog again so the outcome (and any "Reboot needed" note) shows
  document.addEventListener('lh:jobend', function () {
    if (!layer) return;
    var m = layer.querySelector('form');
    var batch = layer.querySelector('[data-batch]');
    if (m || !batch) return;
    load('/updates/' + batch.getAttribute('data-batch'));
  });
})();

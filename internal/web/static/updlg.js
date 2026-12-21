// The update dialog as a real modal: it opens over the page you are on, runs and shows its log there, and
// closes without a page change. Without JavaScript the same links open the same dialog as a page.
(function () {
  'use strict';
  var LH = (window.LH = window.LH || {});
  var layer = null, opener = null, shell = null;

  function csrfOf(root) { var i = root.querySelector('input[name=csrf]'); return i ? i.value : ''; }

  function close() {
    if (!layer) return;
    layer.remove(); layer = null;
    if (shell) { shell.removeAttribute('inert'); shell = null; }
    document.documentElement.classList.remove('updopen');
    if (opener && opener.focus) opener.focus();
    document.dispatchEvent(new Event('lh:update'));
  }

  function show(html) {
    var doc = new DOMParser().parseFromString(html, 'text/html');
    var scrim = doc.querySelector('.updscrim');
    if (!scrim) { close(); return false; }
    if (!layer) {
      layer = document.createElement('div');
      layer.id = 'updlayer';
      document.body.appendChild(layer);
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

  function load(url, opts) {
    return fetch(url, Object.assign({ credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }, opts || {}))
      .then(function (r) {
        if (r.redirected && !/\/updates\//.test(r.url)) { close(); location.href = r.url; return; }
        return r.text().then(function (t) { return show(t); });
      });
  }

  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href^="/updates/start"]');
    if (a && !e.defaultPrevented && e.button === 0 && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
      e.preventDefault(); opener = a;
      load(a.getAttribute('href')).catch(function () { location.href = a.href; });
      return;
    }
    if (layer && e.target.closest) {
      var x = e.target.closest('.updhead a.icon');
      if (x && layer.contains(x)) { e.preventDefault(); close(); }
    }
  });

  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!layer || !layer.contains(f)) return;
    e.preventDefault();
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
    if (e.key === 'Escape' && layer && !document.querySelector('.tppop')) { e.preventDefault(); close(); }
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

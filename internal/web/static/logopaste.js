// Paste a picture on the Apps page: click a Logo field, press Ctrl+V, and the image from the clipboard is
// uploaded and chosen for that app. Without JavaScript use the upload form instead.
(function () {
  'use strict';
  var box = document.getElementById('logos');
  if (!box) return;
  var csrf = box.getAttribute('data-csrf');
  document.addEventListener('paste', function (e) {
    var row = e.target.closest && e.target.closest('[data-logorow]');
    if (!row || !e.clipboardData) return;
    var file = null;
    Array.prototype.forEach.call(e.clipboardData.items || [], function (it) {
      if (!file && it.kind === 'file' && /^image\/(png|jpeg|gif|webp)$/.test(it.type)) file = it.getAsFile();
    });
    if (!file) return;
    e.preventDefault();
    var fd = new FormData();
    fd.append('csrf', csrf);
    fd.append('file', file, 'pasted.' + file.type.split('/')[1]);
    row.classList.add('pasted');
    fetch('/logos', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        if (!res.ok) { row.classList.remove('pasted'); row.querySelector('.help').textContent = res.j.error || 'Could not add the image.'; return; }
        var value = 'l:' + res.j.id;
        document.querySelectorAll('[data-logorow] select').forEach(function (sel) {
          var og = sel.querySelector('optgroup[data-uploaded]');
          var o = document.createElement('option');
          o.value = value; o.textContent = res.j.name;
          og.insertBefore(o, og.firstChild);
        });
        var mine = row.querySelector('select');
        mine.value = value;
        mine.dispatchEvent(new Event('change', { bubbles: true }));
        row.querySelector('.help').textContent = 'Pasted: "' + res.j.name + '". Press Save to keep it.';
      })
      .catch(function () { row.classList.remove('pasted'); });
  });
})();

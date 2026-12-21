// Paste a picture on the Apps page: right-click an image anywhere, choose "Copy image", then press Ctrl+V on this
// page (anywhere, or in the paste box). The image is uploaded and chosen for the app whose Logo field you were in,
// or for the "Add an app" form. Dropping a file on the paste box works too. Without JavaScript use the upload form.
(function () {
  'use strict';
  var box = document.getElementById('logos');
  if (!box) return;
  var csrf = box.getAttribute('data-csrf');
  var zone = document.getElementById('pastezone');
  var note = document.getElementById('pastenote');
  var types = /^image\/(png|jpe?g|gif|webp)$/;

  function say(msg, bad) {
    if (!note) return;
    note.textContent = msg;
    note.className = 'help' + (bad ? ' bad' : '');
  }
  function imageFile(list) {
    var f = null;
    Array.prototype.forEach.call(list || [], function (it) {
      var file = it.kind === 'file' ? it.getAsFile() : (it.type ? it : null);
      if (!f && file && types.test(file.type)) f = file;
    });
    return f;
  }
  function targetRow(el) {
    var r = el && el.closest && el.closest('[data-logorow]');
    return r || document.querySelector('[data-logorow][data-newrow]') || document.querySelector('[data-logorow]');
  }
  function upload(file, row) {
    var ext = (file.type.split('/')[1] || 'png').replace('jpeg', 'jpg');
    var fd = new FormData();
    fd.append('csrf', csrf);
    fd.append('file', file, 'pasted.' + ext);
    if (zone) zone.classList.add('busy');
    say('Uploading the image…');
    fetch('/logos', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); })
      .then(function (res) {
        if (zone) zone.classList.remove('busy');
        if (!res.ok) { say(res.j.error || 'Could not add the image.', true); return; }
        var value = 'l:' + res.j.id;
        document.querySelectorAll('[data-logorow] select').forEach(function (sel) {
          var og = sel.querySelector('optgroup[data-uploaded]');
          var o = document.createElement('option');
          o.value = value; o.textContent = res.j.name;
          og.insertBefore(o, og.firstChild);
        });
        var mine = row && row.querySelector('select');
        if (mine) {
          mine.value = value;
          mine.dispatchEvent(new Event('change', { bubbles: true }));
          row.classList.add('pasted');
          mine.scrollIntoView({ block: 'center' });
        }
        say('Added "' + res.j.name + '"' + (mine ? ' and chosen as the logo. Press Save to keep it.' : '.'));
      })
      .catch(function () { if (zone) zone.classList.remove('busy'); say('Could not reach Lighthouse. Try the upload button.', true); });
  }

  document.addEventListener('paste', function (e) {
    var file = e.clipboardData && imageFile(e.clipboardData.items);
    if (!file && e.clipboardData && e.clipboardData.files && e.clipboardData.files.length) file = imageFile(e.clipboardData.files);
    if (!file) {
      // Only text or a link (for example "Copy image address"): say why nothing happened.
      var t = e.target;
      var typing = t && /^(input|textarea)$/i.test(t.tagName) && t.type !== 'file';
      if (!typing && e.clipboardData && e.clipboardData.types && e.clipboardData.types.length) say('The clipboard has no picture. Right-click the image and choose "Copy image", not "Copy image address".', true);
      return;
    }
    e.preventDefault();
    upload(file, targetRow(e.target));
  });

  if (zone) {
    zone.addEventListener('dragover', function (e) { e.preventDefault(); zone.classList.add('over'); });
    zone.addEventListener('dragleave', function () { zone.classList.remove('over'); });
    zone.addEventListener('drop', function (e) {
      e.preventDefault(); zone.classList.remove('over');
      var f = e.dataTransfer && imageFile(e.dataTransfer.files);
      if (f) upload(f, targetRow(null)); else say('That is not a PNG, JPEG, GIF or WebP picture.', true);
    });
  }
})();

// The Logo box of an app: click it to choose a picture, drop one on it, or focus it and paste. The picture is shrunk to
// at most 256 px here, uploaded and chosen for that app; Save keeps it. Without JavaScript the box is a plain file
// field that is stored when you save.
(function () {
  'use strict';
  var types = /^image\/(png|jpe?g|gif|webp)$/, MAX = 256, LIMIT = 512 * 1024;

  function imageOf(list) {
    var f = null;
    Array.prototype.forEach.call(list || [], function (it) {
      var file = it.kind === 'file' ? it.getAsFile() : (it.type ? it : null);
      if (!f && file && types.test(file.type)) f = file;
    });
    return f;
  }
  // shrink to at most MAX px on the long side, as a PNG (keeps transparency)
  function shrink(file) {
    return createImageBitmap(file).then(function (bmp) {
      var k = Math.min(1, MAX / Math.max(bmp.width, bmp.height));
      var c = document.createElement('canvas');
      c.width = Math.max(1, Math.round(bmp.width * k)); c.height = Math.max(1, Math.round(bmp.height * k));
      c.getContext('2d').drawImage(bmp, 0, 0, c.width, c.height);
      return new Promise(function (ok, no) { c.toBlob(function (b) { if (b) ok(b); else no(new Error('could not read the picture')); }, 'image/png'); });
    });
  }
  function part(ctl, s) { return ctl.querySelector(s); }
  function say(ctl, msg, bad) { var n = part(ctl, '[data-lnote]'); n.textContent = msg; n.classList.toggle('bad', !!bad); }
  // the letters of the name, as initials() in apps.go picks them
  function letters(ctl) {
    var w = (ctl.closest('li') || ctl).querySelector('input[name^=name_]').value.split(' (')[0].trim().split(/\s+/).map(function (x) { return Array.from(x); });
    var a = w[0], z = w[w.length - 1];
    if (!a.length) return '?';
    return (a[0] + (w.length > 1 ? z[0] : a.length > 1 ? a[a.length - 1] : '')).toUpperCase();
  }
  function set(ctl, value, show) {
    part(ctl, 'input[name^=logo_]').value = value;
    part(ctl, 'input[name^=icon_]').value = '';
    part(ctl, 'input[type=file]').value = ''; // the picture is already stored, so the form need not send it again
    var t = part(ctl, '.lt');
    t.textContent = '';
    t.classList.toggle('pic', !!value);
    if (typeof show === 'string') t.textContent = show; else t.appendChild(show);
    part(ctl, '[data-lclear]').hidden = !value;
  }
  function take(ctl, f) {
    var no = function (msg) { part(ctl, 'input[type=file]').value = ''; say(ctl, msg, true); };
    if (!f) { no('That is not a PNG, JPEG, GIF or WebP picture.'); return; }
    say(ctl, 'Uploading…');
    shrink(f).then(function (blob) {
      if (blob.size > LIMIT) { no('That picture is still bigger than 512 KB after shrinking. Use a simpler one.'); return; }
      var fd = new FormData();
      fd.append('csrf', ctl.closest('form').querySelector('input[name=csrf]').value);
      fd.append('file', blob, 'picture.png');
      return fetch('/logos', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }).then(function (r) {
        return r.json().then(function (j) {
          if (!r.ok) { no(j.error || 'Could not add the picture.'); return; }
          var img = new Image(); img.className = 'ltimg'; img.alt = ''; img.src = '/logos/' + j.id;
          set(ctl, 'l:' + j.id, img);
          say(ctl, 'Save to keep it.');
        });
      });
    }).catch(function () { no('That picture could not be read or sent.'); });
  }
  function ctlOf(e) { return e.target.closest && e.target.closest('[data-logoctl]'); }
  function boxOf(e) { return e.target.closest && e.target.closest('.logobox'); }

  document.addEventListener('change', function (e) { var c = ctlOf(e); if (c && e.target.type === 'file' && e.target.files[0]) take(c, imageOf(e.target.files)); });
  document.addEventListener('paste', function (e) {
    var c = ctlOf(e), d = e.clipboardData;
    if (!c || !d) return;
    e.preventDefault();
    take(c, imageOf(d.items) || imageOf(d.files));
  });
  document.addEventListener('dragover', function (e) { var b = boxOf(e); if (b) { e.preventDefault(); b.classList.add('over'); } });
  document.addEventListener('dragleave', function (e) { var b = boxOf(e); if (b && !b.contains(e.relatedTarget)) b.classList.remove('over'); });
  document.addEventListener('drop', function (e) {
    var b = boxOf(e);
    if (!b) return;
    e.preventDefault(); b.classList.remove('over');
    take(ctlOf(e), imageOf(e.dataTransfer && e.dataTransfer.files));
  });
  document.addEventListener('click', function (e) {
    if (!e.target.closest || !e.target.closest('[data-lclear]')) return;
    var c = ctlOf(e);
    set(c, '', letters(c));
    say(c, 'Save to keep it.');
    part(c, 'input[type=file]').focus();
  });
})();

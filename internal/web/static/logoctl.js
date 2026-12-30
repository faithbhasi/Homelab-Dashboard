// The Logo box of an app or a system: click it to choose a picture, drop one on it, or focus it and paste. The picture is shrunk to
// at most 256 px here, uploaded and chosen; Save keeps it. An SVG is drawn into a PNG, so the server never stores one. Without JavaScript the box is a plain file
// field that is stored when you save.
(function () {
  'use strict';
  var types = /^image\/(png|jpe?g|gif|webp|svg\+xml)$/, MAX = 256, LIMIT = 512 * 1024;

  function imageOf(list) {
    var f = null;
    Array.prototype.forEach.call(list || [], function (it) {
      var file = it.kind === 'file' ? it.getAsFile() : (it.type ? it : null);
      if (!f && file && types.test(file.type)) f = file;
    });
    return f;
  }
  // an SVG as an image, MAX px on the long side. Drawn as an image, its scripts and links do nothing.
  function vector(file) {
    return file.text().then(function (t) {
      var d = new DOMParser().parseFromString(t, 'image/svg+xml'), s = d.documentElement;
      if (s.localName !== 'svg') throw new Error('not an SVG');
      var b = (s.getAttribute('viewBox') || '').trim().split(/[\s,]+/).map(Number);
      var w = b[2] || parseFloat(s.getAttribute('width')) || MAX, h = b[3] || parseFloat(s.getAttribute('height')) || w, k = MAX / Math.max(w, h);
      if (!b[2]) s.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
      s.style.width = s.style.height = ''; // these would win over the size set here
      s.setAttribute('width', w * k); s.setAttribute('height', h * k);
      return new Promise(function (ok, no) {
        var i = new Image(w * k, h * k);
        i.onload = function () { ok(i); }; i.onerror = no;
        i.src = 'data:image/svg+xml,' + encodeURIComponent(new XMLSerializer().serializeToString(d));
      });
    });
  }
  // shrink to at most MAX px on the long side, as a PNG (keeps transparency)
  function shrink(file) {
    return (file.type === 'image/svg+xml' ? vector(file) : createImageBitmap(file)).then(function (pic) {
      var k = Math.min(1, MAX / Math.max(pic.width, pic.height));
      var c = document.createElement('canvas');
      c.width = Math.max(1, Math.round(pic.width * k)); c.height = Math.max(1, Math.round(pic.height * k));
      c.getContext('2d').drawImage(pic, 0, 0, c.width, c.height);
      return new Promise(function (ok, no) { c.toBlob(function (b) { if (b) ok(b); else no(new Error('could not read the picture')); }, 'image/png'); });
    });
  }
  function part(ctl, s) { return ctl.querySelector(s); }
  function say(ctl, msg, bad) { var n = part(ctl, '[data-lnote]'); n.textContent = msg; n.classList.toggle('bad', !!bad); }
  // the letters of the name, as initials() in apps.go picks them
  function letters(ctl) {
    var n = ctl.closest('li'), w = (n ? n.querySelector('input[name^=name_]').value : ctl.dataset.name).split(' (')[0].trim().split(/\s+/).map(function (x) { return Array.from(x); });
    var a = w[0], z = w[w.length - 1];
    if (!a.length) return '?';
    return (a[0] + (w.length > 1 ? z[0] : a.length > 1 ? a[a.length - 1] : '')).toUpperCase();
  }
  function picture(id) { var i = new Image(); i.className = 'ltimg'; i.alt = ''; i.src = '/logos/' + id; return i; }
  function set(ctl, value, show) {
    part(ctl, 'input[name^=logo_]').value = value;
    part(ctl, 'input[name^=icon_]').value = '';
    part(ctl, 'input[type=file]').value = ''; // the picture is already stored, so the form need not send it again
    var t = part(ctl, '.lt');
    t.textContent = '';
    t.classList.toggle('pic', typeof show !== 'string');
    t.append(show);
    part(ctl, '[data-lclear]').hidden = !value;
  }
  function take(ctl, f) {
    var no = function (msg) { part(ctl, 'input[type=file]').value = ''; say(ctl, msg, true); };
    if (!f) { no('That is not a PNG, JPEG, GIF, WebP or SVG picture.'); return; }
    say(ctl, 'Uploading…');
    shrink(f).then(function (blob) {
      if (blob.size > LIMIT) { no('That picture is still bigger than 512 KB after shrinking. Use a simpler one.'); return; }
      var fd = new FormData();
      fd.append('csrf', ctl.closest('form').querySelector('input[name=csrf]').value);
      fd.append('file', blob, 'picture.png');
      return fetch('/logos', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }).then(function (r) {
        return r.json().then(function (j) {
          if (!r.ok) { no(j.error || 'Could not add the picture.'); return; }
          set(ctl, 'l:' + j.id, picture(j.id));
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
    set(c, '', c.dataset.from ? picture(c.dataset.from) : letters(c)); // an app goes back to the logo of its system
    say(c, 'Save to keep it.');
    part(c, 'input[type=file]').focus();
  });
})();

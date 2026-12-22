// The Logo control of an app (Apps page). One zone takes a picture three ways at once: drop it, paste it (Ctrl+V)
// or choose a file. The picture is shrunk to at most 256 px here, uploaded, and chosen for that app; Save keeps it.
// Without JavaScript the same panel still works: "choose a file" is part of the form and is stored when you save.
(function () {
  'use strict';
  var LH = (window.LH = window.LH || {});
  // LH.logoctl(root) sets up the Logo controls under root: the popup that shows the Apps form calls it after filling.
  LH.logoctl = function (root) { boot(root || document); };
  boot(document);
  function boot(scope) {
  var form = scope.querySelector('#appsform') || (scope.id === 'appsform' ? scope : null);
  if (!form) return;
  var csrf = form.getAttribute('data-csrf');
  var types = /^image\/(png|jpe?g|gif|webp)$/;
  var MAX = 256, LIMIT = 512 * 1024;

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
      return new Promise(function (ok, no) { c.toBlob(function (b) { b ? ok(b) : no(new Error('could not read the picture')); }, 'image/png'); });
    });
  }

  function setup(ctl) {
    var zone = ctl.querySelector('[data-lzone]'), note = ctl.querySelector('[data-lnote]');
    var sel = ctl.querySelector('[data-lsel]'), emoji = ctl.querySelector('input[name^=icon_]');
    var file = ctl.querySelector('input[type=file]'), thumb = ctl.querySelector('.lt');
    var panel = ctl.querySelector('.logopanel');
    function say(msg, bad) { note.textContent = msg; note.className = 'help lnote' + (bad ? ' bad' : ''); }
    function preview(html) { if (thumb) thumb.innerHTML = html; }

    function take(f) {
      if (!f || !types.test(f.type)) { file.value = ''; say('That is not a PNG, JPEG, GIF or WebP picture.', true); return; }
      say('Shrinking and uploading…');
      shrink(f).then(function (blob) {
        if (blob.size > LIMIT) { file.value = ''; say('That picture is still bigger than 512 KB after shrinking. Use a simpler one.', true); return null; }
        var fd = new FormData();
        fd.append('csrf', csrf);
        fd.append('file', blob, 'picture.png');
        return fetch('/logos', { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } })
          .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, j: j }; }); });
      }).then(function (res) {
        if (!res) return;
        if (!res.ok) { say(res.j.error || 'Could not add the picture.', true); return; }
        var v = 'l:' + res.j.id, o = sel.querySelector('option[value="' + v + '"]');
        if (!o) { o = document.createElement('option'); o.value = v; o.textContent = 'The current picture'; sel.insertBefore(o, sel.children[1]); }
        sel.value = v;
        file.value = ''; // the picture is already stored; the form need not send it again
        if (emoji) emoji.value = '';
        preview('<img class="ltimg" src="/logos/' + res.j.id + '" alt="" width="32" height="32">');
        say('Picture set. Press Save to keep it.');
        ctl.classList.add('changed');
      }).catch(function () { file.value = ''; say('That picture could not be read or sent.', true); });
    }

    file.addEventListener('change', function () { if (file.files[0]) take(file.files[0]); });
    zone.addEventListener('dragover', function (e) { e.preventDefault(); zone.classList.add('over'); });
    zone.addEventListener('dragleave', function () { zone.classList.remove('over'); });
    zone.addEventListener('drop', function (e) { e.preventDefault(); zone.classList.remove('over'); var f = imageOf(e.dataTransfer && e.dataTransfer.files); take(f || { type: '' }); });
    // paste works while the zone, the panel or the row of this app has the focus; anything that is not a picture is ignored
    var row = ctl.closest('li') || ctl;
    row.addEventListener('paste', function (e) {
      var f = e.clipboardData && (imageOf(e.clipboardData.items) || imageOf(e.clipboardData.files));
      if (!f) return;
      e.preventDefault(); take(f);
    });
    sel.addEventListener('change', function () {
      var o = sel.selectedOptions[0];
      if (sel.value === '') preview('');
      else if (o && o.getAttribute('data-svg')) preview(o.getAttribute('data-svg'));
      if (sel.value !== '' && emoji) emoji.value = '';
    });
    var clear = ctl.querySelector('[data-lclear]');
    if (clear) clear.addEventListener('click', function () { sel.value = ''; if (emoji) emoji.value = ''; file.value = ''; preview(''); say('Letters from the name will be used. Press Save to keep it.'); });
    if (panel) {
      var btn = ctl.querySelector('.ltbtn');
      panel.addEventListener('beforetoggle', function (e) {
        if (e.newState !== 'open') return;
        var r = btn.getBoundingClientRect(), w = Math.min(352, window.innerWidth - 16);
        var left = Math.max(8, Math.min(r.left, window.innerWidth - w - 8));
        var top = r.bottom + 6;
        panel.style.left = Math.round(left) + 'px'; panel.style.top = Math.round(top) + 'px';
      });
      panel.addEventListener('toggle', function (e) { if (e.newState === 'open') zone.focus(); });
    }
  }
  scope.querySelectorAll('[data-logoctl]').forEach(setup);
  }
})();

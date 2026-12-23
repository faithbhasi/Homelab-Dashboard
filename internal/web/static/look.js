// Settings, Appearance: the preview follows the form as it changes. Nothing is saved until Save, and without this
// script the form still works.
(function () {
  'use strict';
  var pic = '';
  function byName(f, n) { var e = f.elements[n]; return e ? e.value : undefined; }
  function lum(h) {
    var c = [1, 3, 5].map(function (i) { var v = parseInt(h.slice(i, i + 2), 16) / 255; return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); });
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
  }
  function contrast(a, b) { var x = lum(a), y = lum(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); }
  function accent(f, m, was) {
    var r = f.querySelector('input[name=acc_' + m + ']:checked');
    if (!r) return was;
    var own = r.value === 'custom', hex = own ? f.elements['acc_' + m + '_hex'].value : r.dataset.hex;
    // the same limit and card colours as look.go
    f.querySelector('[data-warn=' + m + ']').hidden = !own || contrast(hex, m === 'l' ? '#ffffff' : '#111a2b') >= 4;
    return hex;
  }
  function draw() {
    var f = document.getElementById('lookform'), p = document.querySelector('.lookprev');
    if (!f || !p) return;
    if (!p.was) p.was = Object.assign({}, p.dataset);
    var d = Object.assign({}, p.was);
    ['density', 'size', 'font', 'corners', 'card', 'tile', 'nav', 'devaccent', 'blur', 'dim', 'opacity'].forEach(function (n) { var v = byName(f, n); if (v !== undefined) d[n] = v; });
    if (f.elements.bg_mode) d.bg = byName(f, 'bg_mode');
    if (f.elements.radius) d.radius = byName(f, 'radius') === '' ? '-1' : byName(f, 'radius');
    if (f.elements.match) d.match = f.elements.match.checked ? '1' : '';
    var th = f.querySelector('input[name=theme]:checked');
    if (th && th.dataset.theme) {
      ['theme', 'font', 'corners', 'card', 'bg'].forEach(function (k) { d[k] = th.dataset[k]; });
      d.radius = '-1'; d.accl = th.dataset.accl; d.accd = th.dataset.accd;
    } else if (th) d.theme = th.value;
    if (d.match) d.theme = window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
    // on the Colours tab, show the mode whose colour was touched last
    if (f.elements.acc_l) { d.accl = accent(f, 'l', d.accl); d.accd = accent(f, 'd', d.accd); if (p.mode) d.theme = p.mode; }
    ['theme', 'density', 'size', 'font', 'corners', 'card', 'tile', 'nav', 'devaccent', 'bg'].forEach(function (k) { p.dataset[k] = d[k]; });
    var st = p.style, set = function (k, v) { if (v) st.setProperty(k, v); else st.removeProperty(k); };
    var dev = d.theme === 'dev', acc = d.theme === 'dark' ? d.accd : d.accl;
    set('--acc', dev ? '' : acc);
    set('--accfg', dev ? '' : f.elements.acc_l && f.querySelector('input[name=acc_' + (d.theme === 'dark' ? 'd' : 'l') + '][value=custom]').checked ? (contrast(acc, '#0b0f17') > contrast(acc, '#ffffff') ? '#0b0f17' : '#ffffff') : '');
    set('--r', Number(d.radius) >= 0 ? d.radius + 'px' : '');
    set('--solid', d.opacity + '%');
    var bg = p.querySelector('.lpbg').style, src = pic || d.pic, show = d.bg === 'picture' && src && !(f.elements.remove_bg && f.elements.remove_bg.checked && !pic);
    bg.backgroundImage = show ? 'linear-gradient(color-mix(in srgb,var(--bg) ' + d.dim + '%,transparent) 0 0),url("' + src + '")' : '';
    bg.filter = show ? 'blur(' + d.blur / 3 + 'px)' : ''; // the preview is about a third of the size
    if (f.elements.title) p.querySelector('.lpnav b').textContent = byName(f, 'title') || 'Lighthouse';
    f.querySelectorAll('input[type=range]').forEach(function (r) { r.closest('label').querySelector('output').textContent = r.value; });
  }
  document.addEventListener('input', function (e) {
    var t = e.target, f = t.form;
    if (!f || f.id !== 'lookform') return;
    var n = t.name, p = document.querySelector('.lookprev'), m = /^acc_([ld])/.exec(n);
    if (m) p.mode = m[1] === 'd' ? 'dark' : 'light';
    if (n === 'devaccent') p.mode = 'dev';
    if (/_hex$/.test(n)) f.querySelector('input[name=' + n.slice(0, 5) + '][value=custom]').checked = true;
    if (n === 'secondary') f.elements.secondary_default.checked = false;
    if (n === 'theme') f.elements.match.checked = t.dataset.match === '1'; // choosing one by hand ends "Match my device"
    if (t.type === 'file' && t.files[0] && (n === 'bg' || n === 'logo')) {
      var rd = new FileReader();
      rd.onload = function () {
        if (n === 'logo') document.querySelector('.lpnav img').src = rd.result;
        else { pic = rd.result; f.querySelector('[name=bg_mode][value=picture]').checked = true; }
        draw();
      };
      rd.readAsDataURL(t.files[0]);
    }
    draw();
  });
  document.addEventListener('lh:page', function () { pic = ''; draw(); });
  draw();
})();

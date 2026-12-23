// The New popup of Automation: one step at a time, in one form. The server answers the first two steps with the
// rest (login, review, confirm); going back only shows an earlier step again, so nothing typed is lost.
(function () {
  'use strict';
  var LH = (window.LH = window.LH || {});
  var H12 = document.documentElement.dataset.clock === '12';
  var MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  var pad = function (n) { return (n < 10 ? '0' : '') + n; };
  var iso = function (d) { return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()); };
  function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function btn(text, label, on) { var b = el('button', 'secondary sm', text); b.type = 'button'; if (label) b.setAttribute('aria-label', label); b.addEventListener('click', on); return b; }

  // ---- calendar and clock: they only fill in the plain fields the server reads
  function calendar(f) {
    var box = f.querySelector('.nfcal'), date = f.elements.date, mday = f.elements.month_day, days = f.querySelectorAll('input[name=day]');
    var m = date.value.split('-'), today = new Date(+m[0], m[1] - 1, +m[2]), view = new Date(+m[0], m[1] - 1, 1);
    box.querySelectorAll('[data-for]').forEach(function (n) { n.hidden = true; });
    var cal = el('div', 'nfmonth'); box.appendChild(cal);
    function picked(d, last) {
      switch (f.elements.repeat.value) {
        case 'once': return iso(d) === date.value;
        case 'weekly': return days[d.getDay()].checked;
        case 'monthly': return d.getDate() === Math.min(+mday.value, last);
      }
      return true;
    }
    function pick(d) {
      switch (f.elements.repeat.value) {
        case 'once': date.value = iso(d); break;
        case 'weekly': days[d.getDay()].checked = !days[d.getDay()].checked; break;
        case 'monthly': mday.value = d.getDate(); break;
      }
      paint(iso(d)); said(f);
    }
    function move(n) { view = new Date(view.getFullYear(), view.getMonth() + n, 1); paint(); }
    function paint(focus) {
      var rep = f.elements.repeat.value, y = view.getFullYear(), mo = view.getMonth(), last = new Date(y, mo + 1, 0).getDate();
      cal.textContent = '';
      var head = el('div', 'tpmonth'), prev = btn('‹', 'Previous month', function () { move(-1); }), title = el('b', null, MONTHS[mo] + ' ' + y);
      title.setAttribute('aria-live', 'polite');
      prev.disabled = view <= today;
      head.append(title, prev, btn('›', 'Next month', function () { move(1); }));
      var grid = el('div', 'tpgrid');
      ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'].forEach(function (d) { grid.append(el('span', 'tpdow', d)); });
      for (var i = (view.getDay() + 6) % 7; i > 0; i--) grid.append(el('span'));
      for (var n = 1; n <= last; n++) (function (d) {
        var b = el('button', 'tpday secondary', String(d.getDate())), on = d >= today && picked(d, last);
        b.type = 'button'; b.dataset.d = iso(d); b.disabled = d < today || rep === 'daily';
        b.setAttribute('aria-label', d.toDateString()); b.setAttribute('aria-pressed', on);
        b.classList.toggle('sel', on); b.classList.toggle('today', +d === +today);
        b.addEventListener('click', function () { pick(d); });
        grid.append(b);
      })(new Date(y, mo, n));
      grid.addEventListener('keydown', function (e) {
        var step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key], from = document.activeElement.dataset.d;
        if (!step || !from) return;
        e.preventDefault();
        var p = from.split('-'), to = new Date(+p[0], p[1] - 1, +p[2] + step);
        if (to < today) return;
        if (to.getMonth() !== view.getMonth()) view = new Date(to.getFullYear(), to.getMonth(), 1);
        paint(iso(to));
      });
      cal.append(head, grid);
      if (focus) { var t = grid.querySelector('[data-d="' + focus + '"]'); if (t) t.focus(); }
    }
    return paint;
  }

  function clock(f) {
    var time = f.elements.time, lab = time.closest('label'), box = el('div', 'nfdigits');
    var t = time.value.split(':'), h = +t[0], m = +t[1];
    box.setAttribute('role', 'group'); box.setAttribute('aria-label', 'Time');
    function set(nh, nm) { h = (nh + 24) % 24; m = (nm + 60) % 60; time.value = pad(h) + ':' + pad(m); hour.value = H12 ? h % 12 || 12 : pad(h); min.value = pad(m); if (ap) ap.textContent = h < 12 ? 'AM' : 'PM'; said(f); }
    function wheel(name, bump, typed) {
      var c = el('div'), i = el('input'); i.type = 'text'; i.inputMode = 'numeric'; i.maxLength = 2; i.setAttribute('aria-label', name);
      i.addEventListener('focus', function () { i.select(); });
      i.addEventListener('change', function () { typed(parseInt(i.value, 10)); });
      i.addEventListener('keydown', function (e) { var d = { ArrowUp: 1, ArrowDown: -1 }[e.key]; if (d) { e.preventDefault(); bump(d); } });
      c.append(btn('▲', name + ' up', function () { bump(1); }), i, btn('▼', name + ' down', function () { bump(-1); }));
      box.append(c);
      return i;
    }
    var hour = wheel('Hour', function (d) { set(h + d, m); }, function (v) { set(v >= 0 && v < 24 ? (H12 && v <= 12 ? v % 12 + (h < 12 ? 0 : 12) : v) : h, m); });
    box.append(el('b', null, ':'));
    var min = wheel('Minute', function (d) { set(h, d > 0 ? m - m % 5 + 5 : Math.ceil(m / 5) * 5 - 5); }, function (v) { set(h, v >= 0 && v < 60 ? v : m); });
    var ap = H12 ? btn('', 'AM or PM', function () { set(h + 12, m); }) : null;
    if (ap) box.append(ap);
    var wrap = el('div', 'nfclock');
    wrap.append(box); var tz = lab.querySelector('.tz'); if (tz) wrap.append(tz);
    time.hidden = true; lab.replaceWith(wrap); wrap.append(time);
    set(h, m);
  }

  // the words under the calendar come from the server, which is what runs it
  var asked = 0;
  function said(f) {
    var out = f.querySelector('.nfsum'), mine = ++asked;
    if (f.elements.repeat.value === 'now') { out.textContent = 'It starts when you press the last button.'; return; }
    var q = new URLSearchParams();
    new FormData(f).forEach(function (v, k) { if (/^(repeat|date|time|day|month_day)$/.test(k)) q.append(k, v); });
    fetch('/automation/when?' + q, { credentials: 'same-origin' }).then(function (r) { return r.json(); }).then(function (j) {
      if (mine !== asked) return;
      out.textContent = '';
      out.append(el('b', null, j.text + '.'));
      if (j.next) out.append(el('span', 'help', 'Next runs: ' + j.next));
    }).catch(function () {});
  }

  // ---- the steps
  LH.newflow = function (root) {
    var f = (root || document).querySelector('form.nf[data-what]');
    if (!f || f.dataset.ready) return;
    f.dataset.ready = '1'; f.noValidate = true;
    var rest = f.querySelector('#nf-rest'), err = f.querySelector('.nferr'), nav = f.querySelector('.nfnav'), next = nav.querySelector('button'), checked = '', cur = 'Where';
    var back = btn('Back', '', function () { var s = steps(); show(s[Math.max(0, s.indexOf(cur) - 1)]); }); back.className = 'secondary';
    nav.insertBefore(back, next);
    var ol = el('ol', 'nfsteps'); f.insertBefore(ol, f.firstChild);
    var paint = calendar(f); clock(f);

    function steps() {
      var s = Array.prototype.filter.call(f.querySelectorAll('section[data-step]'), function (x) { return x.dataset.ifSave === undefined || (f.elements.remember && f.elements.remember.checked); });
      return s.map(function (x) { return x.dataset.step; });
    }
    function show(step) {
      cur = step;
      var s = steps(), at = s.indexOf(step);
      f.querySelectorAll('section[data-step]').forEach(function (x) { x.hidden = x.dataset.step !== step; });
      ol.textContent = '';
      (s.length > 2 ? s : ['Where', 'When', 'Review']).forEach(function (n, i) { var li = el('li', i < at ? 'dn' : '', n); if (n === step) li.setAttribute('aria-current', 'step'); ol.append(li); });
      back.hidden = at === 0;
      next.textContent = at > 1 && at === s.length - 1 ? rest.dataset.go : 'Next';
      next.hidden = !!f.querySelector('section[data-step="' + step + '"] [data-stop]');
      tell('');
      var sec = f.querySelector('section[data-step="' + step + '"]'), first = sec.querySelector('input:not([type=hidden]):not([hidden]):not(:checked), textarea');
      if (step === 'Login' || step === 'Confirm') { sec.querySelectorAll('input').forEach(function (i) { if (first && first.value && !i.value && i.type === 'password') first = i; }); if (first) first.focus(); } else next.focus({ preventScroll: true });
      if (step === 'When') { paint(); when(); }
    }
    function when() {
      var r = f.elements.repeat.value;
      f.querySelector('.nfwhen').hidden = r === 'now';
      f.querySelector('.nfcal').hidden = r === 'daily';
      paint(); said(f);
    }
    function tell(msg) { err.hidden = !msg; err.textContent = msg; if (msg) err.scrollIntoView({ block: 'nearest' }); }
    function busy(on) { next.disabled = on; if (on) next.setAttribute('aria-busy', 'true'); else next.removeAttribute('aria-busy'); }
    function valid() {
      var bad = null;
      f.querySelectorAll('section[data-step="' + cur + '"] [required]').forEach(function (i) { if (!bad && (i.type === 'checkbox' ? !i.checked : !i.value.trim())) bad = i; });
      if (bad) { tell(bad.type === 'checkbox' ? 'Tick the box to go on.' : 'Fill in ' + (bad.closest('label') ? bad.closest('label').firstChild.textContent.trim().toLowerCase() : 'this field') + ' to go on.'); bad.focus(); return false; }
      if (cur !== 'Login') return true;
      var pw = f.querySelectorAll('section[data-step=Login] input[name^=ssh_password]');
      for (var i = 0; i < pw.length; i++) {
        var key = f.elements[pw[i].name.replace('password', 'key')];
        if (!pw[i].value && !(key && key.value.trim())) { tell(key ? 'Type the password, or use a private key.' : 'Type the update token.'); pw[i].focus(); return false; }
      }
      return true;
    }
    function post(url, data) {
      return fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' }, body: data }).then(function (r) {
        return r.text().then(function (t) { return { r: r, html: t, doc: new DOMParser().parseFromString(t, 'text/html') }; });
      });
    }
    function why(doc) {
      var m = doc.querySelector('main [role=alert]:not([hidden]), main .msg.bad:not([hidden])');
      return m ? m.textContent.trim() : 'That did not work. Nothing was started.';
    }
    // the first two steps, in one text, to know whether the server has to be asked again
    function first() {
      var q = new URLSearchParams();
      new FormData(f).forEach(function (v, k) { if (/^(csrf|what|sel|subject|action|script|system|repeat|date|time|day|month_day)$/.test(k)) q.append(k, v); });
      return q;
    }
    function review() {
      var q = first();
      if (q.toString() === checked) { show(steps()[2]); return; }
      checked = ''; busy(true);
      q.append('from', rest.dataset.batchId || '');
      post('/automation/new', q).then(function (x) {
        busy(false);
        var n = x.doc.querySelector('#nf-rest');
        if (!x.r.ok || !n) { tell(why(x.doc)); return; }
        n = document.importNode(n, true);
        n.querySelectorAll('input[name], textarea[name]').forEach(function (i) { // what was typed before stays
          var was = rest.querySelector('[name="' + i.name + '"]');
          if (!was || i.type === 'hidden' || was.type === 'hidden') return;
          if (i.type === 'checkbox') i.checked = was.checked && was.value === i.value; else i.value = was.value;
        });
        rest.replaceWith(n); rest = n;
        f.setAttribute('action', x.doc.querySelector('form.nf').getAttribute('action'));
        checked = first().toString();
        show(steps()[2]);
      }).catch(function () { busy(false); tell('Could not reach Lighthouse. Nothing was started.'); });
    }
    function finish() {
      busy(true);
      post(f.getAttribute('action'), new URLSearchParams(new FormData(f))).then(function (x) {
        busy(false);
        if (x.r.redirected && new URL(x.r.url).pathname === '/login') { location.assign(x.r.url); return; }
        if (x.r.redirected) { LH.popup.done(x.html, x.r.url, rest.dataset.later ? f.querySelector('.nfsentence').textContent.trim() : ''); return; }
        var more = x.doc.querySelectorAll('.askmore');
        if (more.length) { // the host key or a warning has to be confirmed first
          var to = rest.querySelector('#nf-more'); to.textContent = '';
          more.forEach(function (m) { to.append(document.importNode(m, true)); });
          tell('Check this, tick the box, then press ' + next.textContent + ' again.');
          return;
        }
        tell(why(x.doc));
      }).catch(function () { busy(false); tell('Could not reach Lighthouse. Look under Jobs before you try again.'); });
    }
    f.addEventListener('submit', function (e) {
      e.preventDefault();
      if (next.hidden || next.disabled || !valid()) return;
      var s = steps(), at = s.indexOf(cur);
      if (cur === 'Where') {
        var need = { update: ['sel', 'Tick what to update.'], power: ['subject', 'Choose which one.'], script: ['system', 'Choose where to run it.'] }[f.dataset.what];
        if (f.dataset.what === 'script' && !f.querySelector('input[name=script]:checked')) { tell('Choose a script, or write a new one.'); return; }
        if (!f.querySelector('input[name=' + need[0] + ']:checked')) { tell(need[1]); return; }
        show('When');
      } else if (cur === 'When') review();
      else if (at < s.length - 1) show(s[at + 1]);
      else finish();
    });
    f.addEventListener('change', function (e) {
      if (e.target.name === 'repeat') when();
      if (e.target.name === 'remember') show(cur);
    });
    show('Where');
  };
  LH.newflow(document);
  document.addEventListener('lh:page', function () { LH.newflow(document); });
})();

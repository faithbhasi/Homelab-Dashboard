// Calendar and digital clock for the date and time fields. The page already works with the plain inputs
// (the server only ever reads their YYYY-MM-DD and HH:MM values); this puts a nicer picker on top.
(function () {
  var H12 = document.documentElement.dataset.clock === '12';
  var pad = function (n) { return (n < 10 ? '0' : '') + n; };
  var MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
  var DAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
  var iso = function (d) { return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()); };
  var parseISO = function (s) { var m = /^(\d{4})-(\d\d)-(\d\d)$/.exec(s || ''); return m ? new Date(+m[1], +m[2] - 1, +m[3]) : null; };
  var show12 = function (h, m) { return (h % 12 || 12) + ':' + pad(m) + ' ' + (h < 12 ? 'AM' : 'PM'); };
  var show = function (h, m) { return H12 ? show12(h, m) : pad(h) + ':' + pad(m); };
  var el = function (tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };

  function enhance(box) {
    var inputs = box.querySelectorAll('input');
    var dateIn = box.querySelector('input[type=date]'), timeIn = box.querySelector('input[type=time]');
    if (!timeIn || box.dataset.ready) return;
    box.dataset.ready = '1';
    var label = box.dataset.label || 'Time';
    var btn = el('button', 'tpbtn secondary'); btn.type = 'button';
    var refresh = function () {
      var d = dateIn && parseISO(dateIn.value), t = /^(\d\d):(\d\d)$/.exec(timeIn.value);
      var parts = [];
      if (dateIn) parts.push(d ? DAYS[(d.getDay() + 6) % 7] + ' ' + d.getDate() + ' ' + MONTHS[d.getMonth()].slice(0, 3) + ' ' + d.getFullYear() : 'Pick a date');
      parts.push(t ? show(+t[1], +t[2]) : 'Pick a time');
      btn.textContent = parts.join(', ');
    };
    inputs.forEach(function (i) { i.hidden = true; i.required = false; });
    box.insertBefore(btn, box.firstChild);
    refresh();
    btn.addEventListener('click', function () { open(); });

    function open() {
      var today = new Date(); today.setHours(0, 0, 0, 0);
      var min = (dateIn && parseISO(dateIn.min)) || today;
      var sel = (dateIn && parseISO(dateIn.value)) || null;
      var view = new Date((sel || (min > today ? min : today)).getFullYear(), (sel || (min > today ? min : today)).getMonth(), 1);
      var tm = /^(\d\d):(\d\d)$/.exec(timeIn.value);
      var hour = tm ? +tm[1] : 3, minute = tm ? +tm[2] : 0;

      var pop = el('div', 'tppop'); pop.setAttribute('role', 'dialog'); pop.setAttribute('aria-modal', 'true'); pop.setAttribute('aria-label', label);
      var back = el('div', 'tpback');
      var readout = el('div', 'tpread'); readout.setAttribute('aria-live', 'polite');
      var calWrap = el('div', 'tpcal'), clock = el('div', 'tpclock');
      var tz = el('div', 'tptz help', box.dataset.tz || '');
      var actions = el('div', 'tpacts');
      var ok = el('button', null, 'OK'); ok.type = 'button';
      var cancel = el('button', 'secondary', 'Cancel'); cancel.type = 'button';
      actions.append(cancel, ok);

      function paintRead() {
        var s = '';
        if (dateIn) s += sel ? DAYS[(sel.getDay() + 6) % 7] + ' ' + sel.getDate() + ' ' + MONTHS[sel.getMonth()] + ' ' + sel.getFullYear() + '  ' : 'No date  ';
        readout.textContent = s + show(hour, minute);
      }
      function paintCal() {
        calWrap.textContent = '';
        if (!dateIn) return;
        var head = el('div', 'tpmonth');
        var prev = el('button', 'secondary sm', '‹'); prev.type = 'button'; prev.setAttribute('aria-label', 'Previous month');
        var next = el('button', 'secondary sm', '›'); next.type = 'button'; next.setAttribute('aria-label', 'Next month');
        var ttl = el('b', null, MONTHS[view.getMonth()] + ' ' + view.getFullYear()); ttl.setAttribute('aria-live', 'polite');
        prev.disabled = new Date(view.getFullYear(), view.getMonth(), 0) < min;
        prev.onclick = function () { view = new Date(view.getFullYear(), view.getMonth() - 1, 1); paintCal(); focusDay(); };
        next.onclick = function () { view = new Date(view.getFullYear(), view.getMonth() + 1, 1); paintCal(); focusDay(); };
        head.append(prev, ttl, next);
        var grid = el('div', 'tpgrid'); grid.setAttribute('role', 'grid'); grid.setAttribute('aria-label', ttl.textContent);
        DAYS.forEach(function (d) { grid.append(el('span', 'tpdow', d)); });
        var first = (view.getDay() + 6) % 7, n = new Date(view.getFullYear(), view.getMonth() + 1, 0).getDate();
        for (var i = 0; i < first; i++) grid.append(el('span'));
        for (var d = 1; d <= n; d++) {
          var day = new Date(view.getFullYear(), view.getMonth(), d), b = el('button', 'tpday secondary', String(d));
          b.type = 'button'; b.dataset.d = iso(day);
          b.disabled = day < min;
          if (+day === +today) b.classList.add('today');
          if (sel && +day === +sel) { b.classList.add('sel'); b.setAttribute('aria-pressed', 'true'); }
          b.setAttribute('aria-label', day.toDateString());
          b.onclick = function () { sel = parseISO(this.dataset.d); paintCal(); paintRead(); focusDay(); };
          grid.append(b);
        }
        grid.addEventListener('keydown', function (e) {
          var step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key];
          if (!step || !document.activeElement.dataset.d) return;
          e.preventDefault();
          var to = parseISO(document.activeElement.dataset.d); to.setDate(to.getDate() + step);
          if (to < min) return;
          if (to.getMonth() !== view.getMonth() || to.getFullYear() !== view.getFullYear()) { view = new Date(to.getFullYear(), to.getMonth(), 1); paintCal(); }
          var t = calWrap.querySelector('[data-d="' + iso(to) + '"]'); if (t) t.focus();
        });
        calWrap.append(head, grid);
      }
      function focusDay() {
        var t = calWrap.querySelector('.sel:not(:disabled)') || calWrap.querySelector('.today:not(:disabled)') || calWrap.querySelector('.tpday:not(:disabled)');
        if (t && document.activeElement && !pop.contains(document.activeElement)) t.focus();
      }
      function column(title, items, current, pick) {
        var col = el('div', 'tpcol'); col.append(el('b', null, title));
        var list = el('div', 'tplist'); list.setAttribute('role', 'listbox'); list.setAttribute('aria-label', title);
        items.forEach(function (it) {
          var b = el('button', 'tpitem secondary', it.t); b.type = 'button'; b.setAttribute('role', 'option');
          if (it.v === current) { b.classList.add('sel'); b.setAttribute('aria-selected', 'true'); }
          b.onclick = function () { pick(it.v); paintClock(); paintRead(); };
          list.append(b);
        });
        col.append(list); return col;
      }
      function paintClock() {
        clock.textContent = '';
        var hrs = [], mins = [];
        for (var h = 0; h < 24; h++) hrs.push({ v: h, t: H12 ? String(h % 12 || 12) + (h < 12 ? ' AM' : ' PM') : pad(h) });
        for (var m = 0; m < 60; m += 5) mins.push({ v: m, t: pad(m) });
        // free typing: any minute, not only the five-minute steps
        var typed = el('label', 'tptype', 'Type a time ');
        var inp = el('input'); inp.type = 'text'; inp.inputMode = 'numeric'; inp.size = H12 ? 8 : 5; inp.value = show(hour, minute);
        inp.setAttribute('aria-label', 'Type the time'); inp.placeholder = H12 ? '3:30 PM' : '15:30';
        inp.onchange = function () {
          var m = /^\s*(\d{1,2})[:.]?(\d\d)\s*(am|pm)?\s*$/i.exec(inp.value);
          if (!m) { inp.value = show(hour, minute); return; }
          var h = +m[1], mi = +m[2];
          if (m[3]) { h = h % 12 + (m[3].toLowerCase() === 'pm' ? 12 : 0); }
          if (h > 23 || mi > 59) { inp.value = show(hour, minute); return; }
          hour = h; minute = mi; paintClock(); paintRead();
        };
        typed.append(inp);
        var cols = el('div', 'tpcols');
        cols.append(column('Hour', hrs, hour, function (v) { hour = v; }), column('Minute', mins, minute - minute % 5 === minute ? minute : -1, function (v) { minute = v; }));
        clock.append(typed, cols);
        clock.querySelectorAll('.tpitem.sel').forEach(function (b) { b.scrollIntoView({ block: 'nearest' }); });
      }
      function close() { pop.remove(); back.remove(); document.removeEventListener('keydown', keys, true); btn.focus(); }
      function keys(e) {
        if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); return; }
        if (e.key !== 'Tab') return;
        var f = Array.prototype.filter.call(pop.querySelectorAll('button:not(:disabled), input'), function (x) { return x.offsetParent !== null; });
        if (!f.length) return;
        var first = f[0], last = f[f.length - 1];
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
        else if (!pop.contains(document.activeElement)) { e.preventDefault(); first.focus(); }
      }
      cancel.onclick = close; back.onclick = close;
      ok.onclick = function () {
        if (dateIn) { if (!sel) { readout.textContent = 'Pick a date first'; return; } dateIn.value = iso(sel); dateIn.dispatchEvent(new Event('change', { bubbles: true })); }
        timeIn.value = pad(hour) + ':' + pad(minute); timeIn.dispatchEvent(new Event('change', { bubbles: true }));
        refresh(); close();
      };
      pop.append(readout, calWrap, clock, tz, actions);
      document.body.append(back, pop);
      document.addEventListener('keydown', keys, true);
      paintCal(); paintClock(); paintRead();
      var r = btn.getBoundingClientRect(), ph = pop.offsetHeight, pw = pop.offsetWidth;
      var top = r.bottom + 6; if (top + ph > window.innerHeight - 8) top = Math.max(8, r.top - ph - 6); if (top + ph > window.innerHeight - 8) top = Math.max(8, window.innerHeight - ph - 8);
      pop.style.top = top + 'px';
      pop.style.left = Math.max(8, Math.min(r.left, document.documentElement.clientWidth - pw - 8)) + 'px';
      (calWrap.querySelector('.sel:not(:disabled)') || calWrap.querySelector('.today:not(:disabled)') || calWrap.querySelector('.tpday:not(:disabled)') || ok).focus();
    }
  }
  var LH = (window.LH = window.LH || {});
  LH.pickers = function (root) { (root || document).querySelectorAll('.tpick').forEach(enhance); };
  LH.pickers(document);
})();

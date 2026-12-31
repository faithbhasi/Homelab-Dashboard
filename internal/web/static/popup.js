// A form, a set of steps or a running job opens in a popup over the page you are on, and the address does not
// change. A link is not changed: it still goes to its page without JavaScript, and with a modifier key or a middle
// click. The popup shows the page's own content and sends its forms with fetch: the next step or a refusal
// replaces what it shows, and a finished action closes it and refreshes the page underneath.
(function () {
  'use strict';
  if (typeof HTMLDialogElement === 'undefined' || !window.fetch || !window.DOMParser) return;
  var LH = (window.LH = window.LH || {});
  // the pages that open here, by path
  var POPUP = /^\/(start|apps|board\/layout|automation\/new|systems\/new|systems\/\d+|systems\/\d+\/(updates|credentials|credentials\/forget|details|delete|power\/\w+)|containers\/\d+\/\w+\/\w+|guests\/\d+\/[^/]+\/\w+\/\d+\/\w+|credentials\/\d+\/rotate|jobs\/\d+|patch\/\d+|items\/\d+|tiles\/choose|scripts\/(new|\d+)|updates\/[0-9a-f]{12})$/;
  var WIDE = /^\/(start|apps|board|automation\/new|jobs|scripts|updates|patch|systems\/\d+\/updates)/;
  var STAY = /^\/apps$|\/credentials$/; // lists you go on working in after a save
  var dlg = null, body = null, title = null, opener = null, path = '', dirty = false, changed = false, turn = 0;

  function make() {
    if (dlg) return;
    dlg = document.createElement('dialog');
    dlg.className = 'modal poplg';
    dlg.setAttribute('aria-labelledby', 'poplg-title');
    dlg.innerHTML = '<header><h3 id="poplg-title" tabindex="-1"></h3><button type="button" class="icon" aria-label="Close">×</button></header><div class="pad popbody"></div>';
    document.body.appendChild(dlg);
    title = dlg.querySelector('h3'); body = dlg.querySelector('.popbody');
    dlg.querySelector('button.icon').addEventListener('click', leave);
    var down = null; // selecting text and letting go outside is not a click outside
    dlg.addEventListener('pointerdown', function (e) { down = e.target; });
    dlg.addEventListener('click', function (e) { if (e.target === dlg && down === dlg) leave(); });
    // keydown and not cancel: a browser closes on the second Esc whatever cancel says
    dlg.addEventListener('keydown', function (e) { if (e.key === 'Escape' && !document.querySelector('.tppop')) { e.preventDefault(); leave(); } });
    dlg.addEventListener('cancel', function (e) { if (dirty) { e.preventDefault(); leave(); } });
    dlg.addEventListener('close', function () {
      turn++; dirty = false;
      body.textContent = '';
      if (opener && document.contains(opener)) opener.focus();
      opener = null;
      if (changed) { changed = false; if (LH.refresh) LH.refresh(); }
    });
    body.addEventListener('click', inside);
    body.addEventListener('submit', send);
    body.addEventListener('input', function (e) { if (e.isTrusted && !e.target.closest('.leave, [data-autosave]')) dirty = true; });
  }

  // LH.leave asks in a bar at the bottom of a popup before typed details are thrown away
  LH.leave = function (box, isDirty, done) {
    var bar = box.querySelector('.leave');
    if (!isDirty) { done(); return; }
    if (bar) { bar.querySelector('button').focus(); return; }
    bar = document.createElement('div');
    bar.className = 'leave'; bar.setAttribute('role', 'alertdialog'); bar.setAttribute('aria-label', 'Close without saving?');
    bar.innerHTML = '<p>Close without saving what you typed?</p><button type="button" class="sm">Keep editing</button><button type="button" class="secondary sm danger">Close</button>';
    var b = bar.querySelectorAll('button'), back = document.activeElement;
    b[0].addEventListener('click', function () { bar.remove(); if (back && back.focus) back.focus(); });
    b[1].addEventListener('click', function () { bar.remove(); done(); });
    box.appendChild(bar);
    b[0].focus();
  };
  function leave() { LH.leave(dlg, dirty, close); }
  function close() { if (dlg && dlg.open) dlg.close(); }

  function popupURL(a) {
    if (!a || !a.href || a.target === '_blank' || a.hasAttribute('download')) return null;
    var u;
    try { u = new URL(a.href, location.href); } catch (e) { return null; }
    if (u.origin !== location.origin || u.searchParams.has('page')) return null; // ?page=1: "Open as a page"
    if (u.pathname === '/systems' && u.searchParams.get('add') === 'host') return u; // what kind of system to add
    return POPUP.test(u.pathname) ? u : null;
  }

  function parse(html) { return new DOMParser().parseFromString(html, 'text/html'); }

  // fill the popup with the content of a fetched page; false when the page is not one this can show
  function show(html, url) {
    var doc = parse(html), main = doc.querySelector('main');
    if (!main) return false;
    main.querySelectorAll('.backlink, a.back, nav.crumbs, details.tip, .setnav').forEach(function (x) { x.remove(); });
    var run = main.querySelector('.updbody[data-batch]'); // a running update, without the dialog around it
    if (run) { main.textContent = ''; main.appendChild(run); }
    var h = run ? null : main.querySelector('h1, h2');
    var t = h ? h.textContent.trim() : doc.title.replace(/ ·.*$/, '');
    if (h) h.remove();
    path = new URL(url, location.href).pathname;
    dlg.classList.toggle('wide', WIDE.test(path));
    title.textContent = t || 'Lighthouse';
    var bar = dlg.querySelector('.leave'); if (bar) bar.remove();
    dirty = false;
    body.textContent = '';
    Array.prototype.forEach.call(main.childNodes, function (n) { body.appendChild(document.importNode(n, true)); });
    if (LH.pickers) LH.pickers(body);
    if (LH.livelog) LH.livelog(body);
    if (LH.newflow) LH.newflow(body);
    // the title when the popup is for reading, and on touch, where a focused field would open the keyboard over it
    var f = !/\/details$/.test(path) && !matchMedia('(pointer:coarse)').matches && Array.prototype.find.call(body.querySelectorAll('input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([type=file]), select, textarea'), function (i) { return !i.closest('details:not([open])'); }) || title;
    f.focus({ preventScroll: true });
    body.scrollTop = 0;
    return true;
  }

  function load(url) {
    var mine = ++turn;
    return fetch(url, { credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }).then(function (r) {
      if (r.redirected && !POPUP.test(new URL(r.url).pathname)) { location.assign(r.url); return; }
      return r.text().then(function (t) { if (mine === turn && !show(t, r.url)) throw new Error('not a page'); });
    }).catch(function () { if (mine === turn) location.assign(url); });
  }

  function open(url, from) {
    make();
    opener = from || opener;
    if (!dlg.open) dlg.showModal();
    body.textContent = 'Loading…';
    title.textContent = '';
    return load(url);
  }

  // links inside the popup: more popup pages stay, Cancel and Back close, everything else goes where it goes
  function inside(e) {
    var a = e.target.closest && e.target.closest('a[href]');
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
    if (/^\s*(cancel|close)\s*$/i.test(a.textContent)) { e.preventDefault(); leave(); return; }
    var u = popupURL(a);
    if (u) { e.preventDefault(); LH.leave(dlg, dirty, function () { load(u.href); }); return; }
    if (/^\s*(←\s*back|back)/i.test(a.textContent) || a.getAttribute('href') === '/') { e.preventDefault(); leave(); }
  }

  function note(text) {
    var n = body.querySelector('.popnote');
    if (!n) { n = document.createElement('p'); n.className = 'popnote msg bad'; n.setAttribute('role', 'alert'); body.insertBefore(n, body.firstChild); }
    n.textContent = text;
    n.scrollIntoView({ block: 'nearest' });
  }

  function send(e) {
    var f = e.target;
    if (!f || f.tagName !== 'FORM' || e.defaultPrevented) return;
    if (/^\/updates\//.test(f.getAttribute('action') || '')) return; // the update dialog takes it
    e.preventDefault();
    var post = f.method.toLowerCase() === 'post', by = e.submitter;
    var url = (by && by.getAttribute('formaction')) || f.getAttribute('action') || location.pathname;
    var data = new FormData(f);
    if (by && by.name) data.append(by.name, by.value);
    var opts = { credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } };
    if (post) {
      opts.method = 'POST';
      opts.body = f.enctype === 'multipart/form-data' ? data : new URLSearchParams(data);
    } else url += (url.indexOf('?') < 0 ? '?' : '&') + new URLSearchParams(data).toString();
    var btns = Array.prototype.filter.call(f.querySelectorAll('button:not([type=button])'), function (b) { return !b.disabled; });
    btns.forEach(function (b) { b.disabled = true; });
    if (by) by.setAttribute('aria-busy', 'true');
    var ready = function () { btns.forEach(function (b) { b.disabled = false; }); if (by) by.removeAttribute('aria-busy'); };
    var was = path, mine = ++turn;
    fetch(url, opts).then(function (r) {
      return r.text().then(function (t) {
        if (mine !== turn) { if (post && LH.refresh) LH.refresh(); return; } // the popup was closed meanwhile
        var to = new URL(r.url).pathname;
        if (r.redirected && to === '/login') { location.assign(r.url); return; }
        if (post && r.ok) changed = true;
        if (r.redirected && post && (!POPUP.test(to) || (to === was && !STAY.test(to)))) {
          // the action is done: say so on the page you were on
          var ok = parse(t).querySelector('main [data-toast], main .msg.ok[role=status]');
          dirty = false; close();
          if (ok) LH.toast(ok.textContent.trim());
          return;
        }
        if (r.status >= 400) { // a refusal without a form of its own leaves what you typed alone
          var d = parse(t).querySelector('main');
          if (d && !d.querySelector('form')) {
            var m = d.querySelector('.msg.bad, [role=alert]') || d.querySelector('p');
            ready(); note(m ? m.textContent.trim() : 'That did not work. Nothing was changed.');
            return;
          }
        }
        var y = body.scrollTop, act = by && /^(up|down):/.test(by.value) && by.value;
        if (!show(t, r.url)) throw new Error('page');
        if (!act || r.status >= 400) return;
        body.scrollTop = y; // the same arrow is ready for the next step, or the other one at the end of the list
        var id = act.split(':')[1], b = body.querySelector('button[value="' + act + '"]:not(:disabled)') || body.querySelector('button[value="up:' + id + '"]:not(:disabled), button[value="down:' + id + '"]:not(:disabled)');
        if (b) b.focus();
      });
    }).catch(function () { ready(); note('Could not reach Lighthouse. Nothing was changed.'); });
  }

  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href]');
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
    if (dlg && dlg.contains(a)) return;
    var u = popupURL(a);
    if (!u) return;
    e.preventDefault();
    var menu = a.closest('[popover]'), from = a;
    if (menu && menu.hidePopover) {
      while (menu.parentNode.closest('[popover]')) menu = menu.parentNode.closest('[popover]');
      from = document.querySelector('[popovertarget="' + menu.id + '"]');
      menu.hidePopover();
    }
    open(u.href, from);
  });
  // the New popup has done its work: show the live log, or say what was saved and close
  function done(html, url, said) {
    changed = true; dirty = false;
    if (!said && dlg && dlg.open) { show(html, url); return; }
    if (!said) { location.assign(url); return; }
    if (dlg && dlg.open) close(); else location.assign('/automation?view=schedules');
    LH.toast(said);
  }
  // a finished job: fetch the log again, so the outcome shows
  document.addEventListener('lh:jobend', function () {
    var run = dlg && dlg.open && body.querySelector('[data-batch]');
    if (run) load('/updates/' + run.getAttribute('data-batch'));
  });
  LH.popup = { open: open, close: close, done: done, touch: function () { changed = true; } };
})();

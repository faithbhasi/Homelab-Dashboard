// Pages that are only a form or a short task open in a popup over the page you are on: add or edit a system,
// New automation (all its steps), Apps, Bookmarks, Widgets, Look and CSS, a job's log, credentials. A link is
// not changed: it still goes to its page without JavaScript, and with a modifier key or a middle click.
// The popup shows the page's own content and sends its forms with fetch. A finished action closes the popup
// and shows the result on the page you were on; a refusal or the next step of a wizard replaces what the
// popup shows.
(function () {
  'use strict';
  if (typeof HTMLDialogElement === 'undefined' || !window.fetch || !window.DOMParser) return;
  var LH = (window.LH = window.LH || {});
  // the pages that open here, by path
  var POPUP = /^\/(apps|bookmarks|widgets|board|board\/layout|arrange|automation\/new|systems\/new|systems\/\d+|systems\/\d+\/updates|systems\/\d+\/credentials|credentials\/\d+\/rotate|jobs\/\d+|patch\/\d+|items\/\d+|tiles\/choose)$/;
  var dlg = null, body = null, title = null, opener = null;

  function make() {
    if (dlg) return;
    dlg = document.createElement('dialog');
    dlg.className = 'modal wide poplg';
    dlg.setAttribute('aria-labelledby', 'poplg-title');
    dlg.innerHTML = '<header><h3 id="poplg-title"></h3><button type="button" class="icon" aria-label="Close">×</button></header><div class="pad popbody"></div>';
    document.body.appendChild(dlg);
    title = dlg.querySelector('h3'); body = dlg.querySelector('.popbody');
    dlg.querySelector('button.icon').addEventListener('click', close);
    dlg.addEventListener('click', function (e) { if (e.target === dlg) close(); });
    dlg.addEventListener('close', function () {
      body.textContent = '';
      if (opener && document.contains(opener)) opener.focus();
      opener = null;
    });
    body.addEventListener('click', inside);
    body.addEventListener('submit', send);
  }
  function close() { if (dlg && dlg.open) dlg.close(); }

  function popupURL(a) {
    if (!a || !a.href || a.target === '_blank' || a.hasAttribute('data-popup') || a.hasAttribute('download')) return null;
    var u;
    try { u = new URL(a.href, location.href); } catch (e) { return null; }
    if (u.origin !== location.origin) return null;
    if (u.pathname === '/systems' && u.searchParams.get('add') === 'host') return u; // the Host kinds, part of Add a system
    if (!POPUP.test(u.pathname)) return null;
    return u;
  }

  // fill the popup with the content of a fetched page; false when the page is not one this can show
  function show(html) {
    var doc = new DOMParser().parseFromString(html, 'text/html');
    var main = doc.querySelector('main');
    if (!main) return false;
    var h = main.querySelector('h1, h2');
    var t = h ? h.textContent.trim() : (doc.title || '').replace(/ ·.*$/, '');
    if (h) h.remove();
    main.querySelectorAll('.backlink, a.back, nav.crumbs, details.tip').forEach(function (x) { x.remove(); });
    title.textContent = t || 'Lighthouse';
    body.textContent = '';
    Array.prototype.forEach.call(main.childNodes, function (n) { body.appendChild(document.importNode(n, true)); });
    if (body.querySelector('#appsform') && !(LH.logoctl)) {
      var s = document.createElement('script'); s.src = '/static/logoctl.js'; s.onload = function () { LH.logoctl(body); }; document.head.appendChild(s);
    }
    if (LH.pickers) LH.pickers(body);
    if (LH.livelog) LH.livelog(body);
    if (LH.logoctl) LH.logoctl(body);
    var f = body.querySelector('input:not([type=hidden]):not([type=checkbox]):not([type=radio]), select, textarea');
    if (f) { try { f.focus({ preventScroll: true }); } catch (e) { f.focus(); } }
    body.scrollTop = 0;
    return true;
  }

  function load(url) {
    return fetch(url, { credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }).then(function (r) {
      if (r.redirected && !POPUP.test(new URL(r.url).pathname)) { location.assign(r.url); return true; }
      return r.text().then(function (t) { return show(t); });
    });
  }

  function open(url, from) {
    make();
    opener = from || null;
    if (!dlg.open) dlg.showModal();
    body.textContent = 'Loading…';
    title.textContent = '';
    return load(url).then(function (ok) { if (ok === false) throw new Error('not a page'); }).catch(function () { location.assign(url); });
  }

  // links inside the popup: more popup pages stay, Cancel and Back close, everything else goes where it goes
  function inside(e) {
    var a = e.target.closest && e.target.closest('a[href]');
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
    var u = popupURL(a);
    if (u) { e.preventDefault(); body.textContent = 'Loading…'; load(u.href).catch(function () { location.assign(u.href); }); return; }
    if (/^\s*(cancel|close|←\s*back|back to)/i.test(a.textContent) || a.getAttribute('href') === '/') { e.preventDefault(); close(); }
  }

  function send(e) {
    var f = e.target;
    if (!f || f.tagName !== 'FORM' || e.defaultPrevented) return;
    e.preventDefault();
    var method = (f.method || 'get').toUpperCase();
    var submitter = e.submitter;
    var action = (submitter && submitter.getAttribute('formaction')) || f.getAttribute('action') || location.pathname;
    var data = new FormData(f);
    if (submitter && submitter.name) data.append(submitter.name, submitter.value);
    var opts = { credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } };
    var url = action;
    if (method === 'GET') {
      url = action + (action.indexOf('?') < 0 ? '?' : '&') + new URLSearchParams(data).toString();
    } else {
      opts.method = 'POST';
      opts.body = (f.enctype === 'multipart/form-data') ? data : new URLSearchParams(data);
    }
    var btns = f.querySelectorAll('button:not([type=button])'); btns.forEach(function (b) { b.disabled = true; });
    fetch(url, opts).then(function (r) {
      if (r.redirected) {
        var p = new URL(r.url).pathname;
        // the action is done: show its result on the page you were on (a popup page just closes)
        if (/\/credentials$/.test(p) && POPUP.test(p)) { return r.text().then(show); } // it shows what is saved now
        if (POPUP.test(p)) { location.reload(); } else { location.assign(r.url); }
        return;
      }
      return r.text().then(function (t) { if (!show(t)) throw new Error('page'); });
    }).catch(function () { btns.forEach(function (b) { b.disabled = false; }); var n = body.querySelector('.popnote'); if (!n) { n = document.createElement('p'); n.className = 'popnote msg bad'; n.setAttribute('role', 'alert'); body.insertBefore(n, body.firstChild); } n.textContent = 'Could not reach Lighthouse. Nothing was changed.'; });
  }

  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href]');
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
    if (dlg && dlg.contains(a)) return;
    var sd = a.closest('dialog.sysdlg'); // a link in the details popup replaces it
    if (a.closest('.rail, .topbar nav, footer')) return; // the main sections stay pages
    var u = popupURL(a);
    if (!u) return;
    e.preventDefault();
    var menu = a.closest('[popover]'); if (menu && menu.hidePopover) { try { menu.hidePopover(); } catch (x) { } }
    if (sd) sd.close();
    open(u.href, sd ? null : a);
  });
  LH.popup = { open: open, close: close };
})();

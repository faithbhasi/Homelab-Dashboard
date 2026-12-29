// Tabs, sub-tabs, sorting and filters change the content without loading the whole page again. The page that is
// fetched is the same one a click without JavaScript opens, and each tab keeps its own address, so Back, refresh and
// bookmarks work. Anything unexpected falls back to opening the address the plain way.
(function () {
  'use strict';
  if (!window.fetch || !window.DOMParser || !window.history.pushState) return;
  var LH = (window.LH = window.LH || {});
  var TAB = /^\/($|systems(\/credentials)?$|automation$|settings(\/(alerts|security|audit|backup|appearance))?$)/;
  var turn = 0, at = location.pathname + location.search;

  function put(html, focus) {
    var doc = new DOMParser().parseFromString(html, 'text/html');
    var main = document.querySelector('.stage > main'), next = doc.querySelector('.stage > main');
    if (!main || !next) throw new Error('not a page of the app');
    // the layout editor keeps its own state, so it is entered and left with a real page load
    if (doc.getElementById('editbar') || document.getElementById('editbar')) throw new Error('layout editor');
    var key = document.activeElement && (document.activeElement.id || document.activeElement.getAttribute('href'));
    main.replaceWith(document.importNode(next, true));
    ['.topbar h1', '#pageact', '.rail'].forEach(function (s) {
      var o = document.querySelector(s), n = doc.querySelector(s);
      if (o && n) o.replaceWith(document.importNode(n, true));
    });
    // the theme buttons are outside what was replaced: they come back to this page, not to the one opened first
    var here = doc.querySelector('.themeform [name=next]');
    if (here) document.querySelectorAll('.themeform [name=next]').forEach(function (i) { i.value = here.value; });
    document.title = doc.title;
    document.body.className = doc.body.className;
    doc.querySelectorAll('script[src]').forEach(function (s) {
      var src = s.getAttribute('src');
      if (document.querySelector('script[src="' + src + '"]')) return;
      var x = document.createElement('script'); x.src = src; document.body.appendChild(x);
    });
    if (LH.pickers) LH.pickers(document);
    if (LH.livelog) LH.livelog(document);
    document.dispatchEvent(new Event('lh:page'));
    if (focus && key) {
      var f = document.getElementById(key) || Array.prototype.find.call(document.querySelectorAll('.rail a, .stage a'), function (a) { return a.getAttribute('href') === key; });
      if (f) f.focus({ preventScroll: true });
    }
  }

  // how: 'push' adds a step to Back, 'replace' keeps the step, 'none' leaves the address alone
  function go(url, how, opts) {
    var mine = ++turn, u = new URL(url, location.href);
    document.documentElement.classList.add('loading');
    return fetch(url, Object.assign({ credentials: 'same-origin', headers: { 'X-Requested-With': 'lh' } }, opts || {})).then(function (r) {
      if (r.status >= 500) throw new Error('server');
      if (r.redirected && !TAB.test(new URL(r.url).pathname)) { location.assign(r.url); return; }
      return r.text().then(function (html) {
        if (mine !== turn) return; // a later click won
        if (how === 'push') {
          history.replaceState({ y: window.scrollY }, '');
          put(html, true);
          var to = r.redirected ? new URL(r.url) : u;
          history.pushState({ y: 0 }, '', to.pathname + to.search + u.hash);
        } else {
          put(html, true);
          if (how === 'replace') history.replaceState({ y: window.scrollY }, '', u.pathname + u.search);
        }
        at = location.pathname + location.search;
        if (how === 'push') {
          var t = u.hash && document.getElementById(u.hash.slice(1));
          if (t) t.scrollIntoView(); else window.scrollTo(0, 0);
        }
      });
    }).finally(function () { if (mine === turn) document.documentElement.classList.remove('loading'); });
  }

  function plain(e) { return e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey; }

  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href]');
    if (!a || plain(e) || a.target || a.hasAttribute('download') || a.closest('dialog')) return;
    var u = new URL(a.href, location.href);
    if (u.origin !== location.origin || !TAB.test(u.pathname) || u.searchParams.has('edit') || u.searchParams.has('add')) return;
    if (u.hash && u.pathname + u.search === at) return; // a place on this page
    e.preventDefault();
    var menu = a.closest('[popover]');
    if (menu && menu.hidePopover) menu.hidePopover();
    go(u.href, a.hasAttribute('data-swap') ? 'replace' : 'push').catch(function () { location.assign(u.href); });
  });

  // small forms that only change what the page shows
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (e.defaultPrevented || !f.matches || !f.matches('form[data-swap]')) return;
    e.preventDefault();
    var data = new URLSearchParams(new FormData(f)), b = e.submitter;
    if (b && b.name) data.append(b.name, b.value);
    if (b) { b.disabled = true; b.setAttribute('aria-busy', 'true'); }
    go(f.action, 'none', { method: 'POST', body: data }).catch(function () { LH.toast('Could not reach Lighthouse. Reload the page to see where things stand.', true); if (b) { b.disabled = false; b.removeAttribute('aria-busy'); } });
  });

  window.addEventListener('popstate', function (e) {
    if (location.pathname + location.search === at) return;
    if (LH.popup) LH.popup.close();
    var y = (e.state && e.state.y) || 0;
    go(location.href, 'none').then(function () { window.scrollTo(0, y); }).catch(function () { location.reload(); });
  });

  // fetch the page you are on again, after something on it changed
  LH.refresh = function () { return go(location.pathname + location.search, 'none').catch(function () { location.reload(); }); };
})();
